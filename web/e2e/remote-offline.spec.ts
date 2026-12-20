import {
  devices,
  type Browser,
  type Page,
  type TestInfo,
} from "@playwright/test"
import {
  addTeammate,
  approvals,
  expect,
  sandboxName,
  test,
  type Api,
} from "./fixtures"
import { fetchIn, launchPhone, pair, pairingCode, turnOn } from "./remote-phone"

// A paired phone without a connection (docs/design/remote-access.md, "Offline on a device"): it
// opens from what it kept, nothing can be answered, a message stays a draft until it is sent by
// hand, and the copies end with their days, the setting, a sign-out and a revoke.

/** What the phone keeps: its database's keys, and whether the app's own files are all there. */
function keptOn(phone: Page) {
  return phone.evaluate(async () => {
    const shell = !!(await caches.match("/"))
    const names = (await indexedDB.databases()).map((d) => d.name)
    if (!names.includes("studio-offline"))
      return {
        shell,
        device: 0,
        queries: [] as string[],
        chats: [] as string[],
      }
    const db = await new Promise<IDBDatabase>((resolve, reject) => {
      const r = indexedDB.open("studio-offline")
      r.onsuccess = () => resolve(r.result)
      r.onerror = () => reject(r.error)
    })
    const keys = (store: string) =>
      db.objectStoreNames.contains(store)
        ? new Promise<string[]>((resolve, reject) => {
            const r = db.transaction(store).objectStore(store).getAllKeys()
            r.onsuccess = () => resolve(r.result.map(String))
            r.onerror = () => reject(r.error)
          })
        : Promise.resolve([])
    const [device, queries, chats] = [
      await keys("device"),
      await keys("queries"),
      await keys("chats"),
    ]
    db.close()
    return { shell, device: device.length, queries, chats }
  })
}

/** Makes the phone's copies those of another build, as an update of Studio leaves them. */
function asOfAnotherBuild(phone: Page) {
  return phone.evaluate(async () => {
    const db = await new Promise<IDBDatabase>((resolve, reject) => {
      const r = indexedDB.open("studio-offline")
      r.onsuccess = () => resolve(r.result)
      r.onerror = () => reject(r.error)
    })
    await new Promise<void>((resolve, reject) => {
      const tx = db.transaction("device", "readwrite")
      const s = tx.objectStore("device")
      const r = s.get("here")
      r.onsuccess = () =>
        s.put({ ...r.result, build: "/assets/index-before.js" }, "here")
      tx.oncomplete = () => resolve()
      tx.onabort = () => reject(tx.error)
    })
    db.close()
  })
}

const nothing = { device: 0, queries: [], chats: [] }

const banner = (phone: Page) => phone.getByRole("status", { name: "Offline" })

/** Waits for the colours to have changed over: a picture in between shows faded text. */
const settled = (page: Page) =>
  page.evaluate(async () => {
    await new Promise((next) => requestAnimationFrame(next))
    await Promise.allSettled(
      document
        .getAnimations()
        .filter((a) => a instanceof CSSTransition)
        .map((a) => a.finished)
    )
  })

const picture = async (phone: Page, info: TestInfo, name: string) => {
  for (const colorScheme of ["light", "dark"] as const) {
    await phone.emulateMedia({ colorScheme })
    await settled(phone)
    await phone.screenshot({
      path: info.outputPath(`${name}-${colorScheme}.png`),
    })
  }
  await phone.emulateMedia({ colorScheme: "light" })
}

/** A teammate with a chat that has an answer, and a phone paired without a passkey. */
async function pairedPhone(
  browser: Browser,
  page: Page,
  api: Api,
  env: string,
  port: number
) {
  const name = `Offline ${Math.random().toString(36).slice(2, 8)}`
  const teammate = await addTeammate(api, env, name)
  const sb = await api.createSandbox(sandboxName("offline"), teammate)
  await api.guestReady(sb)
  const chat = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/sandboxes/${sb}/chats`
  ))!.id
  await api.json("POST", `/api/environments/${env}/chats/${chat}/prompt`, {
    text: "Please check the release notes",
  })
  await page.goto(`/e/${env}/chats/${chat}`)
  await expect(page.getByRole("main")).toContainText(
    "Hello from the scripted agent."
  )
  const origin = await turnOn(page, env, port)
  const code = await pairingCode(page)
  const context = await browser.newContext({
    ...devices["iPhone 13"],
    ignoreHTTPSErrors: true,
  })
  const phone = await context.newPage()
  await pair(page, phone, origin, code, "Test iPhone")
  await phone.getByRole("button", { name: "Not now" }).click()
  await expect(phone).toHaveURL(new RegExp(`^${origin}/e/${env}`))
  await expect(phone.getByRole("main")).toBeVisible()
  return { name, teammate, sb, chat, origin, context, phone }
}

/** Waits until the phone has the app's files, the lists and the chat. */
async function keptAll(phone: Page, chat: string) {
  await expect
    .poll(
      async () => {
        const kept = await keptOn(phone)
        return {
          shell: kept.shell,
          lists: [
            '"/api/environments"',
            '"/api/approvals"',
            '"/api/environments/{env}/teammates"',
            '"/api/environments/{env}/chats"',
          ].every((p) => kept.queries.some((q) => q.includes(p))),
          chat: kept.chats.includes(chat),
        }
      },
      { timeout: 45_000 }
    )
    .toEqual({ shell: true, lists: true, chat: true })
}

/** Remote access off again, for the worker's other tests. */
async function cleanUp(api: Api) {
  await api.json("PUT", "/api/e2e/remote/wifi", { away: false })
  await api.json("PUT", "/api/remote/offline", { days: 3 })
  await api.json("POST", "/api/remote/devices/revoke-all")
  await api.dismissApprovals()
}

test("a phone without a connection opens from what it kept, and a message written there waits for Send", async ({
  page,
  api,
  env,
  studio,
}, info) => {
  test.setTimeout(180_000)
  await api.dismissApprovals()
  const phoneBrowser = await launchPhone({ trusted: true })
  try {
    const port = Number(new URL(studio.url).port) + 3
    const { name, teammate, sb, chat, origin, context, phone } =
      await pairedPhone(phoneBrowser, page, api, env, port)
    const host = `offline-${Math.random().toString(36).slice(2, 8)}.example.org`
    await api.connect(sb, host)
    const card = approvals(phone)
      .getByTestId("approval-card")
      .filter({ hasText: host })
    await expect(card).toBeVisible()
    await expect(
      card.getByRole("button", { name: "Allow", exact: true })
    ).toBeEnabled()
    await keptAll(phone, chat)

    // Nothing but the app's own files is in the cache, and nothing but the list's in the
    // database, though the phone was on a page with secrets.
    await phone.goto(`${origin}/e/${env}/secrets`)
    await expect(phone.getByRole("note")).toBeVisible()
    await phone.goto(`${origin}/e/${env}`)
    await expect(card).toBeVisible()
    const cached = await phone.evaluate(async () => {
      const all: string[] = []
      for (const n of await caches.keys())
        for (const r of await (await caches.open(n)).keys())
          all.push(new URL(r.url).pathname)
      return all
    })
    expect(cached).toContain("/")
    expect(cached.filter((p) => p.startsWith("/api"))).toEqual([])
    expect((await keptOn(phone)).queries.join()).not.toContain("secrets")

    // The connection goes, and the app starts anew.
    await context.setOffline(true)
    await phone.reload()
    await expect(banner(phone)).toContainText(/Offline: as of \d/)
    await expect(card).toBeVisible()
    await expect(
      card.getByRole("button", { name: "Allow", exact: true })
    ).toBeDisabled()
    await expect(
      phone.getByRole("button", { name: "New thread" })
    ).toBeDisabled()
    await picture(phone, info, "home-offline")
    await phone.evaluate(() => {
      // As Settings → Appearance does; the page reads it again as the scheme changes.
      localStorage.setItem("studio.style", "quiet")
      document.documentElement.dataset.style = "quiet"
    })
    await picture(phone, info, "home-offline-quiet")
    await expect(phone.locator('html[data-style="quiet"]')).toHaveCount(1)
    await phone.evaluate(() => {
      localStorage.removeItem("studio.style")
      delete document.documentElement.dataset.style
    })
    // Its row still opens, and the choices in it are off too.
    await card.locator('[data-slot="approval-open"]').tap()
    for (const b of await card
      .getByRole("button", { name: /^(Allow|Deny)/ })
      .all())
      await expect(b).toBeDisabled()
    await picture(phone, info, "approval-offline")

    // A page this phone keeps nothing of says so.
    await phone.getByRole("link", { name: "More" }).tap()
    await phone
      .getByRole("region", { name: "Environment" })
      .getByRole("link", { name: "Secrets" })
      .tap()
    await expect(
      phone.getByRole("region", { name: "This page needs Studio" })
    ).toBeVisible()
    await picture(phone, info, "needs-studio")

    // The chat is there, and a message written in it stays a draft.
    const nav = phone.getByRole("navigation", { name: "Main" })
    await nav.getByRole("link", { name: "Threads" }).tap()
    await phone.getByRole("main").getByText(name).first().tap()
    const main = phone.getByRole("main")
    await expect(main).toContainText("Please check the release notes")
    await expect(main).toContainText("Hello from the scripted agent.")
    const message = phone.getByRole("textbox", { name: "Message" })
    const send = phone.getByRole("button", { name: "Send" })
    await message.fill("Written on the train")
    await expect(send).toBeDisabled()
    await message.press("Enter")
    await expect(message).toHaveValue("Written on the train")
    await expect(phone.getByText("A draft until Studio is back")).toBeVisible()
    await expect(phone.getByText("Enter steers")).toHaveCount(0)
    await picture(phone, info, "chat-offline")

    // The phone ends the app, and it comes back with the draft.
    await phone.close()
    const again = await context.newPage()
    await again.goto(`${origin}/e/${env}/teammates/${teammate}?thread=${chat}`)
    await expect(banner(again)).toBeVisible()
    const draft = again.getByRole("textbox", { name: "Message" })
    await expect(draft).toHaveValue("Written on the train")

    // Studio is back: the banner goes and the draft stays, unsent, until Send.
    await context.setOffline(false)
    await expect(banner(again)).toHaveCount(0, { timeout: 20_000 })
    await expect(draft).toHaveValue("Written on the train")
    const prompts = async () =>
      JSON.stringify(
        await api.json("GET", `/api/environments/${env}/chats/${chat}`)
      )
    await again.waitForTimeout(3000)
    expect(await prompts()).not.toContain("Written on the train")
    await again.getByRole("button", { name: "Send" }).tap()
    await expect.poll(prompts).toContain("Written on the train")
    await expect(draft).toHaveValue("")
    expect(
      await again.evaluate(() =>
        Object.keys(localStorage).filter((k) =>
          k.startsWith("studio.kept-draft.")
        )
      )
    ).toEqual([])

    // What was asked offline can be answered now.
    await again.goto(`${origin}/e/${env}`)
    await approvals(again)
      .getByTestId("approval-card")
      .filter({ hasText: host })
      .getByRole("button", { name: "Allow", exact: true })
      .tap()
    await expect
      .poll(async () =>
        (await api.guest(sb)).connections.find((c) => c.host === host)
      )
      .toMatchObject({ done: true })
  } finally {
    await phoneBrowser.close()
    await cleanUp(api)
  }
})

test("an open page goes offline when Studio stops answering, and its copies end with their days", async ({
  page,
  api,
  env,
  studio,
}, info) => {
  test.setTimeout(180_000)
  await api.dismissApprovals()
  const phoneBrowser = await launchPhone({ trusted: true })
  try {
    const port = Number(new URL(studio.url).port) + 3
    const { name, chat, origin, context, phone } = await pairedPhone(
      phoneBrowser,
      page,
      api,
      env,
      port
    )
    await keptAll(phone, chat)

    // The phone has a network, but not Studio's: away from home without the VPN.
    await api.json("PUT", "/api/e2e/remote/wifi", { away: true })
    await expect(banner(phone)).toBeVisible({ timeout: 20_000 })
    const nav = phone.getByRole("navigation", { name: "Main" })
    await nav.getByRole("link", { name: "Threads" }).tap()
    await phone.getByRole("main").getByText(name).first().tap()
    const message = phone.getByRole("textbox", { name: "Message" })
    await message.fill("Half a thought")
    const thread = phone.url()
    await api.json("PUT", "/api/e2e/remote/wifi", { away: false })
    await expect(banner(phone)).toHaveCount(0, { timeout: 30_000 })

    // Studio was updated, and the phone opens the new version without a connection: it shows
    // none of what the old one kept.
    await asOfAnotherBuild(phone)
    await context.setOffline(true)
    await phone.reload()
    await expect(
      phone.getByRole("heading", { name: "Can't reach Studio" })
    ).toBeVisible()
    await expect(phone.getByRole("main")).toContainText(
      "Studio was updated, and this device has kept nothing from the new version yet."
    )
    await expect
      .poll(() => keptOn(phone))
      .toMatchObject({ device: 1, queries: [], chats: [] })
    await picture(phone, info, "updated-offline")
    // Once Studio answers, it keeps them anew by itself, and the draft is still there.
    await context.setOffline(false)
    await phone.goto(`${origin}/e/${env}`)
    await keptAll(phone, chat)
    await phone.goto(thread)
    await expect(message).toHaveValue("Half a thought")
    await phone.goto(`${origin}/e/${env}`)
    await expect(nav).toBeVisible()

    // Three days later there is nothing to read any more.
    await context.setOffline(true)
    await phone.reload()
    await expect(banner(phone)).toBeVisible()
    await phone.clock.setSystemTime(Date.now() + 3 * 86_400_000 + 3_600_000)
    await phone.reload()
    await expect(
      phone.getByRole("heading", { name: "Can't reach Studio" })
    ).toBeVisible()
    await picture(phone, info, "cant-reach")
    await expect.poll(() => keptOn(phone)).toMatchObject(nothing)
    // Nor with the clock set back.
    await phone.clock.setSystemTime(Date.now())
    await phone.reload()
    await expect(
      phone.getByRole("heading", { name: "Can't reach Studio" })
    ).toBeVisible()
    // It goes on by itself once Studio answers.
    await context.setOffline(false)
    await expect(phone.getByRole("navigation", { name: "Main" })).toBeVisible({
      timeout: 20_000,
    })
    expect(new URL(phone.url()).origin).toBe(origin)
  } finally {
    await phoneBrowser.close()
    await cleanUp(api)
  }
})

test("turning the copies off, a sign-out and a revoke each leave nothing on the phone", async ({
  page,
  api,
  env,
  studio,
}, info) => {
  test.setTimeout(240_000)
  await api.dismissApprovals()
  const phoneBrowser = await launchPhone({ trusted: true })
  try {
    const port = Number(new URL(studio.url).port) + 3
    const { chat, origin, context, phone } = await pairedPhone(
      phoneBrowser,
      page,
      api,
      env,
      port
    )
    await keptAll(phone, chat)

    // Off in Settings on the host: the phone hears it and drops them.
    await page.reload()
    const section = page.getByRole("region", { name: "Offline copies" })
    const choice = section.getByRole("combobox", {
      name: "Keep offline copies for",
    })
    await expect(choice).toContainText("3 days")
    await section.scrollIntoViewIfNeeded()
    for (const colorScheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme })
      await settled(page)
      await page.screenshot({
        path: info.outputPath(`setting-${colorScheme}.png`),
      })
    }
    await page.emulateMedia({ colorScheme: "light" })
    await choice.click()
    await page.getByRole("option", { name: "Off" }).click()
    await expect(section).toContainText("Devices keep nothing.")
    await expect.poll(() => keptOn(phone)).toMatchObject(nothing)
    await context.setOffline(true)
    await phone.reload()
    await expect(
      phone.getByRole("heading", { name: "Can't reach Studio" })
    ).toBeVisible()
    await context.setOffline(false)
    await expect(phone.getByRole("navigation", { name: "Main" })).toBeVisible({
      timeout: 20_000,
    })

    // On again, the phone signs itself out.
    await choice.click()
    await page.getByRole("option", { name: "1 day" }).click()
    await expect(choice).toContainText("1 day")
    await phone.reload()
    await keptAll(phone, chat)
    await phone.goto(`${origin}/e/${env}/settings/remote`)
    await phone.getByRole("button", { name: "Revoke Test iPhone" }).tap()
    await phone
      .getByRole("alertdialog")
      .getByRole("button", { name: "Revoke", exact: true })
      .tap()
    await expect(
      phone.getByRole("heading", { name: "Pair this device" })
    ).toBeVisible()
    await expect
      .poll(() => keptOn(phone))
      .toMatchObject({ ...nothing, shell: false })

    // Paired again, it keeps copies anew, with a draft; the host revokes it while it is away.
    const code = await pairingCode(page)
    await pair(page, phone, origin, code, "Second iPhone")
    await phone.getByRole("button", { name: "Not now" }).click()
    await expect(phone.getByRole("navigation", { name: "Main" })).toBeVisible()
    await keptAll(phone, chat)
    await context.setOffline(true)
    await phone.goto(`${origin}/e/${env}/chats/${chat}`)
    await expect(banner(phone)).toBeVisible()
    await phone
      .getByRole("textbox", { name: "Message" })
      .fill("Never to be sent")
    await expect
      .poll(() => phone.evaluate(() => JSON.stringify(localStorage)))
      .toContain("Never to be sent")
    await page.reload()
    await page.getByRole("button", { name: "Revoke Second iPhone" }).click()
    await page
      .getByRole("alertdialog")
      .getByRole("button", { name: "Revoke", exact: true })
      .click()
    await context.setOffline(false)
    await expect(
      phone.getByRole("heading", { name: "Pair this device" })
    ).toBeVisible({ timeout: 20_000 })
    await expect
      .poll(() => keptOn(phone))
      .toMatchObject({ ...nothing, shell: false })
    expect(
      await phone.evaluate(
        () => JSON.stringify(localStorage) + JSON.stringify(sessionStorage)
      )
    ).not.toContain("Never to be sent")
    expect((await fetchIn(phone, "/api/environments")).status).toBe(401)
  } finally {
    await phoneBrowser.close()
    await cleanUp(api)
  }
})

test("on the host, the page opens while Studio isn't running and goes on by itself", async ({
  browser,
  session,
  studio,
  env,
}, info) => {
  test.setTimeout(120_000)
  // A context of its own: the tests' pages run without the worker.
  const context = await browser.newContext({
    storageState: session,
    baseURL: studio.url,
  })
  try {
    const page = await context.newPage()
    await page.goto(`/e/${env}`)
    await expect(page.getByRole("main")).toBeVisible()
    await expect
      .poll(() => page.evaluate(async () => !!(await caches.match("/"))), {
        timeout: 40_000,
      })
      .toBe(true)
    await context.setOffline(true)
    await page.reload()
    await expect(
      page.getByRole("heading", { name: "Studio isn't running" })
    ).toBeVisible()
    await page.screenshot({ path: info.outputPath("not-running.png") })
    // Only a paired device keeps copies.
    expect(
      await page.evaluate(async () =>
        (await indexedDB.databases()).map((d) => d.name)
      )
    ).not.toContain("studio-offline")
    await context.setOffline(false)
    await expect(
      page.getByRole("heading", { name: "Home", level: 1 })
    ).toBeAttached({ timeout: 20_000 })

    // Studio is updated under the open page: it says so, and reloads only when asked to.
    const entry = await page.evaluate(
      () =>
        new URL(
          document.querySelector<HTMLScriptElement>(
            'script[type="module"][src^="/assets/"]'
          )!.src
        ).pathname
    )
    // The page listens for a new version 10 seconds after it loaded.
    await page.waitForTimeout(12_000)
    await page.evaluate(async (script) => {
      document.documentElement.dataset.mark = "not reloaded"
      await navigator.serviceWorker.register(
        `/api/e2e/next-sw.js?entry=${encodeURIComponent(script)}`,
        { scope: "/" }
      )
    }, entry)
    const updated = page.getByText("Studio was updated.")
    await expect(updated).toBeVisible({ timeout: 20_000 })
    await page.waitForTimeout(1000)
    await page.screenshot({ path: info.outputPath("updated.png") })
    const mark = page.locator("html[data-mark]")
    await expect(mark).toHaveCount(1)
    await page.getByRole("button", { name: "Reload" }).click()
    await expect(mark).toHaveCount(0)
    await expect(
      page.getByRole("heading", { name: "Home", level: 1 })
    ).toBeAttached()
    await expect(updated).toHaveCount(0)
    await expect
      .poll(() => page.evaluate(() => caches.keys()))
      .toEqual([expect.stringMatching(/^studio-shell-next/)])
  } finally {
    await context.close()
  }
})
