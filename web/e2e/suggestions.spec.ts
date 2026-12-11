import type { Page } from "@playwright/test"
import { addTeammate, expect, sandboxName, test, type Api } from "./fixtures"

// Suggested changes (docs/design/agent-work-and-review.md#7-suggested-changes): an agent offers
// a change to a setting with `studio suggest`, and it waits on the teammate's home, Home and the
// settings page it concerns, marked Proposed, without blocking the agent. Apply takes the
// settings page's own step; Decline sends the user's note to the chat it came from. The calls
// come from the fake guest as the studio command makes them.

type Suggested = {
  approval: string
  status: string
  suggestion: string
}

type Rule = {
  id: string
  host: string
  sandboxId?: string
  teammateId?: string
  method?: string
  pathPrefix?: string
  ports: number[] | null
  action: string
  note?: string
  origin: string
}

type Approval = {
  status: string
  suggestion?: { state?: string; note?: string; ruleId?: string }
}

async function call<T>(
  api: Api,
  sb: string,
  method: string,
  params: Record<string, unknown>,
  chat = ""
) {
  const res = (await api.json<{ result?: T; error?: string }>(
    "POST",
    `/api/e2e/sandboxes/${sb}/calls`,
    { method, params, wait: true, chat }
  ))!
  expect(res.error).toBeUndefined()
  return res.result!
}

async function rulesFor(api: Api, env: string, host: string) {
  const all = (await api.json<Rule[]>("GET", `/api/environments/${env}/rules`))!
  return all.filter((r) => r.host === host)
}

/** A teammate with a computer whose fake guest is up, and a chat on it with one turn done. */
async function teammateWithChat(
  page: Page,
  api: Api,
  env: string,
  name = `Atlas ${sandboxName("")}`
) {
  const teammate = await addTeammate(api, env, name)
  const computer = sandboxName("web")
  const sb = await api.createSandbox(computer, teammate)
  await api.guestReady(sb)
  await api.json("PUT", `/api/e2e/sandboxes/${sb}/quiet`, { on: true })
  const chat = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/sandboxes/${sb}/chats`
  ))!
  await page.goto(`/e/${env}/chats/${chat.id}`)
  const main = page.getByRole("main")
  await main
    .getByRole("textbox", { name: "Message" })
    .fill("Why is the build slow?")
  await main.getByRole("button", { name: "Send" }).click()
  await expect(main).toContainText("Nothing new since the last run.")
  return { name, teammate, sb, computer, chat: chat.id }
}

test("a suggested rule waits on the home and the Network page without blocking the agent, and Apply adds it", async ({
  page,
  api,
  env,
}) => {
  const { name, teammate, sb, computer, chat } = await teammateWithChat(
    page,
    api,
    env
  )
  const host = `cache-${sandboxName("")}.example.com`
  // The call returns at once: the agent doesn't wait on a suggestion.
  const made = await call<Suggested>(
    api,
    sb,
    "suggest_rule_add",
    {
      host,
      ports: "443",
      note: "Build cache",
      reason: "The build fetches its cache from this host on every run.",
    },
    chat
  )
  expect(made.status).toBe("suggested")

  // The teammate's home: in Proposed, not in Needs you, with no notification.
  await page.goto(`/e/${env}/teammates/${teammate}`)
  const group = page.getByRole("region", { name: "Proposed" })
  await expect(group).toContainText("Proposed · 1")
  await expect(group).toContainText(`No notification; ${name} doesn't wait`)
  const row = group.getByTestId("approval-card")
  await expect(row.locator("[data-slot=proposed-chip]")).toBeVisible()
  await expect(row).toContainText(made.suggestion)
  await expect(page.getByRole("region", { name: "Needs you" })).toHaveCount(0)
  // Details shows before and after, and the reason in the agent's words.
  await row.getByRole("button", { name: "Details" }).click()
  await expect(row.getByLabel("Before")).toContainText("No rule")
  await expect(row.getByLabel("After")).toContainText("Build cache")
  await expect(row).toContainText(`${name}'s reason, in its words`)
  await expect(row).toContainText("on every run")
  // The proposals' frame: what it changes in the environment file, and the change as its lines.
  await expect(row.getByTestId("proposal-path")).toContainText("Adds to")
  await expect(row.getByTestId("proposal-path")).toContainText("network.rules")
  await expect(row).toContainText("Proposed against the file as of")
  await expect(row.getByTestId("proposal-patch")).toHaveCount(0)
  await row
    .getByRole("button", { name: "As a change to the environment file" })
    .click()
  const patch = row.getByTestId("proposal-patch")
  await expect(patch.locator("[data-op=key]")).toHaveText([
    "network:",
    "rules:",
  ])
  await expect(patch.locator("[data-op=add]")).toHaveText([
    `+ - host: ${host}`,
    "+ ports: [443]",
    `+ computer: ${computer}`,
    "+ note: Build cache",
  ])

  // The Network page: a banner over the rules, which opens the card.
  await page.goto(`/e/${env}/network`)
  const banner = page.getByTestId("suggestion-banner")
  await expect(banner).toContainText(/\d+ proposed changes?/)
  // On a phone the page doesn't pan sideways, closed or open: the banner's long line of who
  // proposed is cut, not the page's width.
  await page.setViewportSize({ width: 390, height: 844 })
  const pans = () =>
    page
      .locator("main [data-slot=scroll-area-viewport]")
      .first()
      .evaluate((e) => e.scrollWidth - e.clientWidth)
  expect(await pans()).toBe(0)
  await banner.getByRole("button", { name: /proposed change/ }).click()
  const card = banner
    .getByTestId("suggestion-card")
    .filter({ hasText: made.suggestion })
  await expect(card).toBeVisible()
  expect(await pans()).toBe(0)
  await expect(page.getByRole("button", { name: "Add rule" })).toBeInViewport()
  await page.setViewportSize({ width: 1280, height: 800 })
  await card.getByRole("button", { name: "Apply" }).click()
  await expect(page.getByText(`Applied: ${made.suggestion}`)).toBeVisible()
  await expect(card).toHaveCount(0)

  // The rule is the settings page's own: for the computer, with its note.
  const rules = await rulesFor(api, env, host)
  expect(rules).toHaveLength(1)
  expect(rules[0]).toMatchObject({
    sandboxId: sb,
    ports: [443],
    action: "allow",
    note: "Build cache",
  })
  const a = (await api.json<Approval>(
    "GET",
    `/api/environments/${env}/approvals/${made.approval}`
  ))!
  expect(a.status).toBe("approved")
  expect(a.suggestion?.ruleId).toBe(rules[0].id)
})

test("a suggested rule whose rules changed since is refused", async ({
  page,
  api,
  env,
}) => {
  // A long name, so that asking it again makes a long button.
  const { name, teammate, sb, chat } = await teammateWithChat(
    page,
    api,
    env,
    `Maximiliane-Theodora Wolkenstein ${sandboxName("").slice(-4)}`
  )
  const host = `stale-${sandboxName("")}.example.com`
  const made = await call<Suggested>(
    api,
    sb,
    "suggest_rule_add",
    { host, reason: "The tests download fixtures from it." },
    chat
  )
  // The user adds a rule for the host meanwhile, on the settings page.
  await api.json("POST", `/api/environments/${env}/rules`, {
    host,
    action: "deny",
  })

  await page.goto(`/e/${env}/teammates/${teammate}`)
  const row = page
    .getByRole("region", { name: "Proposed" })
    .getByTestId("approval-card")
    .filter({ hasText: made.suggestion })
  await expect(row.getByRole("button", { name: "Apply" })).toBeDisabled()
  // On a phone the section's note cuts the long name with an ellipsis, inside the page.
  await page.setViewportSize({ width: 390, height: 844 })
  const note = page.getByTestId("group-note").locator("span")
  await expect(note).toContainText("No notification;")
  expect(
    await note.evaluate((e) => [
      getComputedStyle(e).textOverflow,
      e.scrollWidth > e.clientWidth,
    ])
  ).toEqual(["ellipsis", true])
  const noteBox = (await note.boundingBox())!
  expect(noteBox.x + noteBox.width).toBeLessThanOrEqual(390)
  await page.setViewportSize({ width: 1280, height: 800 })
  await row.getByRole("button", { name: "Details" }).click()
  await expect(row.getByTestId("proposal-stale")).toContainText(
    `Can't apply it as it is. The rules for ${host} changed since this was suggested.`
  )
  // Apply and Edit first give way to See both and asking for it again.
  await expect(row.getByRole("button", { name: "Apply" })).toHaveCount(0)
  await expect(row.getByRole("button", { name: "Edit first" })).toHaveCount(0)
  // The answers keep together on one line, the long name's button among them.
  const answers = row.getByTestId("proposal-answers")
  const tops = await Promise.all(
    ["Decline…", "See both", `Ask ${name} again`].map(
      async (b) =>
        (await answers.getByRole("button", { name: b }).boundingBox())!.y
    )
  )
  expect(new Set(tops).size).toBe(1)
  await row.getByRole("button", { name: "See both" }).click()
  const patch = row.getByTestId("proposal-patch")
  await expect(patch).toContainText("action: deny")
  await expect(patch.locator("[data-op=add]").first()).toHaveText(
    `+ - host: ${host}`
  )
  // Studio refuses it too.
  const res = await api.request.post(
    `/api/environments/${env}/approvals/${made.approval}/decide`,
    { data: { action: "allow", scope: "environment" } }
  )
  expect(res.status()).toBe(409)
  expect(await rulesFor(api, env, host)).toHaveLength(1)

  // Ask again declines it with a note of what changed, which the agent reads in its chat.
  await row.getByRole("button", { name: `Ask ${name} again` }).click()
  await expect(
    page.getByText(`Asked ${name} to propose it again`)
  ).toBeVisible()
  await expect(row).toHaveCount(0)
  const status = await call<{
    status: string
    result?: { status: string; note?: string }
  }>(api, sb, "approval_status", { approval: made.approval })
  expect(status.status).toBe("denied")
  expect(status.result?.note).toContain(
    `The rules for ${host} changed since this was suggested.`
  )
  expect(status.result?.note).toContain("propose the change again")
  await page.goto(`/e/${env}/chats/${chat}`)
  await expect(page.getByRole("main")).toContainText("propose the change again")
})

test("a suggestion a rule already covers says so, and the agent takes its own back", async ({
  page,
  api,
  env,
}) => {
  const { name, teammate, sb, chat } = await teammateWithChat(page, api, env)
  const zone = `covered-${sandboxName("")}.example.com`
  const host = `api.${zone}`
  const made = await call<Suggested>(
    api,
    sb,
    "suggest_rule_add",
    { host, ports: "443", reason: "The client calls it." },
    chat
  )
  // The user allows the whole zone meanwhile: the suggestion would add nothing.
  await api.json("POST", `/api/environments/${env}/rules`, {
    host: `*.${zone}`,
    action: "allow",
  })
  await page.goto(`/e/${env}/teammates/${teammate}`)
  const row = page
    .getByRole("region", { name: "Proposed" })
    .getByTestId("approval-card")
    .filter({ hasText: made.suggestion })
  await row.getByRole("button", { name: "Details" }).click()
  await expect(row.getByTestId("suggestion-covered")).toContainText(
    `Already covered: the rule for *.${zone}`
  )
  // Before is the rule that covers it, not "no rule, each connection asks you".
  const before = row.getByLabel("Before")
  await expect(before).toContainText(`*.${zone}`)
  await expect(before).not.toContainText("No rule")

  // Asking for another host of the zone is refused at once, with the rule that allows it.
  const again = (await api.json<{ error?: string }>(
    "POST",
    `/api/e2e/sandboxes/${sb}/calls`,
    {
      method: "suggest_rule_add",
      params: { host: `cdn.${zone}`, reason: "Assets." },
      wait: true,
      chat,
    }
  ))!
  expect(again.error).toContain(`nothing to suggest: the rule for *.${zone}`)

  // The agent withdraws what it no longer needs: the card goes, and Activity says who.
  const taken = await call<{ status: string }>(
    api,
    sb,
    "suggest_withdraw",
    { approval: made.approval },
    chat
  )
  expect(taken.status).toBe("withdrawn")
  await expect(row).toHaveCount(0)
  await page.goto(`/e/${env}/activity`)
  await expect(page.getByRole("main")).toContainText(`Withdrawn by ${name}`)
})

test("Edit first changes a suggested rule before it is applied", async ({
  page,
  api,
  env,
}) => {
  const { name, teammate, sb, chat } = await teammateWithChat(page, api, env)
  const host = `edit-${sandboxName("")}.example.com`
  const made = await call<Suggested>(
    api,
    sb,
    "suggest_rule_add",
    { host, ports: "443", reason: "The job reads the release notes." },
    chat
  )
  await page.goto(`/e/${env}/teammates/${teammate}`)
  const row = page
    .getByRole("region", { name: "Proposed" })
    .getByTestId("approval-card")
    .filter({ hasText: made.suggestion })
  await row.getByRole("button", { name: "Details" }).click()
  await row.getByRole("button", { name: "Edit first" }).click()
  const form = row.getByTestId("suggestion-edit")
  // Ports that don't read can't be applied.
  await form.getByRole("textbox", { name: "Ports" }).fill("443, https")
  await expect(form.getByRole("alert")).toContainText("numbers from 1 to 65535")
  await expect(row.getByRole("button", { name: /^Apply/ })).toBeDisabled()
  await form.getByRole("radio", { name: `${name}'s computers` }).check()
  await form.getByRole("textbox", { name: "Method" }).fill("get")
  await form.getByRole("textbox", { name: "Path" }).fill("/releases/*")
  await form.getByRole("textbox", { name: "Note" }).fill("Read only")
  // While the ports don't read, After keeps the proposed ones and shows the other edits.
  await expect(row.getByLabel("After")).toContainText("/releases/*")
  await expect(row.getByLabel("After")).toContainText(`${name}'s computers`)
  await form.getByRole("textbox", { name: "Ports" }).fill("443, 8443")
  // After follows the edit.
  await expect(row.getByLabel("After")).toContainText("443, 8443")
  await expect(row.getByLabel("After")).toContainText(`${name}'s computers`)
  await row.getByRole("button", { name: "Apply with my edits" }).click()
  await expect(row).toHaveCount(0)

  const rules = await rulesFor(api, env, host)
  expect(rules).toHaveLength(1)
  expect(rules[0]).toMatchObject({
    teammateId: teammate,
    ports: [443, 8443],
    action: "allow",
    method: "GET",
    pathPrefix: "/releases/*",
    note: "Read only",
  })
  expect(rules[0].sandboxId ?? "").toBe("")
  // The agent hears that the rule isn't the one it suggested.
  const status = await call<{
    result?: { status: string; edited?: boolean; message?: string }
  }>(api, sb, "approval_status", { approval: made.approval })
  expect(status.result).toMatchObject({ status: "applied", edited: true })
  expect(status.result?.message).toContain("edited your suggestion")

  // Activity keeps it as a proposal, with what it changed.
  await page.goto(`/e/${env}/activity`)
  const record = page.getByRole("row").filter({ hasText: host })
  await expect(record.locator("[data-slot=proposed-chip]")).toBeVisible()
  await expect(record).toContainText("Adds to network.rules")
})

test("Decline with a note reaches the agent in its chat", async ({
  page,
  api,
  env,
}) => {
  const { teammate, sb, chat } = await teammateWithChat(page, api, env)
  const host = `decline-${sandboxName("")}.example.com`
  const made = await call<Suggested>(
    api,
    sb,
    "suggest_rule_add",
    { host, ports: "443", reason: "The build waits on it." },
    chat
  )

  await page.goto(`/e/${env}/teammates/${teammate}`)
  const row = page
    .getByRole("region", { name: "Proposed" })
    .getByTestId("approval-card")
    .filter({ hasText: made.suggestion })
  await row.getByRole("button", { name: "Decline…" }).click()
  const note = "Use the cache mirror instead; it's already allowed."
  await page.getByRole("textbox", { name: /^Note for / }).fill(note)
  await expect(page.getByText("reads this in")).toBeVisible()
  await page.getByRole("button", { name: "Decline", exact: true }).click()
  await expect(row).toHaveCount(0)

  // The agent hears it as the user's message, and `studio wait` would say so too.
  const status = await call<{
    status: string
    result?: { status: string; note?: string }
  }>(api, sb, "approval_status", { approval: made.approval })
  expect(status).toMatchObject({
    status: "denied",
    result: { status: "declined", note },
  })
  await page.goto(`/e/${env}/chats/${chat}`)
  const main = page.getByRole("main")
  await expect(main).toContainText(note)
  await expect(main).toContainText(
    `You declined the suggestion: ${made.suggestion}`
  )
  expect(await rulesFor(api, env, host)).toHaveLength(0)
})

test("a suggested tool policy shows on its MCP server's page, and Apply sets it", async ({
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
  const tools = async () =>
    (await api.json<{ name: string; policy: string }[]>(
      "GET",
      `/api/environments/${env}/mcp/${server.id}/tools`
    ))!
  await expect
    .poll(async () => (await tools()).find((t) => t.name === "create_issue"))
    .toMatchObject({ policy: "review" })
  const name = `Atlas ${sandboxName("")}`
  const teammate = await addTeammate(api, env, name)
  const sb = await api.createSandbox(sandboxName("web"), teammate)
  await api.guestReady(sb)

  const made = await call<Suggested>(api, sb, "suggest_tool_policy", {
    server: slug,
    tool: "create_issue",
    policy: "allow",
    reason: "Each issue I file waits for you, and you allow every one.",
  })
  expect(made.suggestion).toBe("Allow calls of create_issue on Issue tracker")
  // Treat as read stays the user's: no suggestion sets it.
  const res = (await api.json<{ error?: string }>(
    "POST",
    `/api/e2e/sandboxes/${sb}/calls`,
    {
      method: "suggest_tool_policy",
      params: {
        server: slug,
        tool: "create_issue",
        policy: "allow",
        treatAsRead: true,
        reason: "x",
      },
      wait: true,
    }
  ))!
  expect(res.error).toContain("unknown field")

  await page.goto(`/e/${env}/settings/mcp/${server.id}`)
  const banner = page.getByTestId("suggestion-banner")
  await expect(banner).toContainText("1 proposed change")
  await expect(banner).toContainText(`from ${name}`)
  await banner.getByRole("button", { name: /proposed change/ }).click()
  const card = banner.getByTestId("suggestion-card")
  await expect(card.getByLabel("Before")).toContainText("each call waits")
  await expect(card.getByLabel("After")).toContainText("without asking")
  await card.getByRole("button", { name: "Apply" }).click()
  await expect(banner).toHaveCount(0)
  await expect
    .poll(async () => (await tools()).find((t) => t.name === "create_issue"))
    .toMatchObject({ policy: "allow" })
})
