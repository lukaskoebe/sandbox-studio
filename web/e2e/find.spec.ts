import { readFileSync } from "node:fs"
import { join } from "node:path"
import type { Page } from "@playwright/test"
import {
  addTeammate,
  approvals,
  browsing,
  expect,
  sandboxName,
  signInPage,
  test,
} from "./fixtures"

/** The texts a find has marked, all of them or the current one. */
const marked = (page: Page, name = "studio-find") =>
  page.evaluate(
    (name) =>
      Array.from(CSS.highlights.get(name) ?? [], (r) =>
        r instanceof Range ? r.toString() : ""
      ),
    name
  )

/** Waits until the find bar leaves the current match uncovered. */
const clear = (page: Page) =>
  expect
    .poll(() =>
      page.evaluate(() => {
        const [match] = CSS.highlights.get("studio-find-current") ?? []
        const bar = document.querySelector("[data-find-bar]")
        if (!(match instanceof Range) || !bar) return undefined
        return (
          match.getBoundingClientRect().top - bar.getBoundingClientRect().bottom
        )
      })
    )
    .toBeGreaterThan(0)

test("Ctrl+F finds in a chat, and in its earlier turns once they are loaded", async ({
  page,
  api,
  env,
}) => {
  await page.setViewportSize({ width: 1280, height: 640 })
  const teammate = await addTeammate(
    api,
    env,
    `Finder ${Math.random().toString(36).slice(2, 6)}`
  )
  const id = await api.createSandbox(sandboxName("find-chat"), teammate)
  await api.guestReady(id)
  const chat = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/sandboxes/${id}/chats`
  ))!
  await api.json("POST", `/api/e2e/chats/${chat.id}/turns`, { count: 45 })
  await page.goto(`/e/${env}/chats/${chat.id}`)
  const messages = page
    .getByRole("main")
    .getByRole("region", { name: "Messages" })
  await expect(messages.getByText("Answer 45", { exact: true })).toBeVisible()

  await messages.click()
  await page.keyboard.press("Control+f")
  const find = page.getByRole("textbox", { name: "Find in chat" })
  await expect(find).toBeFocused()
  await find.fill("answer 1")
  // 10 to 19 are loaded; 1 isn't yet.
  const bar = page.getByRole("search").filter({ has: find })
  await expect(bar).toContainText("of 10")
  expect(await marked(page)).toEqual(Array(10).fill("Answer 1"))
  await expect(bar).toContainText("5 earlier turns not loaded")
  await clear(page)
  await page.screenshot({ path: test.info().outputPath("find-chat.png") })

  await bar.getByRole("button", { name: "Search them too" }).click()
  await expect(bar).toContainText("of 11")
  await expect(bar).not.toContainText("not loaded")

  // Capitals count when asked to.
  await bar.getByRole("button", { name: "Match case" }).click()
  await expect(bar).toContainText("No results")
  await find.fill("Answer 12")
  await expect(bar).toContainText("1 of 1")
  await expect(
    messages.getByText("Answer 12", { exact: true })
  ).toBeInViewport()
  await clear(page)

  await find.press("Escape")
  await expect(find).toHaveCount(0)
  expect(await marked(page)).toEqual([])
})

test("Ctrl+F finds a line of a long diff that isn't drawn", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const suffix = Math.random().toString(36).slice(2, 8)
  const host = `forge-${suffix}.example.com`
  await api.createUpstream(`${host}/team/steps`)
  await api.json("POST", `/api/environments/${env}/forges`, {
    name: `up-${suffix}`,
    kind: "https",
    baseUrl: `https://${host}`,
    token: "e2e-forge-token",
  })
  const id = await api.createSandbox(sandboxName("find-diff"))
  await api.guestReady(id)
  await api.push(id, {
    url: `https://git.studio.internal/up-${suffix}/team/steps.git`,
    file: "steps.txt",
    content: Array.from({ length: 900 }, (_, i) => `step ${i} done\n`).join(""),
    message: "Many steps",
  })
  await page.goto(`/e/${env}`)
  await approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: "team/steps" })
    .getByRole("button", { name: "Review" })
    .click()
  const pane = page.getByTestId("git-review")
  const line = pane.locator("[data-line]")
  await expect(line.filter({ hasText: "step 0 done" })).toBeVisible()
  await expect(line.filter({ hasText: "step 777 done" })).toHaveCount(0)

  await line.filter({ hasText: "step 0 done" }).click()
  await page.keyboard.press("Control+f")
  const find = page.getByRole("textbox", { name: "Find in changes" })
  await find.fill("step 777")
  const bar = page.getByRole("search").filter({ has: find })
  await expect(bar).toContainText("1 of 1")
  await expect(line.filter({ hasText: "step 777 done" })).toBeInViewport()
  await expect
    .poll(() => marked(page, "studio-find-current"))
    .toEqual(["step 777"])
  await page.screenshot({ path: test.info().outputPath("find-diff.png") })

  // Enter goes round the matches, and Shift+Enter back.
  await find.fill("step 88")
  await expect(bar).toContainText("of 11")
  const at = async () =>
    Number(/(\d+) of 11/.exec((await bar.textContent()) ?? "")?.[1])
  const first = await at()
  await find.press("Enter")
  await expect.poll(at).toBe((first % 11) + 1)
  await find.press("Shift+Enter")
  await expect.poll(at).toBe(first)
})

test("Ctrl+F finds in the page the agents' browser shows, and takes the wheel", async ({
  page,
  api,
  env,
}) => {
  const { name, base } = await browsing(page, api, env)
  await signInPage(page, api, base)
  await page.getByRole("button", { name: `Hand back to ${name}` }).click()
  await expect(page.getByTitle(`${name} isn't using the browser`)).toBeVisible()

  await page.getByRole("button", { name: "Browser options" }).click()
  await page.getByRole("menuitem", { name: "Find in page" }).click()
  const find = page.getByRole("textbox", { name: "Find in page" })
  await expect(find).toBeFocused()
  await find.fill("sign in")
  const bar = page.getByRole("search").filter({ has: find })
  await expect(bar).toContainText("1 of 1")
  await expect(page.getByTitle(/^You're driving/)).toBeVisible()
  await page.screenshot({
    path: test.info().outputPath("find-browser.png"),
  })
  await find.fill("nowhere to be found")
  await expect(bar).toContainText("No results")
  await find.press("Escape")

  // While the user drives, the key is Studio's and not the page's.
  await page.locator("canvas").first().click()
  await page.keyboard.press("Control+f")
  await expect(find).toBeFocused()
  await expect(
    page.getByRole("button", { name: `Hand back to ${name}` })
  ).toBeVisible()
})

test("Ctrl+F finds on any other page", async ({ page, env }) => {
  await page.goto(`/e/${env}`)
  await expect(page.getByRole("main")).toBeVisible()
  await page.keyboard.press("Control+f")
  const find = page.getByRole("textbox", { name: "Find on this page" })
  await expect(find).toBeFocused()
  await find.fill("zzz-not-there")
  await expect(page.getByRole("search")).toContainText("No results")
  await find.press("Escape")
  await expect(find).toHaveCount(0)
})

// The script the guest runs in the agents' browser, from its Go source, on a page with what
// could trip it: the e2e build's browser has no pages of its own.
test("the agents' browser's find script marks what a page shows and scrolls to it", async ({
  page,
}) => {
  const source = readFileSync(
    join(import.meta.dirname, "../../internal/guest/browser_find.go"),
    "utf8"
  )
  const script = /const findTextScript = `([^`]+)`/.exec(source)![1]
  const find = (text: string, go = -1, matchCase = false) =>
    page.evaluate(
      script.replace("__QUERY__", () => JSON.stringify({ text, go, matchCase }))
    )
  await page.setContent(`
    <style>.off { display: none } .far { margin-top: 3000px }</style>
    <p>One nee<b>dle</b> here</p><p>nee</p><p>dle</p>
    <p class="off">needle</p>
    <input value="needle"><textarea>needle</textarea>
    <script>const needle = "needle"</script>
    <div id="host"></div>
    <div id="box" style="height: 100px; overflow: auto">
      <div style="height: 900px"></div><p>NEEDLE in a box</p>
    </div>
    <p class="far" id="far">The last needle</p>`)
  await page.evaluate(() => {
    const root = document.getElementById("host")!.attachShadow({ mode: "open" })
    root.innerHTML = "<p>A shadow needle</p>"
  })

  expect(await find("needle")).toEqual({ count: 4, current: 0 })
  expect(await marked(page)).toHaveLength(4)
  expect(await marked(page, "studio-find-current")).toEqual(["needle"])
  expect(await find("needle", 2)).toEqual({ count: 4, current: 2 })
  await expect(page.getByText("NEEDLE in a box")).toBeInViewport()
  expect(await find("needle", 3)).toEqual({ count: 4, current: 3 })
  await expect(page.locator("#far")).toBeInViewport()
  // Past the last it goes round to the first.
  expect(await find("needle", 4)).toEqual({ count: 4, current: 0 })
  await expect(page.getByText("One needle here")).toBeInViewport()
  expect(await find("NEEDLE", -1, true)).toEqual({ count: 1, current: 0 })
  expect(await find("const needle")).toEqual({ count: 0, current: -1 })
  expect(await find("")).toEqual({ count: 0, current: -1 })
  expect(await marked(page)).toEqual([])
})
