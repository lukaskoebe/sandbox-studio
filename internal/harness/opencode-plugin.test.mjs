import assert from "node:assert/strict"
import { Buffer } from "node:buffer"
import { EventEmitter } from "node:events"
import { readFile } from "node:fs/promises"
import test from "node:test"
import vm from "node:vm"

const source = await readFile(new URL("./opencode-plugin.js", import.meta.url), "utf8")

function loadPlugin(spawn, timers = { setTimeout, clearTimeout }, plainDashes = false) {
  const script = source
    .replace("const PLAIN_DASHES = false\n", `const PLAIN_DASHES = ${plainDashes}\n`)
    .replace('import { spawn } from "node:child_process"', "const spawn = injectedSpawn")
    .replace('import { Buffer } from "node:buffer"', "const Buffer = injectedBuffer")
    .replace("export default {", "globalThis.pluginDefinition = {")
  const context = {
    injectedSpawn: spawn,
    injectedBuffer: Buffer,
    AbortController,
    ...timers,
  }
  vm.runInNewContext(script, context, { filename: "opencode-plugin.js" })
  return context.pluginDefinition
}

function sessionInfo(id, directory) {
  return {
    id,
    directory,
    projectID: "project-test",
    time: { created: 1, updated: 1 },
    title: "Test session",
    version: "1",
  }
}

function v2SessionInfo(id, directory) {
  return {
    id,
    projectID: "project-test",
    location: { directory },
  }
}

function v2UserMessage(id, text) {
  return {
    id,
    time: { created: 1 },
    text,
    type: "user",
  }
}

function v2AssistantMessage(id, text) {
  return {
    id,
    time: { created: 2, completed: 3 },
    type: "assistant",
    agent: "build",
    model: { providerID: "test", id: "model-test" },
    content: [{ type: "text", text }],
  }
}

function sessionMessage(sessionID, id, role, text) {
  return {
    info: {
      id,
      role,
      sessionID,
      time: role === "user" ? { created: 1 } : { created: 1, completed: 2 },
    },
    parts: [{ type: "text", text }],
  }
}

function modelHookEvent(sessionID, system, messages = []) {
  return {
    sessionID,
    agent: "build",
    model: { providerID: "test", id: "model-test" },
    system,
    messages,
    options: {},
    tools: {},
  }
}

function fakeSpawn(replyFor, records = []) {
  return (command, args, options) => {
    const child = new EventEmitter()
    child.stdout = new EventEmitter()
    child.stdin = new EventEmitter()
    child.killSignals = []
    child.kill = (signal) => {
      child.killSignals.push(signal)
      return true
    }
    child.stdin.end = (input) => {
      const record = {
        command,
        args,
        options,
        input: String(input),
        payload: JSON.parse(String(input)),
        child,
      }
      records.push(record)
      queueMicrotask(() => {
        try {
          const reply = replyFor(record.args[1], record.payload)
          child.stdout.emit("data", Buffer.from(JSON.stringify(reply ?? {})))
          child.emit("close", 0)
        } catch (error) {
          child.emit("error", error)
        }
      })
    }
    return child
  }
}

function createEventQueue() {
  const items = []
  const waiters = []
  let signal
  return {
    get signal() {
      return signal
    },
    push(value) {
      const waiter = waiters.shift()
      if (waiter) waiter({ value, done: false })
      else items.push(value)
    },
    subscribe(options) {
      signal = options.signal
      return {
        [Symbol.asyncIterator]() {
          return this
        },
        next() {
          if (items.length) return Promise.resolve({ value: items.shift(), done: false })
          if (signal.aborted) return Promise.resolve({ done: true })
          return new Promise((resolve) => {
            const waiter = (result) => resolve(result)
            waiters.push(waiter)
            signal.addEventListener(
              "abort",
              () => {
                const index = waiters.indexOf(waiter)
                if (index >= 0) waiters.splice(index, 1)
                resolve({ done: true })
              },
              { once: true },
            )
          })
        },
      }
    },
  }
}

async function settleUntil(predicate) {
  for (let attempt = 0; attempt < 50; attempt += 1) {
    if (predicate()) return
    await new Promise((resolve) => setImmediate(resolve))
  }
  assert.fail("plugin callback did not settle")
}

test("exports a dependency-free dual V1 and V2 plugin definition", () => {
  const plugin = loadPlugin(() => {
    throw new Error("unexpected subprocess")
  })
  assert.equal(plugin.id, "sandbox-studio.memory")
  assert.equal(typeof plugin.setup, "function")
  assert.equal(typeof plugin.server, "function")
  assert.doesNotMatch(source, /export\s+(?:const|function)\s+StudioMemory/)
  assert.doesNotMatch(source, /from\s+["']@opencode\/plugin["']/)
})

test("V1 retains prompt/context hooks and bounded transcript extraction", async () => {
  const records = []
  const plugin = loadPlugin(
    fakeSpawn((event) => {
      if (event === "session-start") return { context: "startup memory" }
      if (event === "user-prompt") return { context: "prompt memory" }
      return {}
    }, records),
  )
  const client = {
    session: {
      get: async () => ({ data: { directory: "/workspace/v1-session" } }),
      messages: async () => ({
        data: [
          sessionMessage("ses-v1", "msg-user", "user", "remember this"),
          sessionMessage("ses-v1", "msg-assistant", "assistant", "saved"),
          {
            ...sessionMessage("ses-v1", "msg-internal", "assistant", "internal"),
            parts: [{ type: "text", text: "internal", synthetic: true }],
          },
        ],
      }),
    },
  }
  const hooks = await plugin.server({ client, directory: "/plugin-root" })

  await hooks.event({
    event: { type: "session.created", properties: { info: sessionInfo("ses-v1", "/workspace/v1-session") } },
  })
  const message = {
    message: { id: "msg_0001", sessionID: "ses-v1", role: "user" },
    parts: [
      { id: "prt_0001a", sessionID: "ses-v1", messageID: "msg_0001", type: "text", text: "Where is the setting?" },
      { id: "prt_0001b", sessionID: "ses-v1", messageID: "msg_0001", type: "text", text: "synthetic", synthetic: true },
    ],
  }
  await hooks["chat.message"]({ sessionID: "ses-v1", messageID: "msg_0001" }, message)
  // The recall goes with the user's message, after its parts; the system prompt keeps the pack only.
  assert.deepEqual(plain(message.parts[2]), {
    id: "prt_0001b-studio-memory",
    sessionID: "ses-v1",
    messageID: "msg_0001",
    type: "text",
    text: "prompt memory",
    synthetic: true,
  })
  assert.ok(message.parts.map((part) => part.id).every((id, i, ids) => i === 0 || ids[i - 1] < id))
  const output = { system: [] }
  await hooks["experimental.chat.system.transform"]({ sessionID: "ses-v1" }, output)
  assert.deepEqual(output.system, ["startup memory"])
  const again = { system: [] }
  await hooks["experimental.chat.system.transform"]({ sessionID: "ses-v1" }, again)
  assert.deepEqual(again.system, output.system)

  const compactOutput = { context: [] }
  await hooks["experimental.session.compacting"]({ sessionID: "ses-v1" }, compactOutput)
  assert.deepEqual(compactOutput.context, ["startup memory"])
  await hooks.event({ event: { type: "session.idle", properties: { sessionID: "ses-v1" } } })

  const calls = records.map((record) => [record.args[1], record.payload])
  assert.equal(calls.filter(([event]) => event === "session-start").length, 1)
  assert.equal(records[0].command, "/opt/studio/bin/studio-agent")
  assert.deepEqual(Array.from(records[0].args), ["hook", "session-start", "--harness", "opencode"])
  assert.deepEqual(Array.from(records[0].options.stdio), ["pipe", "pipe", "ignore"])
  assert.deepEqual(calls.find(([event]) => event === "user-prompt")[1], {
    sessionID: "ses-v1",
    prompt: "Where is the setting?",
    cwd: "/workspace/v1-session",
  })
  assert.equal(calls.find(([event]) => event === "pre-compact")[1].transcript, "user: remember this\nassistant: saved\n")
  assert.equal(calls.find(([event]) => event === "stop")[1].cwd, "/workspace/v1-session")
  assert.equal(calls.find(([event]) => event === "stop")[1].transcript, "user: remember this\nassistant: saved\n")
})

test("V1 tells tool calls about a host sleep, a failed one with the next model request", async () => {
  const records = []
  let now = 1000
  const plugin = loadPlugin(
    fakeSpawn((event, payload) => {
      if (event === "tool-end" && payload.durationMs === 5000) return { context: "The host slept." }
      if (event === "tool-error") return { context: "The host slept." }
      return {}
    }, records),
    { setTimeout, clearTimeout, performance: { now: () => now } },
  )
  const hooks = await plugin.server({ client: {}, directory: "/plugin-root" })
  const call = (callID) => ({ tool: "bash", sessionID: "ses-t", callID })

  await hooks["tool.execute.before"](call("c1"), { args: {} })
  now += 5000
  const output = { title: "", output: "done", metadata: {} }
  await hooks["tool.execute.after"]({ ...call("c1"), args: {} }, output)
  assert.equal(output.output, "done\n\nThe host slept.")

  // An MCP result with content parts gets a text part; a quiet answer changes nothing.
  await hooks["tool.execute.before"](call("c2"), { args: {} })
  now += 5000
  const mcp = { title: "", metadata: {}, content: [{ type: "text", text: "r" }] }
  await hooks["tool.execute.after"]({ ...call("c2"), args: {} }, mcp)
  // The part is made in the plugin's realm, so compare its JSON.
  assert.deepEqual(JSON.parse(JSON.stringify(mcp.content)), [
    { type: "text", text: "r" },
    { type: "text", text: "The host slept." },
  ])
  await hooks["tool.execute.before"](call("c3"), { args: {} })
  now += 10
  const quiet = { title: "", output: "fine", metadata: {} }
  await hooks["tool.execute.after"]({ ...call("c3"), args: {} }, quiet)
  assert.equal(quiet.output, "fine")

  // A call that threw never reaches tool.execute.after: its error part does.
  await hooks.event({
    event: { type: "message.part.updated", properties: { sessionID: "ses-t", part: { type: "text", sessionID: "ses-t", text: "x" } } },
  })
  await hooks.event({
    event: {
      type: "message.part.updated",
      properties: {
        sessionID: "ses-t",
        part: {
          type: "tool",
          tool: "webfetch",
          callID: "c4",
          sessionID: "ses-t",
          state: { status: "error", error: "timed out", input: {}, time: { start: 1000, end: 121250 } },
        },
      },
    },
  })
  const system = { system: [] }
  await hooks["experimental.chat.system.transform"]({ sessionID: "ses-t" }, system)
  assert.deepEqual(system.system, ["About your webfetch call that failed: The host slept."])
  const later = { system: [] }
  await hooks["experimental.chat.system.transform"]({ sessionID: "ses-t" }, later)
  assert.deepEqual(later.system, [])

  const calls = records.map((record) => [record.args[1], record.payload])
  assert.deepEqual(calls, [
    ["tool-end", { sessionID: "ses-t", durationMs: 5000 }],
    ["tool-end", { sessionID: "ses-t", durationMs: 5000 }],
    ["tool-end", { sessionID: "ses-t", durationMs: 10 }],
    ["tool-error", { sessionID: "ses-t", durationMs: 120250 }],
  ])
})

test("V1 keeps a failed call's sleep note when another failed call has none", async () => {
  // Studio tells a sleep to one call of the session only; the others get nothing.
  for (const [order, notes] of [
    ["the note first", ["The host slept.", ""]],
    ["the note last", ["", "The host slept."]],
    ["two notes", ["The host slept.", "It slept again."]],
  ]) {
    const plugin = loadPlugin(
      fakeSpawn((event, payload) => (event === "tool-error" ? { context: notes[payload.durationMs - 1] } : {})),
    )
    const hooks = await plugin.server({ client: {}, directory: "/plugin-root" })
    for (const [i, tool] of ["webfetch", "github_search"].entries()) {
      await hooks.event({
        event: {
          type: "message.part.updated",
          properties: {
            sessionID: "ses-p",
            part: {
              type: "tool",
              tool,
              callID: `p${i}`,
              sessionID: "ses-p",
              state: { status: "error", error: "timed out", input: {}, time: { start: 1000, end: 1001 + i } },
            },
          },
        },
      })
    }
    const system = { system: [] }
    await hooks["experimental.chat.system.transform"]({ sessionID: "ses-p" }, system)
    const want = notes
      .map((note, i) => (note ? `About your ${["webfetch", "github_search"][i]} call that failed: ${note}` : ""))
      .filter(Boolean)
      .join("\n\n")
    assert.deepEqual(system.system, [want], order)
  }
})

test("transcript extraction retains a bounded tail and its original offset", async () => {
  const records = []
  const plugin = loadPlugin(fakeSpawn(() => ({}), records))
  const hooks = await plugin.server({
    directory: "/workspace",
    client: {
      session: {
        messages: async () => ({
          data: [sessionMessage("ses-long", "msg-long", "user", "x".repeat(200 * 1024))],
        }),
      },
    },
  })
  await hooks["experimental.session.compacting"]({ sessionID: "ses-long" }, { context: [] })
  const payload = records[0].payload
  assert.ok(payload.transcript.length <= 128 * 1024)
  assert.ok(payload.transcriptOffset > 0)
  assert.ok(Buffer.byteLength(records[0].input, "utf8") <= 1024 * 1024)
})

test("V2 resolves session directories, injects prompt context, extracts on compact and idle, and aborts events", async () => {
  const records = []
  const plugin = loadPlugin(
    fakeSpawn((event, payload) => {
      if (event === "session-start") return { context: `start:${payload.source}` }
      if (event === "user-prompt") return { context: "prompt memory" }
      return {}
    }, records),
  )
  const registered = new Map()
  const queue = createEventQueue()
  const ctx = {
    location: { directory: "/plugin-root" },
    session: {
      hook: async (name, callback) => {
        registered.set(name, callback)
        return { dispose() {} }
      },
      get: async ({ sessionID }) => v2SessionInfo(sessionID, `/session/${sessionID}`),
      context: async () => [
        v2UserMessage("msg_idle_user", "idle transcript"),
        v2AssistantMessage("msg_idle_assistant", "assistant transcript"),
      ],
    },
    event: { subscribe: (options) => queue.subscribe(options) },
  }
  const cleanup = await plugin.setup(ctx)

  queue.push({
    id: "evt_created",
    type: "session.created",
    created: 1,
    durable: { aggregateID: "ses_v2", seq: 0, version: 1 },
    data: {
      sessionID: "ses_v2",
      projectID: "project-test",
      location: { directory: "/session/from-event" },
      slug: "test-session",
      version: "2.0.26",
    },
  })
  await settleUntil(() => records.some((record) => record.args[1] === "session-start"))
  const promptEvent = {
    sessionID: "ses_v2",
    messageID: "msg_v2_user",
    prompt: { text: "Find the API port" },
    metadata: { from: "client" },
    delivery: "steer",
  }
  await registered.get("prompt")(promptEvent)
  // The recall rides in the message's metadata, and the prompt the user typed is unchanged.
  assert.equal(promptEvent.prompt.text, "Find the API port")
  assert.deepEqual(plain(promptEvent.metadata), { from: "client", sandboxStudioRecall: "prompt memory" })
  const modelEvent = modelHookEvent("ses_v2", [{ type: "text", text: "start:startup" }])
  await registered.get("context")(modelEvent)
  await registered.get("context")(modelEvent)
  assert.deepEqual(modelEvent.system.map((part) => ({ type: part.type, text: part.text })), [
    { type: "text", text: "start:startup" },
  ])

  const compactEvent = modelHookEvent("ses_v2", [{ type: "text", text: "start:startup" }], [
    { role: "user", content: [{ type: "text", text: "before compact" }] },
  ])
  await registered.get("compaction")(compactEvent)
  assert.deepEqual(compactEvent.system, [{ type: "text", text: "start:startup" }])

  queue.push({
    id: "evt_compaction_failed",
    type: "session.compaction.failed",
    created: 2,
    data: { sessionID: "ses_v2", reason: "manual" },
  })
  queue.push({
    id: "evt_compacted",
    type: "session.compaction.ended",
    created: 2,
    data: { sessionID: "ses_v2", reason: "manual", text: "## Objective" },
  })
  await settleUntil(() => records.filter((record) => record.args[1] === "session-start").length === 2)
  queue.push({
    id: "evt_succeeded",
    type: "session.execution.succeeded",
    created: 3,
    data: { sessionID: "ses_v2" },
  })
  await settleUntil(() => records.some((record) => record.args[1] === "stop"))
  await cleanup()
  assert.equal(queue.signal.aborted, true)

  const calls = records.map((record) => [record.args[1], record.payload])
  assert.equal(calls.filter(([event]) => event === "session-start").length, 2)
  assert.equal(calls.find(([event]) => event === "session-start")[1].cwd, "/session/from-event")
  const compactStart = calls.find(([event, payload]) => event === "session-start" && payload.source === "compact")
  assert.equal(compactStart[1].cwd, "/session/from-event")
  assert.equal(calls.find(([event]) => event === "user-prompt")[1].cwd, "/session/from-event")
  assert.deepEqual(calls.find(([event]) => event === "pre-compact")[1], {
    sessionID: "ses_v2",
    cwd: "/session/from-event",
    transcript: "user: before compact\n",
    transcriptOffset: 0,
  })
  assert.deepEqual(calls.find(([event]) => event === "stop")[1], {
    sessionID: "ses_v2",
    cwd: "/session/from-event",
    transcript: "user: idle transcript\nassistant: assistant transcript\n",
    transcriptOffset: 0,
  })
})

function v2Context(queue, registered, tools) {
  return {
    location: { directory: "/plugin-root" },
    session: {
      hook: async (name, callback) => {
        registered.set(name, callback)
        return { dispose() {} }
      },
      get: async ({ sessionID }) => v2SessionInfo(sessionID, `/session/${sessionID}`),
      context: async () => [v2UserMessage("msg_user", "hello")],
    },
    event: { subscribe: (options) => queue.subscribe(options) },
    ...(tools ? {
      tool: {
        hook: async (name, callback) => {
          tools.set(name, callback)
          return { dispose() {} }
        },
      },
    } : {}),
  }
}

// A copy in this realm: the plugin's objects come from the vm context's.
function plain(value) {
  return JSON.parse(JSON.stringify(value))
}

function toolEvent(id, extra = {}) {
  return { tool: "shell", codemode: false, sessionID: "ses_tools", agent: "build", messageID: "msg_1", id, input: {}, ...extra }
}

test("V2 ends a turn on each of OpenCode 2's execution end events", async () => {
  const records = []
  const plugin = loadPlugin(fakeSpawn(() => ({}), records))
  const queue = createEventQueue()
  const cleanup = await plugin.setup(v2Context(queue, new Map()))
  for (const type of ["session.execution.succeeded", "session.execution.failed", "session.execution.interrupted", "session.idle"]) {
    queue.push({ id: `evt_${type}`, type, created: 1, data: { sessionID: "ses_turns" } })
  }
  queue.push({ id: "evt_marker", type: "session.deleted", created: 2, data: { sessionID: "ses_turns" } })
  await settleUntil(() => records.filter((record) => record.args[1] === "stop").length === 3)
  await new Promise((resolve) => setImmediate(resolve))
  const stops = records.filter((record) => record.args[1] === "stop")
  assert.equal(stops.length, 3)
  assert.deepEqual(stops[0].payload, {
    sessionID: "ses_turns",
    cwd: "/session/ses_turns",
    transcript: "user: hello\n",
    transcriptOffset: 0,
  })
  await cleanup()
})

test("V2 tells tool calls about a host sleep after their result or error", async () => {
  const records = []
  const plugin = loadPlugin(fakeSpawn((event) => (event === "tool-end" || event === "tool-error" ? { context: `slept (${event})` } : {}), records))
  const tools = new Map()
  const cleanup = await plugin.setup(v2Context(createEventQueue(), new Map(), tools))
  assert.deepEqual(plain([...tools.keys()]), ["execute.before", "execute.after"])

  await tools.get("execute.before")(toolEvent("call_1"))
  const done = toolEvent("call_1", { status: "completed", result: { output: { exit: 0 }, content: [{ type: "text", text: "ok" }], metadata: { exit: 0 } } })
  await tools.get("execute.after")(done)
  assert.deepEqual(plain(done.result), {
    output: { exit: 0 },
    content: [{ type: "text", text: "ok" }, { type: "text", text: "slept (tool-end)" }],
    metadata: { exit: 0 },
  })

  // A result without content is what OpenCode would make of its output, then the note.
  const stringContent = toolEvent("call_2", { status: "completed", result: { content: "plain" } })
  await tools.get("execute.after")(stringContent)
  assert.deepEqual(plain(stringContent.result.content.map((part) => part.text)), ["plain", "slept (tool-end)"])
  const outputOnly = toolEvent("call_3", { status: "completed", result: { output: { a: 1 }, content: [] } })
  await tools.get("execute.after")(outputOnly)
  assert.deepEqual(plain(outputOnly.result.content.map((part) => part.text)), ['{"a":1}', "slept (tool-end)"])

  const failed = toolEvent("call_4", { status: "error", error: { message: "exit 1", metadata: { exit: 1 } } })
  await tools.get("execute.after")(failed)
  assert.deepEqual(plain(failed.error), { message: "exit 1\n\nslept (tool-error)", metadata: { exit: 1 } })

  // A call a Code Mode script makes leaves its note to the script's own call.
  await tools.get("execute.before")(toolEvent("call_5", { codemode: true }))
  const inner = toolEvent("call_5", { codemode: true, status: "completed", result: { content: [{ type: "text", text: "inner" }] } })
  await tools.get("execute.after")(inner)
  assert.deepEqual(plain(inner.result.content), [{ type: "text", text: "inner" }])

  const calls = records.map((record) => [record.args[1], record.payload])
  assert.deepEqual(calls.map(([event]) => event), ["tool-end", "tool-end", "tool-end", "tool-error"])
  assert.equal(calls[0][1].sessionID, "ses_tools")
  assert.equal(typeof calls[0][1].durationMs, "number")
  assert.equal(calls[1][1].durationMs, 0)
  await cleanup()
})

test("V2 leaves a tool result alone when Studio has no note or is unavailable", async () => {
  const plugin = loadPlugin(fakeSpawn(() => {
    throw new Error("studio-agent unavailable")
  }))
  const tools = new Map()
  const cleanup = await plugin.setup(v2Context(createEventQueue(), new Map(), tools))
  const result = { content: [{ type: "text", text: "ok" }] }
  const done = toolEvent("call_1", { status: "completed", result })
  await tools.get("execute.after")(done)
  assert.equal(done.result, result)
  const error = { message: "boom" }
  const failed = toolEvent("call_2", { status: "error", error })
  await tools.get("execute.after")(failed)
  assert.equal(failed.error, error)
  // Malformed events never throw: a rejected execute.before would fail the call.
  await tools.get("execute.before")(undefined)
  await tools.get("execute.after")(undefined)
  await cleanup()

  // Without OpenCode's tool hook API, setup still registers the memory hooks.
  const registered = new Map()
  const without = await plugin.setup(v2Context(createEventQueue(), registered))
  assert.deepEqual(plain([...registered.keys()]), ["prompt", "context", "compaction"])
  await without()
})

test("V2 adds each prompt's recall to its own message on every request, the system prompt unchanged", async () => {
  let n = 0
  const plugin = loadPlugin(fakeSpawn((event) => {
    if (event === "session-start") return { context: "pack" }
    if (event === "user-prompt") return { context: `recall ${++n}` }
    return {}
  }))
  const registered = new Map()
  const cleanup = await plugin.setup(v2Context(createEventQueue(), registered))
  const metadata = []
  for (const text of ["first question", "second question"]) {
    const event = { sessionID: "ses_cache", messageID: `msg_${text}`, prompt: { text }, delivery: "steer" }
    await registered.get("prompt")(event)
    metadata.push(event.metadata)
  }
  // OpenCode builds each request from the stored messages, with their metadata.
  const user = (id, text, meta) => ({ id, role: "user", content: [{ type: "text", text }], ...(meta ? { metadata: meta } : {}) })
  const assistant = { id: "msg_a", role: "assistant", content: [{ type: "text", text: "answer" }] }
  const request = (messages) => {
    const event = modelHookEvent("ses_cache", [], messages)
    return registered.get("context")(event).then(() => event)
  }
  const stored = [user("msg_1", "first question", metadata[0]), assistant, user("msg_2", "second question", metadata[1])]
  const one = await request(stored)
  const two = await request(stored)
  assert.deepEqual(plain(one.messages.map((m) => m.content.map((part) => part.text))), [
    ["first question", "recall 1"],
    ["answer"],
    ["second question", "recall 2"],
  ])
  assert.deepEqual(plain(two.messages), plain(one.messages))
  assert.deepEqual(plain(one.system), [{ type: "text", text: "pack" }])
  assert.deepEqual(plain(two.system), plain(one.system))
  // The session's own messages are left as they were.
  assert.equal(stored[0].content.length, 1)
  // A request built again from messages that already carry the recall adds it once.
  const built = await request(plain(one.messages).map((m, i) => ({ ...m, metadata: stored[i].metadata })))
  assert.deepEqual(plain(built.messages.map((m) => m.content.length)), [2, 1, 2])
  await cleanup()
})

test("V1 sends no recall part when OpenCode gave the message no part ID, and none for an empty recall", async () => {
  const plugin = loadPlugin(fakeSpawn((event, payload) => {
    if (event === "user-prompt") return { context: payload.prompt === "quiet" ? "" : "recall" }
    return {}
  }))
  const hooks = await plugin.server({ client: {}, directory: "/plugin-root" })
  const unnamed = { message: { id: "msg_1" }, parts: [{ type: "text", text: "no id" }] }
  await hooks["chat.message"]({ sessionID: "ses-x" }, unnamed)
  assert.equal(unnamed.parts.length, 1)
  const quiet = { message: { id: "msg_2" }, parts: [{ id: "prt_2", type: "text", text: "quiet" }] }
  await hooks["chat.message"]({ sessionID: "ses-x" }, quiet)
  assert.equal(quiet.parts.length, 1)
  const output = { system: [] }
  await hooks["experimental.chat.system.transform"]({ sessionID: "ses-x" }, output)
  assert.deepEqual(output.system, [])
})

test("V2 session.moved updates the directory and refreshes session context", async () => {
  const records = []
  const plugin = loadPlugin(fakeSpawn((event, payload) => {
    if (event === "session-start") return { context: `start:${payload.source}` }
    if (event === "user-prompt") return { context: "prompt memory" }
    return {}
  }, records))
  const registered = new Map()
  const queue = createEventQueue()
  const ctx = {
    location: { directory: "/plugin-root" },
    session: {
      hook: async (name, callback) => {
        registered.set(name, callback)
        return { dispose() {} }
      },
      get: async ({ sessionID }) => v2SessionInfo(sessionID, "/session/from-get"),
      context: async () => [],
    },
    event: { subscribe: (options) => queue.subscribe(options) },
  }
  const cleanup = await plugin.setup(ctx)
  queue.push({
    id: "evt_moved_created",
    type: "session.created",
    created: 1,
    durable: { aggregateID: "ses_moved", seq: 0, version: 1 },
    data: {
      sessionID: "ses_moved",
      projectID: "project-test",
      location: { directory: "/session/original" },
      slug: "moved-session",
      version: "2.0.26",
    },
  })
  await settleUntil(() => records.some((record) => record.args[1] === "session-start"))
  await registered.get("prompt")({ sessionID: "ses_moved", prompt: { text: "before move" } })

  queue.push({
    id: "evt_moved",
    type: "session.moved",
    created: 2,
    durable: { aggregateID: "ses_moved", seq: 1, version: 1 },
    data: {
      sessionID: "ses_moved",
      location: { directory: "/session/moved" },
      projectID: "project-test",
    },
  })
  await settleUntil(() => records.some((record) =>
    record.args[1] === "session-start" &&
    record.payload.source === "resume" &&
    record.payload.cwd === "/session/moved",
  ))

  const context = modelHookEvent("ses_moved", [])
  await registered.get("context")(context)
  assert.deepEqual(context.system.map((part) => part.text), ["start:resume"])
  const prompt = records.find((record) => record.args[1] === "user-prompt")
  assert.equal(prompt.payload.cwd, "/session/original")
  const starts = records.filter((record) => record.args[1] === "session-start")
  assert.deepEqual(starts.map((record) => [record.payload.source, record.payload.cwd]), [
    ["startup", "/session/original"],
    ["resume", "/session/moved"],
  ])
  await cleanup()
})

test("V2 session.deleted clears cached state from data.sessionID", async () => {
  const records = []
  const plugin = loadPlugin(fakeSpawn((event, payload) => {
    if (event === "session-start") return { context: `start:${payload.source}` }
    return {}
  }, records))
  const registered = new Map()
  const queue = createEventQueue()
  const ctx = {
    location: { directory: "/plugin-root" },
    session: {
      hook: async (name, callback) => {
        registered.set(name, callback)
        return { dispose() {} }
      },
      get: async ({ sessionID }) => v2SessionInfo(sessionID, "/session/deleted"),
      context: async () => [],
    },
    event: { subscribe: (options) => queue.subscribe(options) },
  }
  const cleanup = await plugin.setup(ctx)
  queue.push({
    id: "evt_delete_created",
    type: "session.created",
    created: 1,
    durable: { aggregateID: "ses_deleted", seq: 0, version: 1 },
    data: {
      sessionID: "ses_deleted",
      projectID: "project-test",
      location: { directory: "/session/deleted" },
      slug: "deleted-session",
      version: "2.0.26",
    },
  })
  await settleUntil(() => records.some((record) => record.args[1] === "session-start"))
  queue.push({
    id: "evt_deleted",
    type: "session.deleted",
    created: 2,
    durable: { aggregateID: "ses_deleted", seq: 1, version: 2 },
    data: { sessionID: "ses_deleted" },
  })
  queue.push({
    id: "evt_recreated",
    type: "session.created",
    created: 3,
    durable: { aggregateID: "ses_deleted", seq: 2, version: 1 },
    data: {
      sessionID: "ses_deleted",
      projectID: "project-test",
      location: { directory: "/session/recreated" },
      slug: "recreated-session",
      version: "2.0.26",
    },
  })
  await settleUntil(() => records.filter((record) => record.args[1] === "session-start").length === 2)

  const starts = records.filter((record) => record.args[1] === "session-start")
  assert.deepEqual(starts.map((record) => [record.payload.source, record.payload.cwd]), [
    ["startup", "/session/deleted"],
    ["startup", "/session/recreated"],
  ])
  await cleanup()
})

test("V2 context resumes a reloaded session without a prompt and deduplicates concurrent starts", async () => {
  const records = []
  const plugin = loadPlugin(fakeSpawn((event, payload) => {
    if (event === "session-start") return { context: `start:${payload.source}` }
    return {}
  }, records))
  const registered = new Map()
  const queue = createEventQueue()
  const ctx = {
    location: { directory: "/plugin-root" },
    session: {
      hook: async (name, callback) => {
        registered.set(name, callback)
        return { dispose() {} }
      },
      get: async ({ sessionID }) => v2SessionInfo(sessionID, `/session/${sessionID}`),
      context: async () => [],
    },
    event: { subscribe: (options) => queue.subscribe(options) },
  }
  const cleanup = await plugin.setup(ctx)
  const first = modelHookEvent("ses_reloaded", [])
  const continuation = modelHookEvent("ses_reloaded", [])
  await Promise.all([
    registered.get("context")(first),
    registered.get("context")(continuation),
  ])

  assert.deepEqual(first.system.map((part) => part.text), ["start:resume"])
  assert.deepEqual(continuation.system.map((part) => part.text), ["start:resume"])
  const starts = records.filter((record) => record.args[1] === "session-start")
  assert.equal(starts.length, 1)
  assert.equal(starts[0].payload.sessionID, "ses_reloaded")
  assert.equal(starts[0].payload.source, "resume")
  assert.equal(starts[0].payload.cwd, "/session/ses_reloaded")
  await cleanup()
})

test("V2 fails setup when a required hook or event subscription cannot register", async () => {
  const plugin = loadPlugin(() => {
    throw new Error("unexpected subprocess")
  })
  const session = {
    hook: async (name) => {
      if (name === "context") throw new Error("context hook registration failed")
      return { dispose() {} }
    },
  }
  await assert.rejects(
    plugin.setup({
      session,
      event: { subscribe: () => createEventQueue().subscribe({ signal: new AbortController().signal }) },
    }),
    /context hook registration failed/,
  )

  await assert.rejects(
    plugin.setup({
      session: { hook: async () => ({ dispose() {} }) },
      event: { subscribe: () => { throw new Error("event subscription failed") } },
    }),
    /event subscription failed/,
  )
})

test("V2 resumes sessions through the prompt hook and fails open when the hook process is unavailable", async () => {
  const records = []
  const plugin = loadPlugin(fakeSpawn(() => {
    throw new Error("studio-agent unavailable")
  }, records))
  const registered = new Map()
  const ctx = {
    location: { directory: "/plugin-root" },
    session: {
      hook: async (name, callback) => {
        registered.set(name, callback)
        return { dispose() {} }
      },
      get: async ({ sessionID }) => v2SessionInfo(sessionID, "/resumed-session"),
      context: async () => [],
    },
    event: { subscribe: () => createEventQueue().subscribe({ signal: new AbortController().signal }) },
  }
  const cleanup = await plugin.setup(ctx)
  await registered.get("prompt")({ sessionID: "ses_resumed", prompt: { text: "Continue" } })
  const modelEvent = modelHookEvent("ses_resumed", [])
  await registered.get("context")(modelEvent)
  assert.deepEqual(modelEvent.system, [])
  await cleanup()

  const starts = records.filter((record) => record.args[1] === "session-start")
  const prompts = records.filter((record) => record.args[1] === "user-prompt")
  assert.equal(starts.length, 1)
  assert.equal(starts[0].payload.source, "resume")
  assert.equal(starts[0].payload.cwd, "/resumed-session")
  assert.equal(prompts[0].payload.cwd, "/resumed-session")
})

// A hung or noisy child must not stall OpenCode or inject an unbounded response.
test("hook subprocess failures release the timer and return no context", async (t) => {
  for (const mode of ["timeout", "oversized", "malformed", "nonzero"]) {
    await t.test(mode, async () => {
      let timerCleared = false
      const child = new EventEmitter()
      child.stdout = new EventEmitter()
      child.stdin = new EventEmitter()
      const kills = []
      child.kill = (signal) => kills.push(signal)
      child.stdin.end = () => queueMicrotask(() => {
        if (mode === "timeout") return
        const body = mode === "oversized" ? "x".repeat(128 * 1024 + 1)
          : mode === "malformed" ? "invalid JSON" : '{"context":"discard on failure"}'
        child.stdout.emit("data", Buffer.from(body))
        if (mode !== "oversized") child.emit("close", mode === "nonzero" ? 1 : 0)
      })
      const plugin = loadPlugin(() => child, {
        setTimeout(callback, delay) {
          assert.equal(delay, 8000)
          if (mode === "timeout") queueMicrotask(callback)
          return 1
        },
        clearTimeout() { timerCleared = true },
      })
      const hooks = await plugin.server({ client: {}, directory: "/workspace" })
      await hooks.event({ event: { type: "session.created", properties: { info: sessionInfo("ses-fail", "/workspace") } } })
      const output = { system: [] }
      await hooks["experimental.chat.system.transform"]({ sessionID: "ses-fail" }, output)
      assert.deepEqual(output.system, [])
      assert.equal(timerCleared, true)
      if (mode === "timeout" || mode === "oversized") assert.ok(kills.includes("SIGKILL"))
    })
  }
})

// With the user's setting on, studio-agent rewrites the calls that write, and the agent hears it
// with the result. Other calls, calls without an em dash and failures run as they are.
test("em dashes in what a call writes are replaced only while the setting is on", async () => {
  const answer = (event, payload) =>
    event === "tool-start"
      ? { input: { ...payload.input, content: "a - b" }, context: "replaced" }
      : {}
  const setup = async (spawn, on) => {
    const plugin = loadPlugin(spawn, undefined, on)
    const tools = new Map()
    const cleanup = await plugin.setup({
      location: { directory: "/plugin-root" },
      session: {
        hook: async () => ({ dispose() {} }),
        get: async ({ sessionID }) => v2SessionInfo(sessionID, "/workspace"),
        context: async () => [],
      },
      tool: { hook: async (name, callback) => (tools.set(name, callback), { dispose() {} }) },
      event: { subscribe: () => createEventQueue().subscribe({ signal: new AbortController().signal }) },
    })
    const v1 = await plugin.server({ client: {}, directory: "/workspace" })
    return { tools, v1, cleanup }
  }
  const call = (tool, input) => ({ id: `call_${tool}`, sessionID: "ses_d", tool, input, codemode: false })

  const records = []
  const { tools, v1, cleanup } = await setup(fakeSpawn(answer, records), true)
  const write = call("write", { path: "x", content: "a \u2014 b" })
  await tools.get("execute.before")(write)
  assert.deepEqual(plain(write.input), { path: "x", content: "a - b" })
  assert.deepEqual(plain(records[0].payload), { tool: "write", input: { path: "x", content: "a \u2014 b" }, cwd: "/workspace" })
  const after = { ...write, status: "completed", result: { output: "Wrote it" } }
  await tools.get("execute.after")(after)
  assert.deepEqual(plain(after.result.content.map((part) => part.text)), ["Wrote it", "replaced"])

  const args = { filePath: "x", content: "a \u2014 b" }
  await v1["tool.execute.before"]({ tool: "write", callID: "c1", sessionID: "ses_d" }, { args })
  assert.deepEqual(plain(args), { filePath: "x", content: "a - b" }) // the object OpenCode 1.x runs with
  const output = { output: "Wrote it" }
  await v1["tool.execute.after"]({ tool: "write", callID: "c1", sessionID: "ses_d" }, output)
  assert.equal(output.output, "Wrote it\n\nreplaced")

  const asked = () => records.filter((record) => record.args[1] === "tool-start").length
  assert.equal(asked(), 2)
  await tools.get("execute.before")(call("grep", { pattern: "\u2014" }))
  await tools.get("execute.before")(call("write", { path: "x", content: "plain" }))
  assert.equal(asked(), 2)
  await cleanup()

  const off = []
  const without = await setup(fakeSpawn(answer, off), false)
  const same = call("write", { path: "x", content: "a \u2014 b" })
  await without.tools.get("execute.before")(same)
  assert.equal(same.input.content, "a \u2014 b")
  assert.equal(off.length, 0)
  await without.cleanup()

  const failing = await setup(fakeSpawn(() => { throw new Error("no agent") }, []), true)
  const kept = call("write", { path: "x", content: "a \u2014 b" })
  await failing.tools.get("execute.before")(kept)
  assert.equal(kept.input.content, "a \u2014 b")
  await failing.cleanup()
})
