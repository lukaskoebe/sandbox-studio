import { addTeammate, expect, sandboxName, test } from "./fixtures"

// Notes on tools and failing servers (docs/mcp.md#notes-on-tools, #a-failing-server): an agent
// suggests a tool's note, which the user edits and applies on its Proposed card; and a local
// server whose calls keep failing is restarted once by Studio, then shows on Home with Restart.

type Suggested = { approval: string; status: string; suggestion: string }

type Tool = { name: string; note?: string; noteSource?: string }

type MCPCall = {
  done: boolean
  result?: { content: { type: string; text: string }[]; isError?: boolean }
  error?: string
}

type Server = {
  id: string
  title: string
  status: string
  installing: boolean
  failing?: { state: string; restartable: boolean; restartedAt?: string }
}

test("a suggested tool note is edited first and applied, and the tool's description says it", async ({
  page,
  api,
  env,
}) => {
  const slug = sandboxName("tracker")
  const server = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/mcp`,
    {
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
      title: "Issue tracker",
      values: { TRACKER_KEY: "e2e-mcp-key" },
    }
  ))!
  const tool = async () =>
    (await api.json<Tool[]>(
      "GET",
      `/api/environments/${env}/mcp/${server.id}/tools`
    ))!.find((t) => t.name === "create_issue")
  const name = `Atlas ${sandboxName("")}`
  const teammate = await addTeammate(api, env, name)
  const sb = await api.createSandbox(sandboxName("web"), teammate)
  await api.guestReady(sb)

  const made = await api.agentCall<Suggested>(sb, "suggest_tool_note", {
    server: slug,
    tool: "create_issue",
    note: "Write tickets in German.",
    reason: "The last ticket I filed in English had to be rewritten.",
  })
  expect(made.suggestion).toBe(
    "Note on create_issue on Issue tracker: Write tickets in German."
  )
  expect((await tool())?.note).toBeUndefined()

  await page.goto(`/e/${env}/teammates/${teammate}`)
  const row = page
    .getByRole("region", { name: "Proposed" })
    .getByTestId("approval-card")
    .filter({ hasText: made.suggestion })
  await row.getByRole("button", { name: "Details" }).click()
  const path = row.getByTestId("proposal-path")
  await expect(path).toContainText("Adds to")
  await expect(path.locator("code")).toHaveText(
    `mcp.servers.${slug}.tools.create_issue.note`
  )
  await expect(row.getByLabel("Before")).toContainText("No note.")
  await row.getByRole("button", { name: "Edit first" }).click()
  const form = row.getByRole("textbox", { name: "Your edit of the note" })
  await form.fill("Always create tickets in English.")
  await expect(row.getByLabel("After")).toContainText(
    "Always create tickets in English."
  )
  await row.getByRole("button", { name: "Apply with my edits" }).click()
  await expect(row).toHaveCount(0)
  await expect.poll(tool).toMatchObject({
    note: "Always create tickets in English.",
    noteSource: "suggestion",
  })

  // The agent hears it was edited, and studio mcp shows the note with the tool.
  const status = await api.agentCall<{
    result?: { status: string; edited?: boolean; note?: string }
  }>(sb, "approval_status", { approval: made.approval })
  expect(status.result).toMatchObject({
    status: "applied",
    edited: true,
    note: "Always create tickets in English.",
  })
  const listed = await api.agentCall<{
    tools: { name: string; description: string; note?: string }[]
  }>(sb, "mcp_tools", { server: slug })
  expect(listed.tools.find((t) => t.name === "create_issue")).toMatchObject({
    note: "Always create tickets in English.",
    description: expect.stringContaining("Always create tickets in English."),
  })
  // The worker's Studio is shared: a server left behind reaches the next spec's computers.
  await api.json("DELETE", `/api/environments/${env}/mcp/${server.id}`)
})

test("a local server whose calls fail is restarted once, then Home and its page offer Restart", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const base = `/api/environments/${env}/mcp`
  const slug = sandboxName("flaky")
  const res = await api.request.post(base, {
    data: {
      json: JSON.stringify({
        mcpServers: {
          tracker: {
            command: "npx",
            args: ["-y", "@e2e/tracker@1.4.2", "--project", "${PROJECT}"],
            env: { TRACKER_KEY: "${TRACKER_KEY}" },
          },
        },
      }),
      slug,
      title: "Flaky tracker",
      values: { PROJECT: "core", TRACKER_KEY: "e2e-mcp-key" },
    },
  })
  expect(res.status(), await res.text()).toBe(201)
  const created = (await res.json()) as Server
  const server = async () =>
    (await api.json<Server>("GET", `${base}/${created.id}`))!
  await expect
    .poll(
      async () => {
        const s = await server()
        return s.installing ? "installing" : s.status
      },
      { timeout: 30_000 }
    )
    .toBe("ready")

  const sb = await api.createSandbox(sandboxName("mcp"))
  await api.guestReady(sb)
  const search = async () =>
    (await api.json<MCPCall>("POST", `/api/e2e/sandboxes/${sb}/mcp`, {
      slug,
      tool: "search",
      arguments: { query: "slow build" },
      wait: true,
    }))!

  // Three calls fail: the third has Studio restart the server, and says so; the next works.
  await api.json("PUT", "/api/e2e/mcp/fail", { slug, calls: 3 })
  for (let i = 0; i < 2; i++) {
    const c = await search()
    expect(c.error ?? "").not.toContain("Studio restarted")
  }
  const third = await search()
  expect(third.error).toContain(
    "Studio restarted Flaky tracker; the call can be made again."
  )
  expect(await server()).toMatchObject({
    failing: { state: "restarted", restartable: true },
  })
  const fourth = await search()
  expect(fourth.error).toBeUndefined()
  expect((await server()).failing).toBeUndefined()

  // Still failing after Studio's restart: Home shows it, with Restart.
  await api.json("PUT", "/api/e2e/mcp/fail", { slug, calls: 10 })
  for (let i = 0; i < 4; i++) await search()
  expect((await server()).failing).toMatchObject({ state: "failing" })
  await page.goto(`/e/${env}`)
  const notice = page.getByTestId("mcp-failing")
  await expect(notice).toContainText("Flaky tracker fails:")
  await expect(notice).toContainText("Studio restarted it once already.")
  await expect(notice.getByRole("link", { name: "Logs" })).toBeVisible()
  await notice.getByRole("button", { name: "Restart" }).click()
  await expect(notice).toHaveCount(0)

  // The user's own tries fail as an agent's calls do, and the server's page says so on top,
  // with Restart.
  for (let i = 0; i < 4; i++)
    await api.json("POST", `${base}/${created.id}/tools/search/try`, {
      arguments: { query: "login" },
    })
  await page.goto(`/e/${env}/settings/mcp/${created.id}`)
  await expect(page.getByTestId("server-status")).toHaveText("Failing")
  const problems = page.getByRole("region", { name: "Problems" })
  await expect(problems).toContainText("Flaky tracker fails:")
  await expect(problems).toContainText("Studio restarted it once at")
  await expect(problems.getByRole("button", { name: "Logs" })).toBeVisible()
  await api.json("PUT", "/api/e2e/mcp/fail", { slug, calls: 0 })
  await problems.getByRole("button", { name: "Restart" }).click()
  await expect(problems).toHaveCount(0)
  await expect(page.getByTestId("server-status")).toHaveText("Ready")
  await api.json("DELETE", `${base}/${created.id}`)
})
