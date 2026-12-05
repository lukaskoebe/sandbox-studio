import { expect, sandboxName, test, type Api } from "./fixtures"

// An MCP server Studio owns, through the API and the fake guest (docs/mcp.md). Studio keeps
// the key, the computer's config carries the harnesses' locks, and the computer reaches the
// server at mcp.studio.internal through its gateway. A read-only tool goes through; a call to
// a tool at review waits for the user. The fake upstream server is internal/e2e/mcp.go, and
// the e2e Studio holds a call 5 s rather than 30.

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
  mcpCall?: {
    mcp: string
    tool: string
    arguments: unknown
    sandboxId: string
    state?: string
  }
}

/** The pending mcp.call card for a call of tool. */
async function pendingCall(api: Api, env: string, tool: string) {
  let card: Approval | undefined
  await expect
    .poll(async () => {
      const list =
        (await api.json<Approval[]>(
          "GET",
          `/api/environments/${env}/approvals?status=pending`
        )) ?? []
      card = list.find((a) => a.kind === "mcp.call" && a.mcpCall?.tool === tool)
      return card !== undefined
    })
    .toBe(true)
  return card!
}

test("a computer calls an MCP server Studio owns, and a call to review waits for the user", async ({
  api,
  env,
}) => {
  await api.dismissApprovals()
  const slug = sandboxName("tracker")
  const server = (await api.json<{
    id: string
    endpoint: string
    tools: { allow: number; review: number }
  }>("POST", `/api/environments/${env}/mcp`, {
    json: JSON.stringify({
      mcpServers: {
        tracker: {
          type: "http",
          url: "https://mcp.example.test/mcp",
          headers: { "X-Api-Key": "${TRACKER_KEY}" },
        },
      },
    }),
    slug,
    values: { TRACKER_KEY: "e2e-mcp-key" },
  }))!
  expect(server.endpoint).toBe(`https://mcp.studio.internal/${slug}`)
  // search is read-only, so it starts allowed; create_issue starts at review.
  expect(server.tools).toMatchObject({ allow: 1, review: 1 })

  const id = await api.createSandbox(sandboxName("mcp"))
  await api.guestReady(id)
  await expect
    .poll(async () => (await api.guest(id)).systemFiles)
    .toEqual(
      expect.arrayContaining([
        "/etc/claude-code/managed-settings.json",
        "/etc/codex/config.toml",
        "/etc/codex/requirements.toml",
        "/etc/opencode/opencode.json",
      ])
    )
  const call = async (tool: string, args?: object, wait = true) =>
    (await api.json<MCPCall>("POST", `/api/e2e/sandboxes/${id}/mcp`, {
      slug,
      tool,
      arguments: args,
      wait,
    }))!
  const outcome = async (n: number) => {
    let c: MCPCall | undefined
    await expect
      .poll(async () => {
        c = await api.json<MCPCall>("GET", `/api/e2e/sandboxes/${id}/mcp/${n}`)
        return c!.done
      })
      .toBe(true)
    expect(c!.error).toBeUndefined()
    return c!.result!
  }
  const decide = (approval: string, body: object) =>
    api.json(
      "POST",
      `/api/environments/${env}/approvals/${approval}/decide`,
      body
    )

  expect((await call("")).tools?.sort()).toEqual(["create_issue", "search"])
  const found = await call("search", { query: "login" })
  expect(found.error).toBeUndefined()
  expect(found.result?.content[0].text).toBe("found 1 issue for login")

  // Allowed in time, the agent gets the server's answer.
  const held = await call("create_issue", { title: "Fix login" }, false)
  let card = await pendingCall(api, env, "create_issue")
  expect(card.mcpCall).toMatchObject({
    mcp: slug,
    tool: "create_issue",
    arguments: { title: "Fix login" },
    sandboxId: id,
  })
  await decide(card.id, { action: "allow" })
  expect((await outcome(held.id)).content[0].text).toBe(
    "created issue: Fix login"
  )

  // Undecided, the call is queued; once allowed, studio wait (approval_status) has the result.
  const queued = await call("create_issue", { title: "Later" })
  const text = queued.result?.content[0].text ?? ""
  const approval = /Queued for review \(approval ([0-9a-z]+)\)/.exec(text)?.[1]
  expect(approval, text).toBeTruthy()
  await decide(approval!, { action: "allow" })
  await expect
    .poll(async () => {
      const c = await api.json<{ result: { result?: unknown } }>(
        "POST",
        `/api/e2e/sandboxes/${id}/calls`,
        { method: "approval_status", params: { approval }, wait: true }
      )
      return c!.result
    })
    .toMatchObject({
      settled: true,
      result: {
        status: "done",
        result: { content: [{ text: "created issue: Later" }] },
      },
    })

  // Denied, the agent gets an error with the user's note.
  const denied = await call("create_issue", { title: "Nope" }, false)
  card = await pendingCall(api, env, "create_issue")
  await decide(card.id, { action: "deny", note: "Use the board instead." })
  const refused = await outcome(denied.id)
  expect(refused.isError).toBe(true)
  expect(refused.content[0].text).toContain("Use the board instead.")

  // Deleted, the computer loses it.
  await api.json("DELETE", `/api/environments/${env}/mcp/${server.id}`)
  await expect
    .poll(async () => (await api.guest(id)).systemFiles)
    .not.toContain("/etc/claude-code/managed-settings.json")
  await api.dismissApprovals()
})
