import { rm, writeFile } from "node:fs/promises"
import path from "node:path"
import { request as requests, type Page } from "@playwright/test"
import { addTeammate, Api, expect, test } from "./fixtures"
import { logInTo, startStudio, studioPort, type Studio } from "./studio"

// Another computer's Studio, connected over SSH (docs/design/connected-studios.md). Both run
// here, and fake-ssh.mjs stands in for ssh.

let near: Studio
let far: Studio
let running: Studio[] = []
let nearEnv: string

test.beforeEach(async ({ context }, info) => {
  const port = studioPort(info.parallelIndex * 2 + 1)
  far = await startStudio(port + 5)
  running.push(far)
  near = await startStudio(port, { ssh: far })
  running.push(near)
  nearEnv = await logInTo(near, context)
})

test.afterEach(async () => {
  await Promise.all(running.map((s) => s.stop()))
  running = []
})

const sshFails = (why: string) =>
  writeFile(path.join(far.home, "e2e-ssh-fails"), why)
const sshWorks = () => rm(path.join(far.home, "e2e-ssh-fails"), { force: true })

const settings = () => `${near.url}/e/${nearEnv}/settings/studios`
/** The other Studio's address in this browser. */
const there = () => `http://studio-nas.localhost:${new URL(near.url).port}`

async function connect(page: Page, host = "nas") {
  await page.goto(settings())
  await page.getByRole("button", { name: "Connect a Studio…" }).click()
  const dialog = page.getByRole("dialog")
  await dialog.getByLabel("SSH name").fill(host)
  await dialog.getByRole("button", { name: /uses another port/ }).click()
  await dialog.getByLabel("Port there").fill(new URL(far.url).port)
  await dialog.getByRole("button", { name: "Connect", exact: true }).click()
  return dialog
}

/** What a page's own requests get, as a fetch in it sees them. */
const asked = (page: Page, url: string) =>
  page.evaluate(
    (u) =>
      fetch(u).then(
        (r) => r.status,
        () => 0
      ),
    url
  )

for (const scheme of ["light", "dark"] as const)
  test(`another computer's Studio opens in this browser (${scheme})`, async ({
    page,
    request,
  }, info) => {
    await page.emulateMedia({ colorScheme: scheme })
    const farEnv = await logInTo(far, request)
    await request.patch(`${far.url}/api/environments/${farEnv}`, {
      data: { name: "Home lab" },
    })

    // What ssh says comes back to the form, and nothing is kept.
    await sshFails("me@nas: Permission denied (publickey).")
    const dialog = await connect(page)
    await expect(dialog).toContainText("didn't take this computer's SSH key")
    await page.screenshot({ path: info.outputPath("refused.png") })
    await sshWorks()
    await dialog.getByRole("button", { name: "Connect", exact: true }).click()
    await expect(dialog).toBeHidden()
    const row = page.getByRole("group", { name: "nas", exact: true })
    await expect(row).toContainText("Connected")
    await page.screenshot({ path: info.outputPath("settings.png") })

    // Through the switcher, in the same window.
    const switcher = page.locator('[data-slot="sidebar-header"]')
    await switcher.getByRole("button").click()
    await page.screenshot({ path: info.outputPath("switcher.png") })
    await page.getByRole("menuitem", { name: /^nas/ }).click()
    await expect(page).toHaveURL(new RegExp(`^${there()}/e/${farEnv}`))
    await expect(switcher).toContainText("Home lab")
    await expect(switcher).toContainText("on nas")
    await expect(page).toHaveTitle(/nas · Sandbox Studio/)

    // Its news comes through as it happens.
    const made = await request.post(
      `${far.url}/api/environments/${farEnv}/sandboxes`,
      { data: { name: "greenhouse" } }
    )
    expect(made.ok(), await made.text()).toBe(true)
    await expect(
      page.locator('[data-slot="sidebar"]').getByText("greenhouse")
    ).toBeVisible()

    // It is that Studio's own page: what it writes lands there, and a reload stays.
    await switcher.getByRole("button").click()
    await page.screenshot({ path: info.outputPath("there.png") })
    await page.getByRole("menuitem", { name: "New environment" }).click()
    await page.getByRole("textbox", { name: "Name" }).fill("Garden")
    await page.getByRole("button", { name: "Create" }).click()
    await expect(switcher).toContainText("Garden")
    const names = async (url: string, req = request) =>
      (
        (await (await req.get(`${url}/api/environments`)).json()) as {
          name: string
        }[]
      ).map((e) => e.name)
    expect(await names(far.url)).toContain("Garden")
    expect(await names(near.url, page.request)).not.toContain("Garden")
    await page.reload()
    await expect(switcher).toContainText("Garden")

    // Neither Studio's page reads the other, and the login there never reaches the browser.
    expect(await asked(page, `${near.url}/api/environments`)).toBe(0)
    expect(await asked(page, "/api/studios")).toBe(403)
    const cookies = await page.context().cookies(there())
    expect(cookies.map((c) => c.name)).toEqual(["studio_connected"])

    // The way back.
    await switcher.getByRole("button").click()
    await page.getByRole("menuitem", { name: "This computer" }).click()
    await expect(page).toHaveURL(new RegExp(`^${near.url}/`))
    expect(await asked(page, `${there()}/api/environments`)).toBe(0)
  })

for (const scheme of ["light", "dark"] as const)
  test(`what waits on another computer shows here (${scheme})`, async ({
    page,
    request,
  }, info) => {
    await page.emulateMedia({ colorScheme: scheme })
    // Notifications are recorded, as for a window behind another app.
    await page.addInitScript(() => {
      const shown: string[] = []
      Object.assign(window, { shown })
      document.hasFocus = () => false
      class Recorded {
        static permission = "granted"
        static requestPermission = () => Promise.resolve("granted")
        onclick: (() => void) | null = null
        constructor(title: string, options?: { body?: string }) {
          shown.push(`${title} / ${options?.body ?? ""}`)
        }
        close() {}
      }
      Object.assign(window, { Notification: Recorded })
    })
    const farEnv = await logInTo(far, request)
    await request.patch(`${far.url}/api/environments/${farEnv}`, {
      data: { name: "Home lab" },
    })
    await request.post(`${far.url}/api/environments`, {
      data: { name: "Garden" },
    })
    const made = await request.post(
      `${far.url}/api/environments/${farEnv}/sandboxes`,
      { data: { name: "greenhouse" } }
    )
    expect(made.ok(), await made.text()).toBe(true)
    const { id } = (await made.json()) as { id: string }
    /** A request there that waits for an answer. */
    const asks = async (host: string) => {
      await expect
        .poll(async () => {
          const res = await request.get(`${far.url}/api/e2e/sandboxes/${id}`)
          if (!res.ok()) return false
          const s = (await res.json()) as { connected: boolean; ca: string }
          return s.connected && !!s.ca
        })
        .toBe(true)
      const res = await request.post(
        `${far.url}/api/e2e/sandboxes/${id}/connect`,
        { data: { host, port: 80 } }
      )
      expect(res.ok(), await res.text()).toBe(true)
    }

    await connect(page)
    const row = page.getByRole("group", { name: "nas", exact: true })
    await expect(row).toContainText("Connected")
    await row
      .getByRole("switch", { name: /Tell me when something there waits/ })
      .click()
    await page.screenshot({ path: info.outputPath("settings.png") })

    await page.goto(`${near.url}/e/${nearEnv}`)
    const others = page.getByRole("region", { name: "On other computers" })
    const line = others.getByRole("link", { name: /^nas/ })
    await expect(line).toContainText("Nothing needs you · nobody working")
    await asks("seeds.example.org")
    // The other Studio is asked every 10 seconds.
    await expect(line).toContainText("1 needs you in Home lab", {
      timeout: 25_000,
    })
    await expect
      .poll(() =>
        page.evaluate(() => (window as unknown as { shown: string[] }).shown)
      )
      .toEqual([
        "nas: 1 needs you / greenhouse wants to reach seeds.example.org:80.",
      ])
    await page.screenshot({ path: info.outputPath("home.png") })
    const switcher = page.locator('[data-slot="sidebar-header"]')
    await switcher.getByRole("button").click()
    await expect(page.getByRole("menuitem", { name: /^nas/ })).toContainText(
      "1 needs you"
    )
    await page.screenshot({ path: info.outputPath("switcher.png") })
    await page.keyboard.press("Escape")

    await page.setViewportSize({ width: 390, height: 844 })
    await expect(line).toBeVisible()
    await line.scrollIntoViewIfNeeded()
    expect(
      await page.evaluate(
        () => document.documentElement.scrollWidth - window.innerWidth
      )
    ).toBeLessThanOrEqual(0)
    await page.screenshot({ path: info.outputPath("phone.png") })
    await page.setViewportSize({ width: 1280, height: 720 })

    // It opens the Home there on which the request waits.
    await line.click()
    await expect(page).toHaveURL(`${there()}/e/${farEnv}`)
    await expect(page.getByRole("region", { name: "Approvals" })).toContainText(
      "seeds.example.org"
    )
    await expect(
      page.getByRole("region", { name: "On other computers" })
    ).toHaveCount(0)
  })

test("the teammates and requests of another computer are part of this Studio", async ({
  page,
}, info) => {
  const ctx = await requests.newContext({ baseURL: far.url })
  const farEnv = await logInTo(far, ctx)
  const api = new Api(ctx, farEnv)
  const iris = await addTeammate(api, farEnv, "Iris")
  const id = await api.createSandbox("greenhouse", iris)
  await api.guestReady(id)
  const chat = await api.json<{ id: string }>(
    "POST",
    `/api/environments/${farEnv}/sandboxes/${id}/chats`
  )
  await api.json("PUT", `/api/environments/${farEnv}/chats/${chat!.id}/title`, {
    title: "Water the tomatoes",
  })
  await connect(page)
  await expect(
    page.getByRole("group", { name: "nas", exact: true })
  ).toContainText("Connected")
  await page.goto(`${near.url}/e/${nearEnv}`)
  const sidebar = page.getByRole("group", { name: "On nas" })
  // The other Studio is asked every 10 seconds.
  await expect(sidebar.getByRole("link", { name: /^Iris/ })).toBeVisible({
    timeout: 25_000,
  })

  // A held connection is answered from here, for this one time.
  const connects = (host: string) =>
    api.json("POST", `/api/e2e/sandboxes/${id}/connect`, { host, port: 443 })
  await connects("seeds.example.org")
  const others = page.getByRole("region", { name: "On other computers" })
  const request = others
    .getByRole("listitem")
    .filter({ hasText: "wants to reach seeds.example.org:443" })
    .last()
  await expect(request).toContainText("Iris (greenhouse)", { timeout: 25_000 })
  await expect(
    sidebar.getByRole("link", { name: /^Iris/ }).getByTitle("Needs you: 1")
  ).toBeVisible()
  const shots = async (name: string) => {
    for (const scheme of ["light", "dark"] as const)
      for (const width of [1280, 390]) {
        await page.emulateMedia({ colorScheme: scheme })
        await page.setViewportSize({ width, height: 844 })
        await request.scrollIntoViewIfNeeded()
        await page.screenshot({
          path: info.outputPath(`${name}-${width}-${scheme}.png`),
          animations: "disabled",
        })
        expect(
          await page.evaluate(
            () => document.documentElement.scrollWidth - window.innerWidth
          )
        ).toBeLessThanOrEqual(0)
      }
    await page.setViewportSize({ width: 1280, height: 844 })
  }
  await shots("requests")
  await request.getByRole("button", { name: "Allow once" }).click()
  await expect(request).toHaveCount(0)
  const status = async (host: string) =>
    (await api.json<{ subject: string; status: string; ruleId?: string }[]>(
      "GET",
      `/api/environments/${farEnv}/approvals`
    ))!.find((a) => a.subject.startsWith(host))
  await expect
    .poll(async () => (await status("seeds.example.org"))?.status)
    .toBe("approved")
  expect((await status("seeds.example.org"))?.ruleId).toBeFalsy()

  // The search finds what is there, and opens it there.
  await page.keyboard.press("ControlOrMeta+k")
  await page.keyboard.type("tomatoes")
  const found = page.getByRole("option", { name: /Water the tomatoes/ })
  await expect(found).toContainText("on nas")
  await page.screenshot({ path: info.outputPath("search.png") })
  await found.click()
  await expect(page).toHaveURL(
    new RegExp(`^${there()}/e/${farEnv}/.*${chat!.id}`)
  )

  // So does the sidebar.
  await page.goto(`${near.url}/e/${nearEnv}`)
  await sidebar.getByRole("link", { name: /^Iris/ }).click()
  await expect(page).toHaveURL(
    new RegExp(`^${there()}/e/${farEnv}/teammates/${iris}`)
  )
  await ctx.dispose()
})

test("previews and DevTools of another computer open here", async ({
  page,
}, info) => {
  const ctx = await requests.newContext({ baseURL: far.url })
  const farEnv = await logInTo(far, ctx)
  const api = new Api(ctx, farEnv)
  await api.json("PUT", "/api/system/previews", { enabled: true })
  await connect(page)
  await expect(
    page.getByRole("group", { name: "nas", exact: true })
  ).toContainText("Connected")
  await page.goto(`${there()}/e/${farEnv}`)
  await expect(page).toHaveURL(`${there()}/e/${farEnv}`)
  const nearPort = new URL(near.url).port

  // In the panel, whose address bar follows the page and steers it.
  const id = await api.createSandbox("greenhouse")
  await api.guestReady(id)
  await api.json("PUT", `/api/e2e/sandboxes/${id}/ports`, {
    ports: [3000, 5173],
  })
  await page.goto(
    `${there()}/e/${farEnv}/sandboxes/${id}?tab=preview&port=3000`
  )
  const shown = page.locator('iframe[title="Preview of port 3000"]')
  const frame = shown.contentFrame()
  await expect(frame.getByText(/Preview of sandbox/)).toBeVisible()
  const bar = page.getByLabel("Preview path")
  await bar.fill("nav/one")
  await bar.press("Enter")
  await expect(
    frame.getByRole("heading", { name: "Nav page /nav/one" })
  ).toBeVisible()
  await frame.getByRole("link", { name: "Two" }).click()
  await expect(bar).toHaveValue("/nav/two?x=1")
  await page.screenshot({ path: info.outputPath("preview.png") })
  await frame.getByRole("link", { name: "Other port" }).click()
  await expect(
    page
      .locator('iframe[title="Preview of port 5173"]')
      .contentFrame()
      .getByText(/on port 5173, path \/from-link/)
  ).toBeVisible()

  // In a tab of its own, at this Studio's port.
  const [tab] = await Promise.all([
    page.waitForEvent("popup"),
    page.getByRole("button", { name: "Open in new tab" }).click(),
  ])
  await expect(tab.getByText(/Preview of sandbox/)).toBeVisible()
  expect(new URL(tab.url()).host).toBe(`5173-${id}.localhost:${nearPort}`)
  await tab.close()

  // DevTools, whose page reaches its socket.
  const iris = await addTeammate(api, farEnv, "Iris")
  const computer = await api.createSandbox("web", iris)
  await api.guestReady(computer)
  await api.startBrowser(
    `/api/environments/${farEnv}/teammates/${iris}/browser`
  )
  await page.goto(`${there()}/e/${farEnv}/teammates/${iris}?tab=browser`)
  const address = page.getByLabel("Browser address")
  await address.fill("https://example.com/login")
  await address.press("Enter")
  await expect(page.getByLabel("Live view of the browser")).toBeVisible()
  await page.getByRole("button", { name: "Browser options" }).click()
  await page.getByRole("menuitemcheckbox", { name: "DevTools" }).click()
  const devtools = page
    .getByRole("region", { name: "DevTools" })
    .locator("iframe")
  await expect(devtools.contentFrame().locator("#state")).toHaveText(
    /^Inspecting .+ at https:\/\/example\.com\/login/
  )
  expect(new URL((await devtools.getAttribute("src"))!).port).toBe(nearPort)
  await page.screenshot({ path: info.outputPath("devtools.png") })
  await ctx.dispose()
})

test("a Studio that can't be reached says why, and opens once it can", async ({
  page,
}, info) => {
  await connect(page)
  const row = page.getByRole("group", { name: "nas", exact: true })
  await expect(row).toContainText("Connected")

  await sshFails("Host key verification failed.")
  await expect(row).toContainText("Not connected")
  await expect(row).toContainText("doesn't know nas's host key yet")
  await page.screenshot({ path: info.outputPath("down.png") })

  // A bookmark of a page there goes by way of this Studio, and on to that page.
  await page.goto(`${there()}/ca`)
  await expect(
    page.getByRole("heading", { name: "nas can't be reached" })
  ).toBeVisible()
  await expect(page).toHaveURL(`${near.url}/studios/nas?next=%2Fca`)
  await page.screenshot({ path: info.outputPath("unreachable.png") })
  await sshWorks()
  await page.getByRole("button", { name: "Try again" }).click()
  await expect(page).toHaveURL(`${there()}/ca`)

  // Disconnected, its address answers nothing.
  await page.goto(settings())
  await page.getByRole("button", { name: "Rename nas" }).click()
  await page.getByRole("textbox", { name: "Name" }).fill("Cellar")
  await page.getByRole("button", { name: "Rename", exact: true }).click()
  await page.getByRole("button", { name: "Disconnect Cellar" }).click()
  await page.getByRole("button", { name: "Disconnect", exact: true }).click()
  await expect(page.getByText("None yet.")).toBeVisible()
  expect((await page.goto(there()))?.status()).toBe(404)
})

test.describe("on a phone's width", () => {
  test.use({ viewport: { width: 390, height: 844 } })
  test("the page of other Studios fits", async ({ page }, info) => {
    await connect(page, "someone@a-long-name-for-a-computer.example.internal")
    const row = page.getByRole("group", {
      name: "a-long-name-for-a-computer",
      exact: true,
    })
    await expect(row).toContainText("Connected")
    expect(
      await page.evaluate(
        () => document.documentElement.scrollWidth - window.innerWidth
      )
    ).toBeLessThanOrEqual(0)
    await page.screenshot({ path: info.outputPath("phone.png") })
  })
})
