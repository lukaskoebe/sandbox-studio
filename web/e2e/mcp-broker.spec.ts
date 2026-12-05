import { expect, sandboxName, test, type Api } from "./fixtures"

// A local MCP server Studio owns, through the API and the fake guests (docs/mcp.md#local-servers).
// Studio installs its package in a broker VM of its own, then runs a process of it for each
// computer that calls it. The broker's fake guest (internal/e2e/broker.go) reaches the registry
// during the install without a card, and its server is a scripted stdio one: search names the
// computer it serves, and lookup asks mcp.example.test with the process's TRACKER_KEY, which
// only the right key gets a 200 from.

type Command = {
  install: string[]
  hosts: string[]
  run: string
  env?: Record<string, string>
}

type Server = {
  id: string
  status: string
  statusNote?: string
  transport: string
  installing: boolean
  command?: Command
  install?: {
    registry: string
    package: string
    version: string
    integrity?: string
  }
  tools: { allow: number; review: number }
}

type ToolResult = {
  content: { type: string; text: string }[]
  isError?: boolean
}

type MCPCall = {
  id: number
  done: boolean
  tools?: string[]
  result?: ToolResult
  error?: string
}

type Approval = {
  id: string
  kind: string
  sandboxId: string
  network?: { host: string; port: number; sandboxName: string }
}

type BrokerState = {
  mcpInstalls: {
    package: string
    version: string
    program: string
    integrity: string
  }[]
  mcpProcesses: {
    server: string
    computer: string
    command: string[]
    env: Record<string, string>
    running: boolean
  }[]
}

const entry = (pkg: string) =>
  JSON.stringify({
    mcpServers: {
      tracker: {
        command: "npx",
        args: ["-y", pkg, "--project", "${PROJECT}"],
        env: { TRACKER_KEY: "${TRACKER_KEY}" },
      },
    },
  })

/** Waits for a server's install to end, and returns the server. */
async function installed(api: Api, env: string, id: string) {
  let server: Server | undefined
  await expect
    .poll(
      async () => {
        server = await api.json<Server>(
          "GET",
          `/api/environments/${env}/mcp/${id}`
        )
        return server!.installing ? "installing" : server!.status
      },
      { timeout: 30_000 }
    )
    .not.toBe("installing")
  return server!
}

test("a computer calls a local MCP server, which runs in a broker VM with the key as a placeholder", async ({
  api,
  env,
}) => {
  await api.dismissApprovals()
  const base = `/api/environments/${env}/mcp`

  // Before anything is installed, the parse shows the commands Studio will run.
  const parsed = (await api.json<{
    packages: {
      command?: Command
      fields: { name: string; secret: boolean }[]
    }[]
  }>("POST", `${base}/parse`, { json: entry("@e2e/tracker@1.4.2") }))!
  expect(parsed.packages[0].command).toMatchObject({
    install: [
      expect.stringContaining("npm install --prefix /opt/mcp/tracker "),
    ],
    hosts: ["registry.npmjs.org"],
    run: "/opt/mcp/tracker/node_modules/.bin/tracker --project '{PROJECT}'",
  })
  expect(parsed.packages[0].fields).toEqual([
    expect.objectContaining({ name: "PROJECT", secret: false }),
    expect.objectContaining({ name: "TRACKER_KEY", secret: true }),
  ])

  const slug = sandboxName("local")
  const res = await api.request.post(base, {
    data: {
      json: entry("@e2e/tracker@1.4.2"),
      slug,
      values: { PROJECT: "core", TRACKER_KEY: "e2e-mcp-key" },
      placeholders: { TRACKER_KEY: ["mcp.example.test"] },
    },
  })
  expect(res.status(), await res.text()).toBe(201)
  expect(await res.text()).not.toContain("e2e-mcp-key")
  const created = (await res.json()) as Server
  expect(created).toMatchObject({ status: "installing", transport: "stdio" })
  expect(created.command!.run).toBe(
    `/opt/mcp/${slug}/node_modules/.bin/tracker --project core`
  )
  // The page shows the placeholder the broker gets, never the key.
  expect(created.command!.env!.TRACKER_KEY).toMatch(/^studio-/)

  // The install reached the registry without a card, and pinned what it found.
  const server = await installed(api, env, created.id)
  expect(server).toMatchObject({
    status: "ready",
    tools: { allow: 2, review: 0 },
  })
  expect(server.install).toMatchObject({
    package: "@e2e/tracker",
    version: "1.4.2",
    integrity: "sha512-e2e-@e2e/tracker@1.4.2",
  })
  const log = (await api.json<{ install: string }>(
    "GET",
    `${base}/${created.id}/log`
  ))!
  expect(log.install).toContain(`npm install --prefix /opt/mcp/${slug} `)
  expect(log.install).toContain("added 1 package")
  const pending = async () =>
    (await api.json<Approval[]>(
      "GET",
      `/api/environments/${env}/approvals?status=pending`
    )) ?? []
  expect(
    (await pending()).filter((a) => a.network?.host === "registry.npmjs.org")
  ).toEqual([])

  const id = await api.createSandbox(sandboxName("mcp"))
  await api.guestReady(id)
  await expect
    .poll(async () => (await api.guest(id)).systemFiles)
    .toContain("/etc/claude-code/managed-settings.json")
  const call = async (tool: string, args?: object, wait = true) =>
    (await api.json<MCPCall>("POST", `/api/e2e/sandboxes/${id}/mcp`, {
      slug,
      tool,
      arguments: args,
      wait,
    }))!

  expect((await call("")).tools?.sort()).toEqual(["lookup", "search"])
  const found = await call("search", { query: "login" })
  expect(found.error).toBeUndefined()
  expect(found.result?.content[0].text).toBe(
    `found 1 issue for login, in the process of ${id}`
  )

  // The broker's first request to the server's host asks, on a card that names the server.
  const lookup = await call("lookup", {}, false)
  let card: Approval | undefined
  await expect
    .poll(async () => {
      card = (await pending()).find(
        (a) => a.kind === "network" && a.network?.host === "mcp.example.test"
      )
      return card?.network?.sandboxName
    })
    .toBe("tracker MCP server")
  await api.json(
    "POST",
    `/api/environments/${env}/approvals/${card!.id}/decide`,
    { action: "allow" }
  )
  // The broker sent the placeholder; the gateway swapped in the key.
  await expect
    .poll(async () => {
      const c = (await api.json<MCPCall>(
        "GET",
        `/api/e2e/sandboxes/${id}/mcp/${lookup.id}`
      ))!
      return c.done ? (c.error ?? c.result?.content[0].text) : undefined
    })
    .toBe("200 hello from mcp.example.test")

  // The rule is the broker's alone, and the broker is no computer.
  const rules = (await api.json<{ host: string; sandboxId?: string }[]>(
    "GET",
    `/api/environments/${env}/rules`
  ))!
  expect(rules.find((r) => r.host === "mcp.example.test")?.sandboxId).toBe(
    card!.sandboxId
  )
  const computers = (await api.json<{ id: string }[]>(
    "GET",
    `/api/environments/${env}/sandboxes`
  ))!
  expect(computers.map((c) => c.id)).not.toContain(card!.sandboxId)

  // The broker runs the installed program for the computer, with the placeholder.
  const broker = (await api.json<BrokerState>(
    "GET",
    `/api/e2e/sandboxes/${card!.sandboxId}`
  ))!
  const program = `/opt/mcp/${slug}/node_modules/.bin/tracker`
  expect(broker.mcpInstalls.map((i) => i.program)).toContain(program)
  const proc = broker.mcpProcesses.find((p) => p.computer === id && p.running)
  expect(proc?.command).toEqual([program, "--project", "core"])
  expect(proc?.env.TRACKER_KEY).toBe(created.command!.env!.TRACKER_KEY)

  // A reinstall finds the same files and keeps the server ready.
  const again = await api.request.post(`${base}/${created.id}/install`)
  expect(again.status(), await again.text()).toBe(202)
  expect(await installed(api, env, created.id)).toMatchObject({
    status: "ready",
  })

  await api.json("DELETE", `${base}/${created.id}`)
  await expect
    .poll(async () => (await api.guest(id)).systemFiles)
    .not.toContain("/etc/claude-code/managed-settings.json")
  await api.dismissApprovals()
})

test("a failed install keeps its output, and the server says so", async ({
  api,
  env,
}) => {
  const base = `/api/environments/${env}/mcp`
  const created = (await api.json<Server>("POST", base, {
    json: entry("@e2e/tracker-missing@1.0.0"),
    slug: sandboxName("missing"),
    values: { PROJECT: "core", TRACKER_KEY: "e2e-mcp-key" },
  }))!
  const server = await installed(api, env, created.id)
  expect(server.status).toBe("failed")
  expect(server.statusNote).toContain("The install failed")
  const log = (await api.json<{ install: string }>(
    "GET",
    `${base}/${created.id}/log`
  ))!
  expect(log.install).toContain("404 Not Found")
  await api.json("DELETE", `${base}/${created.id}`)
})
