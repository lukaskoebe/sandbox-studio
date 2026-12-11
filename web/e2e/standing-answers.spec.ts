import {
  addTeammate,
  approvals,
  expect,
  openRow,
  sandboxName,
  test,
  type Api,
} from "./fixtures"

// Settings → Standing answers: what stays answered across kinds, in one list, with Revoke
// (docs/approvals.md#standing-answers). A network rule, an MCP tool allowed for an hour from
// its call's card, and a browser action allowed for an hour from the teammate's question.

type Grant = {
  id: string
  source: string
  kind: string
  effect: string
  what: string
  scope: string
  lifetime: string
  expiresAt?: string
  origin?: string
  sandbox?: string
  teammate?: string
}

type Call = { id: number; done: boolean; result?: unknown; error?: string }

const grants = async (api: Api, env: string) =>
  (await api.json<Grant[]>("GET", `/api/environments/${env}/grants`)) ?? []

/** Adds the fake tracker (internal/e2e/mcp.go) as an MCP server, and returns its ID. */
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

test("a rule and a tool allowed for an hour are standing answers, and Revoke makes the tool ask again", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const name = sandboxName("answers")
  const slug = sandboxName("tracker")
  const title = `Tracker ${slug}`
  const host = `blocked-${Math.random().toString(36).slice(2, 8)}.example.org`
  const mcpId = await addTracker(api, env, slug, title)
  const id = await api.createSandbox(name)
  await api.guestReady(id)
  await api.json("POST", `/api/environments/${env}/rules`, {
    host,
    action: "deny",
    sandboxId: id,
  })
  const callTool = (text: string) =>
    api.json<Call>("POST", `/api/e2e/sandboxes/${id}/mcp`, {
      slug,
      tool: "create_issue",
      arguments: { title: text, priority: "normal" },
      wait: false,
    })
  const pending = async () =>
    (
      (await api.json<{ kind: string; mcpCall?: { mcpId: string } }[]>(
        "GET",
        `/api/environments/${env}/approvals?status=pending`
      )) ?? []
    ).filter((a) => a.kind === "mcp.call" && a.mcpCall?.mcpId === mcpId).length

  // The call's card: More decisions allows the tool for an hour.
  await page.goto(`/e/${env}`)
  await callTool("First")
  const card = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: `${name} wants to call create_issue on ${title}` })
  await openRow(card)
  await card.getByRole("button", { name: "More decisions" }).click()
  await page
    .getByRole("menuitem", { name: /Allow this tool for 1 hour/ })
    .click()
  await expect(card).toHaveCount(0)
  const tool = async () =>
    (await api.json<{ name: string; policy: string; policyUntil?: string }[]>(
      "GET",
      `/api/environments/${env}/mcp/${mcpId}/tools`
    ))!.find((t) => t.name === "create_issue")!
  await expect.poll(async () => (await tool()).policy).toBe("allow")
  const until = Date.parse((await tool()).policyUntil!)
  expect(until).toBeGreaterThan(Date.now() + 55 * 60_000)
  expect(until).toBeLessThan(Date.now() + 61 * 60_000)
  // Within the hour a call asks nobody.
  await callTool("Second")
  await page.waitForTimeout(500)
  expect(await pending()).toBe(0)

  // One list of both, each with whom it covers and until when.
  await page.goto(`/e/${env}/settings/answers`)
  await expect(
    page.getByRole("heading", { name: "Standing answers" })
  ).toBeVisible()
  const ruleRow = page.getByRole("row").filter({ hasText: host })
  await expect(ruleRow).toContainText("Deny")
  await expect(ruleRow).toContainText("Network · Set by hand")
  await expect(ruleRow).toContainText(name)
  await expect(ruleRow).toContainText("Until revoked")
  const toolRow = page
    .getByRole("row")
    .filter({ hasText: `${title}: create_issue` })
  await expect(toolRow).toContainText("Allow")
  await expect(toolRow).toContainText("MCP tool · From an approval")
  await expect(toolRow).toContainText("Everyone")
  await expect(toolRow).toContainText(/Until .*\d{1,2}:\d{2}/)
  // What takes the room and is read whole, wrapping if it must; whom it covers gives way to it.
  await page.setViewportSize({ width: 1280, height: 800 })
  expect(
    await toolRow
      .getByTitle(`${title}: create_issue`)
      .evaluate((e) => e.scrollWidth - e.clientWidth)
  ).toBe(0)
  const what = (await toolRow
    .getByTitle(`${title}: create_issue`)
    .boundingBox())!
  const covers = (await ruleRow
    .getByTitle(name, { exact: true })
    .boundingBox())!
  expect(covers.width).toBeLessThanOrEqual(192)
  expect(what.width).toBeGreaterThan(covers.width)

  // Revoked, the tool is at review and its next call asks; the rule's row follows its rule.
  await toolRow
    .getByRole("button", { name: `Revoke ${title}: create_issue` })
    .click()
  await expect(toolRow).toHaveCount(0)
  expect((await tool()).policy).toBe("review")
  await callTool("Third")
  await expect.poll(pending).toBe(1)
  const rule = (await grants(api, env)).find((g) => g.what === host)!
  expect(rule).toMatchObject({
    source: "rule",
    kind: "network",
    effect: "deny",
    scope: "sandbox",
    lifetime: "always",
    sandbox: name,
  })
  await api.request.delete(
    `/api/environments/${env}/rules/${rule.id.replace(/^rule:/, "")}`
  )
  await expect(ruleRow).toHaveCount(0)
  await api.dismissApprovals()
})

test("a browser action allowed for an hour is a pattern that expires, listed with the standing answers", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const name = `Ada ${Math.random().toString(36).slice(2, 8)}`
  const tm = await addTeammate(api, env, name)
  const sb = await api.createSandbox(sandboxName("web"), tm)
  const base = `/api/environments/${env}/teammates/${tm}/browser`
  await api.json("POST", `${base}/start`)
  await expect
    .poll(async () => (await api.json<{ vm: string }>("GET", base))!.vm)
    .toBe("running")
  const call = (method: string, params: object, wait = true) =>
    api.json<Call>("POST", `/api/e2e/sandboxes/${sb}/calls`, {
      method,
      params,
      wait,
    })
  await page.goto(`/e/${env}/teammates/${tm}?tab=browser`)
  await call("browser_open", { url: "https://example.com/login" })
  await call("browser_snapshot", {})
  const click = (await call("browser_click", { ref: "e4" }, false))!

  const ask = page.getByRole("alertdialog", { name: `${name} is asking` })
  await expect(ask.getByText(/wants to click/)).toBeVisible()
  await ask.getByRole("button", { name: "More decisions" }).click()
  await page.getByRole("menuitem", { name: /Allow for 1 hour/ }).click()
  await expect(ask).toBeHidden()
  await expect
    .poll(
      async () =>
        (await api.json<Call>(
          "GET",
          `/api/e2e/sandboxes/${sb}/calls/${click.id}`
        ))!.done
    )
    .toBe(true)

  const mine = async () =>
    (await grants(api, env)).filter((g) => g.teammate === name)
  const list = await mine()
  expect(list).toHaveLength(1)
  expect(list[0]).toMatchObject({
    source: "browser-pattern",
    kind: "browser.action",
    effect: "allow",
    what: "click on https://example.com",
    scope: "teammate",
    lifetime: "time",
    origin: "approval",
  })
  expect(Date.parse(list[0].expiresAt!)).toBeGreaterThan(
    Date.now() + 55 * 60_000
  )

  await page.goto(`/e/${env}/settings/answers`)
  const row = page
    .getByRole("row")
    .filter({ hasText: "click on https://example.com" })
    .filter({ hasText: name })
  await expect(row).toContainText("Browser · From an approval")
  await row.getByRole("button", { name: /^Revoke/ }).click()
  await expect(row).toHaveCount(0)
  expect(await mine()).toEqual([])
  expect(await api.json<unknown[]>("GET", `${base}/patterns`)).toEqual([])
})

test("Deny at once fails what nothing answers right away, and a rule made ahead lets it through", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const id = await api.createSandbox(sandboxName("unattended"))
  const suffix = Math.random().toString(36).slice(2, 8)
  const unknown = `unknown-${suffix}.example.org`
  const ahead = `ahead-${suffix}.example.org`
  const connection = async (host: string) =>
    (await api.guest(id)).connections.find((c) => c.host === host)

  await page.goto(`/e/${env}/settings/answers`)
  const choice = page.getByRole("group", { name: "Requests nothing answers" })
  await expect(choice.getByRole("button", { name: "Ask me" })).toHaveAttribute(
    "aria-pressed",
    "true"
  )
  try {
    await choice.getByRole("button", { name: "Deny at once" }).click()
    await expect(
      choice.getByRole("button", { name: "Deny at once" })
    ).toHaveAttribute("aria-pressed", "true")
    // The explanation is of the choice made, first: a phone shows its first sentence.
    await page.setViewportSize({ width: 390, height: 844 })
    await expect(
      page.getByText(/^Deny at once fails the action right away/)
    ).toBeVisible()
    await page.setViewportSize({ width: 1280, height: 800 })
    await expect
      .poll(
        async () =>
          (await api.json<{ id: string; unknown: string }[]>(
            "GET",
            "/api/environments"
          ))!.find((e) => e.id === env)!.unknown
      )
      .toBe("deny")

    // The e2e Studio holds a connection for a minute; this one is refused at once, and says why.
    const started = Date.now()
    await api.connect(id, unknown)
    await expect
      .poll(() => connection(unknown), { timeout: 10_000 })
      .toMatchObject({ done: true, status: 403 })
    expect(Date.now() - started).toBeLessThan(15_000)
    expect((await connection(unknown))!.body).toContain(
      "this environment asks nobody"
    )
    // It is on record, as any request: answering it covers the next try.
    const pending =
      (await api.json<{ id: string; subject: string }[]>(
        "GET",
        `/api/environments/${env}/approvals?status=pending`
      )) ?? []
    expect(pending.some((a) => a.subject.startsWith(unknown))).toBe(true)

    // Allowed ahead for an hour, as `studio allow --for 1h` does: the connection goes through,
    // and the rule is a standing answer with its end.
    await api.json("POST", `/api/environments/${env}/rules`, {
      host: ahead,
      action: "allow",
      lifetime: "1h",
    })
    await api.connect(id, ahead)
    await expect
      .poll(() => connection(ahead))
      .toMatchObject({ done: true, status: 200 })
    const row = page.getByRole("row").filter({ hasText: ahead })
    await expect(row).toContainText("Network · Set by hand")
    await expect(row).toContainText(/Until .*\d{1,2}:\d{2}/)
  } finally {
    await api.json("PUT", `/api/environments/${env}/unknown`, {
      unknown: "ask",
    })
    await api.dismissApprovals()
  }
  await expect(choice.getByRole("button", { name: "Ask me" })).toHaveAttribute(
    "aria-pressed",
    "true"
  )
})
