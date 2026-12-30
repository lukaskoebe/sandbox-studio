import type { Locator, Page, TestInfo, WebSocketRoute } from "@playwright/test"
import { addTeammate, expect, sandboxName, terminal, test } from "./fixtures"

// A terminal under a phone's fingers and keyboard, and what other apps share with Studio
// (docs/frontend.md#on-a-phone).
test.use({
  viewport: { width: 390, height: 844 },
  hasTouch: true,
  isMobile: true,
  deviceScaleFactor: 2,
})

type Api = Parameters<typeof addTeammate>[0]

async function computer(api: Api, env: string, what: string) {
  const name = `${what} ${Math.random().toString(36).slice(2, 8)}`
  const tm = await addTeammate(api, env, name)
  const box = sandboxName(what.toLowerCase())
  const sb = await api.createSandbox(box, tm)
  await api.guestReady(sb)
  await api.json("POST", `/api/environments/${env}/sandboxes/${sb}/chats`)
  return { name, tm, sb, box }
}

/** The middle of an element. */
async function middle(of: Locator) {
  const b = (await of.boundingBox())!
  return { x: b.x + b.width / 2, y: b.y + b.height / 2 }
}

/** Pictures in light and dark, in both styles, for a look at them before a release. */
async function pictures(
  page: Page,
  info: TestInfo,
  name: string,
  styles = ["pixel", "quiet"]
) {
  for (const style of styles)
    for (const scheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme: scheme })
      await setStyle(page, style)
      await page.screenshot({
        path: info.outputPath(`${name}-${style}-${scheme}.png`),
        animations: "disabled",
      })
    }
  await page.emulateMedia({ colorScheme: null })
}

const setStyle = (page: Page, style: string) =>
  page.evaluate((s) => {
    document.documentElement.dataset.style = s
  }, style)

async function finger(page: Page) {
  const cdp = await page.context().newCDPSession(page)
  const touch = (
    type: "touchStart" | "touchMove" | "touchEnd",
    at?: { x: number; y: number }
  ) =>
    cdp.send("Input.dispatchTouchEvent", { type, touchPoints: at ? [at] : [] })
  return { cdp, touch }
}

test("a phone's keyboard types and corrects words in a terminal once", async ({
  page,
  api,
  env,
}) => {
  const { tm } = await computer(api, env, "Typing")
  await page.goto(`/e/${env}/teammates/${tm}?tab=terminal`)
  const term = terminal(page)
  await expect(term.rows).toContainText("$")
  await page.locator(".xterm").filter({ visible: true }).click()
  const { cdp } = await finger(page)
  const compose = (text: string, over?: [number, number]) =>
    cdp.send("Input.imeSetComposition", {
      text,
      selectionStart: text.length,
      selectionEnd: text.length,
      ...(over ? { replacementStart: over[0], replacementEnd: over[1] } : {}),
    })
  for (const w of ["e", "ec", "ecjo"]) await compose(w)
  // The keyboard's suggestion takes the word's place, and it goes on after it.
  await page.keyboard.insertText("echo ")
  for (const w of ["t", "tw", "twcie"]) await compose(w)
  await page.keyboard.insertText("twice-not")
  await page.keyboard.press("Enter")
  await expect(term.line("twice-not")).toHaveCount(1)
  await expect(term.rows).toContainText("$ echo twice-not")
  await expect(term.rows).not.toContainText("echo echo")
})

test("a held arrow key goes on until the finger leaves", async ({
  page,
  api,
  env,
}) => {
  const { tm } = await computer(api, env, "Arrows")
  await page.goto(`/e/${env}/teammates/${tm}?tab=terminal`)
  const term = terminal(page)
  await expect(term.rows).toContainText("$")
  await page.locator(".xterm").filter({ visible: true }).click()
  const { touch } = await finger(page)
  const left = page.getByRole("button", { name: "Arrow left" })
  const presses = async () =>
    // The fake shell shows a key it doesn't know.
    ((await term.rows.textContent()) ?? "").split("[D").length - 1

  await left.tap()
  await expect.poll(presses).toBe(1)
  await touch("touchStart", await middle(left))
  await expect.poll(presses).toBeGreaterThan(5)
  await touch("touchEnd")
  await page.waitForTimeout(200)
  const after = await presses()
  await page.waitForTimeout(500)
  expect(await presses()).toBe(after)
})

test("a finger selects a terminal's text, moves its ends and copies it", async ({
  page,
  api,
  env,
  context,
}, info) => {
  await context.grantPermissions(["clipboard-read", "clipboard-write"])
  const { tm } = await computer(api, env, "Select")
  await page.goto(`/e/${env}/teammates/${tm}?tab=terminal`)
  const term = terminal(page)
  await term.run("echo pick this/word.ts now")
  const line = term.line("pick this/word.ts now")
  await expect(line).toHaveCount(1)
  // The program takes the mouse from here on, as tmux does.
  await term.run(`printf '\\e[?1000h\\e[?1006h'`)
  await expect(term.rows).toContainText(/1006h'\s*agent@/)
  // Where a character of the line is.
  const at = (n: number) =>
    line.evaluate((el, n) => {
      const walk = document.createTreeWalker(el, NodeFilter.SHOW_TEXT)
      let left = n
      for (let t = walk.nextNode(); t; t = walk.nextNode()) {
        const length = t.textContent!.length
        if (left < length) {
          const r = document.createRange()
          r.setStart(t, left)
          r.setEnd(t, left + 1)
          const b = r.getBoundingClientRect()
          return { x: b.x + b.width / 2, y: b.y + b.height / 2 }
        }
        left -= length
      }
      throw new Error("not there")
    }, n)
  const { touch } = await finger(page)
  const bar = page.getByRole("toolbar", { name: "Selected text" })
  const copied = () => page.evaluate(() => navigator.clipboard.readText())

  await touch("touchStart", await at(8))
  await expect(bar).toBeVisible()
  await touch("touchEnd")
  await expect(bar).toBeVisible()
  await pictures(page, info, "selected", ["pixel"])
  await bar.getByRole("button", { name: "Copy" }).tap()
  await expect.poll(copied).toBe("this/word.ts")
  await expect(bar).toBeHidden()
  // tmux would have taken a click.
  await expect(term.rows).not.toContainText("[<0;")

  // The other style may give the terminal another size, which ends a selection.
  await setStyle(page, "quiet")
  await page.waitForTimeout(500)
  // The finger goes on to the line's start, and a handle takes the rest of the line.
  await touch("touchStart", await at(8))
  await expect(bar).toBeVisible()
  await touch("touchMove", await at(3))
  await touch("touchMove", await at(0))
  await touch("touchEnd")
  // Both handles are within the screen, also at the first column.
  const first = (await page.locator("[data-handle=start]").boundingBox())!
  expect(first.x).toBeGreaterThanOrEqual(0)
  const handle = page.locator("[data-handle=end]")
  const from = await middle(handle)
  const end = await at(20)
  const was = await at(16)
  await touch("touchStart", from)
  for (const part of [0.5, 1])
    await touch("touchMove", {
      x: from.x + (end.x - was.x) * part,
      y: from.y,
    })
  await touch("touchEnd")
  await pictures(page, info, "handles", ["quiet"])
  await bar.getByRole("button", { name: "Copy" }).tap()
  await expect.poll(copied).toBe("pick this/word.ts now")

  // A tap elsewhere in the terminal ends a selection.
  await touch("touchStart", await at(8))
  await expect(bar).toBeVisible()
  await touch("touchEnd")
  await touch("touchStart", await middle(page.locator(".xterm:visible")))
  await touch("touchEnd")
  await expect(bar).toBeHidden()
})

test("a selection stays when the program, the browser or the keyboard gets in its way", async ({
  page,
  api,
  env,
  context,
}) => {
  await context.grantPermissions(["clipboard-read", "clipboard-write"])
  const { tm } = await computer(api, env, "Keep")
  let socket: WebSocketRoute | undefined
  await page.routeWebSocket(/\/attach\?/, (ws) => {
    socket = ws
    ws.connectToServer()
  })
  await page.goto(`/e/${env}/teammates/${tm}?tab=terminal`)
  const term = terminal(page)
  await term.run("echo keep-this-word")
  const line = term.line("keep-this-word")
  await expect(line).toHaveCount(1)
  // The program follows the mouse's every move.
  await term.run(`printf '\\e[?1003h\\e[?1006h'`)
  await expect(term.rows).toContainText(/1006h'\s*agent@/)
  const box = (await line.boundingBox())!
  const at = { x: box.x + 30, y: box.y + box.height / 2 }
  const { touch } = await finger(page)
  const bar = page.getByRole("toolbar", { name: "Selected text" })
  await touch("touchStart", at)
  await expect(bar).toBeVisible()
  // Chrome on Android makes a mouse move of a long press.
  await line.evaluate((el, at) => {
    el.dispatchEvent(
      new MouseEvent("mousemove", {
        clientX: at.x,
        clientY: at.y,
        bubbles: true,
        cancelable: true,
      })
    )
  }, at)
  await touch("touchEnd")
  await expect(bar).toBeVisible()
  // It asks for the mouse again, and writes on.
  socket!.send(Buffer.from("\x1b[?1003h\x1b[?1006hasked-again"))
  await expect(term.rows).toContainText("asked-again")
  await expect(bar).toBeVisible()
  // The keyboard takes a part of the screen.
  const size = page.viewportSize()!
  await page.setViewportSize({ width: size.width, height: size.height - 250 })
  await page.waitForTimeout(300)
  await expect(bar).toBeVisible()
  await bar.getByRole("button", { name: "Copy" }).tap()
  await expect
    .poll(() => page.evaluate(() => navigator.clipboard.readText()))
    .toBe("keep-this-word")
  await expect(bar).toBeHidden()
  await page.setViewportSize(size)

  // Typing ends one.
  const again = (await line.boundingBox())!
  await touch("touchStart", {
    x: again.x + 30,
    y: again.y + again.height / 2,
  })
  await expect(bar).toBeVisible()
  await touch("touchEnd")
  await page.locator(".xterm-helper-textarea:visible").first().focus()
  await page.keyboard.press("a")
  await expect(bar).toBeHidden()
})

test("a tapped address opens, whole also when the program broke it over rows", async ({
  page,
  api,
  env,
  context,
}) => {
  await context.route("https://links.example/**", (r) =>
    r.fulfill({ contentType: "text/html", body: "<p>there</p>" })
  )
  const { tm } = await computer(api, env, "Links")
  let socket: WebSocketRoute | undefined
  await page.routeWebSocket(/\/attach\?/, (ws) => {
    socket = ws
    ws.connectToServer()
  })
  await page.goto(`/e/${env}/teammates/${tm}?tab=terminal`)
  const term = terminal(page)
  await expect(term.rows).toContainText("$")
  // As Codex does: it follows the mouse's every move and draws the screen itself.
  const draw = (text: string) =>
    socket!.send(Buffer.from(`\x1b[?1003h\x1b[?1006h\x1b[H\x1b[2J${text}`))
  draw("nothing here yet\r\n")
  const line = page.locator(".xterm-rows:visible > div").first()
  await expect(line).toContainText("nothing here yet")
  const { touch } = await finger(page)
  const tap = async (row: number, column: number) => {
    const b = (await page
      .locator(".xterm-rows:visible > div")
      .nth(row)
      .boundingBox())!
    await touch("touchStart", { x: b.x + column * 8, y: b.y + b.height / 2 })
    await touch("touchEnd")
  }
  // The same row was tapped before the link stood there.
  await tap(0, 2)
  draw("see https://links.example/one now\r\n")
  await expect(line).toContainText("links.example/one")
  const popup = page.waitForEvent("popup")
  await tap(0, 12)
  const one = await popup
  await expect(one).toHaveURL("https://links.example/one")
  await one.close()
  await page.bringToFront()

  // The screen's width decides where a program breaks the address.
  const cols = await line.evaluate((el) => {
    const cell = document.createRange()
    const text = document.createTreeWalker(el, NodeFilter.SHOW_TEXT).nextNode()!
    cell.setStart(text, 0)
    cell.setEnd(text, 1)
    return Math.floor(
      el.getBoundingClientRect().width / cell.getBoundingClientRect().width
    )
  })
  const url = `https://links.example/${"long-path/".repeat(8)}end`
  const wide = cols - 4
  const parts = url.match(new RegExp(`.{1,${wide}}`, "g"))!
  expect(parts.length).toBeGreaterThan(1)
  draw(parts.map((p) => `  ${p}`).join("\r\n") + "\r\n")
  await expect(line).toContainText("links.example/long-path")
  await tap(1, 5)
  const offer = page.getByRole("group", { name: "Open a page" })
  await expect(offer).toContainText("links.example")
  const second = page.waitForEvent("popup")
  await offer.getByRole("button", { name: "Open", exact: true }).tap()
  await expect(await second).toHaveURL(url)
})

test("a terminal whose connection went silent while the page was away connects again", async ({
  page,
  api,
  env,
}) => {
  const { tm } = await computer(api, env, "Stale")
  let silent = false
  const sockets: WebSocketRoute[] = []
  await page.routeWebSocket(/\/attach\?/, (ws) => {
    const n = sockets.push(ws)
    const server = ws.connectToServer()
    // The first one is cut without a word, as by a phone that put the page away.
    const cut = () => silent && n === 1
    ws.onMessage((m) => {
      if (!cut()) server.send(m)
    })
    server.onMessage((m) => {
      if (!cut()) ws.send(m)
    })
  })
  await page.goto(`/e/${env}/teammates/${tm}?tab=terminal`)
  const term = terminal(page)
  await term.run("echo before")
  await expect(term.line("before")).toHaveCount(1)
  const back = () =>
    page.evaluate(() => document.dispatchEvent(new Event("visibilitychange")))

  // A connection that answers stays.
  await back()
  await page.waitForTimeout(3000)
  expect(sockets).toHaveLength(1)

  silent = true
  await back()
  await expect.poll(() => sockets.length, { timeout: 8000 }).toBe(2)
  await term.run("echo after")
  await expect(term.line("after")).toHaveCount(1)
})

test("what another app shares goes to a teammate, a computer's files or its terminal", async ({
  page,
  api,
  env,
}, info) => {
  const { name, tm, sb, box } = await computer(api, env, "Share")
  // The fake computer takes no uploads.
  const uploads: string[] = []
  await page.route(/\/sandboxes\/[^/]+\/(files|pastes)\?/, (route) => {
    const r = route.request()
    if (r.method() !== "POST") return route.fallback()
    const url = new URL(r.url())
    uploads.push(`${url.pathname.split("/").slice(-2).join("/")}${url.search}`)
    return route.fulfill({
      status: 201,
      json: { path: "/tmp/shot-1.png", name: "shot 1.png", size: 70 },
    })
  })
  // As the service worker leaves it; the tests' pages have none.
  const share = async (text = "Look at this") => {
    await page.goto(`/e/${env}`)
    await page.evaluate(async (text) => {
      const cache = await caches.open("studio-shared")
      const headers = { "Content-Type": "image/png", "X-Name": "shot%201.png" }
      const png = Uint8Array.from(
        atob(
          "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=="
        ),
        (c) => c.charCodeAt(0)
      )
      await cache.put("/__shared/0", new Response(png, { headers }))
      const info = {
        title: "",
        text,
        url: "",
        files: 1,
        at: Date.now(),
      }
      await cache.put("/__shared/info", new Response(JSON.stringify(info)))
    }, text)
    await page.goto("/share")
    await expect(page.getByText(text)).toBeVisible()
  }
  await share(`https://example.com/${"a-long-address/".repeat(30)}`)
  await pictures(page, info, "share-long")
  await page.setViewportSize({ width: 1280, height: 900 })
  await pictures(page, info, "share-wide")
  await page.setViewportSize({ width: 390, height: 844 })
  expect(
    await page.evaluate(
      () => document.documentElement.scrollWidth - window.innerWidth
    )
  ).toBeLessThanOrEqual(0)
  await share()
  await pictures(page, info, "share")
  await page
    .getByRole("region", { name: "New thread with" })
    .getByRole("button", { name })
    .tap()
  await expect(page).toHaveURL(new RegExp(`/teammates/${tm}`))
  await expect(page.getByText("Look at this")).toBeVisible()
  await expect(
    page.getByRole("button", { name: "Remove shot 1.png" })
  ).toBeVisible()

  // It was taken: nothing is left to share.
  await page.goto("/share")
  await expect(page.getByText("Nothing is waiting here.")).toBeVisible()

  await share()
  await page
    .getByRole("region", { name: "Files of a computer" })
    .getByRole("button", { name: box })
    .tap()
  await expect(
    page.getByText(`Saved shot 1.png in /workspace on ${box}`)
  ).toBeVisible()
  await expect(page).toHaveURL(new RegExp(`computer=${sb}`))
  expect(uploads).toEqual([`${sb}/files?path=&name=shot+1.png&conflict=keep`])

  await share()
  await page
    .getByRole("region", { name: "A terminal's input" })
    .getByRole("button", { name: box })
    .tap()
  await expect(terminal(page).rows).toContainText("Look at this")
  await expect(terminal(page).rows).toContainText("/tmp/shot-1.png")
  expect(uploads.at(-1)).toMatch(new RegExp(`^${sb}/pastes\\?`))
})
