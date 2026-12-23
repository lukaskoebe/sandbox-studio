import {
  addTeammate,
  composingEnter,
  expect,
  sandboxName,
  test,
} from "./fixtures"

// Lead writes the day with the e2e Studio's fake model (internal/e2e/lead.go): a fold note
// "Working on <thread>: <prompt>" per teammate, and a day whose heading is "a steady day".
test("Lead writes today's day from Home, the day page links its work, and the settings rename it", async ({
  page,
  api,
  env,
}) => {
  test.setTimeout(120_000)
  await api.dismissApprovals()
  const name = `Ada ${Math.random().toString(36).slice(2, 6)}`
  const teammate = await addTeammate(api, env, name)
  const id = await api.createSandbox(sandboxName("lead"), teammate)
  await api.guestReady(id)
  const chat = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/sandboxes/${id}/chats`
  ))!
  await api.json("POST", `/api/environments/${env}/chats/${chat.id}/prompt`, {
    text: "Please run the tests",
  })

  // Home's card shows the day so far, then Summarize now writes it.
  await page.goto(`/e/${env}`)
  const card = page.getByRole("region", { name: "Today so far" })
  await expect(card).toBeVisible()
  await expect(card).toContainText(/of turns/)
  await card.getByRole("button", { name: "Summarize now" }).click()
  await expect(card.getByRole("heading", { name: "Today" })).toBeVisible({
    timeout: 30_000,
  })
  await expect(card).toContainText(/written \d?\d:\d\d/)
  // The summary names every teammate that worked, those of other tests too, and is cut when long.
  await expect(card).toContainText(/ worked today\.|…/)
  await card.getByRole("link", { name: "Open the day" }).click()

  // The day: its heading, each teammate's lines with links to the threads, and the costs.
  await expect(page).toHaveURL(new RegExp(`/e/${env}/lead$`))
  const crumbs = page.getByRole("navigation", { name: "Where you are" })
  await expect(crumbs.getByRole("listitem")).toHaveText(["Lead", "Today"])
  await expect(
    page.getByRole("heading", { level: 1, name: /· a steady day$/ })
  ).toBeVisible()
  const block = page.getByRole("region", { name, exact: true })
  await expect(block).toContainText("done")
  await expect(
    block.getByRole("link", { name: /Please run the tests/ }).first()
  ).toBeVisible()
  await expect(page.getByRole("region", { name: "Costs" })).toContainText(
    "Lead"
  )
  await expect(
    page.getByText(/written \d?\d:\d\d( [AP]M)? on request · e2e-writer/)
  ).toBeVisible()

  // Copy as Markdown puts the day on the clipboard.
  await page.context().grantPermissions(["clipboard-read", "clipboard-write"])
  await page.getByRole("button", { name: "Copy as Markdown" }).click()
  await expect(page.getByText("The day is copied as Markdown")).toBeVisible()
  const markdown = await page.evaluate(() => navigator.clipboard.readText())
  expect(markdown).toMatch(/^# \w+day \d+ \w+ \d{4} · a steady day/)
  expect(markdown).toContain(`## ${name}`)

  // Ask Lead: the answer comes back under the question, linking the thread it speaks of.
  const ask = page.getByRole("form", { name: "Ask Lead" })
  const question = `What did ${name} get done?`
  const box = ask.getByLabel("Your question for Lead")
  await expect(box).toHaveAttribute("placeholder", "Ask Lead about today…")
  await box.fill(question)
  // The Enter that ends an input method's composition, as Safari sends it, asks nothing.
  expect(await composingEnter(box)).toBe(true)
  await box.press("Enter")
  const qa = page.getByRole("article", { name: question })
  await expect(qa).toContainText(`You asked: ${question}`, { timeout: 30_000 })
  await expect(qa.getByRole("link").first()).toBeVisible()
  await expect(qa).toContainText(/\d?\d:\d\d( [AP]M)? · e2e-writer/)
  await expect(box).toHaveValue("")

  // The sidebar has Lead at the top of Teammates.
  const sidebar = page.locator("[data-sidebar=sidebar]")
  // A thread another test left, such as "Lead's errand", isn't Lead's row.
  await expect(sidebar.getByRole("link", { name: /^Lead(?!'s)/ })).toBeVisible()

  // The settings, from Lead's menu in the crumbs as a teammate's are: a heading turned off
  // leaves the date alone; a new name reaches the sidebar.
  await crumbs.getByRole("button", { name: "Lead's pages: Lead" }).click()
  await page.getByRole("menuitem", { name: "Settings" }).click()
  await expect(page).toHaveURL(new RegExp(`/e/${env}/lead/settings$`))
  await expect(crumbs.getByRole("listitem")).toHaveText(["Lead", "Settings"])
  await expect(
    page.getByRole("group", { name: "The model it calls" })
  ).toContainText("Studio's own model, on the Anthropic provider")
  const heading = page.getByRole("switch", { name: "A heading for the day" })
  await heading.click()
  await expect(heading).not.toBeChecked()
  const rename = page.getByRole("group", { name: "Name" })
  await rename.getByLabel("Lead's name").fill("Guide")
  await rename.getByRole("button", { name: "Rename" }).click()
  await expect(sidebar.getByRole("link", { name: /^Guide/ })).toBeVisible()
  await page.getByRole("link", { name: "Back to Guide" }).click()
  await expect(page.getByRole("heading", { level: 1 })).not.toContainText(
    "a steady day"
  )

  // Put things back for the tests after this one.
  const settings = (await api.json<Record<string, unknown>>(
    "GET",
    `/api/environments/${env}/lead`
  ))!.settings as Record<string, unknown>
  await api.json("PUT", `/api/environments/${env}/lead/settings`, {
    ...settings,
    updatedAt: undefined,
    name: "Lead",
    heading: true,
  })
  await api.dismissApprovals()
})

test("an emptied daily limit keeps the one Lead had, rather than stopping it at $0", async ({
  page,
  api,
  env,
}) => {
  const limit = async () =>
    (await api.json<{ settings: { dailyLimit: number } }>(
      "GET",
      `/api/environments/${env}/lead`
    ))!.settings.dailyLimit
  const before = await limit()
  // Lead calls the provider's utility model, which has a price.
  await addTeammate(api, env, `Limit ${Math.random().toString(36).slice(2, 6)}`)
  await page.goto(`/e/${env}/lead/settings`)
  const field = page.getByLabel("Daily limit in dollars")
  await expect(field).toHaveValue(String(before / 1e6))
  await expect(field).toBeEnabled()
  await field.fill("")
  await field.press("Enter")
  await expect(
    page.getByText("The daily limit is an amount from $0 to $100")
  ).toBeVisible()
  await expect(field).toHaveValue(String(before / 1e6))
  await page.reload()
  await expect(field).toHaveValue(String(before / 1e6))
  expect(await limit()).toBe(before)
})

test("two settings changed one after the other both stay, before the page reloads them", async ({
  page,
  api,
  env,
}) => {
  type Settings = Record<string, unknown> & {
    heading: boolean
    skipQuiet: boolean
  }
  const settings = async () =>
    (await api.json<{ settings: Settings }>(
      "GET",
      `/api/environments/${env}/lead`
    ))!.settings
  const before = await settings()
  await page.goto(`/e/${env}/lead/settings`)
  const heading = page.getByRole("switch", { name: "A heading for the day" })
  const quiet = page.getByRole("switch", { name: "Skip days without turns" })
  await expect(heading).toBeEnabled()
  // The page's reload of the settings takes its time.
  await page.route(`**/api/environments/${env}/lead`, async (route) => {
    await new Promise((r) => setTimeout(r, 2000))
    await route.fallback()
  })
  await heading.click()
  // The click waits for the first change to be saved.
  await quiet.click()
  await expect
    .poll(async () => {
      const s = await settings()
      return [s.heading, s.skipQuiet]
    })
    .toEqual([!before.heading, !before.skipQuiet])

  await api.json("PUT", `/api/environments/${env}/lead/settings`, {
    ...before,
    updatedAt: undefined,
  })
})

test("Summarize now writes today, so a past day doesn't offer it", async ({
  page,
  api,
  env,
}) => {
  const name = `Past ${Math.random().toString(36).slice(2, 6)}`
  const teammate = await addTeammate(api, env, name)
  const id = await api.createSandbox(sandboxName("past"), teammate)
  await api.guestReady(id)
  const chat = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/sandboxes/${id}/chats`
  ))!
  await api.json("POST", `/api/environments/${env}/chats/${chat.id}/prompt`, {
    text: "Please run the tests",
  })
  const today = (await api.json<{ today: { day: string } }>(
    "GET",
    `/api/environments/${env}/lead`
  ))!.today.day
  const date = new Date(`${today}T12:00:00Z`)
  date.setUTCDate(date.getUTCDate() - 1)
  const yesterday = date.toISOString().slice(0, 10)
  // Yesterday held work too: today's, as the e2e Studio has no past.
  await expect
    .poll(
      async () =>
        (
          await api.json<{ facts: { teammates: unknown[] | null } }>(
            "GET",
            `/api/environments/${env}/lead/days/${today}`
          )
        )?.facts.teammates?.length ?? 0
    )
    .toBeGreaterThan(0)
  const day = (await api.json<Record<string, unknown>>(
    "GET",
    `/api/environments/${env}/lead/days/${today}`
  ))!
  await page.route(
    `**/api/environments/${env}/lead/days/${yesterday}`,
    (route) => route.fulfill({ json: { ...day, day: yesterday } })
  )

  await page.goto(`/e/${env}/lead/${yesterday}`)
  await expect(
    page.getByRole("button", { name: "Copy as Markdown" })
  ).toBeVisible()
  await expect(page.getByRole("button", { name: "Summarize now" })).toHaveCount(
    0
  )
  await page.goto(`/e/${env}/lead`)
  await expect(
    page.getByRole("button", { name: "Summarize now" })
  ).toBeVisible()
})
