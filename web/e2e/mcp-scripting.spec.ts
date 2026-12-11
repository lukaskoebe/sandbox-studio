import {
  addTeammate,
  approvals,
  expect,
  openRow,
  sandboxName,
  test,
  type Api,
} from "./fixtures"

// An MCP server's Scripting switch, its limits and its watches (docs/design/mcp-scripting.md).
// The calls come from the fake guest as `studio mcp` makes them (POST /api/e2e/sandboxes/{id}/calls);
// the fake upstream is internal/e2e/mcp.go, whose search tool is read-only. The e2e Studio holds
// a request to script 30 s, which leaves a test time to answer it in the UI.

type Call = { id: number; done: boolean; result?: unknown; error?: string }

type ScriptCall = {
  status: string
  result?: { content: { type: string; text: string }[]; isError?: boolean }
  approval?: string
  message?: string
}

type Watch = { id: string; state: string; reason?: string; calls: number }

/** Adds the fake tracker as an MCP server for every computer, and returns its ID. */
async function addTracker(api: Api, env: string, slug: string, title: string) {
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
      title,
      values: { TRACKER_KEY: "e2e-mcp-key" },
    }
  ))!
  return server.id
}

/** A call from the computer to Studio, as the studio command makes it, and its outcome. */
function caller(api: Api, id: string) {
  const start = async (method: string, params: object) =>
    (await api.json<Call>("POST", `/api/e2e/sandboxes/${id}/calls`, {
      method,
      params,
    }))!.id
  const outcome = async <T>(n: number) => {
    let c: Call | undefined
    await expect
      .poll(
        async () => {
          c = await api.json<Call>("GET", `/api/e2e/sandboxes/${id}/calls/${n}`)
          return c!.done
        },
        { timeout: 40_000 }
      )
      .toBe(true)
    expect(c!.error).toBeUndefined()
    return c!.result as T
  }
  const call = async <T>(method: string, params: object) =>
    outcome<T>(await start(method, params))
  return { start, outcome, call }
}

test("Scripting is asked for on Home, and the server's page has the switch and the limits", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const name = sandboxName("script")
  const slug = sandboxName("atlas")
  const mcpId = await addTracker(api, env, slug, "Atlas tracker")
  const id = await api.createSandbox(name)
  await api.guestReady(id)
  const { start, outcome, call } = caller(api, id)

  // Scripting starts off, and the limits' placeholders are its defaults.
  await page.goto(`/e/${env}/settings/mcp/${mcpId}?tab=access`)
  const scripting = page.getByRole("region", { name: "Scripting" })
  await expect(
    scripting.getByRole("switch", { name: "Scripting" })
  ).not.toBeChecked()
  await expect(scripting).toContainText("held by the limits")
  const limits = page.getByRole("region", { name: "Limits" })
  await expect(limits.getByLabel("Reads a minute")).toHaveAttribute(
    "placeholder",
    "30"
  )
  await expect(limits.getByLabel("Writes a minute")).toHaveAttribute(
    "placeholder",
    "5"
  )
  await expect(limits.getByLabel("Calls a day")).toHaveAttribute(
    "placeholder",
    "1000"
  )
  // Under each field, its default, so an empty one doesn't read as a number set.
  await expect(limits).toContainText("Empty: the default, 30")
  await expect(limits).toContainText("Empty: the default, 1,000")

  // Listing needs no Scripting; a call asks the user, and Turn on Scripting lets it through.
  const listed = await call<{
    servers: { slug: string; scripting: boolean }[]
  }>("mcp_servers", {})
  expect(listed.servers.find((s) => s.slug === slug)).toMatchObject({
    scripting: false,
  })
  const asked = await start("mcp_call", {
    server: slug,
    tool: "search",
    arguments: { query: "login" },
  })
  await page.goto(`/e/${env}`)
  const card = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: `${name} wants to script Atlas tracker` })
  // Folded, its button says what it does, as the card does; opened, the card names the numbers.
  await expect(
    card.getByRole("button", { name: "Turn on Scripting" })
  ).toBeVisible()
  await openRow(card)
  await expect(card).toContainText(
    "30 → 120 reads a minute, 5 → 20 writes, 1,000 → 5,000 calls a day"
  )
  await expect(card).toContainText("every computer that has this server")
  await card.getByRole("button", { name: "Turn on Scripting" }).click()
  await expect(card).toHaveCount(0)
  const done = await outcome<ScriptCall>(asked)
  expect(done.status).toBe("done")
  expect(done.result?.content[0].text).toBe("found 1 issue for login")

  // On, the switch says so and the placeholders are the higher defaults.
  await page.goto(`/e/${env}/settings/mcp/${mcpId}?tab=access`)
  await expect(
    scripting.getByRole("switch", { name: "Scripting" })
  ).toBeChecked()
  await expect(limits.getByLabel("Reads a minute")).toHaveAttribute(
    "placeholder",
    "120"
  )
  await expect(limits.getByLabel("Calls a day")).toHaveAttribute(
    "placeholder",
    "5000"
  )

  // A daily limit of 2: the computer made 1 call, so the 2nd goes and the 3rd waits for a card.
  await limits.getByLabel("Calls a day").fill("2")
  await expect(limits).toContainText("Default 5,000")
  await limits.getByRole("button", { name: "Save limits" }).click()
  await expect(limits).toContainText("2 calls a day")
  const search = { server: slug, tool: "search", arguments: { query: "x" } }
  expect((await call<ScriptCall>("mcp_call", search)).status).toBe("done")
  const held = await call<ScriptCall>("mcp_call", search)
  expect(held.status).toBe("awaiting approval")
  expect(held.message).toContain("Waiting for the user")
  await page.goto(`/e/${env}`)
  const cap = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: `Daily limit reached: Atlas tracker on ${name}` })
  await expect(
    cap.getByRole("button", { name: "Allow more", exact: true })
  ).toBeVisible()
  await openRow(cap)
  await cap.getByRole("button", { name: "Allow 2 more today" }).first().click()
  await expect(cap).toHaveCount(0)
  expect((await call<ScriptCall>("mcp_call", search)).status).toBe("done")

  // A read a minute: the refusals of a minute share a row of Recent calls, which counts them.
  await api.json("PATCH", `/api/environments/${env}/mcp/${mcpId}`, {
    limits: { reads: 1, writes: 0, day: 0 },
  })
  for (let i = 0; i < 5; i++) await call<ScriptCall>("mcp_call", search)
  await page.goto(`/e/${env}/settings/mcp/${mcpId}?tab=calls`)
  const recent = page.getByRole("region", { name: "Recent calls" })
  await expect(
    recent.getByRole("row").filter({ hasText: /Limited\s*×[2-5]/ })
  ).not.toHaveCount(0)

  // Off again, a call asks again.
  await page.goto(`/e/${env}/settings/mcp/${mcpId}?tab=access`)
  await scripting.getByRole("switch", { name: "Scripting" }).click()
  await expect(
    scripting.getByRole("switch", { name: "Scripting" })
  ).not.toBeChecked()
  await expect(limits.getByLabel("Reads a minute")).toHaveAttribute(
    "placeholder",
    "30"
  )
  await api.json("DELETE", `/api/environments/${env}/mcp/${mcpId}`)
  await api.dismissApprovals()
})

test("a watch is listed on the server's and the computer's pages, asks once at Review, and stops", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const name = sandboxName("watcher")
  const slug = sandboxName("atlas")
  const mcpId = await addTracker(api, env, slug, "Atlas issues")
  await api.json("PATCH", `/api/environments/${env}/mcp/${mcpId}`, {
    scripting: true,
  })
  const id = await api.createSandbox(name)
  await api.guestReady(id)
  const { call } = caller(api, id)
  const watches = async () =>
    (await api.json<Watch[]>(
      "GET",
      `/api/environments/${env}/mcp/watches?sandboxId=${id}`
    ))!

  // search is read-only and allowed: the watch starts at once.
  const started = await call<{ status: string; watch: Watch }>("mcp_watch", {
    server: slug,
    tool: "search",
    arguments: { query: "login" },
    everySeconds: 60,
    forSeconds: 3600,
    note: "Tell me when the login issue moves",
  })
  expect(started.status).toBe("watching")
  await expect.poll(async () => (await watches())[0]?.calls).toBeGreaterThan(0)

  await page.goto(`/e/${env}/settings/mcp/${mcpId}?tab=calls`)
  const list = page.getByRole("region", { name: "Watches" })
  const row = list.getByRole("listitem", { name: "Watch of search" })
  await expect(row).toContainText(name)
  await expect(row).toContainText("every 1 min")
  // A watch started in the last hour of the day ends tomorrow, which adds the date.
  await expect(row).toContainText(/ends (\w{3} \d{1,2} )?\d?\d:\d\d/)
  await expect(row).toContainText("fires when the answer changes")
  await expect(row).toContainText('{"query":"login"}')
  await expect(row).toContainText("Tell me when the login issue moves")
  await expect(row).toContainText("Watching")

  // The computer's Details have it too.
  await page.goto(`/e/${env}/sandboxes/${id}?tab=details`)
  const details = page
    .getByRole("region", { name: `${name}'s details` })
    .getByRole("region", { name: "MCP watches" })
  await expect(
    details.getByRole("listitem", { name: "Watch of search" })
  ).toContainText(slug)

  // Stopped from the server's page, it says who stopped it.
  await page.goto(`/e/${env}/settings/mcp/${mcpId}?tab=calls`)
  await row.getByRole("button", { name: "Stop the watch of search" }).click()
  await expect(row).toContainText("Stopped")
  await expect(row).toContainText("You stopped it")
  await expect(row).toContainText("Tell me when the login issue moves")
  await expect(row.getByRole("button", { name: /Stop/ })).toHaveCount(0)
  expect((await watches())[0]).toMatchObject({ state: "stopped" })

  // The computer's Details fold the ended ones under their count.
  await page.goto(`/e/${env}/sandboxes/${id}?tab=details`)
  await expect(details).toContainText("No watch runs now.")
  await details.getByRole("button", { name: "1 ended this week" }).click()
  await expect(
    details.getByRole("listitem", { name: "Watch of search" })
  ).toContainText("You stopped it")
  await page.goto(`/e/${env}/settings/mcp/${mcpId}`)

  // At Review, one card covers the whole watch.
  const tools = page.getByRole("region", { name: "Tools" })
  await tools
    .getByRole("listitem", { name: "search" })
    .getByRole("button", { name: "Review", exact: true })
    .click()
  await expect(
    tools
      .getByRole("listitem", { name: "search" })
      .getByRole("button", { name: "Review", exact: true })
  ).toHaveAttribute("aria-pressed", "true")
  const pending = await call<{ status: string; approval: string }>(
    "mcp_watch",
    {
      server: slug,
      tool: "search",
      arguments: { query: "deploy" },
      everySeconds: 120,
      forSeconds: 7200,
      until: 'test("closed")',
    }
  )
  expect(pending.status).toBe("awaiting approval")

  // Waiting, its row under Calls leads to its card, in the top bar's list.
  await page.getByRole("tab", { name: "Calls" }).click()
  const waiting = list
    .getByRole("listitem", { name: "Watch of search" })
    .filter({ hasText: "Waiting for you" })
  await expect(waiting).toContainText("for 2 h once allowed")
  await expect(waiting).toContainText('fires when test("closed")')
  await waiting.getByRole("button", { name: "Answer its card" }).click()
  await expect(
    approvals(page)
      .getByTestId("approval-card")
      .filter({ hasText: `${name} wants to watch search (Atlas issues)` })
  ).toBeVisible()
  await page.keyboard.press("Escape")

  await page.goto(`/e/${env}`)
  const card = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: `${name} wants to watch search (Atlas issues)` })
  await openRow(card)
  await expect(card).toContainText('{"query":"deploy"}')
  await expect(card).toContainText("every 2 min for 2 h from when you allow it")
  await expect(card).toContainText("shows its news here on Home")
  await expect(card).toContainText('test("closed")')
  await card.getByRole("button", { name: "Allow watch" }).first().click()
  await expect(card).toHaveCount(0)
  await expect
    .poll(async () => (await watches()).map((w) => w.state).sort())
    .toEqual(["active", "stopped"])

  // Scripting turned off ends the server's watches.
  await api.json("PATCH", `/api/environments/${env}/mcp/${mcpId}`, {
    scripting: false,
  })
  await expect
    .poll(async () => (await watches()).map((w) => w.state))
    .toEqual(["stopped", "stopped"])
  await api.json("DELETE", `/api/environments/${env}/mcp/${mcpId}`)
  await api.dismissApprovals()
})

test("a watch that fires without a chat shows on Home", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const name = sandboxName("fired")
  const slug = sandboxName("atlas")
  const mcpId = await addTracker(api, env, slug, "Atlas board")
  await api.json("PATCH", `/api/environments/${env}/mcp/${mcpId}`, {
    scripting: true,
  })
  const id = await api.createSandbox(name)
  await api.guestReady(id)
  const { call } = caller(api, id)

  // The answer already holds the word: the first call fires it.
  const started = await call<{ status: string }>("mcp_watch", {
    server: slug,
    tool: "search",
    arguments: { query: "login" },
    until: 'test("found")',
    note: "Login issue found",
  })
  expect(started.status).toBe("watching")
  await page.goto(`/e/${env}`)
  const card = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: "Watch fired: search (Atlas board)" })
    .filter({ hasText: name })
  await expect(card).toHaveCount(1)

  // A second one's news joins the same card, newest first.
  const again = await call<{ status: string }>("mcp_watch", {
    server: slug,
    tool: "search",
    arguments: { query: "deploy" },
    until: 'test("found")',
    note: "Deploy issue found",
  })
  expect(again.status).toBe("watching")
  await expect(card).toContainText(
    "Watch fired: search (Atlas board), and 1 more"
  )
  await openRow(card)
  await expect(card).toContainText("found 1 issue for login")
  await expect(card).toContainText("found 1 issue for deploy")
  await expect(card).toContainText("Note: Deploy issue found")
  await expect(card).toContainText("No chat started it")
  const text = (await card.textContent()) ?? ""
  expect(text.indexOf("for deploy")).toBeLessThan(text.indexOf("for login"))
  await card.getByRole("button", { name: "Seen" }).first().click()
  await expect(card).toHaveCount(0)

  // Activity: each watch's arguments and note, its news On Home, and the card Seen.
  await page.goto(`/e/${env}/activity`)
  const rows = page.getByRole("row").filter({ hasText: name })
  const begun = rows
    .filter({ hasText: "Watch started" })
    .filter({ hasText: '{"query":"deploy"}' })
  await expect(begun).toContainText("Note: Deploy issue found")
  await expect(
    rows
      .filter({ hasText: "Watch fired: search (Atlas board)" })
      .filter({ hasText: '{"query":"login"}' })
      .filter({ hasNotText: "and 1 more" })
  ).toContainText("On Home")
  await expect(rows.filter({ hasText: "and 1 more" })).toContainText("Seen")
  await api.json("DELETE", `/api/environments/${env}/mcp/${mcpId}`)
  await api.dismissApprovals()
})

test("a watch's news goes into the chat that started it, as Studio's message", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const name = sandboxName("news")
  const slug = sandboxName("atlas")
  const mcpId = await addTracker(api, env, slug, "Atlas inbox")
  await api.json("PATCH", `/api/environments/${env}/mcp/${mcpId}`, {
    scripting: true,
  })
  const teammate = await addTeammate(api, env, `Sam ${slug.slice(-4)}`)
  const id = await api.createSandbox(name, teammate)
  await api.guestReady(id)
  const chat = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/sandboxes/${id}/chats`
  ))!
  const started = await api.json<Call>(
    "POST",
    `/api/e2e/sandboxes/${id}/calls`,
    {
      method: "mcp_watch",
      params: {
        server: slug,
        tool: "search",
        arguments: { query: "login" },
        until: 'test("found")',
        note: "The login issue",
      },
      chat: chat.id,
      wait: true,
    }
  )
  expect((started!.result as { status: string }).status).toBe("watching")

  await page.goto(`/e/${env}/chats/${chat.id}`)
  const news = page.getByTestId("sent-message")
  await expect(news).toContainText("fired")
  await expect(news).toContainText("Your note: The login issue")
  // The result is a code block, not a fence in plain text.
  await expect(news.locator("pre")).toContainText("found 1 issue for login")
  await expect(news).not.toContainText("```")
  await expect(
    page.getByText(`Studio, from the agent's watch of ${slug} search`)
  ).toBeVisible()
  // No card on Home: the chat had it.
  await page.goto(`/e/${env}`)
  await expect(
    approvals(page)
      .getByTestId("approval-card")
      .filter({ hasText: "Watch fired: search (Atlas inbox)" })
  ).toHaveCount(0)
  await api.json("DELETE", `/api/environments/${env}/mcp/${mcpId}`)
  await api.dismissApprovals()
})

test("a queued call denied with a note tells the agent in its chat", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const name = sandboxName("queue")
  const slug = sandboxName("atlas")
  const mcpId = await addTracker(api, env, slug, "Atlas desk")
  await api.json("PATCH", `/api/environments/${env}/mcp/${mcpId}`, {
    scripting: true,
  })
  const teammate = await addTeammate(api, env, `Kim ${slug.slice(-4)}`)
  const id = await api.createSandbox(name, teammate)
  await api.guestReady(id)
  const chat = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/sandboxes/${id}/chats`
  ))!

  // create_issue is at review. Nobody answers while the call is held, so it is queued and
  // the agent goes on: nothing waits for the answer any more.
  const queued = await api.json<Call>(
    "POST",
    `/api/e2e/sandboxes/${id}/calls`,
    {
      method: "mcp_call",
      params: {
        server: slug,
        tool: "create_issue",
        arguments: { title: "Later" },
      },
      chat: chat.id,
      wait: true,
    }
  )
  expect(queued!.error).toBeUndefined()
  expect((queued!.result as ScriptCall).status).toBe("awaiting approval")

  await page.goto(`/e/${env}`)
  const card = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: `${name} wants to call create_issue on Atlas desk` })
  await openRow(card)
  await card.getByRole("button", { name: "Deny…" }).click()
  const note = "Use the board instead; the tracker is frozen this week."
  await page.getByRole("textbox", { name: "Note for the agent" }).fill(note)
  await page.getByRole("button", { name: "Deny the call" }).click()
  await expect(card).toHaveCount(0)

  // The note is the agent's next message in the chat the call came from, and says what it answers.
  await page.goto(`/e/${env}/chats/${chat.id}`)
  const main = page.getByRole("main")
  await expect(main).toContainText(note)
  await expect(main).toContainText(
    "You denied the call: create_issue on Atlas desk"
  )
  // The note answers the call: it doesn't name the thread, in the top bar or the sidebar.
  await expect(
    page
      .getByRole("navigation", { name: "Where you are" })
      .getByRole("button", { name: "Thread options: New chat" })
  ).toBeVisible()
  await expect(
    page.getByRole("link", { name: new RegExp(`^Use the board`) })
  ).toHaveCount(0)
  expect(
    (await api.json<{ chat: { title?: string } }>(
      "GET",
      `/api/environments/${env}/chats/${chat.id}`
    ))!.chat.title ?? ""
  ).not.toContain("Use the board")
  await api.json("DELETE", `/api/environments/${env}/mcp/${mcpId}`)
  await api.dismissApprovals()
})

test("a tool the server doesn't mark read-only can be watched once the user treats it as a read", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const name = sandboxName("treated")
  const slug = sandboxName("atlas")
  const mcpId = await addTracker(api, env, slug, "Atlas sync")
  await api.json("PATCH", `/api/environments/${env}/mcp/${mcpId}`, {
    scripting: true,
  })
  const id = await api.createSandbox(name)
  await api.guestReady(id)
  const { start, call } = caller(api, id)
  const watch = { server: slug, tool: "create_issue", arguments: {} }

  // Not marked read-only, it can't be watched, and the answer says who can change that.
  const n = await start("mcp_watch", watch)
  let refused: Call | undefined
  await expect
    .poll(async () => {
      refused = await api.json<Call>(
        "GET",
        `/api/e2e/sandboxes/${id}/calls/${n}`
      )
      return refused!.done
    })
    .toBe(true)
  expect(refused!.error).toContain("Treat as read")

  // Only the server's page has the switch, for the tools not marked read-only.
  await page.goto(`/e/${env}/settings/mcp/${mcpId}`)
  const tools = page.getByRole("region", { name: "Tools" })
  const tool = tools.getByRole("listitem", { name: "create_issue" })
  const search = tools.getByRole("listitem", { name: "search" })
  // The switch is in a tool's Details.
  await search.getByRole("button", { name: "Details" }).click()
  await expect(search).toContainText("The server marks it read-only")
  await expect(
    search.getByRole("switch", { name: "Treat search as read" })
  ).toHaveCount(0)
  await tool.getByRole("button", { name: "Details" }).click()
  const toggle = tool.getByRole("switch", {
    name: "Treat create_issue as read",
  })
  await expect(toggle).not.toBeChecked()
  await toggle.click()
  await expect(toggle).toBeChecked()
  await expect(tool).toContainText(
    "Keep this on only if calling it again and again changes nothing"
  )

  // At Review it still asks once for the whole watch.
  const pending = await call<{ status: string; watch: Watch }>(
    "mcp_watch",
    watch
  )
  expect(pending.status).toBe("awaiting approval")

  // Taking the word back ends it.
  await toggle.click()
  await expect(toggle).not.toBeChecked()
  await expect
    .poll(async () =>
      (await api.json<Watch[]>(
        "GET",
        `/api/environments/${env}/mcp/watches?sandboxId=${id}`
      ))!.map((w) => w.state)
    )
    .toEqual(["stopped"])
  await api.json("DELETE", `/api/environments/${env}/mcp/${mcpId}`)
  await api.dismissApprovals()
})
