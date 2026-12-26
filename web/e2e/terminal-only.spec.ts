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

const newSession = async (page: Page) => {
  await page.getByRole("button", { name: "New session", exact: true }).click()
  await page.getByRole("menuitem", { name: "Claude Code" }).click()
}

const beside = (page: Page) =>
  page.getByRole("complementary", { name: "Beside the terminal" })

test("a terminal-only teammate's page is its terminal, with the sign-in beside it on request", async ({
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
  const tabs = page.getByRole("tablist", { name: `${computer}'s screen` })
  await expect(tabs.getByRole("tab", { name: "Terminal" })).toHaveAttribute(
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
  // The panel is closed until it is asked for, and stays as it was left.
  const rail = beside(page)
  await expect(rail).toBeHidden()
  await page.getByRole("button", { name: "Show pictures and sign-in" }).click()
  await expect(rail).toContainText(`Not signed in on ${computer}`)
  await rail
    .getByRole("button", { name: "What works with a Claude subscription" })
    .click()
  await expect(
    rail
      .getByRole("listitem")
      .filter({ hasText: "Chats, check-ins, schedules" })
  ).toContainText("off")
  await expect(
    rail.getByRole("button", { name: `Use an API key for ${name}` })
  ).toBeVisible()
  await shootStyles(
    page,
    "terminal-only-signed-out",
    async () => {
      await expect(strip).toBeVisible()
    },
    test.info().outputDir
  )
  await page.setViewportSize({ width: 1280, height: 900 })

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
  await page.reload()
  await expect(rail).toContainText(`Signed in on ${computer}`)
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
  await newSession(page)
  await expect(page).toHaveURL(/term=claude-2/)
  expect(await sessions()).toEqual(["claude", "claude-2"])
  // In the order they were made, which the shell and the first one share when they are quick.
  const tabs = page
    .getByRole("tablist", { name: "Terminal sessions" })
    .getByRole("tab")
  await expect
    .poll(async () => (await tabs.allTextContents()).sort())
    .toEqual(["claude", "claude 2", "workspace"])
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
  // Its tab is there once the session is.
  await expect(
    page.getByRole("tablist", { name: "Terminal sessions" }).getByRole("tab")
  ).not.toHaveCount(0)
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
  await newSession(page)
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
  await newSession(page)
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

const checkout = "/home/agent/shots/checkout.png"

/** A hook of Claude Code in the terminal claude, as the computer's agent sends it. */
const hook = (api: Api, sb: string, event: string, pictures: unknown[]) =>
  api.json("POST", `/api/e2e/sandboxes/${sb}/calls`, {
    method: "hook",
    params: {
      harness: "claude",
      event,
      sessionId: "s",
      terminal: "claude",
      pictures,
    },
    wait: true,
  })

test("a terminal-only teammate without a computer keeps a phone's bar", async ({
  page,
  api,
  env,
}) => {
  const provider = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/providers`,
    { name: "Claude, no computer", kind: "claude_terminal" }
  ))!
  const id = await addTeammate(api, env, "Bea", {
    providerId: provider.id,
    harness: "claude",
    model: "",
  })
  await page.setViewportSize({ width: 390, height: 844 })
  await page.goto(`/e/${env}/teammates/${id}`)
  await expect(
    page.getByRole("navigation", { name: "Where you are" }).getByText("Bea")
  ).toBeVisible()
  await expect(page.getByRole("navigation", { name: "Main" })).toBeVisible()
})

const work = (api: Api, sb: string, paneTitle: string) =>
  api.setTerminal(sb, "claude", {
    command: "claude",
    foreground: ["claude"],
    path: "/home/agent",
    harness: "claude",
    paneTitle,
  })

test("sessions are named by what Claude Code works on, and their pictures open beside them", async ({
  page,
  api,
  env,
}) => {
  const { name, id, sb } = await terminalTeammate(api, env)
  await api.json("PUT", `/api/e2e/sandboxes/${sb}/claude-auth`, {
    signedIn: true,
    ends: "2027-02-12",
  })
  await page.goto(`/e/${env}/teammates/${id}`)
  const sessions = page.getByRole("tablist", { name: "Terminal sessions" })
  await expect(
    sessions.getByRole("tab", { name: "claude", exact: true })
  ).toBeVisible()

  // Claude Code names its conversation after the first prompt: the tab and the sidebar follow.
  await work(api, sb, "◐ Fix voucher total")
  const tab = sessions.getByRole("tab", { name: /Fix voucher total/ })
  await expect(tab).toBeVisible({ timeout: 15_000 })
  await expect(
    page
      .getByRole("list", { name: `${name}'s threads` })
      .getByText("Fix voucher total")
  ).toBeVisible({ timeout: 15_000 })

  // A look at its name, left as it is, isn't a name the user gave it: it goes on following.
  await tab.dblclick()
  await expect(page.getByLabel("Name of Fix voucher total")).toBeFocused()
  await page.keyboard.press("Enter")
  await work(api, sb, "◐ Check the vouchers")
  await expect(
    sessions.getByRole("tab", { name: /Check the vouchers/ })
  ).toBeVisible({ timeout: 15_000 })
  await work(api, sb, "◐ Fix voucher total")
  await expect(tab).toBeVisible({ timeout: 15_000 })

  // A picture the user pastes, numbered by the prompt it goes into, and one the agent looks at.
  await tab.click()
  const root = page.locator(".xterm").filter({ visible: true })
  await expect(root.locator(".xterm-rows")).toContainText("$")
  await root.locator("textarea").evaluate((el) => {
    const files = new DataTransfer()
    files.items.add(new File(["x"], "image.png", { type: "image/png" }))
    el.dispatchEvent(
      new ClipboardEvent("paste", { clipboardData: files, bubbles: true })
    )
  })
  await expect(root.locator(".xterm-rows")).toContainText(
    "studio-pastes/paste-"
  )
  await page.keyboard.press("Enter")
  await hook(api, sb, "user-prompt", [{ how: "pasted", n: 1 }])
  await hook(api, sb, "tool-end", [{ path: checkout, how: "read" }])

  const toggle = page.getByRole("button", { name: /pictures and sign-in, 2$/ })
  await expect(toggle).toBeVisible()
  await toggle.click()
  const list = beside(page).getByRole("region", {
    name: "Pictures in this session",
  })
  await expect(list.getByRole("listitem")).toHaveCount(2)
  await expect(list.getByRole("listitem").first()).toContainText("checkout.png")
  await expect(list.getByRole("listitem").first()).toContainText(
    "The agent looked at it"
  )
  await expect(list.getByRole("listitem").last()).toContainText("You pasted it")
  await shoot(
    page,
    "terminal-only-pictures",
    async () => {
      await expect(root).toBeVisible()
    },
    test.info().outputDir
  )
  await page.setViewportSize({ width: 1280, height: 900 })
  await toggle.click()
  await expect(beside(page)).toBeHidden()

  // Its name in the terminal is a link: a click shows it beside the terminal.
  const click = async (text: string) => {
    const line = root
      .locator(".xterm-rows > div")
      .filter({ hasText: new RegExp(`^\\s*${text}\\s*$`) })
      .last()
    const box = (await line.boundingBox())!
    await page.mouse.move(box.x + 60, box.y + box.height / 2 + 1)
    await page.mouse.move(box.x + 40, box.y + box.height / 2)
    await page.mouse.click(box.x + 40, box.y + box.height / 2)
  }
  await root.click()
  await page.keyboard.type("echo shots/checkout.png")
  await page.keyboard.press("Enter")
  await click("shots/checkout\\.png")
  const shown = beside(page).getByRole("region", { name: "checkout.png" })
  await expect
    .poll(() =>
      shown
        .getByRole("img", { name: "checkout.png" })
        .evaluate((e: HTMLImageElement) => e.naturalWidth)
    )
    .toBeGreaterThan(0)
  await shoot(
    page,
    "terminal-only-picture",
    async () => {
      await expect(root).toBeVisible()
    },
    test.info().outputDir
  )
  await page.setViewportSize({ width: 1280, height: 900 })
  await shown.getByRole("button", { name: "Open large" }).click()
  const large = page.getByRole("dialog", { name: checkout })
  await expect(large.getByRole("img", { name: "checkout.png" })).toBeVisible()
  await page.keyboard.press("Escape")
  await expect(large).toBeHidden()

  // The number Claude Code gives a pasted one leads to it too, here to one that is gone.
  await root.click()
  await page.keyboard.type("echo [Image #1]")
  await page.keyboard.press("Enter")
  await click("\\[Image #1\\]")
  const pasted = beside(page).getByRole("region", { name: /^paste-.*\.png$/ })
  await expect(pasted).toContainText("isn't on the computer any more")
  await pasted.getByRole("button", { name: "All pictures" }).click()
  await list.getByRole("button", { name: /checkout\.png/ }).click()
  await shown.getByRole("button", { name: "Show in Files" }).click()
  await expect(page).toHaveURL(/tab=files/)
  await expect(page).toHaveURL(/checkout\.png/)
})

test.describe("on a phone", () => {
  test.use({
    viewport: { width: 390, height: 844 },
    hasTouch: true,
    isMobile: true,
  })

  test("a terminal-only teammate's page is the terminal, with its tabs and pictures at the thumb", async ({
    page,
    api,
    env,
  }) => {
    const { id, sb } = await terminalTeammate(api, env)
    await api.json("PUT", `/api/e2e/sandboxes/${sb}/claude-auth`, {
      signedIn: true,
      ends: "2027-02-12",
    })
    await page.goto(`/e/${env}/teammates/${id}`)
    const sessions = page.getByRole("tablist", { name: "Terminal sessions" })
    await expect(sessions.getByRole("tab", { name: "claude" })).toBeVisible()
    await work(api, sb, "✳ Fix voucher total")
    await expect(
      sessions.getByRole("tab", { name: /Fix voucher total/ })
    ).toBeVisible({ timeout: 15_000 })
    await hook(api, sb, "tool-end", [{ path: checkout, how: "made" }])

    const dock = page.getByRole("navigation", { name: "What to show" })
    await expect(page.getByRole("navigation", { name: "Main" })).toHaveCount(0)
    const shot = (what: string) =>
      page.screenshot({
        path: test.info().outputPath(`terminal-only-phone-${what}.png`),
        animations: "disabled",
      })
    await expect(
      dock.getByRole("button", { name: "Pictures, 1" })
    ).toBeVisible()
    await shot("terminal")
    await dock.getByRole("button", { name: "Pictures, 1" }).click()
    const sheet = page.getByRole("dialog", { name: "Beside the terminal" })
    await expect(sheet).toContainText("Signed in on")
    await shot("pictures")
    await sheet.getByRole("button", { name: /checkout\.png/ }).click()
    await expect(sheet.getByRole("img", { name: "checkout.png" })).toBeVisible()
    await shot("picture")
    await sheet.getByRole("button", { name: "Close" }).click()
    await expect(sheet).toBeHidden()
    expect(
      await page.evaluate(
        () => document.documentElement.scrollWidth - window.innerWidth
      )
    ).toBeLessThanOrEqual(0)

    // Another tab, and Back to the terminal; from there Back leaves the page.
    await dock.getByRole("button", { name: "Files" }).click()
    await expect(page).toHaveURL(/tab=files/)
    await page.getByRole("button", { name: "Back", exact: true }).click()
    await expect(
      dock.getByRole("button", { name: "Terminal" })
    ).toHaveAttribute("aria-pressed", "true")
    await page.getByRole("button", { name: "Back", exact: true }).click()
    await expect(page).not.toHaveURL(new RegExp(`/teammates/${id}`))
  })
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
  const { id } = await terminalTeammate(api, env)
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

  // The panel beside the terminal-only teammate's terminal says its memory doesn't learn, and
  // links here.
  await page.goto(`/e/${env}/teammates/${id}`)
  await page.getByRole("button", { name: "Show pictures and sign-in" }).click()
  const rail = beside(page)
  await rail
    .getByRole("button", { name: "What works with a Claude subscription" })
    .click()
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
  // The top bar counts every request that waits, those of the specs before too.
  await api.dismissApprovals()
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
  // The panel is closed: the top bar says that something waits, and the panel has it.
  await expect(
    page.getByRole("button", { name: /^\d+ needs? you/ })
  ).toBeVisible()
  // It says so once.
  await expect(page.getByText(/requests? needs? you/)).toHaveCount(0)
  await page.getByRole("button", { name: "Show pictures and sign-in" }).click()
  await expect(
    page.getByRole("button", { name: /^\d+ needs? you/ })
  ).toHaveCount(0)
  const card = beside(page)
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
