import type { Page } from "@playwright/test"
import {
  addTeammate,
  approvals,
  expect,
  openRow,
  sandboxName,
  test,
  type Api,
} from "./fixtures"

// Apps (docs/design/apps.md). The fake guest's job "serve <port>" listens there while it runs,
// with a small page (internal/e2e/jobs.go); "false" exits at once.

const remote = "https://git.studio.internal/studio/teammate.git"

const prices = `<!doctype html>
<html><head><meta charset="utf-8"><title>Prices</title>
<link rel="stylesheet" href="/_studio/theme.v1.css"><link rel="stylesheet" href="/_studio/base.v1.css"></head>
<body><h1>Prices this week</h1>
<table><tr><th>Item</th><th>Price</th></tr><tr><td>Coffee</td><td>8.40</td></tr><tr><td>Olive oil</td><td>11.90</td></tr></table>
<p><a href="notes.html">How it is counted</a></p><p id="probe">probing</p>
<script>(async () => {
  let api = "blocked"
  try { await fetch("/api/environments"); api = "open" } catch {}
  document.getElementById("probe").textContent = "api: " + api
})()</script></body></html>`

/** Pictures of the page as it is, at both widths, light and dark. */
async function shoot(
  page: Page,
  name: string,
  at: () => Promise<void> = async () => {}
) {
  for (const scheme of ["light", "dark"] as const)
    for (const width of [1280, 390]) {
      await page.emulateMedia({ colorScheme: scheme })
      await page.setViewportSize({ width, height: 800 })
      await at()
      await page.waitForTimeout(400)
      await page.screenshot({
        path: test.info().outputPath(`apps-${name}-${width}-${scheme}.png`),
      })
    }
  await page.emulateMedia({ colorScheme: "light" })
  await page.setViewportSize({ width: 1280, height: 800 })
}

async function teammate(api: Api, env: string) {
  await api.dismissApprovals()
  const who = `Iris ${Math.random().toString(36).slice(2, 6)}`
  const tm = await addTeammate(api, env, who, {
    gitName: "Iris",
    gitEmail: "iris@sandbox.test",
  })
  const sb = await api.createSandbox(sandboxName("apps"), tm)
  await api.guestReady(sb)
  return { who, tm, sb }
}

type Waiting = { approval: string }

/** Proposes a served app and adds it as the user. */
async function addServed(
  api: Api,
  env: string,
  sb: string,
  params: Record<string, unknown>
) {
  const p = await api.agentCall<Waiting>(sb, "app_propose", {
    reason: "You asked for a place to see what is left to do.",
    ...params,
  })
  await api.json(
    "POST",
    `/api/environments/${env}/approvals/${p.approval}/decide`,
    { action: "allow", scope: "environment" }
  )
}

test.beforeEach(({ api }) =>
  api.json("PUT", "/api/system/previews", { enabled: true })
)

test("a teammate proposes an app that is a page, the user adds it and opens it", async ({
  page,
  api,
  env,
}) => {
  const { who, tm, sb } = await teammate(api, env)
  await api.json("PUT", `/api/environments/${env}/teammates/${tm}/repository`, {
    on: true,
  })
  const pushed = await api.push(sb, {
    url: remote,
    file: "projects/prices/index.html",
    content: prices,
    message: "Prices page",
    earlier: [
      {
        file: "projects/prices/notes.html",
        content: "<title>Notes</title><p>Counted from the receipts.</p>",
        message: "Notes",
      },
    ],
  })
  expect(pushed.error, pushed.output).toBeUndefined()

  const title = `Prices ${who.slice(5)}`
  await api.agentCall(sb, "app_propose", {
    name: "prices",
    title,
    icon: "cart",
    page: "projects/prices/index.html",
    reason: "You asked for this week's prices in one place.",
  })
  await page.goto(`/e/${env}/apps`)
  await expect(
    page.getByTestId("app-tile").filter({ hasText: title })
  ).toHaveCount(0)

  // The card says what the app is; nothing is there before the user adds it.
  await page.goto(`/e/${env}`)
  const card = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: `${who} wants to add the app ${title}` })
  await openRow(card)
  await expect(card).toContainText("You asked for this week's prices")
  await expect(card.getByTestId("app-change")).toContainText(
    "projects/prices/index.html"
  )
  await shoot(page, "proposal", () => card.scrollIntoViewIfNeeded())
  await card.getByRole("button", { name: "Add app" }).click()
  await expect(card).toHaveCount(0)

  // Its tile on the Apps page, which the sidebar lists.
  await page.getByRole("link", { name: "Apps", exact: true }).first().click()
  const tile = page.getByTestId("app-tile").filter({ hasText: title })
  await expect(tile).toContainText(`by ${who}`)
  await page.getByRole("button", { name: "Close toast" }).click()
  await shoot(page, "page")
  await tile.click()

  // Studio's own bar names whose app it is; the page is main's, and can't reach Studio.
  const bar = page.getByTestId("app-bar")
  await expect(bar).toContainText(title)
  await expect(bar).toContainText(`App by ${who}`)
  const frame = page.frameLocator("main iframe")
  await expect(
    frame.getByRole("heading", { name: "Prices this week" })
  ).toBeVisible()
  await expect(frame.locator("#probe")).toHaveText("api: blocked")
  await shoot(page, "static")
  await frame.getByRole("link", { name: "How it is counted" }).click()
  await expect(frame.getByText("Counted from the receipts.")).toBeVisible()
  await bar
    .getByRole("button", { name: "Back to the app's first page" })
    .click()

  // A push to main changes the page without asking.
  await api.push(sb, {
    url: remote,
    file: "projects/prices/index.html",
    content: prices.replace("Prices this week", "Prices today"),
    message: "Prices of today",
  })
  await expect(
    frame.getByRole("heading", { name: "Prices today" })
  ).toBeVisible()

  // Its apps on the teammate's home.
  await page.goto(`/e/${env}/teammates/${tm}`)
  const its = page.getByRole("region", { name: `${who}'s apps` })
  await expect(its.getByRole("link", { name: title })).toBeVisible()
  await shoot(page, "home")
  await its.getByRole("link", { name: title }).click()

  // The user removes it.
  await bar.getByRole("button", { name: "App options" }).click()
  await page.getByRole("menuitem", { name: "Remove the app…" }).click()
  await page
    .getByRole("alertdialog")
    .getByRole("button", { name: "Remove" })
    .click()
  await expect(page).toHaveURL(/\/apps$/)
  await expect(tile).toHaveCount(0)
})

test("an app's file in the teammate's repository is a proposal the user merges", async ({
  page,
  api,
  env,
}) => {
  const { who, tm, sb } = await teammate(api, env)
  await api.json("PUT", `/api/environments/${env}/teammates/${tm}/repository`, {
    on: true,
  })
  await api.json(
    "PUT",
    `/api/environments/${env}/teammates/${tm}/settings/storage`,
    { storage: "repository" }
  )
  const files = {
    file: "apps/desk/app.yaml",
    content: `title: Desk ${who.slice(5)}\nicon: list\nserve:\n  job: desk\n`,
    earlier: [
      {
        file: "jobs/desk.yaml",
        content: "command: serve 8010\nport: 8010\n",
        message: "The desk's program",
      },
    ],
    message: "Add the desk",
  }
  const refused = await api.push(sb, { url: remote, ...files })
  expect(refused.output).toContain("propose/<name>")
  const pushed = await api.push(sb, {
    url: remote,
    branch: "propose/desk",
    from: "main",
    ...files,
  })
  expect(pushed.error, pushed.output).toBeUndefined()
  await page.goto(`/e/${env}`)
  const card = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: `${who} proposes: Add the desk` })
  await openRow(card)
  await expect(card.getByTestId("app-change")).toContainText("serve 8010")
  await shoot(page, "file-proposal", () => card.scrollIntoViewIfNeeded())
  await card.getByRole("button", { name: "Merge" }).click()
  await expect(card).toHaveCount(0)
  await page.goto(`/e/${env}/apps`)
  await expect(
    page.getByTestId("app-tile").filter({ hasText: `Desk ${who.slice(5)}` })
  ).toContainText("Asleep")
})

test("an app with a program starts when opened, stops, and starts again", async ({
  page,
  api,
  env,
}) => {
  const { who, sb } = await teammate(api, env)
  const title = `Desk ${who.slice(5)}`
  await addServed(api, env, sb, {
    name: "desk",
    title,
    icon: "list",
    command: "serve 8011",
    port: 8011,
  })
  await page.goto(`/e/${env}/apps`)
  const tile = page.getByTestId("app-tile").filter({ hasText: title })
  await expect(tile).toContainText("Asleep")
  await tile.click()
  const bar = page.getByTestId("app-bar")
  await expect(bar).toContainText("Running")
  const frame = page.frameLocator(`iframe[title="${title}"]`)
  await expect(frame.getByRole("heading", { name: "Desk" })).toBeVisible()
  await expect(frame.getByText("Served on port 8011")).toBeVisible()
  await shoot(page, "served")

  // Stopped, it stays so until it is started.
  await bar.getByRole("button", { name: "App options" }).click()
  await page.getByRole("menuitem", { name: "Stop" }).click()
  const says = page.getByTestId("app-says")
  await expect(says).toContainText(`${title} is asleep`)
  await shoot(page, "asleep")
  await says.getByRole("button", { name: "Start" }).click()
  await expect(frame.getByRole("heading", { name: "Desk" })).toBeVisible()

  // Opening it starts its computer too.
  await api.json("POST", `/api/environments/${env}/sandboxes/${sb}/stop`)
  await expect(says).toBeVisible()
  await page.goto(`/e/${env}/apps`)
  await tile.click()
  await expect(frame.getByRole("heading", { name: "Desk" })).toBeVisible({
    timeout: 30_000,
  })
})

test("an app that fails says why, and Restart starts it again", async ({
  page,
  api,
  env,
}) => {
  const { who, sb } = await teammate(api, env)
  const title = `Board ${who.slice(5)}`
  await addServed(api, env, sb, {
    name: "board",
    title,
    icon: "chart",
    command: "false",
    port: 8012,
    restart: "never",
  })
  await page.goto(`/e/${env}/apps`)
  const tile = page.getByTestId("app-tile").filter({ hasText: title })
  await tile.click()
  const says = page.getByTestId("app-says")
  await expect(says).toContainText(`${title} doesn't run`)
  await expect(says).toContainText(
    "It exited with code 1 before it answered on port 8012."
  )
  await shoot(page, "failed")
  await says.getByRole("button", { name: "Logs" }).click()
  await expect(page.getByTestId("job-log")).toContainText(
    "Error: it didn't start"
  )
  await page.getByRole("dialog").getByRole("button", { name: "Close" }).click()

  // The teammate mends the program, which needs no approval, and Restart runs it.
  await api.agentCall(sb, "app_propose", {
    name: "board",
    command: "serve 8012",
    port: 8012,
  })
  await says.getByRole("button", { name: "Restart" }).click()
  await expect(
    page
      .frameLocator(`iframe[title="${title}"]`)
      .getByText("Served on port 8012")
  ).toBeVisible()
})
