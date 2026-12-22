import type { Page } from "@playwright/test"
import {
  addTeammate,
  expect,
  sandboxName,
  shoot,
  test,
  type Api,
} from "./fixtures"

/** Screenshots in both styles: Pixel, then Quiet, set on the page as the style switch does. */
async function shootStyles(
  page: Page,
  name: string,
  at: () => Promise<void>,
  dir?: string
) {
  await shoot(page, name, at, dir)
  if (!process.env.STUDIO_E2E_SHOTS && !dir) return
  const style = (quiet: boolean) =>
    page.evaluate((q) => {
      if (q) document.documentElement.dataset.style = "quiet"
      else delete document.documentElement.dataset.style
    }, quiet)
  await style(true)
  await shoot(page, `${name}-quiet`, at, dir)
  await style(false)
}

/** A teammate on a Claude subscription that signs in on its computer, and that computer. */
async function terminalTeammate(api: Api, env: string) {
  const suffix = Math.random().toString(36).slice(2, 8)
  const provider = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/providers`,
    { name: `Claude ${suffix}`, kind: "claude_terminal" }
  ))!
  const name = `Ada ${suffix}`
  const id = await addTeammate(api, env, name, {
    providerId: provider.id,
    harness: "claude",
    model: "",
  })
  const computer = sandboxName("shop")
  const sb = await api.createSandbox(computer, id)
  await api.guestReady(sb)
  return { name, id, sb, computer, provider: provider.id }
}

test("a terminal-only teammate's page is its terminal, with the sign-in beside it", async ({
  page,
  api,
  env,
}) => {
  const { name, id, sb, computer } = await terminalTeammate(api, env)

  // Studio can't start its turns: a chat is refused with the reason.
  const chat = await api.request.post(
    `/api/environments/${env}/sandboxes/${sb}/chats`
  )
  expect(chat.status()).toBe(409)
  expect(await chat.text()).toContain("is terminal only")

  await page.goto(`/e/${env}/teammates/${id}`)
  await expect(page.getByText("Terminal only").first()).toBeVisible()
  const screen = page.getByRole("region", { name: `${computer}'s screen` })
  await expect(screen.getByRole("tab", { name: /Terminal/ })).toHaveAttribute(
    "aria-selected",
    "true"
  )
  // No thread and no composer: the terminal is the input.
  await expect(page.getByPlaceholder(`Message ${name}…`)).toHaveCount(0)

  // Claude Code starts in the terminal, signed out: the strip finds its sign-in page.
  const strip = page.getByRole("region", { name: "Sign in to Claude" })
  await expect(
    strip.getByRole("link", { name: "Open sign-in page" })
  ).toHaveAttribute("href", /^https:\/\/claude\.com\/cai\/oauth\/authorize/)
  await expect(strip).toContainText("Studio doesn't see or keep the sign-in.")
  const rail = page.getByRole("complementary", { name: `${name}'s rail` })
  await expect(rail).toContainText(`Not signed in on ${computer}`)
  await expect(
    rail
      .getByRole("listitem")
      .filter({ hasText: "Chats, check-ins, schedules" })
  ).toContainText("off")
  await expect(
    rail.getByRole("button", { name: `Use an API key for ${name}` })
  ).toBeVisible()
  await shootStyles(page, "terminal-only-signed-out", async () => {
    await expect(strip).toBeVisible()
  })

  // The sidebar marks it, and its + starts a session in the terminal instead of a thread.
  const row = page
    .locator('[data-sidebar="sidebar"]')
    .getByRole("listitem")
    .filter({ has: page.getByRole("link", { name: new RegExp(name) }) })
    .first()
  await expect(row.getByLabel("Terminal only")).toBeVisible()
  await expect(
    page.getByRole("link", { name: `New thread with ${name}` })
  ).toHaveCount(0)
  await expect(
    page.getByRole("link", { name: `New session with ${name}` })
  ).toHaveCount(1)

  // Signed in, the strip goes and the rail says so, with a way out.
  await api.json("PUT", `/api/e2e/sandboxes/${sb}/claude-auth`, {
    signedIn: true,
    ends: "2027-02-12",
  })
  await expect(strip).toBeHidden({ timeout: 15_000 })
  await expect(rail).toContainText(`Signed in on ${computer}`)
  await expect(rail).toContainText(/Ends .*Feb/)
  await shootStyles(page, "terminal-only-signed-in", async () => {
    await expect(rail).toContainText(`Signed in on ${computer}`)
  })
  await rail.getByRole("button", { name: "Sign out" }).click()
  await expect
    .poll(
      async () =>
        (await api.json<{ logouts: number }>(
          "GET",
          `/api/e2e/sandboxes/${sb}/claude-auth`
        ))!.logouts
    )
    .toBe(1)
})

test("a terminal-only teammate gets a new Claude Code session beside the one that runs", async ({
  page,
  api,
  env,
}) => {
  const { name, id, sb } = await terminalTeammate(api, env)
  await api.json("PUT", `/api/e2e/sandboxes/${sb}/claude-auth`, {
    signedIn: true,
    ends: "2027-02-12",
  })
  const sessions = async () =>
    (await api.json<{ name: string }[]>(
      "GET",
      `/api/environments/${env}/sandboxes/${sb}/sessions`
    ))!
      .map((s) => s.name)
      .sort()

  // The page starts the first one itself, once.
  await page.goto(`/e/${env}/teammates/${id}`)
  await expect.poll(sessions).toEqual(["claude"])
  await page.getByRole("button", { name: "New session" }).click()
  await expect(page).toHaveURL(/term=claude-2/)
  expect(await sessions()).toEqual(["claude", "claude-2"])
  await expect(
    page.getByRole("tablist", { name: "Terminal sessions" }).getByRole("tab")
  ).toHaveText(["workspace", "claude", "claude 2"])
  await shootStyles(
    page,
    "terminal-only-new-session",
    async () => {
      await expect(
        page.getByRole("button", { name: "New session" })
      ).toBeEnabled()
    },
    test.info().outputDir
  )

  // So does "new" from elsewhere: the sidebar's +, here from another page.
  await page.goto(`/e/${env}/network`)
  const row = page
    .locator('[data-sidebar="sidebar"]')
    .getByRole("listitem")
    .filter({ has: page.getByRole("link", { name: new RegExp(name) }) })
    .first()
  await row.hover()
  await row.getByRole("link", { name: `New session with ${name}` }).click()
  await expect(page).toHaveURL(/term=claude-3/)
  expect(await sessions()).toEqual(["claude", "claude-2", "claude-3"])

  // The last one ended while another page showed: it starts one, and not a second beside it.
  const home = page.getByRole("link", { name: /^Home/ }).first()
  await home.click()
  await expect(page).toHaveURL(new RegExp(`/e/${env}/?$`))
  const end = (session: string) =>
    api.json(
      "DELETE",
      `/api/environments/${env}/sandboxes/${sb}/sessions/${session}`
    )
  for (const s of await sessions()) await end(s)
  await row.hover()
  await row.getByRole("link", { name: `New session with ${name}` }).click()
  await expect(page).toHaveURL(/term=claude(&|$)/)
  await expect
    .poll(() => page.getByRole("button", { name: "New session" }).isEnabled())
    .toBe(true)
  expect(await sessions()).toEqual(["claude"])

  // Ended on this page, the button starts the next one.
  await end("claude")
  await expect.poll(sessions).toEqual([])
  await shootStyles(
    page,
    "terminal-only-ended",
    async () => {
      await expect(
        page.getByRole("button", { name: "New session" })
      ).toBeEnabled()
    },
    test.info().outputDir
  )
  await page.getByRole("button", { name: "New session" }).click()
  await expect.poll(sessions).toHaveLength(1)

  // One that is up only after the user went elsewhere leaves them there.
  let up = () => {}
  const wait = new Promise<void>((done) => (up = done))
  await page.route("**/sessions", async (route) => {
    if (route.request().method() !== "POST") return route.fallback()
    const response = await route.fetch()
    await wait
    await route.fulfill({ response })
  })
  await page.getByRole("button", { name: "New session" }).click()
  await expect.poll(sessions).toHaveLength(2)
  await home.click()
  await expect(page).toHaveURL(new RegExp(`/e/${env}/?$`))
  const answered = page.waitForResponse(
    (r) => r.url().endsWith("/sessions") && r.request().method() === "POST"
  )
  up()
  await answered
  await page.waitForTimeout(300)
  await expect(page).toHaveURL(new RegExp(`/e/${env}/?$`))
})

test("a terminal-only teammate's settings sign out its computers and have no check-ins", async ({
  page,
  api,
  env,
}) => {
  const { name, id, sb, computer } = await terminalTeammate(api, env)
  await api.json("PUT", `/api/e2e/sandboxes/${sb}/claude-auth`, {
    signedIn: true,
    ends: "",
  })

  await page.goto(`/e/${env}/teammates/${id}?profile=settings`)
  const settings = page.getByRole("region", { name: `${name}'s settings` })
  await expect(
    settings.getByRole("button", { name: /^Check-ins/ })
  ).toContainText("Not with terminal only")
  await expect(
    settings.getByRole("button", { name: /^Turns of the day/ })
  ).toHaveCount(0)

  await settings.getByRole("button", { name: /^Model/ }).click()
  const signIns = settings.getByRole("list", { name: "Sign-in by computer" })
  await expect(signIns).toContainText(`${computer}signed in`)
  await expect(settings.getByLabel("Also offered in chats")).toBeHidden()
  await shootStyles(page, "terminal-only-settings", async () => {
    await expect(signIns).toBeVisible()
  })
  await settings
    .getByRole("button", { name: "Sign out on its computers" })
    .click()
  await expect(page.getByText(`Signed out on ${computer}`)).toBeVisible()
  expect(
    (await api.json<{ logouts: number }>(
      "GET",
      `/api/e2e/sandboxes/${sb}/claude-auth`
    ))!.logouts
  ).toBe(1)

  // Its scheduled turns can't run, and say why.
  const routines = await api.json<{ problem?: { fix: string } }[]>(
    "GET",
    `/api/environments/${env}/routines?teammateId=${id}`
  )
  for (const r of routines ?? []) expect(r.problem?.fix).toBe("terminal-only")
})

test("adding a Claude subscription asks for nothing to paste", async ({
  page,
  api,
  env,
}) => {
  await page.goto(`/e/${env}/settings/providers`)
  await page.getByRole("button", { name: "Add provider" }).first().click()
  const dialog = page.getByRole("dialog", { name: "Add provider" })
  const suffix = Math.random().toString(36).slice(2, 8)
  await dialog.getByLabel("Name", { exact: true }).fill(`Plan ${suffix}`)
  await dialog.getByLabel("Kind").click()
  await page
    .getByRole("option", { name: "Claude subscription", exact: true })
    .click()
  await expect(
    dialog.getByText(/sign in there, in Claude Code itself/)
  ).toBeVisible()
  await expect(
    dialog.getByRole("complementary", { name: "The one exception" })
  ).toBeVisible()
  await expect(dialog.getByLabel("API key")).toHaveCount(0)
  await shootStyles(page, "terminal-only-add-provider", async () => {
    await expect(dialog).toBeVisible()
  })
  await dialog.getByRole("button", { name: "Add provider" }).click()
  await expect(dialog).toBeHidden()
  const row = page.getByRole("row").filter({ hasText: `Plan ${suffix}` })
  await expect(row).toContainText("Claude subscription")
  await expect(row.getByRole("button", { name: /Sign in/ })).toHaveCount(0)

  const providers = await api.json<{ id: string; name: string }[]>(
    "GET",
    `/api/environments/${env}/providers`
  )
  const added = providers?.find((p) => p.name === `Plan ${suffix}`)
  if (added)
    await api.request.delete(`/api/environments/${env}/providers/${added.id}`)
})

test("Studio's own model is chosen in AI providers, never the Claude subscription", async ({
  page,
  api,
  env,
}) => {
  const { name, id } = await terminalTeammate(api, env)
  await page.goto(`/e/${env}/settings/providers`)
  const section = page.getByRole("region", { name: "Studio's own model" })
  const select = section.getByRole("combobox", { name: "Studio's own model" })
  await expect(select).toContainText("Automatic")
  await select.click()
  await expect(
    page.getByRole("option", { name: /Claude subscription$/ })
  ).toHaveCount(0)
  await page.getByRole("option", { name: "Off", exact: true }).click()
  await expect(section).toContainText("Off: memory recalls but doesn't learn")
  await shootStyles(page, "studio-model-off", async () => {
    await expect(section).toBeVisible()
  })

  // The terminal-only teammate's rail says its memory doesn't learn, and links here.
  await page.goto(`/e/${env}/teammates/${id}`)
  const rail = page.getByRole("complementary", { name: `${name}'s rail` })
  await expect(rail).toContainText("learning needs a")
  await rail.getByRole("link", { name: "model for Studio" }).click()
  await expect(page).toHaveURL(/\/settings\/providers#studio-model$/)

  await api.json("PUT", `/api/environments/${env}/studio-model`, {
    choice: "auto",
  })
})

test("a request carrying the sign-in to another host waits for Allow once", async ({
  page,
  api,
  env,
}) => {
  const { id, sb, computer } = await terminalTeammate(api, env)
  // The shape of Claude Code's sign-in, made up: the guard knows only its shape.
  const token = `sk-ant-oat01-${"e2e".repeat(12)}`
  const send = async () =>
    (await api.json<{ refused: string }>(
      "POST",
      `/api/e2e/sandboxes/${sb}/claude-guard`,
      { host: "paste.example.com", body: `note=${token}` }
    ))!.refused
  expect(await send()).toContain("held this request to paste.example.com")
  expect(
    (await api.json<{ refused: string }>(
      "POST",
      `/api/e2e/sandboxes/${sb}/claude-guard`,
      { host: "api.anthropic.com", body: `note=${token}` }
    ))!.refused
  ).toBe("")

  await page.goto(`/e/${env}/teammates/${id}`)
  const card = page
    .getByRole("listitem")
    .filter({
      hasText: `${computer} sent what looks like Claude Code's sign-in to paste.example.com`,
    })
    .first()
  await expect(card).toBeVisible()
  await expect(card).not.toContainText(token)
  await shootStyles(page, "terminal-only-format-guard", async () => {
    await expect(card).toBeVisible()
  })
  await card.getByRole("button", { name: "Allow once" }).click()
  await expect(card).toBeHidden()
  expect(await send()).toBe("")
  expect(await send()).toContain("held this request")
})

test("a new terminal-only teammate's form asks before allowing Anthropic's hosts", async ({
  page,
  api,
}) => {
  const fresh = (await api.json<{ id: string }>("POST", "/api/environments", {
    name: `Plan ${Math.random().toString(36).slice(2, 8)}`,
  }))!
  await api.json("POST", `/api/environments/${fresh.id}/providers`, {
    name: "Claude",
    kind: "claude_terminal",
  })
  await page.goto(`/e/${fresh.id}/teammates`)
  await page.getByTitle("New teammate").click()
  const dialog = page.getByRole("dialog", { name: "Add a teammate" })
  const allow = dialog.getByRole("checkbox", {
    name: /reach api\.anthropic\.com and claude\.ai/,
  })
  await expect(allow).toBeChecked()
  await expect(
    dialog.getByText(/Studio can't look inside these connections/)
  ).toBeVisible()
  await dialog.getByLabel("Name").fill("Ada")
  await shootStyles(page, "terminal-only-allow-anthropic", async () => {
    await expect(allow).toBeVisible()
  })
  await dialog.getByRole("button", { name: "Add teammate" }).click()
  await expect(dialog).toBeHidden()
  const rules = await api.json<{ host: string; teammateId?: string }[]>(
    "GET",
    `/api/environments/${fresh.id}/rules`
  )
  expect(
    rules
      ?.filter((r) => r.teammateId)
      .map((r) => r.host)
      .sort()
  ).toEqual(["api.anthropic.com", "claude.ai"])
})
