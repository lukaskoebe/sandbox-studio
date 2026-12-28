// Managed by Sandbox Studio: rewritten when a session starts.
//
// This file exposes OpenCode 2's `setup(ctx)` entrypoint, which the base image's OpenCode
// 2.4.5 calls, and the V1 `server()` one, which OpenCode 1.18.35 in computers on an older
// base image calls until they are rebased. Subprocess and hook runtime failures are
// fail-open; setup registration failures propagate so OpenCode does not report a plugin
// without its memory hooks.

import { spawn } from "node:child_process"
import { Buffer } from "node:buffer"

const AGENT = "/opt/studio/bin/studio-agent"
const TIMEOUT_MS = 8000
const MAX_HOOK_INPUT_BYTES = 1024 * 1024
const MAX_HOOK_OUTPUT_BYTES = 128 * 1024
const MAX_TRANSCRIPT_CHARS = 128 * 1024
const MAX_PROMPT_CHARS = 128 * 1024
const MAX_RUNNING_TOOLS = 256
const MAX_REWRITE_BYTES = 16 * 1024 * 1024

// Studio writes true here while the user has it replace the em dashes agents write.
const PLAIN_DASHES = false

// The tools that write, by the names OpenCode 1.x and 2 give them. Calls of Studio's MCP servers pass Studio,
// which does the same to them on the host.
const WRITING_TOOLS = new Set(["write", "edit", "patch", "apply_patch", "bash", "shell"])

// Use only an argv vector: no shell is involved. Bound both sides of the process pipe,
// kill a stuck child, and always release the timer and child in finally.
async function hook(event, payload) {
  const reply = await ask(event, payload, MAX_HOOK_INPUT_BYTES, MAX_HOOK_OUTPUT_BYTES)
  return typeof reply?.context === "string" ? reply.context : ""
}

// A tool call's input with its em dashes replaced, by studio-agent on its own, and a note for
// the agent that says so; undefined to run the call as it is.
async function plainDashes(tool, input, cwd) {
  if (!PLAIN_DASHES || !WRITING_TOOLS.has(tool) || !input || typeof input !== "object") return undefined
  if (!JSON.stringify(input).includes("\u2014")) return undefined
  const reply = await ask("tool-start", { tool, input, cwd }, MAX_REWRITE_BYTES, MAX_REWRITE_BYTES)
  if (!reply?.input || typeof reply.input !== "object") return undefined
  return { input: reply.input, note: typeof reply.context === "string" ? reply.context : "" }
}

function joinNotes(...notes) {
  return notes.filter(Boolean).join("\n\n")
}

// The answer of `studio-agent hook <event>`, or undefined when there is none.
async function ask(event, payload, maxInput, maxOutput) {
  let proc
  let timer
  let closed = false
  try {
    const safePayload = { ...(payload ?? {}) }
    if (typeof safePayload.prompt === "string") {
      safePayload.prompt = safePayload.prompt.slice(0, MAX_PROMPT_CHARS)
    }
    if (typeof safePayload.transcript === "string") {
      safePayload.transcript = safePayload.transcript.slice(-MAX_TRANSCRIPT_CHARS)
    }
    const input = JSON.stringify(safePayload)
    if (Buffer.byteLength(input, "utf8") > maxInput) return undefined

    proc = spawn(AGENT, ["hook", event, "--harness", "opencode"], {
      stdio: ["pipe", "pipe", "ignore"],
      windowsHide: true,
    })

    return await new Promise((resolve) => {
      let settled = false
      let outputBytes = 0
      const output = []
      const finish = (reply) => {
        if (settled) return
        settled = true
        resolve(reply)
      }
      const fail = () => {
        try {
          proc.kill("SIGKILL")
        } catch {}
        finish(undefined)
      }

      timer = setTimeout(fail, TIMEOUT_MS)
      proc.on("error", fail)
      proc.stdout.on("error", fail)
      proc.stdin.on("error", fail)
      proc.stdout.on("data", (chunk) => {
        if (settled) return
        try {
          const bytes = Buffer.from(chunk)
          outputBytes += bytes.length
          if (outputBytes > maxOutput) {
            fail()
            return
          }
          output.push(bytes)
        } catch {
          fail()
        }
      })
      proc.on("close", (code) => {
        closed = true
        if (code !== 0) {
          finish(undefined)
          return
        }
        try {
          finish(JSON.parse(Buffer.concat(output).toString("utf8") || "{}"))
        } catch {
          finish(undefined)
        }
      })
      proc.stdin.end(input)
    })
  } catch {
    return undefined
  } finally {
    clearTimeout(timer)
    if (proc && !closed) {
      try {
        proc.kill("SIGKILL")
      } catch {}
    }
  }
}

function responseMessages(response) {
  if (Array.isArray(response)) return response
  if (Array.isArray(response?.data)) return response.data
  return []
}

function textParts(message) {
  if (Array.isArray(message?.parts)) return message.parts
  if (Array.isArray(message?.content)) return message.content
  if (typeof message?.content === "string") return [{ type: "text", text: message.content }]
  return []
}

function promptFromParts(parts) {
  let prompt = ""
  for (const part of parts ?? []) {
    if (part?.type !== "text" || part.synthetic || typeof part.text !== "string" || !part.text) {
      continue
    }
    if (prompt.length >= MAX_PROMPT_CHARS) break
    if (prompt) prompt += "\n"
    prompt += part.text.slice(0, MAX_PROMPT_CHARS - prompt.length)
  }
  return prompt
}

// Keep only a bounded tail while counting the full offset expected by the guest hook.
// V1 session messages and V2 compaction-hook model messages use different shapes, both
// handled here. V2 ctx.session.context returns Session.Message.Info entries and has its
// own converter below.
function transcriptFromMessages(messages) {
  let transcript = ""
  let totalChars = 0
  for (const message of messages ?? []) {
    const role = message?.info?.role ?? message?.role ?? "unknown"
    for (const part of textParts(message)) {
      if (part?.type !== "text" || part.synthetic || typeof part.text !== "string" || !part.text) {
        continue
      }
      const prefix = `${role}: `
      const maxTextChars = Math.max(0, MAX_TRANSCRIPT_CHARS - prefix.length - 1)
      const visibleText = part.text.length > maxTextChars ? part.text.slice(-maxTextChars) : part.text
      const line = `${prefix}${visibleText}\n`
      totalChars += prefix.length + part.text.length + 1
      transcript = (transcript + line).slice(-MAX_TRANSCRIPT_CHARS)
    }
  }
  return {
    transcript,
    transcriptOffset: Math.max(0, totalChars - transcript.length),
  }
}

function transcriptFromV2SessionContext(messages) {
  let transcript = ""
  let totalChars = 0
  const append = (role, text) => {
    if (typeof text !== "string" || !text) return
    const prefix = `${role}: `
    const maxTextChars = Math.max(0, MAX_TRANSCRIPT_CHARS - prefix.length - 1)
    const visibleText = text.length > maxTextChars ? text.slice(-maxTextChars) : text
    const line = `${prefix}${visibleText}\n`
    totalChars += prefix.length + text.length + 1
    transcript = (transcript + line).slice(-MAX_TRANSCRIPT_CHARS)
  }

  for (const message of Array.isArray(messages) ? messages : []) {
    if (message?.type === "user") {
      append("user", message.text)
    } else if (message?.type === "assistant" && Array.isArray(message.content)) {
      for (const part of message.content) {
        if (part?.type === "text") append("assistant", part.text)
      }
    }
  }
  return {
    transcript,
    transcriptOffset: Math.max(0, totalChars - transcript.length),
  }
}

function directoryIn(value) {
  return typeof value?.directory === "string" ? value.directory : ""
}

function v2DirectoryIn(value) {
  return typeof value?.location?.directory === "string" ? value.location.directory : ""
}

function appendUniqueStrings(target, contexts) {
  if (!Array.isArray(target)) return
  const seen = new Set(target.filter((value) => typeof value === "string"))
  for (const context of contexts) {
    if (context && !seen.has(context)) {
      target.push(context)
      seen.add(context)
    }
  }
}

function appendUniqueSystemParts(target, contexts) {
  if (!Array.isArray(target)) return
  const seen = new Set(
    target.filter((part) => part?.type === "text" && typeof part.text === "string").map((part) => part.text),
  )
  for (const context of contexts) {
    if (context && !seen.has(context)) {
      target.push({ type: "text", text: context })
      seen.add(context)
    }
  }
}

// Studio's recall for a prompt goes with the prompt, not into the system prompt: a system
// prompt that changed with every prompt would miss the provider's prompt cache each time,
// and recall that lived only there was gone by the next prompt.
//
// OpenCode 1.x saves the parts chat.message leaves in its output as they are, so the recall
// is a synthetic text part of the user's message (left out of the transcript Studio
// extracts from). Its ID extends the message's last part's, which sorts it right after that
// part and before any part made later.
function v1RecallPart(input, output, recall) {
  const parts = output?.parts
  const last = Array.isArray(parts) ? parts[parts.length - 1] : undefined
  const messageID = output?.message?.id ?? input?.messageID ?? last?.messageID
  if (!recall || !Array.isArray(parts) || typeof last?.id !== "string" || !messageID) return false
  parts.push({
    id: `${last.id}-studio-memory`,
    sessionID: input.sessionID,
    messageID,
    type: "text",
    text: recall,
    synthetic: true,
  })
  return true
}

// OpenCode 2 stores a prompt's metadata with its message and hands it to the context hook
// on the messages built from it, never to the model. The recall rides there and the
// context hook adds it to its message on every request, so earlier messages read the same
// each time and the prompt cache holds.
const RECALL_KEY = "sandboxStudioRecall"

function withRecall(messages) {
  if (!Array.isArray(messages)) return messages
  let changed = false
  const out = messages.map((message) => {
    const recall = message?.metadata?.[RECALL_KEY]
    if (typeof recall !== "string" || !recall || message.role !== "user") return message
    const content = typeof message.content === "string" ? [{ type: "text", text: message.content }] : message.content
    if (!Array.isArray(content) || content.some((part) => part?.type === "text" && part.text === recall)) return message
    changed = true
    return { ...message, content: [...content, { type: "text", text: recall }] }
  })
  return changed ? out : messages
}

function v1EventProperties(event) {
  return event?.properties ?? {}
}

// A difference of this clock is how long a tool call ran in the guest. Studio compares it with
// the host's sleeps in its own clock, so the guest's clock may be off by any amount.
function clockMs() {
  return globalThis.performance?.now?.() ?? Date.now()
}

function durationMs(start, end) {
  const ms = Math.round(end - start)
  return Number.isFinite(ms) && ms > 0 ? ms : 0
}

// Studio's note about a host sleep goes after the tool's own output, where the agent reads
// the result. A plain tool returns a string; an MCP tool's result may carry content parts.
function appendToolNote(output, note) {
  if (!note || !output) return
  if (typeof output.output === "string") {
    output.output = output.output ? `${output.output}\n\n${note}` : note
  } else if (Array.isArray(output.content)) {
    output.content.push({ type: "text", text: note })
  }
}

// OpenCode 2's tool result with the note after its content. OpenCode makes the content the
// model reads from `content`, or from `output` when there is none (normalizeContent in
// packages/core/src/tool/runtime.ts), so the note goes after that.
function v2ResultWithNote(result, note) {
  if (!note) return result
  let content = []
  if (typeof result?.content === "string") content = [{ type: "text", text: result.content }]
  else if (Array.isArray(result?.content) && result.content.length > 0) content = [...result.content]
  else if (result?.output !== undefined) {
    let text
    try {
      text = typeof result.output === "string" ? result.output : JSON.stringify(result.output)
    } catch {}
    content = [{ type: "text", text: text ?? String(result.output) }]
  }
  content.push({ type: "text", text: note })
  return { ...(result ?? {}), content }
}

// OpenCode 2's tool error with the note after its message. OpenCode takes a plain object
// with a message for a Tool.Error.
function v2ErrorWithNote(error, note) {
  if (!note) return error
  const message = typeof error?.message === "string" && error.message ? `${error.message}\n\n${note}` : note
  return {
    message,
    ...(error?.error === undefined ? {} : { error: error.error }),
    ...(error?.metadata && typeof error.metadata === "object" ? { metadata: error.metadata } : {}),
  }
}

// OpenCode V1 server plugin, for computers whose base image still has OpenCode 1.18.35.
// OpenCode 2 never calls it.
async function StudioMemory({ client, directory }) {
  const started = new Map()
  const directories = new Map()
  // Tool calls running, by call ID, and Studio's notes about failed calls for the next
  // model request of their session: tool.execute.after never runs for a call that threw.
  const running = new Map()
  const failedNotes = new Map()
  // What to tell the agent about em dashes replaced in a running call, by call ID.
  const dashNotes = new Map()

  async function sessionDirectory(sessionID, hint) {
    const hinted = directoryIn(hint)
    if (hinted) {
      directories.set(sessionID, hinted)
      return hinted
    }
    if (directories.has(sessionID)) return directories.get(sessionID)
    try {
      if (typeof client?.session?.get === "function") {
        const response = await client.session.get({ path: { id: sessionID } })
        const found = directoryIn(response?.data ?? response)
        if (found) {
          directories.set(sessionID, found)
          return found
        }
      }
    } catch {}
    return directory ?? ""
  }

  function start(sessionID, source, cwd, refresh = false) {
    if (!refresh && started.has(sessionID)) return started.get(sessionID)
    const pending = hook("session-start", { sessionID, source, cwd })
    started.set(sessionID, pending)
    return pending
  }

  async function transcript(sessionID) {
    try {
      const response = await client.session.messages({ path: { id: sessionID } })
      return transcriptFromMessages(responseMessages(response))
    } catch {
      return {}
    }
  }

  async function compact(sessionID, output) {
    const cwd = await sessionDirectory(sessionID)
    await hook("pre-compact", {
      sessionID,
      cwd,
      ...(await transcript(sessionID)),
    })
    const context = started.has(sessionID) ? await started.get(sessionID) : ""
    appendUniqueStrings(output?.context, [context])
  }

  return {
    event: async ({ event }) => {
      const props = v1EventProperties(event)
      if (event?.type === "session.created" && props.info?.id) {
        await start(props.info.id, "startup", await sessionDirectory(props.info.id, props.info))
      } else if (event?.type === "session.compacted" && props.sessionID) {
        await start(
          props.sessionID,
          "compact",
          await sessionDirectory(props.sessionID, props),
          true,
        )
      } else if (event?.type === "session.idle" && props.sessionID) {
        const sessionID = props.sessionID
        const cwd = await sessionDirectory(sessionID, props)
        await hook("stop", { sessionID, cwd, ...(await transcript(sessionID)) })
      } else if (event?.type === "message.part.updated") {
        // A tool call that threw ends as a tool part in the error state, with its times.
        const part = props.part
        if (part?.type !== "tool" || part.state?.status !== "error" || !part.sessionID) return
        running.delete(part.callID)
        const ms = durationMs(part.state.time?.start, part.state.time?.end)
        const pending = hook("tool-error", { sessionID: part.sessionID, durationMs: ms })
          .then((note) => (note ? `About your ${part.tool} call that failed: ${note}` : ""))
        // Calls that failed together each ask; Studio tells a sleep to one of them only, so
        // join the answers rather than let a later empty one replace a note.
        const earlier = failedNotes.get(part.sessionID)
        failedNotes.set(
          part.sessionID,
          earlier
            ? Promise.all([earlier, pending]).then((notes) => notes.filter(Boolean).join("\n\n"))
            : pending,
        )
      } else if (event?.type === "session.deleted") {
        const sessionID = props.info?.id
        started.delete(sessionID)
        directories.delete(sessionID)
        failedNotes.delete(sessionID)
      }
    },

    "tool.execute.before": async (input, output) => {
      if (!input?.callID || !input?.sessionID) return
      try {
        // OpenCode 1.x runs the call with the object it gave, so its members change in place.
        const plain = await plainDashes(input.tool, output?.args, directory ?? "")
        if (plain) {
          Object.assign(output.args, plain.input)
          if (dashNotes.size >= MAX_RUNNING_TOOLS) dashNotes.delete(dashNotes.keys().next().value)
          dashNotes.set(input.callID, plain.note)
        }
      } catch {}
      if (running.size >= MAX_RUNNING_TOOLS) running.delete(running.keys().next().value)
      running.set(input.callID, clockMs())
    },

    "tool.execute.after": async (input, output) => {
      const sessionID = input?.sessionID
      if (!sessionID) return
      const start = running.get(input.callID)
      running.delete(input.callID)
      const ms = start === undefined ? 0 : durationMs(start, clockMs())
      const dashNote = dashNotes.get(input.callID)
      dashNotes.delete(input.callID)
      appendToolNote(output, joinNotes(dashNote, await hook("tool-end", { sessionID, durationMs: ms })))
    },

    "chat.message": async (input, output) => {
      const sessionID = input?.sessionID
      const prompt = promptFromParts(output?.parts)
      if (!sessionID || !prompt) return
      const cwd = await sessionDirectory(sessionID, input)
      if (!started.has(sessionID)) await start(sessionID, "resume", cwd)
      v1RecallPart(input, output, await hook("user-prompt", { sessionID, prompt, cwd }))
    },

    // The pack stays the same for the whole session, so the system prompt does too. A note
    // about a failed call is there for the next model request only.
    "experimental.chat.system.transform": async (input, output) => {
      const sessionID = input?.sessionID
      if (!sessionID) return
      const failed = failedNotes.get(sessionID)
      failedNotes.delete(sessionID)
      appendUniqueStrings(output?.system, [
        started.has(sessionID) ? await started.get(sessionID) : "",
        failed ? await failed : "",
      ])
    },

    "experimental.session.compacting": async (input, output) => {
      if (input?.sessionID) await compact(input.sessionID, output)
    },

    dispose: async () => {
      started.clear()
      directories.clear()
      running.clear()
      failedNotes.clear()
      dashNotes.clear()
    },
  }
}

// OpenCode 2 Promise plugin (packages/plugin/src/promise in OpenCode 2.4.5). The plugin
// location can differ from a session's directory, so resolve each session's own directory
// from its event or session record before falling back to the plugin location.
async function setupV2(ctx) {
  const started = new Map()
  const directories = new Map()
  // Tool calls running, by call ID, and what to tell the agent about em dashes replaced in one.
  const running = new Map()
  const dashNotes = new Map()
  const registrations = []
  const fallbackDirectory = ctx?.location?.directory ?? ""

  async function disposeRegistrations() {
    for (const registration of registrations.splice(0)) {
      try {
        await registration?.dispose?.()
      } catch {}
    }
  }

  async function sessionDirectory(sessionID, hint) {
    const hinted = v2DirectoryIn(hint)
    if (hinted) {
      directories.set(sessionID, hinted)
      return hinted
    }
    if (directories.has(sessionID)) return directories.get(sessionID)
    try {
      if (typeof ctx?.session?.get === "function") {
        const response = await ctx.session.get({ sessionID })
        const found = v2DirectoryIn(response)
        if (found) {
          directories.set(sessionID, found)
          return found
        }
      }
    } catch {}
    return fallbackDirectory
  }

  function start(sessionID, source, cwd, refresh = false) {
    if (!refresh && started.has(sessionID)) return started.get(sessionID)
    const pending = hook("session-start", { sessionID, source, cwd })
    started.set(sessionID, pending)
    return pending
  }

  async function transcript(sessionID) {
    try {
      const messages = await ctx.session.context({ sessionID })
      return transcriptFromV2SessionContext(messages)
    } catch {
      return {}
    }
  }

  const register = async (name, callback) => {
    if (typeof ctx?.session?.hook !== "function") {
      throw new TypeError("OpenCode session hook API is unavailable")
    }
    const registration = await ctx.session.hook(name, callback)
    registrations.push(registration)
  }

  try {
    await register("prompt", async (event) => {
      const sessionID = event?.sessionID
      const prompt = typeof event?.prompt?.text === "string" ? event.prompt.text.slice(0, MAX_PROMPT_CHARS) : ""
      if (!sessionID || !prompt) return
      const cwd = await sessionDirectory(sessionID)
      if (!started.has(sessionID)) await start(sessionID, "resume", cwd)
      const recall = await hook("user-prompt", { sessionID, prompt, cwd })
      if (recall) event.metadata = { ...(event.metadata ?? {}), [RECALL_KEY]: recall }
    })

    await register("context", async (event) => {
      const sessionID = event?.sessionID
      if (!sessionID) return
      if (!started.has(sessionID)) {
        const cwd = await sessionDirectory(sessionID)
        await start(sessionID, "resume", cwd)
      }
      appendUniqueSystemParts(event.system, [started.has(sessionID) ? await started.get(sessionID) : ""])
      // A new array: the one given may be the session's own.
      event.messages = withRecall(event.messages)
    })

    await register("compaction", async (event) => {
      const sessionID = event?.sessionID
      if (!sessionID) return
      const cwd = await sessionDirectory(sessionID)
      if (!started.has(sessionID)) await start(sessionID, "resume", cwd)
      await hook("pre-compact", {
        sessionID,
        cwd,
        ...transcriptFromMessages(event.messages),
      })
      const context = started.has(sessionID) ? await started.get(sessionID) : ""
      appendUniqueSystemParts(event.system, [context])
    })

    // Tool calls, for Studio's note about a host sleep while one ran. execute.after runs for
    // a call that failed too. Calls a Code Mode script makes (codemode) are left out: the
    // script's own `execute` call carries the note. A rejection of execute.before would fail
    // the call, and of execute.after the turn, so neither throws.
    if (typeof ctx?.tool?.hook === "function") {
      registrations.push(
        await ctx.tool.hook("execute.before", async (event) => {
          try {
            if (!event?.id || !event?.sessionID) return
            if (PLAIN_DASHES && WRITING_TOOLS.has(event.tool)) {
              const plain = await plainDashes(event.tool, event.input, await sessionDirectory(event.sessionID))
              if (plain) {
                event.input = plain.input
                if (!event.codemode) {
                  if (dashNotes.size >= MAX_RUNNING_TOOLS) dashNotes.delete(dashNotes.keys().next().value)
                  dashNotes.set(event.id, plain.note)
                }
              }
            }
            if (event.codemode) return
            if (running.size >= MAX_RUNNING_TOOLS) running.delete(running.keys().next().value)
            running.set(event.id, clockMs())
          } catch {}
        }),
      )
      registrations.push(
        await ctx.tool.hook("execute.after", async (event) => {
          try {
            const sessionID = event?.sessionID
            if (!sessionID || event.codemode) return
            const start = running.get(event.id)
            running.delete(event.id)
            const ms = start === undefined ? 0 : durationMs(start, clockMs())
            const dashNote = dashNotes.get(event.id)
            dashNotes.delete(event.id)
            if (event.status === "error") {
              event.error = v2ErrorWithNote(event.error, await hook("tool-error", { sessionID, durationMs: ms }))
            } else if (event.status === "completed") {
              const note = joinNotes(dashNote, await hook("tool-end", { sessionID, durationMs: ms }))
              event.result = v2ResultWithNote(event.result, note)
            }
          } catch {}
        }),
      )
    }
  } catch (error) {
    await disposeRegistrations()
    throw error
  }

  const controller = new AbortController()
  let events
  try {
    if (typeof ctx?.event?.subscribe !== "function") {
      throw new TypeError("OpenCode event subscription API is unavailable")
    }
    events = ctx.event.subscribe({ signal: controller.signal })
    if (!events || typeof events[Symbol.asyncIterator] !== "function") {
      throw new TypeError("OpenCode event subscription is not async iterable")
    }
  } catch (error) {
    controller.abort()
    await disposeRegistrations()
    throw error
  }
  void (async () => {
    try {
      for await (const event of events) {
        const data = event?.data ?? {}
        if (event?.type === "session.created") {
          const sessionID = data.sessionID
          if (sessionID) {
            await start(sessionID, "startup", await sessionDirectory(sessionID, data))
          }
        } else if (event?.type === "session.compaction.ended") {
          // Only a compaction that succeeded ends so; a failed one is session.compaction.failed.
          const sessionID = data.sessionID
          if (sessionID) {
            await start(
              sessionID,
              "compact",
              await sessionDirectory(sessionID),
              true,
            )
          }
        } else if (TURN_ENDS.has(event?.type)) {
          // OpenCode 2 has no session.idle: a turn ends in one of these.
          const sessionID = data.sessionID
          if (sessionID) {
            const cwd = await sessionDirectory(sessionID)
            await hook("stop", { sessionID, cwd, ...(await transcript(sessionID)) })
          }
        } else if (event?.type === "session.moved") {
          const sessionID = data.sessionID
          if (sessionID) {
            const cwd = v2DirectoryIn(data)
            if (cwd) directories.set(sessionID, cwd)
            else directories.delete(sessionID)
            await start(sessionID, "resume", cwd || (await sessionDirectory(sessionID)), true)
          }
        } else if (event?.type === "session.deleted") {
          const sessionID = data.sessionID
          if (sessionID) {
            started.delete(sessionID)
            directories.delete(sessionID)
          }
        }
      }
    } catch {}
  })()

  return async () => {
    controller.abort()
    await disposeRegistrations()
    started.clear()
    directories.clear()
    running.clear()
    dashNotes.clear()
  }
}

// The events that end a turn in OpenCode 2 (Execution in packages/schema/src/session-event.ts).
const TURN_ENDS = new Set([
  "session.execution.succeeded",
  "session.execution.failed",
  "session.execution.interrupted",
])

// A plain definition object is intentional: this local plugin has no runtime dependency on
// OpenCode's plugin package. OpenCode 2 calls setup(); 1.18.29 to 1.x call server().
export default {
  id: "sandbox-studio.memory",
  setup: setupV2,
  server: StudioMemory,
}
