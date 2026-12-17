import { expect, sandboxName, shoot, test } from "./fixtures"

// Every e2e computer's /workspace is a repository with the same changes (internal/e2e/files.go).
test("Changes shows git's view of the computer, and a change opens its diff and its file", async ({
  page,
  api,
  env,
}) => {
  const name = sandboxName("git")
  const id = await api.createSandbox(name)
  await api.guestReady(id)
  await page.goto(`/e/${env}/sandboxes/${id}`)
  const screen = page.getByRole("region", { name: `${name}'s screen` })
  const tab = screen.getByRole("tab", { name: /^Changes/ })
  // The tab counts the changed files.
  await expect(tab).toHaveAccessibleName("Changes, 6 changed")
  await tab.click()

  const repo = screen.getByRole("region", { name: "Repository workspace" })
  const branch = repo.getByRole("region", { name: "Branch fix-coupon" })
  await expect(branch).toBeVisible()
  await expect(
    repo.getByTitle(/^2 commits origin\/main doesn't have/)
  ).toHaveText("2")
  const area = (n: string) => repo.getByRole("list", { name: n, exact: true })
  await expect(area("Staged").getByRole("listitem")).toHaveText([
    /coupon\.ts\s*\+2 −1/,
    /coupon\.test\.ts\s*\+3/,
  ])
  await expect(area("Not staged").getByRole("listitem")).toHaveText([
    /main\.go/,
    /old\.md\s*−2/,
    /cart\.ts\s*\+3 −2/,
  ])
  await expect(area("Untracked").getByRole("listitem")).toHaveText([
    /notes\.txt/,
  ])

  // With nothing picked, the first change shows beside the rail.
  const shown = (path: string) =>
    screen.getByRole("region", { name: `The change to ${path}` })
  await expect(shown("web/src/checkout/coupon.ts")).toContainText("staged")
  await expect(
    area("Staged").getByRole("button", { name: /checkout\/\s*coupon\.ts/ })
  ).toHaveAttribute("aria-current", "true")

  // The repository folds to its count even though its first change shows only by default.
  const fold = repo.getByRole("button", { name: /^workspace/ })
  await fold.click()
  await expect(fold).toHaveAttribute("aria-expanded", "false")
  await expect(fold).toContainText("6 files")
  await expect(area("Staged")).toBeHidden()
  await fold.click()
  await expect(area("Staged")).toBeVisible()

  // A change shows its diff beside the rail, and Open in Files shows the file in Files.
  await area("Not staged")
    .getByRole("button", { name: /main\.go/ })
    .click()
  await expect(page).toHaveURL(/change=unstaged%3Amain\.go/)
  const mainGo = shown("main.go")
  await expect(mainGo).toContainText("not staged")
  await expect(mainGo).toContainText("hello, shop")
  // The diff shows stacked until Split is picked, which stays picked in this browser.
  const lines = mainGo.locator("pre[data-diff-type]")
  await expect(lines).toHaveAttribute("data-diff-type", "single")
  const layout = mainGo.getByRole("group", { name: "Diff layout" })
  await layout.getByRole("button", { name: "Split" }).click()
  await expect(lines).toHaveAttribute("data-diff-type", "split")
  expect(
    await page.evaluate(() => localStorage.getItem("studio.diff.style"))
  ).toBe("split")
  await layout.getByRole("button", { name: "Stacked" }).click()
  await expect(lines).toHaveAttribute("data-diff-type", "single")
  await mainGo.getByRole("button", { name: "Open in Files" }).click()
  await expect(screen.getByRole("tab", { name: "Files" })).toHaveAttribute(
    "aria-selected",
    "true"
  )
  await expect(page).toHaveURL(/file=main\.go/)
  await expect(
    screen.locator("pre .tok-keyword", { hasText: "package" })
  ).toBeVisible()
  // Back returns to Changes, on the same change.
  await page.goBack()
  await expect(tab).toHaveAttribute("aria-selected", "true")
  await expect(shown("main.go")).toContainText("hello, shop")
  await area("Untracked")
    .getByRole("button", { name: /notes\.txt/ })
    .click()
  await expect(shown("notes.txt")).toContainText("Ask about free shipping.")

  // The Changes tab returns to Changes too, though Files keeps its file in the URL.
  await shown("notes.txt")
    .getByRole("button", { name: "Open in Files" })
    .click()
  await expect(page).toHaveURL(/file=notes\.txt/)
  await tab.click()
  await expect(tab).toHaveAttribute("aria-selected", "true")
  await expect(shown("notes.txt")).toBeVisible()
  await area("Staged")
    .getByRole("button", { name: /coupon\.test\.ts/ })
    .click()
  await expect(
    shown("web/src/checkout/coupon.test.ts")
      .locator("pre[data-diff-type]")
      .first()
  ).toBeVisible()

  // On a phone the picked change takes the tab, and its back arrow shows the rail.
  await page.setViewportSize({ width: 390, height: 800 })
  await expect(repo).toBeHidden()
  await expect(shown("web/src/checkout/coupon.test.ts")).toBeVisible()
  await screen.getByRole("button", { name: "Changes", exact: true }).click()
  await expect(repo).toBeVisible()
  await expect(shown("web/src/checkout/coupon.test.ts")).toBeHidden()
})

// cart.ts's diff names both its versions by whole object IDs, as the guest's git diff does, and
// the lines between its hunks come from them: the index's version and the working tree's.
test("A change's diff expands the unchanged lines between its hunks", async ({
  page,
  api,
  env,
}) => {
  // The diff draws only the lines near the screen: a tall one shows all of cart.ts's.
  await page.setViewportSize({ width: 1280, height: 2400 })
  const name = sandboxName("expand")
  const id = await api.createSandbox(name)
  await api.guestReady(id)
  await page.goto(`/e/${env}/sandboxes/${id}?tab=changes`)
  const screen = page.getByRole("region", { name: `${name}'s screen` })
  const shown = (path: string) =>
    screen.getByRole("region", { name: `The change to ${path}` })
  const notStaged = screen.getByRole("list", {
    name: "Not staged",
    exact: true,
  })

  // A diff without the IDs, as an older guest's, has nothing to expand with.
  await notStaged.getByRole("button", { name: /main\.go/ }).click()
  await expect(shown("main.go")).toContainText("hello, shop")
  await expect(
    shown("main.go").getByRole("button", { name: /^Expand/ })
  ).toHaveCount(0)

  await notStaged.getByRole("button", { name: /cart\.ts/ }).click()
  const cart = shown("web/src/checkout/cart.ts")
  const line = (text: string) =>
    cart.locator("[data-line]:visible").filter({ hasText: text })
  // A gap between hunks, by what it says: the one of its copies whose buttons show.
  const gap = (n: number | string) =>
    cart
      .locator("[data-separator]")
      .filter({ hasText: typeof n === "number" ? `${n} unmodified lines` : n })
      .filter({ has: page.locator("[data-expand-button]:visible") })
  await expect(line("a quantity under 1 adds none")).toBeVisible()
  await expect(gap(18)).toBeVisible()
  await expect(gap(46)).toBeVisible()
  await expect(gap("More unchanged context may be available")).toBeVisible()
  await expect(line("export function removeItem")).toHaveCount(0)
  const all = cart.getByRole("button", { name: "Expand all 46 lines" })
  await expect(all).toBeVisible()
  // Split has no Expand all, which would cover the gap's text there: Shift-click does it.
  const layout = cart.getByRole("group", { name: "Diff layout" })
  await layout.getByRole("button", { name: "Split" }).click()
  await expect(cart.locator("pre[data-diff-type]")).toHaveAttribute(
    "data-diff-type",
    "split"
  )
  await expect(gap(46)).toBeVisible()
  await expect(all).toBeHidden()
  await layout.getByRole("button", { name: "Stacked" }).click()
  await expect(all).toBeVisible()

  // The versions are fetched on the first click; one that fails says why, and the next tries
  // again, showing the lines of both.
  await page.route(/\/git\/blob\?/, (route) =>
    route.fulfill({
      status: 422,
      contentType: "application/problem+json",
      body: JSON.stringify({
        title: "Unprocessable Entity",
        detail: "the sandbox's user can't read the file",
      }),
    })
  )
  const top = gap(18).getByRole("button", { name: "Expand 18 lines up" })
  await top.click()
  await expect(
    page.getByText("Couldn't show more of web/src/checkout/cart.ts")
  ).toBeVisible()
  await expect(
    page.getByText("the sandbox's user can't read the file")
  ).toBeVisible()
  const first = line('import type { Coupon } from "./coupon"')
  await expect(first).toHaveCount(0)
  await page.unroute(/\/git\/blob\?/)
  const fetched: string[] = []
  page.on("request", (r) => {
    if (r.url().includes("/git/blob?")) fetched.push(r.url())
  })
  await top.click()
  await expect(first).toBeVisible()
  await expect(gap(18)).toHaveCount(0)

  // Down shows the twenty lines below the hunk above, up the twenty above the hunk below.
  await gap(46).getByRole("button", { name: "Expand 20 lines down" }).click()
  await expect(line("export function removeItem")).toBeVisible()
  await expect(line("export function itemCount")).toBeVisible()
  await expect(gap(26)).toBeVisible()
  await expect(line("export function withCoupon")).toHaveCount(0)
  await gap(26).getByRole("button", { name: "Expand 20 lines up" }).click()
  await expect(line("export function withCoupon")).toBeVisible()
  await expect(line("export function itemOf")).toBeVisible()
  await expect(line("export function isEmpty")).toHaveCount(0)
  // Expand all shows the rest, from the keyboard too.
  await gap(6)
    .first()
    .getByRole("button", { name: "Expand all 6 lines" })
    .focus()
  await page.keyboard.press("Enter")
  await expect(line("export function isEmpty")).toBeVisible()
  await expect(line("export function hasItem")).toBeVisible()
  await expect(gap(26)).toHaveCount(0)

  // The last lines of the file, below the last hunk: Studio knows how many once it has them.
  // The view draws the rows near where it shows, so it goes there first.
  await line("export function isEmpty").hover()
  await page.mouse.wheel(0, 3000)
  await gap(6).getByRole("button", { name: "Expand 6 lines down" }).click()
  await expect(line("function total(items: Item[])")).toBeVisible()
  await expect(cart.locator("[data-separator]")).toHaveCount(0)
  // Both versions came once: the index's and the working tree's, which names its file.
  expect(fetched).toHaveLength(2)
  expect(fetched.filter((u) => u.includes("path="))).toHaveLength(1)

  // The diff asked again, the same, stays expanded.
  await page.waitForResponse((r) => r.url().includes("/git/diff?"), {
    timeout: 15_000,
  })
  await expect(line("function total(items: Item[])")).toBeVisible()
  await expect(cart.locator("[data-separator]")).toHaveCount(0)
})

test("A part of Studio that fails to load says so in its place, and the rest stays", async ({
  page,
  api,
  env,
}) => {
  const name = sandboxName("gitload")
  const id = await api.createSandbox(name)
  await api.guestReady(id)
  // As after an update: the page asks for a file of the version it loaded with, which is gone.
  await page.route(/\/assets\/diff-view-[^/]+\.js$/, (route) =>
    route.fulfill({ status: 404, body: "404 page not found" })
  )
  await page.goto(`/e/${env}/sandboxes/${id}?tab=changes`)
  const screen = page.getByRole("region", { name: `${name}'s screen` })
  await screen
    .getByRole("list", { name: "Not staged", exact: true })
    .getByRole("button", { name: /main\.go/ })
    .click()
  const notice = screen
    .getByRole("region", { name: "The change to main.go" })
    .getByRole("alert")
  await expect(notice).toContainText("Couldn't show the changes")
  await expect(notice).toContainText("Studio was updated")
  await expect(notice.getByRole("button", { name: "Reload" })).toBeVisible()
  await expect(notice.getByRole("button", { name: "Try again" })).toHaveCount(0)
  // The rest of the screen still works.
  await screen.getByRole("tab", { name: "Files" }).click()
  await expect(screen.getByRole("tab", { name: "Files" })).toHaveAttribute(
    "aria-selected",
    "true"
  )
})

// A worktree is a checkout of its repository like the main folder: each is a branch of it, and a
// repository whose branches have no changes is one line.
test("Changes lists a repository's branches alike, and one without changes folded", async ({
  page,
  api,
  env,
}) => {
  const name = sandboxName("trees")
  const id = await api.createSandbox(name)
  await api.guestReady(id)
  await api.json("POST", `/api/e2e/sandboxes/${id}/worktrees`)
  await page.goto(`/e/${env}/sandboxes/${id}`)
  const screen = page.getByRole("region", { name: `${name}'s screen` })
  await screen.getByRole("tab", { name: /^Changes/ }).click()

  const repos = screen.getByRole("region", { name: /^Repository / })
  await expect(repos).toHaveCount(2)
  const main = screen.getByRole("region", { name: "Repository workspace" })
  await expect(main.getByRole("button", { name: /^workspace/ })).toContainText(
    "2 branches"
  )
  const branches = main.getByRole("region", { name: /^Branch / })
  await expect(branches).toHaveCount(2)
  await expect(branches.first()).toHaveAccessibleName("Branch fix-coupon")
  await expect(branches.last()).toHaveAccessibleName("Branch review-coupon")
  await expect(branches.last().getByTitle(/trees\/review/)).toBeVisible()
  await shoot(page, "changes-branches", () => expect(main).toBeVisible())

  // Its repository isn't in /workspace, and it has no changes: one line until unfolded.
  const tools = screen.getByRole("region", { name: "Repository tools" })
  const line = tools.getByRole("button", { name: /^tools/ })
  await expect(line).toHaveAttribute("aria-expanded", "false")
  await expect(line).toContainText("no changes")
  await expect(tools.getByRole("region")).toHaveCount(0)
  await line.click()
  await expect(tools.getByTitle(/tools-port/)).toBeVisible()
})
