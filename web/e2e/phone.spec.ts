import type { Page, TestInfo } from "@playwright/test"
import {
  addTeammate,
  approvals,
  approvalsButton,
  expect,
  sandboxName,
  terminal,
  test,
  type Api,
} from "./fixtures"

// Studio on a phone (docs/frontend.md#on-a-phone): the bar at the bottom, a thread's own bar
// with the computer's tabs, and a finger in a teammate's browser.
test.use({
  viewport: { width: 390, height: 844 },
  hasTouch: true,
  isMobile: true,
  deviceScaleFactor: 2,
})

/** What the fake browser got from its live views: its last 50 messages. */
type FakeBrowser = {
  browser?: {
    inputs: { eventType?: string; button?: string; deltaY?: number }[]
  }
}

const picture = (page: Page, info: TestInfo, name: string) =>
  page.screenshot({
    path: info.outputPath(`${name}.png`),
    animations: "disabled",
  })

const bar = (page: Page) => page.getByRole("navigation", { name: "Main" })
const dock = (page: Page) =>
  page.getByRole("navigation", { name: "This thread" })

/** Nothing on the page is wider than the phone. */
const fits = async (page: Page) =>
  expect(
    await page.evaluate(
      () => document.documentElement.scrollWidth - window.innerWidth
    )
  ).toBeLessThanOrEqual(0)

async function worker(api: Api, env: string, what: string) {
  const name = `${what} ${Math.random().toString(36).slice(2, 8)}`
  const tm = await addTeammate(api, env, name)
  const computer = sandboxName(what.toLowerCase())
  const sb = await api.createSandbox(computer, tm)
  await api.guestReady(sb)
  return { name, tm, sb, computer }
}

test("the bar goes to Home, the threads, the computers and everything else", async ({
  page,
  api,
  env,
}, info) => {
  const { name, sb, computer } = await worker(api, env, "Bar")
  await addTeammate(
    api,
    env,
    `Second ${Math.random().toString(36).slice(2, 8)}`
  )
  await api.json("POST", `/api/environments/${env}/sandboxes/${sb}/chats`)

  await page.goto(`/e/${env}`)
  await expect(bar(page)).toBeVisible()
  await expect(bar(page).getByRole("link", { name: /^Home/ })).toHaveAttribute(
    "aria-current",
    "page"
  )
  await picture(page, info, "home")

  // Threads are rows that name the teammate and the computer, within the phone's width.
  await bar(page).getByRole("link", { name: "Threads" }).tap()
  await expect(page).toHaveURL(new RegExp(`/e/${env}/chats`))
  const row = page
    .getByRole("main")
    .getByRole("listitem")
    .filter({ hasText: name })
  await expect(row).toContainText(computer)
  await fits(page)
  await picture(page, info, "threads")
  // The filters leave the threads that wait, or work.
  await page.getByRole("button", { name: /^Working/ }).tap()
  await expect(row).toHaveCount(0)
  await page.getByRole("button", { name: "All", exact: true }).tap()
  await expect(row).toBeVisible()

  await bar(page).getByRole("link", { name: "Computers" }).tap()
  await expect(page).toHaveURL(new RegExp(`/e/${env}/computers`))

  // More is a page: the teammates as faces, then the environment's pages. What it opens goes
  // back to it.
  const more = bar(page).getByRole("link", { name: "More" })
  await more.tap()
  await expect(page).toHaveURL(new RegExp(`/e/${env}/more`))
  await expect(more).toHaveAttribute("aria-current", "page")
  await expect(
    page
      .getByRole("region", { name: "Teammates" })
      .getByRole("link", { name: new RegExp(name) })
  ).toBeVisible()
  await fits(page)
  await picture(page, info, "more")
  const header = page.getByRole("navigation", { name: "Where you are" })
  await page
    .getByRole("region", { name: "Environment" })
    .getByRole("link", { name: "Secrets" })
    .tap()
  await expect(page).toHaveURL(new RegExp(`/e/${env}/(settings/)?secrets`))
  await picture(page, info, "secrets")
  await header.getByRole("button", { name: "Back" }).tap()
  await expect(page).toHaveURL(new RegExp(`/e/${env}/more`))
  await page.getByRole("button", { name: "Add a teammate" }).tap()
  await expect(page.getByRole("dialog")).toBeVisible()
  await page.keyboard.press("Escape")
  await expect(page.getByRole("dialog")).toHaveCount(0)

  // Settings is the list of its sections there, and a section's Back leads to the list.
  await page
    .getByRole("region", { name: "Environment" })
    .getByRole("link", { name: "Settings" })
    .tap()
  await expect(page).toHaveURL(new RegExp(`/e/${env}/settings$`))
  const section = page.getByRole("main").getByRole("link", {
    name: "Runtime",
  })
  await expect(section).toBeVisible()
  await picture(page, info, "settings")
  await section.tap()
  await expect(page).toHaveURL(/settings\/runtime/)
  await picture(page, info, "runtime")
  await header.getByRole("button", { name: "Back" }).tap()
  await expect(section).toBeVisible()
  await header.getByRole("button", { name: "Back" }).tap()
  await expect(page).toHaveURL(new RegExp(`/e/${env}/more`))

  // The plus asks who should do it, and that teammate's composer takes the words.
  await bar(page).getByRole("button", { name: "New thread" }).tap()
  await expect(
    page.getByRole("dialog", { name: "Who should do it?" })
  ).toBeVisible()
  await picture(page, info, "new-thread")
})

test("a thread's bar switches between the chat and the computer", async ({
  page,
  api,
  env,
}, info) => {
  await api.dismissApprovals()
  const { tm, sb, computer } = await worker(api, env, "Dock")
  const chat = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/sandboxes/${sb}/chats`
  ))!
  await page.goto(`/e/${env}/teammates/${tm}?thread=${chat.id}`)
  const message = page
    .getByRole("main")
    .getByRole("textbox", { name: "Message" })
  await expect(message).toBeVisible()
  await expect(bar(page)).toHaveCount(0)
  const tab = (name: string | RegExp) =>
    dock(page).getByRole("button", { name })
  await expect(tab("Chat")).toHaveAttribute("aria-pressed", "true")
  await picture(page, info, "thread")

  const screen = page.getByRole("region", { name: `${computer}'s screen` })
  await tab("Terminal").tap()
  await expect(screen).toBeVisible()
  await expect(screen.getByRole("heading", { name: "Terminal" })).toBeVisible()
  await expect(tab("Terminal")).toHaveAttribute("aria-pressed", "true")
  await picture(page, info, "terminal")

  await tab(/^Changes/).tap()
  await expect(screen.getByRole("heading", { name: "Changes" })).toBeVisible()
  await picture(page, info, "changes")

  // Details has no button of its own.
  await tab("More").tap()
  await page.getByRole("menuitem", { name: "Details" }).tap()
  await expect(tab("Details")).toBeVisible()
  await expect(screen.getByRole("heading", { name: "Details" })).toBeVisible()

  // Chat, and the phone's Back after a tab, show the chat again.
  await tab("Chat").tap()
  await expect(screen).toHaveCount(0)
  await expect(message).toBeVisible()
  await tab("Files").tap()
  await expect(screen).toBeVisible()
  await page.goBack()
  await expect(screen).toHaveCount(0)
  await expect(tab("Chat")).toHaveAttribute("aria-pressed", "true")

  // So does the header's Back, which then leaves the thread.
  await tab("Files").tap()
  await expect(screen).toBeVisible()
  await picture(page, info, "files")
  await page.getByRole("button", { name: "Back" }).tap()
  await expect(screen).toHaveCount(0)
  await expect(message).toBeVisible()
  await expect(page).toHaveURL(new RegExp(`thread=${chat.id}`))

  // A request whose card the open computer hides is a tap away, in the header.
  await tab("Terminal").tap()
  const host = `dock-${Math.random().toString(36).slice(2, 8)}.example.org`
  await api.connect(sb, host)
  await approvalsButton(page).tap()
  await expect(
    approvals(page).getByTestId("approval-card").filter({ hasText: host })
  ).toBeVisible()
  await picture(page, info, "request")
  await api.dismissApprovals()
})

test("Back leaves a thread and a home that a push was reviewed over", async ({
  page,
  api,
  env,
}, info) => {
  await api.dismissApprovals()
  const { tm, sb } = await worker(api, env, "Pushes")
  const chat = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/sandboxes/${sb}/chats`
  ))!
  const name = `up-${Math.random().toString(36).slice(2, 8)}`
  const host = `${name}.example.com`
  await api.createUpstream(`${host}/team/app`)
  await api.json("POST", `/api/environments/${env}/forges`, {
    name,
    kind: "forgejo",
    baseUrl: `https://${host}`,
    token: "e2e-forge-token",
  })
  const pushed = await api.push(sb, {
    url: `https://git.studio.internal/${name}/team/app.git`,
    branch: "feature/a-fairly-long-branch-name",
    from: "main",
    file: "hello.txt",
    content: "hello\n",
    message:
      "Say hello to everyone who opens the page, with a title longer than its line",
  })
  expect(pushed.error, pushed.output).toBeUndefined()
  const review = /approval (\S+)\)/.exec(pushed.output)![1]

  const header = page.getByRole("navigation", { name: "Where you are" })
  const back = header.getByRole("button", { name: "Back" })
  const pane = page.getByTestId("git-review")

  // From a thread: the request is in the header's count.
  await page.goto(`/e/${env}/chats`)
  await expect(header).toContainText("Threads")
  await page.getByRole("main").locator(`a[href*="${chat.id}"]`).first().tap()
  await expect(dock(page)).toBeVisible()
  await approvalsButton(page).tap()
  await approvals(page)
    .getByRole("button", { name: /^Review/ })
    .first()
    .tap()
  await expect(pane).toBeVisible()
  await expect(page).toHaveURL(new RegExp(`review=${review}`))

  // The decision takes a line per choice and a row of buttons, all within the phone, and leaves
  // the diff most of the height; opened, it scrolls rather than push the diff away.
  const decision = pane.getByRole("group", { name: "Decision" })
  const inside = async () => {
    const box = (await decision.boundingBox())!
    for (const b of await decision.getByRole("button").all()) {
      const r = (await b.boundingBox())!
      expect(r.x).toBeGreaterThanOrEqual(box.x)
      expect(r.x + r.width).toBeLessThanOrEqual(box.x + box.width)
    }
    expect(box.x + box.width).toBeLessThanOrEqual(390)
    expect(box.y + box.height).toBeLessThanOrEqual(844)
    return box.height
  }
  await expect(
    decision.getByRole("button", { name: "Push and open PR" })
  ).toBeVisible()
  expect(await inside()).toBeLessThan(170)
  // The one commit's id stays on one line beside its long title, which gives way.
  const sha = pane.getByText(/^[0-9a-f]{10}$/).first()
  expect((await sha.boundingBox())!.height).toBeLessThan(24)
  await fits(page)
  await picture(page, info, "push")
  await decision.getByRole("button", { name: "Edit the pull request" }).tap()
  await expect(
    decision.getByRole("textbox", { name: "Pull request title" })
  ).toBeVisible()
  await decision.getByRole("button", { name: "Add a note" }).tap()
  await inside()
  await fits(page)
  await picture(page, info, "push-open")
  // With the room for it the lines are one, under the opened ones.
  await page.setViewportSize({ width: 1600, height: 900 })
  await expect(decision).toBeVisible()
  await picture(page, info, "push-open-wide")
  await decision.getByRole("button", { name: "Hide the note" }).click()
  await decision.getByRole("button", { name: "Edit the pull request" }).click()
  const wide = (await decision.boundingBox())!
  expect(wide.height).toBeLessThan(110)
  await picture(page, info, "push-wide")
  await page.setViewportSize({ width: 1280, height: 800 })
  await picture(page, info, "push-1280")
  await page.setViewportSize({ width: 390, height: 844 })

  // Chat shows the chat, and Changes the push again.
  const chatTab = dock(page).getByRole("button", { name: "Chat" })
  await chatTab.tap()
  await expect(pane).toHaveCount(0)
  await dock(page)
    .getByRole("button", { name: /^Changes/ })
    .tap()
  await expect(pane).toBeVisible()
  // Back over the push shows the chat, then leaves it.
  await back.tap()
  await expect(pane).toHaveCount(0)
  await expect(chatTab).toHaveAttribute("aria-pressed", "true")
  await back.tap()
  await expect(page).toHaveURL(new RegExp(`/e/${env}/chats$`))

  // A file opened from a chat keeps its place the same way.
  await page.goto(
    `/e/${env}/teammates/${tm}?thread=${chat.id}&tab=files&file=README.md`
  )
  await expect(dock(page)).toBeVisible()
  await chatTab.tap()
  await expect(chatTab).toHaveAttribute("aria-pressed", "true")
  await back.tap()
  await expect(page).toHaveURL(new RegExp(`/e/${env}/chats$`))

  // From Home, with no thread: the header's switch shows the teammate's home, which has the bar
  // of every page, and Back leads to Home.
  await page.goto(`/e/${env}`)
  await page
    .getByRole("main")
    .getByRole("button", { name: /^Review/ })
    .first()
    .tap()
  await expect(pane).toBeVisible()
  await expect(bar(page)).toHaveCount(0)
  await page.getByRole("button", { name: "Desk only" }).tap()
  await expect(pane).toHaveCount(0)
  await expect(bar(page)).toBeVisible()
  await back.tap()
  await expect(page).toHaveURL(new RegExp(`/e/${env}$`))
  await api.dismissApprovals()
})

test("a computer that hangs while it starts can be stopped from its thread", async ({
  page,
  api,
  env,
}, info) => {
  const { tm, sb, computer } = await worker(api, env, "Hang")
  const chat = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/sandboxes/${sb}/chats`
  ))!
  // Running, while its agent doesn't answer yet.
  const list = `/api/environments/${env}/sandboxes`
  await page.route(
    (url) => url.pathname === list,
    async (route) => {
      if (route.request().method() !== "GET") return route.fallback()
      const response = await route.fetch()
      const all = (await response.json()) as { id: string; agent?: unknown }[]
      for (const s of all) if (s.id === sb) delete s.agent
      await route.fulfill({ response, json: all })
    }
  )
  await page.goto(`/e/${env}/teammates/${tm}?thread=${chat.id}&tab=terminal`)
  await page.getByRole("button", { name: `More for ${computer}` }).tap()
  const stop = page.getByRole("menuitem", { name: "Stop", exact: true })
  await expect(stop).toBeVisible()
  await fits(page)
  await picture(page, info, "booting-menu")
  await stop.tap()
  await expect
    .poll(
      async () =>
        (await api.json<{ id: string; status: string }[]>("GET", list))!.find(
          (s) => s.id === sb
        )?.status
    )
    .toBe("stopped")
  // The page still asks as the test ends, which would take the answer away.
  await page.unrouteAll({ behavior: "ignoreErrors" })
})

test("turned to its side on the list of settings, a phone shows the first of them", async ({
  page,
  env,
}, info) => {
  await page.goto(`/e/${env}/settings`)
  await expect(page.getByRole("link", { name: "General" })).toBeVisible()
  await page.setViewportSize({ width: 844, height: 390 })
  await expect(page).toHaveURL(new RegExp(`/e/${env}/settings/general$`))
  await expect(page.getByRole("main")).toContainText("General")
  await picture(page, info, "settings-on-its-side")
})

test("a finger taps and scrolls the teammate's browser, and moves a pointer", async ({
  page,
  api,
  env,
}, info) => {
  const { name, tm } = await worker(api, env, "Finger")
  const base = `/api/environments/${env}/teammates/${tm}/browser`
  await api.startBrowser(base)
  await page.goto(`/e/${env}/teammates/${tm}?tab=browser`)
  const address = page.getByLabel("Browser address")
  await address.fill("https://example.com/login")
  await address.press("Enter")
  await expect(page.getByTitle(/^You're driving/)).toBeVisible()
  const canvas = page.getByLabel("Live view of the browser")
  const modes = page.getByRole("group", { name: "What your finger does" })
  await expect(modes.getByRole("button", { name: "Touch" })).toHaveAttribute(
    "aria-pressed",
    "true"
  )
  await address.blur()
  await page.waitForTimeout(400)

  const cdp = await page.context().newCDPSession(page)
  type Finger = { x: number; y: number }
  const touch = (type: "touchStart" | "touchMove" | "touchEnd", at: Finger[]) =>
    cdp.send("Input.dispatchTouchEvent", {
      type,
      touchPoints: at.map((p, id) => ({ ...p, id })),
    })
  const inputs = async () =>
    (await api.json<FakeBrowser>("GET", `/api/e2e/teammates/${tm}/browser`))!
      .browser!.inputs
  const middle = async (of = canvas) => {
    const b = (await of.boundingBox())!
    return { x: b.x + b.width / 2, y: b.y + b.height / 2 }
  }
  const slide = async (from: Finger, by: Finger) => {
    await touch("touchStart", [from])
    for (let i = 1; i <= 5; i++)
      await touch("touchMove", [
        { x: from.x + (by.x * i) / 5, y: from.y + (by.y * i) / 5 },
      ])
    await touch("touchEnd", [])
  }

  // A tap is one click where it lands.
  const presses = async () =>
    (await inputs()).filter((i) => i.eventType === "mousePressed")
  let at = await middle()
  await touch("touchStart", [at])
  expect(await presses()).toHaveLength(0)
  await touch("touchEnd", [])
  await expect.poll(async () => (await presses()).length).toBe(1)

  // A slide turns the page's wheel against the finger, and presses nothing.
  at = await middle()
  await slide(at, { x: 0, y: -60 })
  await expect
    .poll(async () =>
      (await inputs()).some(
        (i) => i.eventType === "mouseWheel" && (i.deltaY ?? 0) > 10
      )
    )
    .toBe(true)
  expect((await presses()).length).toBeLessThanOrEqual(1)
  await picture(page, info, "touch")

  // Two fingers apart magnify the view, over the same room.
  const width = (await canvas.boundingBox())!.width
  at = await middle()
  await touch("touchStart", [
    { x: at.x - 20, y: at.y },
    { x: at.x + 20, y: at.y },
  ])
  for (const d of [30, 40, 60])
    await touch("touchMove", [
      { x: at.x - d, y: at.y },
      { x: at.x + d, y: at.y },
    ])
  await touch("touchEnd", [])
  await expect
    .poll(async () => (await canvas.boundingBox())!.width)
    .toBeGreaterThan(width * 2)
  const view = page.getByTestId("browser-view")
  expect(
    await view.evaluate((el) => [
      el.scrollWidth - el.clientWidth,
      el.scrollHeight - el.clientHeight,
    ])
  ).toEqual([0, 0])
  await picture(page, info, "magnified")
  at = await middle(view)
  await touch("touchStart", [
    { x: 60, y: at.y - 100 },
    { x: 330, y: at.y - 100 },
  ])
  await touch("touchMove", [
    { x: 180, y: at.y - 100 },
    { x: 210, y: at.y - 100 },
  ])
  await touch("touchEnd", [])
  await expect
    .poll(async () => Math.round((await canvas.boundingBox())!.width))
    .toBe(Math.round(width))

  // Pointer mode: sliding on the trackpad moves the pointer, and its button clicks there.
  // It takes the keyboard's place.
  await modes.getByRole("button", { name: "Pointer" }).tap()
  const pad = page.getByLabel("Trackpad")
  const arrow = page.getByTestId("page-pointer")
  await expect(arrow).toBeVisible()
  const before = (await arrow.boundingBox())!
  await slide(await middle(pad), { x: 40, y: 0 })
  await expect
    .poll(async () => (await arrow.boundingBox())!.x)
    .toBeGreaterThan(before.x + 30)
  await page.getByRole("button", { name: "Right-click" }).tap()
  await expect.poll(async () => (await presses()).at(-1)?.button).toBe("right")
  await picture(page, info, "pointer")
  await modes.getByRole("button", { name: "Touch" }).tap()
  await page.getByRole("button", { name: `Hand back to ${name}` }).tap()
})

test("a finger scrolls a terminal, which has the phone's size", async ({
  page,
  api,
  env,
}, info) => {
  const { sb, tm } = await worker(api, env, "Scroll")
  // The size in the terminal's address is from before the box changed.
  await page.addInitScript(() => {
    const Real = window.WebSocket
    window.WebSocket = class extends Real {
      constructor(url: string | URL, protocols?: string | string[]) {
        super(String(url).replace(/cols=\d+/, "cols=200"), protocols)
      }
    }
  })
  await api.json("POST", `/api/environments/${env}/sandboxes/${sb}/chats`)
  await page.goto(`/e/${env}/teammates/${tm}?tab=terminal`)
  const term = terminal(page)
  await term.run("stty size")
  await expect(term.rows).toContainText(/\d+ [2-6]\dagent/)
  await expect(term.rows).not.toContainText(" 200agent")

  // The program takes the mouse, as tmux does: the wheel turns against the finger.
  await term.run(`printf '\\e[?1000h\\e[?1006h'`)
  const box = (await page
    .locator(".xterm")
    .filter({ visible: true })
    .boundingBox())!
  const x = box.x + box.width / 2
  const y = box.y + box.height / 2
  const cdp = await page.context().newCDPSession(page)
  const slide = async (by: number) => {
    const touch = (type: string, points: { x: number; y: number }[]) =>
      cdp.send("Input.dispatchTouchEvent", {
        type: type as "touchStart",
        touchPoints: points,
      })
    await touch("touchStart", [{ x, y }])
    for (let i = 1; i <= 10; i++)
      await touch("touchMove", [{ x, y: y + (by * i) / 10 }])
    await touch("touchEnd", [])
  }
  await expect(term.rows).not.toContainText("[<6")
  await slide(120)
  await expect(term.rows).toContainText("[<64;")
  await expect(term.rows).not.toContainText("[<65;")
  await slide(-120)
  await expect(term.rows).toContainText("[<65;")
  await fits(page)
  await picture(page, info, "terminal")
})

test("a phone shows a computer's files over its whole width, and a file with its lines wrapped", async ({
  page,
  api,
  env,
}, info) => {
  const { sb, tm, computer } = await worker(api, env, "Files")
  await api.json("POST", `/api/environments/${env}/sandboxes/${sb}/chats`)
  await page.goto(`/e/${env}/teammates/${tm}?tab=files`)
  const screen = page.getByRole("region", { name: `${computer}'s screen` })
  const tree = screen.getByRole("tree", { name: "Workspace" })
  const item = (n: string) =>
    tree.getByRole("treeitem", { name: new RegExp(`^${n}( |$)`) })
  await expect(item("README\\.md")).toBeVisible()
  // Rows are as high as a finger, and the list is as wide as the phone.
  const row = (await item("README\\.md").boundingBox())!
  expect(row.height).toBeGreaterThanOrEqual(44)
  expect(row.width).toBeGreaterThan(330)
  await expect(
    screen.getByRole("button", { name: /^Upload into workspace/ })
  ).toBeVisible()
  await item("web").tap()
  await item("src").tap()
  await item("checkout").tap()
  await expect(
    screen.getByRole("button", { name: "Root: /workspace" })
  ).toBeVisible()
  await fits(page)
  await picture(page, info, "files")

  await item("coupon\\.ts").tap()
  const code = screen.locator("pre")
  await expect(code).toContainText("applyCoupon")
  await expect(tree).toHaveCount(0)
  const over = () =>
    code.evaluate((pre) => {
      const box = pre.closest("[data-slot=scroll-area-viewport]")!
      return box.scrollWidth - box.clientWidth
    })
  expect(await over()).toBeLessThanOrEqual(0)
  await picture(page, info, "file")
  const wrap = screen.getByRole("button", { name: "Wrap long lines" })
  await expect(wrap).toHaveAttribute("aria-pressed", "true")
  await wrap.tap()
  await expect.poll(over).toBeGreaterThan(0)

  // Back is the folder it was in, still open.
  await screen.getByRole("button", { name: "Back to the files" }).tap()
  await expect(item("coupon\\.ts")).toBeVisible()

  await screen.getByRole("combobox", { name: "Go to file" }).tap()
  await page.keyboard.type("readme")
  await screen
    .getByRole("listbox", { name: "Files to go to" })
    .getByRole("option")
    .first()
    .tap()
  await expect(code).toContainText("shop with coupons")
  await fits(page)
})
