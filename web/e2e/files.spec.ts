import { expect, sandboxName, test } from "./fixtures"

// Every e2e computer's /workspace has the same few files (internal/e2e/files.go).
test("Files highlights a file, shows the tree beside it, goes to a file by name, and Back and Forward step through the places it showed", async ({
  page,
  api,
  env,
}) => {
  const name = sandboxName("files")
  const id = await api.createSandbox(name)
  await page.goto(`/e/${env}/sandboxes/${id}`)
  const screen = page.getByRole("region", { name: `${name}'s screen` })
  await screen.getByRole("tab", { name: "Files" }).click()

  // With no file open, the view beside the tree is empty: the tree lists the folders.
  const tree = screen.getByRole("tree", { name: "Workspace" })
  const item = (n: string) =>
    tree.getByRole("treeitem", { name: new RegExp(`^${n}( |$)`) })
  const noFile = screen.getByLabel("No file open")
  await expect(noFile).toContainText("Pick a file in the tree")
  await expect(
    noFile.getByRole("button", { name: /^Upload into workspace/ })
  ).toBeVisible()
  await item("web").click()
  await item("src").click()
  await item("checkout").click()
  await expect(noFile).toBeVisible()
  await item("coupon\\.ts").click()
  await expect(page).toHaveURL(/file=web%2Fsrc%2Fcheckout%2Fcoupon\.ts/)
  const code = screen.locator("pre")
  await expect(code).toContainText("applyCoupon")
  await expect(code.locator(".tok-keyword", { hasText: "import" })).toHaveCount(
    1
  )
  await expect(code.locator(".tok-comment")).toContainText(
    "A code applies once per cart"
  )

  // Back, as Alt+← and the mouse's back button do, goes to the places Files showed rather
  // than another page; Forward comes back.
  await page.goBack()
  await expect(noFile).toBeVisible()
  await expect(item("checkout")).toHaveAttribute("aria-selected", "true")
  await page.goBack()
  await expect(item("src")).toHaveAttribute("aria-selected", "true")
  await expect(page).toHaveURL(/files=web%2Fsrc(&|$)/)
  await page.goForward()
  await page.goForward()
  await expect(code).toContainText("applyCoupon")

  // A place in Files is a link: it opens there again, and Back returns to it from a folder of
  // its path.
  await page.reload()
  await expect(code).toContainText("applyCoupon")
  await screen
    .getByRole("navigation", { name: "Path" })
    .getByRole("button", { name: "checkout" })
    .click()
  await expect(noFile).toBeVisible()
  await page.goBack()
  await expect(code).toContainText("applyCoupon")

  // The tree beside the file has opened to it. A file opens from the tree, whose folders stay
  // open; the keys move through it.
  await expect(item("coupon\\.ts")).toHaveAttribute("aria-selected", "true")
  await expect(item("checkout")).toHaveAttribute("aria-expanded", "true")
  await item("README\\.md").click()
  await expect(code).toContainText("shop with coupons")
  await expect(item("checkout")).toHaveAttribute("aria-expanded", "true")
  await item("README\\.md").press("Home")
  await expect(item("web")).toBeFocused()
  await page.keyboard.press("ArrowLeft")
  await expect(item("web")).toHaveAttribute("aria-expanded", "false")
  await expect(item("checkout")).toHaveCount(0)
  await page.keyboard.press("ArrowRight")
  await expect(item("checkout")).toHaveAttribute("aria-expanded", "true")

  // Folded away, the file shown leaves Tab's stop to the first row, and takes it back.
  const tabStop = tree.locator('[role="treeitem"][tabindex="0"]')
  await item("coupon\\.ts").click()
  await expect(tabStop).toHaveCount(1)
  await item("web").focus()
  await page.keyboard.press("ArrowLeft")
  await expect(item("coupon\\.ts")).toHaveCount(0)
  await expect(tabStop).toHaveCount(1)
  await page.keyboard.press("ArrowRight")
  await expect(tabStop).toHaveCount(1)
  await expect(item("coupon\\.ts")).toHaveAttribute("tabindex", "0")

  // Go to file: / from anywhere in Files, then the best match opens.
  await page.keyboard.press("/")
  const find = screen.getByRole("combobox", { name: "Go to file" })
  await expect(find).toBeFocused()
  await find.pressSequentially("coup")
  await expect(
    screen
      .getByRole("listbox", { name: "Files to go to" })
      .getByRole("option")
      .first()
  ).toContainText("coupon.ts")
  await find.press("Enter")
  await expect(page).toHaveURL(/file=web%2Fsrc%2Fcheckout%2Fcoupon\.ts/)
  await expect(code).toContainText("applyCoupon")

  // A phone shows the tree or the file, and goes back to the tree.
  await page.setViewportSize({ width: 390, height: 800 })
  await expect(tree).toBeHidden()
  await screen.getByRole("button", { name: "Back to the files" }).click()
  await expect(code).toBeHidden()
  await expect(item("coupon\\.ts")).toBeVisible()
  await item("README\\.md").click()
  await expect(tree).toBeHidden()
  await expect(code).toContainText("shop with coupons")

  // Go files are Go, Markdown is Markdown.
  await page.goto(`/e/${env}/sandboxes/${id}?tab=files&file=main.go`)
  await expect(
    screen.locator("pre .tok-keyword", { hasText: "package" })
  ).toBeVisible()
  // Files keeps its place in the URL while Changes shows, and shows it again.
  await page.goto(`/e/${env}/sandboxes/${id}?tab=changes&file=README.md`)
  const changes = screen.getByRole("tab", { name: /^Changes/ })
  await expect(changes).toHaveAttribute("aria-selected", "true")
  await screen.getByRole("tab", { name: "Files" }).click()
  await expect(
    screen.locator("pre .tok-keyword", { hasText: "Webshop" })
  ).toBeVisible()

  // A file longer than the window ends at the panel's bottom and scrolls there, not the page.
  await page.goto(
    `/e/${env}/sandboxes/${id}?tab=files&file=web%2Fsrc%2Fcheckout%2Fcoupon.ts`
  )
  await page.setViewportSize({ width: 1200, height: 330 })
  await expect(code).toContainText("applyCoupon")
  await expect
    .poll(() =>
      code.evaluate((pre) => {
        const box = pre.closest("[data-slot=scroll-area-viewport]")!
        return [
          box.scrollHeight > box.clientHeight,
          box.getBoundingClientRect().bottom <= window.innerHeight,
          document.documentElement.scrollHeight <= window.innerHeight,
        ]
      })
    )
    .toEqual([true, true, true])
})

test("Files browses /tmp from the path's root, without uploads or mentions there", async ({
  page,
  api,
  env,
}) => {
  const name = sandboxName("files-tmp")
  const id = await api.createSandbox(name)
  await page.goto(`/e/${env}/sandboxes/${id}`)
  const screen = page.getByRole("region", { name: `${name}'s screen` })
  await screen.getByRole("tab", { name: "Files" }).click()
  const path = screen.getByRole("navigation", { name: "Path" })
  await path.getByRole("button", { name: "Root: /workspace" }).click()
  await page.getByRole("menuitemradio", { name: "/tmp" }).click()

  // The tree shows the whole computer, open at /tmp.
  const tree = screen.getByRole("tree", { name: "Computer" })
  const item = (n: string) =>
    tree.getByRole("treeitem", { name: new RegExp(`^${n}( |$)`) })
  const noFile = screen.getByLabel("No file open")
  await expect(noFile).toContainText("Pick a file of /tmp in the tree")
  await expect(
    noFile.getByRole("button", { name: /^Upload into/ })
  ).toHaveCount(0)
  await item("vite-cache").click()
  await expect(item("deps\\.json")).toBeVisible()
  await item("build\\.log").click()
  await expect(page).toHaveURL(/file=%2Ftmp%2Fbuild\.log/)
  await expect(screen.locator("pre")).toContainText("42 modules transformed")
  await expect(path).toHaveAttribute("title", "/tmp/build.log")
  await expect(
    screen.getByRole("button", { name: "Mention in chat" })
  ).toHaveCount(0)

  // /workspace in the tree is the workspace again.
  await item("workspace").click()
  await expect(path).toHaveAttribute("title", "/workspace")
  await expect(screen.getByRole("tree", { name: "Workspace" })).toBeVisible()
  await path.getByRole("button", { name: "Root: /workspace" }).click()
  await page.getByRole("menuitemradio", { name: "/tmp" }).click()
  // Back to the workspace from the root.
  await path.getByRole("button", { name: "Root: /" }).click()
  await page.getByRole("menuitemradio", { name: "/workspace" }).click()
  await expect(
    screen.getByRole("tree", { name: "Workspace" }).getByRole("treeitem", {
      name: /^README\.md( |$)/,
    })
  ).toBeVisible()
})

test("Files goes to any path typed, a folder or a file, and / finds a file from anywhere", async ({
  page,
  api,
  env,
}) => {
  const name = sandboxName("files-path")
  const id = await api.createSandbox(name)
  await page.goto(`/e/${env}/sandboxes/${id}?tab=files`)
  const screen = page.getByRole("region", { name: `${name}'s screen` })
  const path = screen.getByRole("navigation", { name: "Path" })
  const field = screen.getByRole("textbox", { name: "Path to go to" })

  // The root's menu goes to the whole computer.
  await path.getByRole("button", { name: "Root: /workspace" }).click()
  await page.getByRole("menuitemradio", { name: /^\/ the computer/ }).click()
  const tree = screen.getByRole("tree", { name: "Computer" })
  await expect(tree.getByRole("treeitem", { name: /^etc( |$)/ })).toBeVisible()

  // A typed folder opens in the tree; a typed file opens beside it.
  await path.getByRole("button", { name: "Go to a path" }).click()
  await expect(field).toHaveValue("/")
  await field.fill("/home/agent")
  await field.press("Enter")
  await expect(path).toHaveAttribute("title", "/home/agent")
  await expect(
    tree.getByRole("treeitem", { name: /^\.bashrc( |$)/ })
  ).toBeVisible()
  await path.getByRole("button", { name: "Root: /" }).click()
  await page.getByRole("menuitem", { name: "Go to a path…" }).click()
  await field.fill("/etc/../etc/hostname")
  await field.press("Enter")
  await expect(path).toHaveAttribute("title", "/etc/hostname")
  await expect(screen.locator("pre")).toContainText("shop")

  // A path in /workspace is the workspace's, and Escape keeps the place.
  await path.getByRole("button", { name: "Go to a path" }).click()
  await field.fill("/workspace/main.go")
  await field.press("Enter")
  await expect(page).toHaveURL(/file=main\.go/)
  await path.getByRole("button", { name: "Go to a path" }).click()
  await field.fill("/nowhere")
  await field.press("Escape")
  await expect(field).toHaveCount(0)
  await expect(path).toHaveAttribute("title", "/workspace/main.go")
  await path.getByRole("button", { name: "Go to a path" }).click()
  await field.fill("/nowhere")
  await field.press("Enter")
  await expect(page.getByText("Can't open /nowhere")).toBeVisible()

  // / reaches Go to file also when nothing has the focus.
  await page.evaluate(() =>
    (document.activeElement as HTMLElement | null)?.blur()
  )
  await page.keyboard.press("/")
  await expect(
    screen.getByRole("combobox", { name: /Go to file/ })
  ).toBeFocused()
})

test("Files shows a picture larger than 1 MiB and downloads any file, also one it can't show", async ({
  page,
  api,
  env,
}) => {
  const name = sandboxName("files-download")
  const id = await api.createSandbox(name)
  await page.goto(`/e/${env}/sandboxes/${id}?tab=files`)
  const screen = page.getByRole("region", { name: `${name}'s screen` })
  const path = screen.getByRole("navigation", { name: "Path" })
  const field = screen.getByRole("textbox", { name: "Path to go to" })
  const go = async (to: string) => {
    await path.getByRole("button", { name: /^Go to a path/ }).click()
    await field.fill(to)
    await field.press("Enter")
    await expect(path).toHaveAttribute("title", to)
  }

  // Too large to come with the file's data, the picture streams.
  await go("/home/agent/shots/wide.png")
  const picture = screen.getByRole("img", { name: "wide.png" })
  await expect(picture).toBeVisible()
  await expect
    .poll(() => picture.evaluate((i: HTMLImageElement) => i.naturalWidth))
    .toBe(720)

  // A file it can't show still downloads, whole.
  await go("/usr/local/bin/shop")
  await expect(
    screen.getByText("This kind of file can't be shown here.")
  ).toBeVisible()
  const [download] = await Promise.all([
    page.waitForEvent("download"),
    screen.getByRole("link", { name: /^Download \(/ }).click(),
  ])
  expect(download.suggestedFilename()).toBe("shop")
  const file = await download.path()
  const { statSync } = await import("node:fs")
  expect(statSync(file).size).toBe(8 + 1024)
  await expect(page.getByText("Downloading shop")).toBeVisible()

  // The header's Download takes the picture as a file.
  await go("/home/agent/shots/wide.png")
  const [picked] = await Promise.all([
    page.waitForEvent("download"),
    screen.getByRole("link", { name: "Download", exact: true }).click(),
  ])
  expect(picked.suggestedFilename()).toBe("wide.png")
})

// Ctrl+F (⌘F on a Mac) finds in the file shown, as the desktop app's web view has no find of
// its own: the matches are marked, Enter and Shift+Enter step through them, and Escape closes.
test("Ctrl+F finds in the file shown", async ({ page, api, env }) => {
  const name = sandboxName("find")
  const id = await api.createSandbox(name)
  await page.goto(`/e/${env}/sandboxes/${id}?tab=files&file=main.go`)
  const screen = page.getByRole("region", { name: `${name}'s screen` })
  const code = screen.locator("pre")
  await expect(code).toContainText("fmt.Println")

  await code.click()
  await page.keyboard.press("ControlOrMeta+f")
  const find = screen.getByRole("textbox", { name: "Find in file" })
  await expect(find).toBeFocused()
  await find.fill("main")
  const search = screen.getByRole("search")
  await expect(search).toContainText("1 of 3")
  await expect(code.locator("mark")).toHaveCount(3)
  const current = code.locator("[data-find-current]")
  await expect(current).toHaveCount(1)
  await expect(code.locator('[data-line="1"] [data-find-current]')).toHaveText(
    "main"
  )
  await find.press("Enter")
  await expect(search).toContainText("2 of 3")
  await expect(code.locator('[data-line="5"] [data-find-current]')).toHaveText(
    "main"
  )
  await find.press("Shift+Enter")
  await expect(search).toContainText("1 of 3")
  // A match inside a highlighted token keeps the token's colour.
  await find.fill("fmt")
  await expect(search).toContainText("1 of 2")
  await expect(code.locator('[data-line="3"] mark.tok-string')).toHaveText(
    "fmt"
  )

  await find.fill("Main")
  await expect(search).toContainText("1 of 3")
  await screen.getByRole("button", { name: "Match case" }).click()
  await expect(search).toContainText("No results")
  await expect(code.locator("mark")).toHaveCount(0)

  await find.press("Escape")
  await expect(search).toBeHidden()
  await screen.getByRole("button", { name: "Find in file" }).click()
  await expect(find).toBeFocused()
  await expect(find).toHaveValue("Main")
  await find.press("Escape")

  // From the tree, Ctrl+F finds in the next file picked there, from its first match.
  const tree = screen.getByRole("tree", { name: "Workspace" })
  await tree.getByRole("treeitem", { name: /^README\.md( |$)/ }).click()
  await expect(code).toContainText("small")
  await page.keyboard.press("ControlOrMeta+f")
  await expect(find).toBeFocused()
  await find.fill("shop")
  await expect(search).toContainText("1 of 2")
})
