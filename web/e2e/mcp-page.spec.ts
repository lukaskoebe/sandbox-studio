import {
  approvals,
  expect,
  openRow,
  sandboxName,
  test,
  type Api,
} from "./fixtures"

// An MCP server's page (docs/mcp.md#the-servers-page): a header with its status, what is wrong
// on top, and the tabs Tools, Access, Runtime and Calls, the tab in ?tab=. Try runs a tool as
// the user, once, and logs it as theirs. The fake upstream is internal/e2e/mcp.go.

type Server = { id: string; status: string; installing: boolean }

type Call = { tool: string; decidedBy: string; status: string }

/** Adds a server of the fake upstream for every computer: the tracker, or the chat server. */
async function addServer(
  api: Api,
  env: string,
  title: string,
  path: "mcp" | "chat" = "mcp"
) {
  return (await api.json<Server>("POST", `/api/environments/${env}/mcp`, {
    json: JSON.stringify({
      mcpServers: {
        tracker: {
          type: "http",
          url: `https://mcp.example.test/${path}`,
          headers: { "X-Api-Key": "${TRACKER_KEY}" },
        },
      },
    }),
    slug: sandboxName("page"),
    title,
    values: { TRACKER_KEY: "e2e-mcp-key" },
  }))!
}

test("a server's page opens on its tools, keeps its tab in the URL, and puts a failed install on top", async ({
  page,
  api,
  env,
}) => {
  const server = await addServer(api, env, "Page tracker")
  const url = `/e/${env}/settings/mcp/${server.id}`
  await page.goto(url)
  await expect(
    page.getByRole("heading", { name: "Page tracker" })
  ).toBeVisible()
  await expect(page.getByTestId("server-status")).toHaveText("Ready")
  await expect(page.getByTestId("server-subline")).toHaveText(
    "https://mcp.example.test/mcp · 2 tools · used by every computer"
  )
  await expect(page.getByRole("region", { name: "Problems" })).toHaveCount(0)
  const tools = page.getByRole("tab", { name: /^Tools/ })
  await expect(tools).toHaveAttribute("aria-selected", "true")
  await expect(tools).toContainText("2")
  await expect(
    page.getByRole("region", { name: "Tools" }).getByRole("listitem")
  ).toHaveCount(2)

  // Each tab holds its own sections, and says so in the URL.
  await page.getByRole("tab", { name: "Access" }).click()
  await expect(page).toHaveURL(/\?tab=access$/)
  await expect(page.getByRole("region", { name: "Computers" })).toBeVisible()
  await expect(page.getByRole("region", { name: "Scripting" })).toBeVisible()
  await expect(page.getByRole("region", { name: "Tools" })).toHaveCount(0)
  await page.getByRole("tab", { name: "Runtime" }).click()
  await expect(page).toHaveURL(/\?tab=runtime$/)
  const about = page.getByRole("region", { name: "Server" })
  await expect(about).toContainText("https://mcp.studio.internal/")
  await expect(page.getByRole("region", { name: "Setup" })).toBeVisible()
  await expect(page.getByRole("region", { name: "Computers" })).toHaveCount(0)
  await page.getByRole("tab", { name: /^Tools/ }).click()
  await expect(page).toHaveURL(new RegExp(`${server.id}$`))
  await page.goBack()
  await expect(page).toHaveURL(/\?tab=runtime$/)

  // A link opens a tab; one the page doesn't have opens Tools.
  await page.goto(`${url}?tab=calls`)
  await expect(page.getByRole("tab", { name: "Calls" })).toHaveAttribute(
    "aria-selected",
    "true"
  )
  await expect(page.getByRole("region", { name: "Recent calls" })).toBeVisible()
  await expect(page.getByRole("region", { name: "Watches" })).toBeVisible()
  await page.goto(`${url}?tab=nope`)
  await expect(tools).toHaveAttribute("aria-selected", "true")

  // Turn off is in the header's menu.
  await page.getByRole("button", { name: "More for Page tracker" }).click()
  await page.getByRole("menuitem", { name: /Turn off/ }).click()
  await expect(page.getByTestId("server-status")).toHaveText("Off")
  await expect(
    page.getByRole("button", { name: "Try create_issue" })
  ).toBeDisabled()
  await api.json("DELETE", `/api/environments/${env}/mcp/${server.id}`)

  // An install that failed is on top, whatever the tab, with Reinstall and its log.
  const broken = (await api.json<Server>(
    "POST",
    `/api/environments/${env}/mcp`,
    {
      json: JSON.stringify({
        mcpServers: {
          tracker: {
            command: "npx",
            args: [
              "-y",
              "@e2e/tracker-missing@1.0.0",
              "--project",
              "${PROJECT}",
            ],
            env: { TRACKER_KEY: "${TRACKER_KEY}" },
          },
        },
      }),
      slug: sandboxName("missing"),
      title: "Missing tracker",
      values: { PROJECT: "core", TRACKER_KEY: "e2e-mcp-key" },
    }
  ))!
  await expect
    .poll(
      async () => {
        const s = (await api.json<Server>(
          "GET",
          `/api/environments/${env}/mcp/${broken.id}`
        ))!
        return s.installing ? "installing" : s.status
      },
      { timeout: 30_000 }
    )
    .toBe("failed")
  await page.goto(`/e/${env}/settings/mcp/${broken.id}?tab=access`)
  await expect(page.getByTestId("server-status")).toHaveText("Failing")
  const problems = page.getByRole("region", { name: "Problems" })
  await expect(problems).toContainText("The install failed")
  await expect(
    problems.getByRole("button", { name: "Reinstall" })
  ).toBeVisible()
  await problems.getByRole("button", { name: "Logs" }).click()
  await expect(page).toHaveURL(/\?tab=runtime$/)
  const install = page.getByRole("region", { name: "Install" })
  await install.getByRole("button", { name: "Log" }).click()
  await expect(install).toContainText("404 Not Found")
  await api.json("DELETE", `/api/environments/${env}/mcp/${broken.id}`)
})

test("Try runs a tool as the user, logs it as theirs, and asks before a destructive one", async ({
  page,
  api,
  env,
}) => {
  const server = await addServer(api, env, "Try tracker")
  await page.goto(`/e/${env}/settings/mcp/${server.id}`)

  // A form from the tool's schema, its required title in place.
  await page.getByRole("button", { name: "Try create_issue" }).click()
  const dialog = page.getByRole("dialog", { name: "Try create_issue" })
  await expect(dialog).toContainText(
    "Runs as you, once. Recorded under Calls as “You”. It doesn’t count toward a computer’s limit."
  )
  const form = dialog.getByRole("group", { name: "Arguments of create_issue" })
  await form.getByRole("textbox", { name: "title" }).fill("From the page")
  await form.getByRole("button", { name: "priority", exact: true }).click()
  await dialog.getByRole("button", { name: "Run", exact: true }).click()
  const result = dialog.getByRole("region", { name: "Result" })
  await expect(result).toContainText("created issue: From the page (low)")
  await expect(dialog).toContainText(/\d+ ms/)

  // As JSON: what the form holds, and what is written runs.
  await dialog.getByRole("button", { name: "Arguments as JSON" }).click()
  const json = dialog.getByRole("textbox", { name: "Arguments as JSON" })
  await expect(json).toHaveValue(/"title": "From the page"/)
  await json.fill("[1]")
  await dialog.getByRole("button", { name: "Run", exact: true }).click()
  await expect(dialog.getByRole("alert")).toContainText("a JSON object")
  await json.fill('{"title": "Written", "priority": "high"}')
  await dialog.getByRole("button", { name: "Run", exact: true }).click()
  await expect(result).toContainText("created issue: Written (high)")
  await page.keyboard.press("Escape")
  await expect(dialog).toBeHidden()

  // Calls lists them as the user's, and so does the API.
  await page.getByRole("tab", { name: "Calls" }).click()
  const rows = page
    .getByRole("region", { name: "Recent calls" })
    .getByRole("row")
    .filter({ hasText: "create_issue" })
  await expect(rows).toHaveCount(2)
  await expect(rows.first()).toContainText("You")
  await expect(rows.first()).toContainText("Done")
  const calls = (await api.json<Call[]>(
    "GET",
    `/api/environments/${env}/mcp/${server.id}/calls`
  ))!
  expect(calls.map((c) => [c.tool, c.decidedBy, c.status])).toEqual([
    ["create_issue", "you", "ok"],
    ["create_issue", "you", "ok"],
  ])
  await api.json("DELETE", `/api/environments/${env}/mcp/${server.id}`)

  // A tool the server marks destructive asks once more before it runs.
  const chat = await addServer(api, env, "Try notes", "chat")
  await page.goto(`/e/${env}/settings/mcp/${chat.id}`)
  const row = page
    .getByRole("region", { name: "Tools" })
    .getByRole("listitem", { name: "delete_note" })
  await expect(row).toContainText("Destructive")
  await row.getByRole("button", { name: "Try delete_note" }).click()
  const second = page.getByRole("dialog", { name: "Try delete_note" })
  await second.getByRole("textbox", { name: "id" }).fill("n1")
  await second.getByRole("button", { name: "Run", exact: true }).click()
  await expect(second.getByRole("alert")).toContainText("Run it for real?")
  await expect(second.getByRole("region", { name: "Result" })).toHaveCount(0)
  await second.getByRole("button", { name: "Run it for real" }).click()
  await expect(second.getByRole("region", { name: "Result" })).toContainText(
    'delete_note done: {"id":"n1"}'
  )
  await api.json("DELETE", `/api/environments/${env}/mcp/${chat.id}`)
})

test("a server whose calls fail says so on top, with Restart, and a tool's note is set on its row", async ({
  page,
  api,
  env,
}) => {
  const base = `/api/environments/${env}/mcp`
  const slug = sandboxName("flaky")
  const created = (await api.json<Server>("POST", base, {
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
    title: "Flaky page tracker",
    values: { PROJECT: "core", TRACKER_KEY: "e2e-mcp-key" },
  }))!
  await expect
    .poll(
      async () => {
        const s = (await api.json<Server>("GET", `${base}/${created.id}`))!
        return s.installing ? "installing" : s.status
      },
      { timeout: 30_000 }
    )
    .toBe("ready")

  // The user's own tries fail as an agent's calls do: Studio restarts it once, then it fails.
  await api.json("PUT", "/api/e2e/mcp/fail", { slug, calls: 10 })
  for (let i = 0; i < 4; i++)
    await api.json("POST", `${base}/${created.id}/tools/search/try`, {
      arguments: { query: "login" },
    })
  await page.goto(`/e/${env}/settings/mcp/${created.id}`)
  await expect(page.getByTestId("server-status")).toHaveText("Failing")
  const problems = page.getByRole("region", { name: "Problems" })
  await expect(problems).toContainText("Flaky page tracker fails:")
  await expect(problems).toContainText("Studio restarted it once at")
  await expect(problems.getByRole("button", { name: "Logs" })).toBeVisible()
  await api.json("PUT", "/api/e2e/mcp/fail", { slug, calls: 0 })
  await problems.getByRole("button", { name: "Restart" }).click()
  await expect(problems).toHaveCount(0)
  await expect(page.getByTestId("server-status")).toHaveText("Ready")

  // A note for agents, from the tool's Details.
  const row = page
    .getByRole("region", { name: "Tools" })
    .getByRole("listitem", { name: "search" })
  await row.getByRole("button", { name: "Details" }).click()
  await row.getByLabel("Note for agents").fill("Search the open issues first.")
  await row.getByRole("button", { name: "Save" }).click()
  await expect(row).toContainText("you wrote it here")
  await row.getByRole("button", { name: "Details" }).click()
  await expect(row.getByTestId("tool-note")).toHaveText(
    "Note for agents: Search the open issues first."
  )
  const tools = (await api.json<{ name: string; note?: string }[]>(
    "GET",
    `${base}/${created.id}/tools`
  ))!
  expect(tools.find((t) => t.name === "search")?.note).toBe(
    "Search the open issues first."
  )
  await api.json("DELETE", `${base}/${created.id}`)
})

test("a denied call's note can be kept as the tool's note", async ({
  page,
  api,
  env,
}) => {
  const server = await addServer(api, env, "Noted tracker")
  const slug = (await api.json<{ slug: string }>(
    "GET",
    `/api/environments/${env}/mcp/${server.id}`
  ))!.slug
  const name = sandboxName("noted")
  const id = await api.createSandbox(name)
  await api.guestReady(id)
  await page.goto(`/e/${env}`)
  await api.json("POST", `/api/e2e/sandboxes/${id}/mcp`, {
    slug,
    tool: "create_issue",
    arguments: { title: "Fehler beim Login" },
    wait: false,
  })
  const card = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: `${name} wants to call create_issue on Noted tracker` })
  await openRow(card)
  await card.getByRole("button", { name: "Deny…" }).click()
  const keep = page.getByRole("checkbox", {
    name: /Keep as a note for this tool/,
  })
  await expect(keep).toHaveCount(0)
  await page
    .getByRole("textbox", { name: "Note for the agent" })
    .fill("Write tickets in English.")
  await keep.click()
  await page.getByRole("button", { name: "Deny the call" }).click()
  await expect(card).toHaveCount(0)
  await expect
    .poll(async () =>
      (await api.json<{ name: string; note?: string; noteSource?: string }[]>(
        "GET",
        `/api/environments/${env}/mcp/${server.id}/tools`
      ))!.find((t) => t.name === "create_issue")
    )
    .toMatchObject({ note: "Write tickets in English.", noteSource: "denial" })
  await page.goto(`/e/${env}/settings/mcp/${server.id}`)
  await expect(
    page
      .getByRole("listitem", { name: "create_issue" })
      .getByTestId("tool-note")
  ).toContainText("Write tickets in English.")
  await api.json("DELETE", `/api/environments/${env}/mcp/${server.id}`)
})
