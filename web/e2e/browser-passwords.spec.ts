import type { Page } from "@playwright/test"
import { addTeammate, expect, sandboxName, test, type Api } from "./fixtures"

type Status = { vm: string; url?: string }
type Call = { id: number; done: boolean; result?: unknown; error?: string }
type Onboarding = { notes: string[] }
type FakeBrowser = {
  browser?: { sessions: { slot: number; leased?: boolean }[] }
}

// The login fixture marks the note read for every other spec; this one brings it back, so put
// it away again after, since a worker's specs share one Studio.
test.afterEach(async ({ api, env }) => {
  await api.json("PUT", `/api/onboarding?env=${env}`, {
    seen: [],
    dismissed: true,
    tipsOff: true,
    notes: ["browser-password"],
  })
})

// A click on the fake page's frame, which is 640x400 CSS pixels.
async function clickPage(page: Page, x: number, y: number) {
  const canvas = page.getByLabel("Live view of the browser")
  const box = (await canvas.boundingBox())!
  await page.mouse.click(
    box.x + (x / 640) * box.width,
    box.y + (y / 400) * box.height
  )
}

// The fake sign-in form: Email spans (40,110)-(600,146), the password field (40,166)-(600,202).
const emailField = [300, 128] as const
const passwordField = [300, 184] as const

async function signInPage(page: Page, api: Api, env: string) {
  const name = `Ada ${Math.random().toString(36).slice(2, 8)}`
  const host = `shop-${Math.random().toString(36).slice(2, 8)}.test`
  const tm = await addTeammate(api, env, name)
  const sb = await api.createSandbox(sandboxName("web"), tm)
  const base = `/api/environments/${env}/teammates/${tm}/browser`
  await api.json("POST", `${base}/start`)
  await expect
    .poll(async () => (await api.json<Status>("GET", base))!.vm)
    .toBe("running")
  const call = (method: string, params: object) =>
    api.json<Call>("POST", `/api/e2e/sandboxes/${sb}/calls`, {
      method,
      params,
      wait: true,
    })
  await page.goto(`/e/${env}/teammates/${tm}?tab=browser`)
  const address = page.getByLabel("Browser address")
  await address.fill(`https://${host}/login`)
  await address.press("Enter")
  await expect(page.getByTitle(/^You're driving/)).toBeVisible()
  await expect
    .poll(async () => (await api.json<Status>("GET", base))!.url)
    .toBe(`https://${host}/login`)
  await expect(page.getByRole("button", { name: "Reload" })).toBeEnabled()
  // Studio has the page report focused password fields while you drive.
  await expect
    .poll(
      async () =>
        (await api.json<FakeBrowser>(
          "GET",
          `/api/e2e/teammates/${tm}/browser`
        ))!.browser!.sessions.find((s) => s.slot === 0)?.leased
    )
    .toBe(true)
  await page.waitForTimeout(300) // the frame of the new page
  return { name, call }
}

// The first password field the user focuses while driving brings a note on what the teammate
// sees of it, until it is read; the menu shows it again. Handed back, the teammate gets no
// screenshot of that page and no value of its fields until it loads again.
test("the first password field you focus explains what the teammate sees", async ({
  page,
  api,
  env,
}) => {
  await api.json("PUT", `/api/onboarding?env=${env}`, {
    seen: [],
    dismissed: true,
    tipsOff: true,
    notes: [],
  })
  const notes = async () =>
    (await api.json<Onboarding>("GET", `/api/onboarding?env=${env}`))!.notes
  const { name, call } = await signInPage(page, api, env)
  const canvas = page.getByLabel("Live view of the browser")
  const note = page.getByTestId("password-note")

  await clickPage(page, ...emailField)
  await page.keyboard.type("ada@example.com")
  await expect(note).toHaveCount(0)
  await clickPage(page, ...passwordField)
  await expect(note).toBeVisible()
  await expect(note).toContainText("First password field")
  await expect(note).toContainText(`What ${name} sees of your password`)
  await expect(note).toContainText(`While you drive, ${name} is paused`)
  await expect(note.getByRole("link", { name: "Learn more" })).toHaveAttribute(
    "href",
    /\/browser\/#passwords-you-type$/
  )
  // Beside the field, which it leaves free to type into, once it has zoomed in.
  await note.evaluate((el) =>
    Promise.all(el.getAnimations({ subtree: true }).map((a) => a.finished))
  )
  const box = (await canvas.boundingBox())!
  const shown = (await note.boundingBox())!
  const field = {
    left: box.x + (40 / 640) * box.width,
    right: box.x + (600 / 640) * box.width,
    top: box.y + (166 / 400) * box.height,
    bottom: box.y + (202 / 400) * box.height,
  }
  expect(
    shown.x + shown.width <= field.left + 1 ||
      shown.x >= field.right - 1 ||
      shown.y + shown.height <= field.top + 1 ||
      shown.y >= field.bottom - 1
  ).toBe(true)
  await expect(canvas).toBeFocused()
  await page.keyboard.type("hunter2")

  // Handed back, the note goes unread, and the page stays out of the agent's sight.
  await page.getByRole("button", { name: /^Hand back to / }).click()
  await expect(note).toHaveCount(0)
  expect(await notes()).toEqual([])
  const shot = (await call("browser_screenshot", {}))!
  expect(shot.error).toContain("typed or filled into this page")
  const snap = JSON.stringify((await call("browser_snapshot", {}))!.result)
  expect(snap).toContain("its field values are hidden")
  expect(snap).not.toContain("ada@example.com")
  expect(snap).not.toContain("hunter2")

  // Driving again, the field brings it back until Got it.
  await page.getByRole("button", { name: "Take the wheel" }).click()
  await expect(page.getByTitle(/^You're driving/)).toBeVisible()
  await expect(page.getByRole("button", { name: "Reload" })).toBeEnabled()
  await clickPage(page, ...emailField)
  await clickPage(page, ...passwordField)
  await expect(note).toBeVisible()
  await note.getByRole("button", { name: "Got it" }).click()
  await expect(note).toHaveCount(0)
  await expect.poll(notes).toEqual(["browser-password"])
  await expect(canvas).toBeFocused()
  await clickPage(page, ...emailField)
  await clickPage(page, ...passwordField)
  await page.waitForTimeout(1000)
  await expect(note).toHaveCount(0)

  // The menu shows it again, under the menu's button.
  await page.getByRole("button", { name: "Browser options" }).click()
  await page.getByRole("menuitem", { name: "Passwords you type" }).click()
  await expect(note).toBeVisible()
  await expect(note).not.toContainText("First password field")
  await note.getByRole("button", { name: "Got it" }).click()
  await expect(note).toHaveCount(0)

  // A new address gives the agent its sight back.
  const address = page.getByLabel("Browser address")
  await address.fill("https://example.com/order")
  await address.press("Enter")
  await page.getByRole("button", { name: /^Hand back to / }).click()
  const again = (await call("browser_screenshot", {}))!
  expect(again.error ?? "").not.toContain("password field")
})

// A login Studio fills for the agent marks the page as well: a Show password button could turn
// the field into text, so the agent gets no screenshot of it until it moves on.
test("a filled login keeps the agent from screenshots of its page", async ({
  api,
  env,
}) => {
  const host = `shop-${Math.random().toString(36).slice(2, 8)}.test`
  const tm = await addTeammate(
    api,
    env,
    `Ada ${Math.random().toString(36).slice(2, 8)}`
  )
  const sb = await api.createSandbox(sandboxName("web"), tm)
  const base = `/api/environments/${env}/teammates/${tm}/browser`
  await api.json("POST", `${base}/start`)
  await expect
    .poll(async () => (await api.json<Status>("GET", base))!.vm)
    .toBe("running")
  const login = `SHOP_${Math.random().toString(36).slice(2, 8).toUpperCase()}`
  await api.json("POST", `/api/environments/${env}/secrets`, {
    name: login,
    value: "hunter2",
    hosts: [host],
    teammateIds: [tm],
    browserOnly: true,
    agentMayUse: true,
  })
  const call = (method: string, params: object) =>
    api.json<Call>("POST", `/api/e2e/sandboxes/${sb}/calls`, {
      method,
      params,
      wait: true,
    })
  await call("browser_open", { url: `https://${host}/login` })
  await call("browser_snapshot", {})
  const filled = (await call("browser_fill_credential", {
    ref: "e2",
    name: login,
  }))!
  expect(filled.error).toBeUndefined()
  const shot = (await call("browser_screenshot", {}))!
  expect(shot.error).toContain("typed or filled into this page")
  const snap = JSON.stringify((await call("browser_snapshot", {}))!.result)
  expect(snap).toContain("its field values are hidden")
  expect(snap).not.toContain("hunter2")

  await call("browser_open", { url: "https://example.com/order" })
  const again = (await call("browser_screenshot", {}))!
  expect(again.error).toBeUndefined()
})
