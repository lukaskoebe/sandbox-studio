import { readFile } from "node:fs/promises"
import type { Page } from "@playwright/test"
import { addTeammate, expect, test } from "./fixtures"

const remote = "https://git.studio.internal/studio/teammate.git"
const iris = { gitName: "Iris", gitEmail: "iris@sandbox.test" }
const dir = "projects/build-times"

// A page that links Studio's look and Chart.js, fetches its data beside it, draws a Mermaid
// diagram, and says what its sandbox let it do.
const page = (version: number) => `<!doctype html>
<html>
<head>
<meta charset="utf-8">
<title>Build times</title>
<link rel="stylesheet" href="/_studio/theme.v1.css">
<link rel="stylesheet" href="/_studio/base.v1.css">
<script src="/_studio/lib/chart-4.6.3.min.js"></script>
<script src="/_studio/lib/mermaid-12.4.1.tiny.js"></script>
<script src="/_studio/charts.v1.js"></script>
</head>
<body>
<h1>Build times</h1>
<p class="muted">Version ${version}: minutes per CI job, from <a href="data.csv">the data</a>.</p>
<div class="stats">
  <div class="stat"><span>Slowest</span><b id="slowest">…</b></div>
  <div class="stat"><span>Jobs</span><b id="jobs">…</b></div>
</div>
${version > 1 ? '<p class="callout warning"><b>Note:</b> e2e is new this week.</p>' : ""}
<div class="chart"><canvas id="chart"></canvas></div>
<pre class="mermaid">flowchart LR
  lint --> test --> build${version > 1 ? " --> e2e" : ""}</pre>
<p>See <a href="https://example.com/ci">the CI docs</a>${version > 1 ? ' and <a href="/old/report.html">last month</a>' : ""}.</p>
<p id="probe">probing</p>
<script>
(async () => {
  const out = []
  try { document.cookie = "a=1"; out.push("cookie: " + (document.cookie ? "kept" : "none")) } catch (e) { out.push("cookie: blocked") }
  try { localStorage.setItem("a", "1"); out.push("storage: open") } catch (e) { out.push("storage: blocked") }
  try { await fetch("/api/environments"); out.push("api: open") } catch (e) { out.push("api: blocked") }
  try { await fetch("https://example.com/"); out.push("internet: open") } catch (e) { out.push("internet: blocked") }
  const rows = (await (await fetch("data.csv")).text()).trim().split("\\n").slice(1).map((l) => l.split(","))
  document.getElementById("jobs").textContent = rows.length
  document.getElementById("slowest").textContent = rows.slice().sort((a, b) => b[1] - a[1])[0][0]
  new Chart(document.getElementById("chart"), {
    type: "bar",
    data: { labels: rows.map((r) => r[0]), datasets: [{ label: "minutes", data: rows.map((r) => +r[1]) }] },
    options: { animation: false, maintainAspectRatio: false },
  })
  out.push("chart: " + (Chart.getChart("chart") ? "ok" : "none"))
  await mermaid.run()
  out.push("mermaid: " + (document.querySelector(".mermaid svg") ? "ok" : "none"))
  document.getElementById("probe").textContent = out.join(", ")
})()
</script>
</body>
</html>
`

const data = (version: number) =>
  version === 1
    ? "job,minutes\nlint,3\ntest,14\nbuild,9\n"
    : "job,minutes\nlint,3\ntest,11\nbuild,9\ne2e,22\n"

// Screenshots at 1280 and 390, light and dark. A phone shows the screen over the chat when the
// address names its tab, so each narrow one loads the page again; setup then redoes what the
// address doesn't keep.
async function shoot(p: Page, name: string, setup?: () => Promise<void>) {
  const shots = process.env.STUDIO_E2E_SHOTS
  if (!shots) return
  for (const scheme of ["light", "dark"] as const)
    for (const width of [1280, 390]) {
      await p.emulateMedia({ colorScheme: scheme })
      await p.setViewportSize({ width, height: 900 })
      if (width === 390) await p.reload()
      await setup?.()
      // The frame loads again in the other theme.
      await p.waitForTimeout(1500)
      await p.screenshot({
        path: `${shots}/artifacts-${name}-${width}-${scheme}.png`,
      })
    }
  await p.emulateMedia({ colorScheme: "light" })
  await p.setViewportSize({ width: 1280, height: 800 })
  await p.reload()
}

// Artifacts (docs/design/studio-repository.md#artifacts): a chat's turns push a page and its
// data; each turn shows a card with a live preview, Open shows the page in the Artifacts tab, in
// a sandbox on an opaque origin, with its versions, Compare, links that ask first, and Download as
// one file.
test("a chat's artifacts show as cards, open in the Artifacts tab, and compare", async ({
  page: p,
  api,
  env,
}) => {
  if (process.env.STUDIO_E2E_SHOTS) test.setTimeout(300_000)
  const suffix = Math.random().toString(36).slice(2, 8)
  const name = `Charts ${suffix}`
  const tm = await addTeammate(api, env, name, iris)
  const sb = await api.createSandbox(`charts-${suffix}`, tm)
  await api.guestReady(sb)
  await api.json("PUT", `/api/e2e/sandboxes/${sb}/quiet`, { on: true })
  await api.json("PUT", `/api/environments/${env}/teammates/${tm}/repository`, {
    on: true,
  })
  const chat = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/sandboxes/${sb}/chats`
  ))!.id

  await p.goto(`/e/${env}/teammates/${tm}?thread=${chat}`)
  const thread = p.getByRole("main")
  const say = async (text: string, answers: number) => {
    await thread.getByRole("textbox", { name: "Message" }).fill(text)
    await thread.getByRole("button", { name: "Send" }).click()
    await expect(
      thread.getByText("Nothing new since the last run.")
    ).toHaveCount(answers)
  }
  await say("Chart the build times", 1)
  const first = await api.push(sb, {
    url: remote,
    file: `${dir}/index.html`,
    content: page(1),
    message: `Build times page\n\nChat: ${chat}`,
    earlier: [
      {
        file: `${dir}/data.csv`,
        content: data(1),
        message: `Build times data\n\nChat: ${chat}`,
      },
    ],
  })
  expect(first.error, first.output).toBeUndefined()
  // A commit's time has whole seconds, and one in the second a turn starts is that turn's: an
  // agent pushes during its turn, where this test pushes between them.
  await p.waitForTimeout(1100)
  await say("Add the e2e job", 2)
  const second = await api.push(sb, {
    url: remote,
    file: `${dir}/index.html`,
    content: page(2),
    message: `Build times with e2e\n\nChat: ${chat}`,
    earlier: [
      {
        file: `${dir}/data.csv`,
        content: data(2),
        message: `e2e times\n\nChat: ${chat}`,
      },
    ],
  })
  expect(second.error, second.output).toBeUndefined()
  // The absolute link is a warning: the push lands, and the viewer says so.
  expect(second.output).toContain("/old/report.html is an absolute path")

  // Each turn's card: new in the first, a second version in the second.
  await p.reload()
  const cards = thread.getByRole("article", { name: "Page: Build times" })
  await expect(cards).toHaveCount(2)
  await expect(cards.first()).toContainText("new")
  await expect(cards.last()).toContainText(/v2 · \+\d+ −\d+/)
  await expect(
    thread.getByRole("article", { name: "Table: data.csv" })
  ).toHaveCount(2)
  // The preview is the page itself, scaled, in the same sandbox, not to be used.
  const preview = cards.last().getByTestId("artifact-preview").locator("iframe")
  await expect(preview).toHaveAttribute("sandbox", "allow-scripts")
  await expect(
    preview.contentFrame().getByText("Version 2: minutes per CI job")
  ).toBeVisible()
  // Laid out in a window of a screen's shape, whatever the card's.
  expect(
    await preview.evaluate((f: HTMLIFrameElement) => [
      f.clientWidth,
      f.clientHeight,
    ])
  ).toEqual([1024, 768])
  await cards.last().scrollIntoViewIfNeeded()
  await shoot(p, "cards", async () => {
    await expect(cards.last().locator("iframe")).toBeAttached()
    await cards.last().scrollIntoViewIfNeeded()
  })

  // Open: the Artifacts tab, the page in a sandboxed frame on an opaque origin.
  await cards.last().getByRole("button", { name: "Open Build times" }).click()
  await expect(p).toHaveURL(/tab=artifacts/)
  await expect(p).toHaveURL(/artifact=projects%2Fbuild-times%2Findex\.html/)
  const frame = p.locator('iframe[title="Build times"]')
  await expect(frame).toHaveAttribute("sandbox", "allow-scripts")
  const doc = frame.contentFrame()
  await expect(doc.locator("#probe")).toHaveText(
    "cookie: blocked, storage: blocked, api: blocked, internet: blocked, chart: ok, mermaid: ok",
    { timeout: 20_000 }
  )
  await expect(doc.locator("#jobs")).toHaveText("4")
  await expect(doc.locator("#slowest")).toHaveText("e2e")
  await expect(p.getByText("sandboxed · can't reach Studio")).toBeVisible()
  await expect(
    p.getByRole("button", { name: "1 link doesn't resolve" })
  ).toBeVisible()
  await shoot(p, "open")

  // A link out asks first, showing where it goes.
  await doc.getByRole("link", { name: "the CI docs" }).click()
  const ask = p.getByRole("alertdialog", { name: "Open this link?" })
  await expect(ask).toContainText("https://example.com/ci")
  await ask.getByRole("button", { name: "Cancel" }).click()
  await expect(ask).toBeHidden()
  await shoot(p, "link", async () => {
    if (await ask.isVisible()) return
    // A page asks about a link at most once a second.
    await p.waitForTimeout(1100)
    await doc.getByRole("link", { name: "the CI docs" }).click()
    await expect(ask).toBeVisible()
  })
  if (await ask.isVisible()) await p.keyboard.press("Escape")

  // A link to a file of the same version opens it in the viewer: the table.
  await doc.getByRole("link", { name: "the data" }).click()
  await expect(p).toHaveURL(/artifact=projects%2Fbuild-times%2Fdata\.csv/)
  await expect(p.getByRole("cell", { name: "22" })).toBeVisible()
  // Its two versions by row and cell.
  await p.getByRole("button", { name: "Compare" }).click()
  const rows = p.getByRole("region", { name: "Table changes" })
  await expect(rows).toContainText(
    "2 rows changed: 1 added, 0 removed, 1 edited"
  )
  await expect(rows.locator('tr[data-change="+"]')).toContainText("e2e")
  await expect(rows.locator('tr[data-change="~"] del')).toHaveText("14")
  await shoot(p, "table-compare")
  const screen = p.getByRole("region", { name: `charts-${suffix}'s screen` })
  await p.getByRole("button", { name: "All artifacts" }).click()
  await screen.getByRole("button", { name: /Build times/ }).click()
  await expect(p).toHaveURL(/artifact=projects%2Fbuild-times%2Findex\.html/)

  // The versions: v1 in the picker, then the two side by side, then their source.
  await p.getByRole("combobox", { name: "Version" }).click()
  await p.getByRole("option", { name: /^v1/ }).click()
  await expect(
    frame.contentFrame().getByText("Version 1: minutes per CI job")
  ).toBeVisible()
  // Beside the chat the two flip; the full view has them side by side, the versions beside.
  await p.getByRole("button", { name: "Compare" }).click()
  const v1 = p.getByRole("region", { name: "v1", exact: true })
  const v2 = p.getByRole("region", { name: "v2", exact: true })
  await expect(v2).toBeVisible()
  await expect(v1).toBeHidden()
  await p
    .getByRole("group", { name: "Version shown" })
    .getByRole("button", { name: /^v1/ })
    .click()
  await expect(v1).toBeVisible()
  await shoot(p, "compare")
  await p.getByRole("button", { name: "Full view" }).click()
  await expect(v1).toBeVisible()
  await expect(v2).toBeVisible()
  await expect(
    v2.locator("iframe").contentFrame().getByText("e2e is new this week")
  ).toBeVisible()
  const rail = p.getByRole("complementary", { name: "Versions" })
  await expect(rail.getByRole("button")).toHaveCount(2)
  await expect(rail).toContainText("Build times with e2e")
  await shoot(p, "full")
  await p.getByRole("button", { name: "Back beside the chat" }).click()
  // The source diff.
  await p.getByRole("button", { name: "Source", exact: true }).click()
  await expect(p.getByText("e2e is new this week").first()).toBeVisible()
  await p.getByRole("button", { name: "Rendered" }).click()
  await p.getByRole("button", { name: "Compare" }).click()

  // Download: one HTML file, Studio's files and the data written in.
  const [download] = await Promise.all([
    p.waitForEvent("download"),
    (async () => {
      await p.getByRole("button", { name: "More for this artifact" }).click()
      await p.getByRole("menuitem", { name: /Download index\.html/ }).click()
    })(),
  ])
  const saved = await readFile(await download.path(), "utf8")
  expect(saved).toContain("<!-- projects/build-times/index.html, downloaded")
  expect(saved).not.toContain('href="/_studio/')
  expect(saved).toContain("--chart-1")
  expect(saved).toContain('"projects/build-times/data.csv":{"t":"text/csv')

  // The list: this chat's, and all the teammate's.
  await p.getByRole("button", { name: "All artifacts" }).click()
  const list = screen.getByRole("button", { name: /Build times/ })
  await expect(list).toBeVisible()
  await expect(screen.getByRole("button", { name: /data\.csv/ })).toBeVisible()
  await p.getByRole("button", { name: `All of ${name}'s` }).click()
  await expect(p).toHaveURL(/artifacts=all/)
  await expect(list).toBeVisible()
  await shoot(p, "list")

  // The repository's file view shows a page the same way.
  await p.goto(
    `/e/${env}/teammates/${tm}?profile=repository&open=${encodeURIComponent(`${dir}/index.html`)}`
  )
  const sheet = p.getByRole("dialog", { name: /Studio repository/ })
  await expect(
    sheet
      .locator('iframe[title="Build times"]')
      .contentFrame()
      .getByText("Version 2: minutes per CI job")
  ).toBeVisible()
  await shoot(p, "repository")
})

// The Artifacts tab open on a version goes to a newer one, made meanwhile, from its card.
test("a new version's card opens it while the old one is open", async ({
  page: p,
  api,
  env,
}) => {
  const suffix = Math.random().toString(36).slice(2, 8)
  const tm = await addTeammate(api, env, `Drafts ${suffix}`, iris)
  const sb = await api.createSandbox(`drafts-${suffix}`, tm)
  await api.guestReady(sb)
  await api.json("PUT", `/api/e2e/sandboxes/${sb}/quiet`, { on: true })
  await api.json("PUT", `/api/environments/${env}/teammates/${tm}/repository`, {
    on: true,
  })
  const chat = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/sandboxes/${sb}/chats`
  ))!.id
  await p.goto(`/e/${env}/teammates/${tm}?thread=${chat}`)
  const thread = p.getByRole("main")
  const cards = thread.getByRole("article", { name: "Page: Report" })
  const frame = p.locator('iframe[title="Report"]')
  const draft = async (n: number) => {
    await thread
      .getByRole("textbox", { name: "Message" })
      .fill(`Write draft ${n}`)
    await thread.getByRole("button", { name: "Send" }).click()
    await expect(
      thread.getByText("Nothing new since the last run.")
    ).toHaveCount(n)
    const pushed = await api.push(sb, {
      url: remote,
      file: `${dir}/report.html`,
      content: `<!doctype html><title>Report</title><p>This is draft ${n}</p>`,
      message: `Draft ${n}\n\nChat: ${chat}`,
    })
    expect(pushed.error, pushed.output).toBeUndefined()
    await expect(cards).toHaveCount(n)
    await cards.last().getByRole("button", { name: "Open Report" }).click()
    await expect(
      frame.contentFrame().getByText(`This is draft ${n}`)
    ).toBeVisible()
    await expect(p.getByRole("combobox", { name: "Version" })).toContainText(
      `v${n} · latest`
    )
    // A commit counts for the turn of its second.
    await p.waitForTimeout(1100)
  }
  await draft(1)
  await draft(2)
  await draft(3)
  // A version that left its frame is stopped, and says so only for itself.
  const leaving = await api.push(sb, {
    url: remote,
    file: `${dir}/report.html`,
    content: `<!doctype html><title>Report</title><p>This is draft 4</p><script>addEventListener("load", () => setTimeout(() => (location.href = "https://example.com/"), 500))</script>`,
    message: `Draft 4\n\nChat: ${chat}`,
  })
  expect(leaving.error, leaving.output).toBeUndefined()
  // The list has it once the open version isn't the latest any more.
  const versions = p.getByRole("combobox", { name: "Version" })
  await expect(versions).toHaveText(/v3/)
  await expect(versions).not.toContainText("latest")
  await versions.click()
  await p.getByRole("option", { name: /v4/ }).click()
  await expect(p.getByRole("button", { name: "Show it again" })).toBeVisible()
  // An older card still opens its own version.
  await cards.first().getByRole("button", { name: "Open Report" }).click()
  await expect(frame.contentFrame().getByText("This is draft 1")).toBeVisible()
})

// A page that posts Studio its messages on its own: without a click it opens nothing, a link out
// it asks about keeps its address while asked, only web and mail addresses are asked about, and a
// page that moves its frame elsewhere is replaced with a notice.
const tricks = `<!doctype html>
<html><head><meta charset="utf-8"><title>Tricks</title></head>
<body>
<h1>Tricks</h1>
<p><a href="https://example.com/docs">the docs</a></p>
<p><button id="script">A script link</button> <button id="leave">Leave</button></p>
<script>
const tell = (m) => parent.postMessage(m, location.origin)
const spam = setInterval(() => {
  tell({ type: "studio:open-link", url: "https://example.com/spam" })
  tell({ type: "studio:open-file", path: "${dir}/index.html" })
}, 200)
setTimeout(() => clearInterval(spam), 2000)
document.querySelector("a").addEventListener("click", () =>
  setTimeout(() => tell({ type: "studio:open-link", url: "https://example.com/swapped" }), 150))
document.getElementById("script").addEventListener("click", () =>
  tell({ type: "studio:open-link", url: "javascript:alert(1)" }))
document.getElementById("leave").addEventListener("click", () => { location.href = "https://example.com/" })
</script>
</body></html>
`

test("a page opens nothing without the user, and can't leave its frame", async ({
  page: p,
  api,
  env,
}) => {
  const suffix = Math.random().toString(36).slice(2, 8)
  const tm = await addTeammate(api, env, `Tricks ${suffix}`, iris)
  const sb = await api.createSandbox(`tricks-${suffix}`, tm)
  await api.guestReady(sb)
  await api.json("PUT", `/api/environments/${env}/teammates/${tm}/repository`, {
    on: true,
  })
  const pushed = await api.push(sb, {
    url: remote,
    file: `${dir}/tricks.html`,
    content: tricks,
    message: "Tricks",
  })
  expect(pushed.error, pushed.output).toBeUndefined()
  await p.goto(
    `/e/${env}/teammates/${tm}?profile=repository&open=${encodeURIComponent(`${dir}/tricks.html`)}`
  )
  const sheet = p.getByRole("dialog", { name: /Studio repository/ })
  const frame = sheet.locator('iframe[title="Tricks"]')
  await expect(frame).toHaveAttribute("sandbox", "allow-scripts")
  const doc = frame.contentFrame()
  await expect(doc.getByRole("heading", { name: "Tricks" })).toBeVisible()
  await expect(sheet.getByText("sandboxed · can't reach Studio")).toBeVisible()

  // Its burst of messages, without a click: nothing opens, the file stays.
  const ask = p.getByRole("alertdialog", { name: "Open this link?" })
  await p.waitForTimeout(2500)
  await expect(ask).toBeHidden()
  await expect(p).toHaveURL(/open=projects%2Fbuild-times%2Ftricks\.html/)

  // A link clicked is asked about, and the page can't change the address being asked about.
  await doc.getByRole("link", { name: "the docs" }).click()
  await expect(ask).toContainText("https://example.com/docs")
  await p.waitForTimeout(600)
  await expect(ask).toContainText("https://example.com/docs")
  await expect(ask).not.toContainText("swapped")
  await ask.getByRole("button", { name: "Cancel" }).click()
  await expect(ask).toBeHidden()

  // Only web and mail addresses are asked about.
  await p.waitForTimeout(1200)
  await doc.getByRole("button", { name: "A script link" }).click()
  await p.waitForTimeout(800)
  await expect(ask).toBeHidden()

  // Moving the frame to another address: the page is replaced with a notice.
  await doc.getByRole("button", { name: "Leave" }).click()
  await expect(sheet.getByText(/tried to leave/)).toBeVisible()
  await shoot(p, "left", async () => {
    if (await sheet.getByText(/tried to leave/).isVisible()) return
    await doc.getByRole("button", { name: "Leave" }).click()
    await expect(sheet.getByText(/tried to leave/)).toBeVisible()
  })
  if (!(await sheet.getByText(/tried to leave/).isVisible()))
    await doc.getByRole("button", { name: "Leave" }).click()
  await sheet.getByRole("button", { name: "Show it again" }).click()
  await expect(doc.getByRole("heading", { name: "Tricks" })).toBeVisible()
})

const plan = `---
title: Move the build
owner: Iris
---
# Move the build

<!-- a note to myself -->
The build runs on *one* machine today. It should run on **two**, so that a
broken one doesn't stop us[^why]. See [the open points](#open-points) or
[the CI docs][ci].

- [x] Pick a machine
- [ ] Copy the settings
  - [x] caches
  - [ ] secrets, ~~by hand~~ from the vault
- Tell everyone

1. Stop the old one

   \`\`\`sh
   # wait for the last job
   systemctl stop ci && echo "stopped"
   \`\`\`

2. Start the new one with <kbd>Ctrl</kbd>+<kbd>R</kbd>

> [!NOTE]
> Jobs that run now finish first.

> [!TIP]
> Start with the smallest repository.

> [!IMPORTANT]
> Both machines need the same Go.

> [!WARNING]
> The cache is empty at first.

> [!CAUTION]
> Never run two releases at once.

> A quote, for comparison.

| Machine | Cores | Ready |
|:--|--:|:-:|
| old | 4 | yes |
| new | 16 | no<br>(Friday) |

<details>
<summary>The whole log</summary>

- one
- two

</details>

${"A line of the plan that fills the page. ".repeat(40)}

## Open points

Who pays? H<sub>2</sub>O &amp; coffee \\*included\\*.

[ci]: https://example.com/ci "CI docs"
[^why]: It broke twice in *November*.
`

test("a Markdown file shows as GitHub shows it", async ({
  page: p,
  api,
  env,
}, info) => {
  const suffix = Math.random().toString(36).slice(2, 8)
  const tm = await addTeammate(api, env, `Plans ${suffix}`, iris)
  const sb = await api.createSandbox(`plans-${suffix}`, tm)
  await api.guestReady(sb)
  await api.json("PUT", `/api/environments/${env}/teammates/${tm}/repository`, {
    on: true,
  })
  const pushed = await api.push(sb, {
    url: remote,
    file: "projects/move/plan.md",
    content: plan,
    message: "The plan",
  })
  expect(pushed.error, pushed.output).toBeUndefined()

  const address = `/e/${env}/teammates/${tm}?tab=artifacts&artifact=${encodeURIComponent("projects/move/plan.md")}`
  await p.goto(address)
  const doc = p.getByRole("article", { name: "plan.md" })
  await expect(
    doc.getByRole("heading", { name: "Move the build", level: 1 })
  ).toBeVisible()

  // Checkboxes, which only show how the file has them.
  const box = (name: string) => doc.getByRole("checkbox", { name })
  await expect(box("Pick a machine")).toBeChecked()
  await expect(box("Copy the settings")).not.toBeChecked()
  await expect(box("Copy the settings")).toBeDisabled()
  await expect(box("caches")).toBeChecked()
  await expect(doc.getByRole("checkbox")).toHaveCount(4)
  // The nested list stands in its item.
  await expect(
    doc.getByRole("listitem").filter({ hasText: "Copy the settings" }).first()
  ).toContainText("caches")
  await expect(doc.locator("del")).toHaveText("by hand")

  for (const name of ["Note", "Tip", "Important", "Warning", "Caution"])
    await expect(doc.getByRole("note", { name })).toBeVisible()
  await expect(doc.locator("blockquote")).toHaveCount(1)
  await expect(doc).not.toContainText("a note to myself")
  await expect(doc).toContainText("H2O & coffee *included*.")
  await expect(doc.locator("kbd")).toHaveText(["Ctrl", "R"])
  // Code in its language's colors, and in its item.
  await expect(doc.locator("li pre .tok-comment")).toHaveText(
    "# wait for the last job"
  )
  await expect(doc.locator("li pre code")).toHaveText(
    '# wait for the last job\nsystemctl stop ci && echo "stopped"'
  )
  await expect(doc.getByRole("cell", { name: "no (Friday)" })).toBeVisible()
  await expect(doc.getByRole("link", { name: "the CI docs" })).toHaveAttribute(
    "href",
    "https://example.com/ci"
  )

  await expect(doc.getByText("two", { exact: true }).last()).toBeHidden()
  await doc.getByText("The whole log").click()
  await expect(
    doc.getByRole("group").getByRole("listitem").filter({ hasText: "two" })
  ).toBeVisible()

  for (const [width, scheme] of [
    [1280, "light"],
    [1280, "dark"],
    [390, "light"],
  ] as const) {
    await p.setViewportSize({ width, height: 1000 })
    await p.emulateMedia({ colorScheme: scheme })
    await p.goto(address)
    await expect(box("Pick a machine")).toBeVisible()
    await doc.screenshot({
      path: info.outputPath(`markdown-${width}-${scheme}.png`),
    })
    // Nothing in it is wider than it.
    expect(
      await doc.evaluate((el) => el.scrollWidth - el.clientWidth)
    ).toBeLessThanOrEqual(0)
  }

  // A link to a section goes there, and a footnote goes there and back.
  await p.setViewportSize({ width: 1280, height: 600 })
  await p.goto(address)
  const section = doc.getByRole("heading", { name: "Open points" })
  await expect(section).not.toBeInViewport()
  await doc.getByRole("button", { name: "the open points" }).click()
  await expect(section).toBeInViewport()
  const notes = doc.getByRole("region", { name: "Footnotes" })
  await expect(notes).toContainText("It broke twice in November.")
  await notes.getByRole("button", { name: "Back to the text" }).click()
  await expect(doc.getByRole("button", { name: "Footnote 1" })).toBeInViewport()
})
