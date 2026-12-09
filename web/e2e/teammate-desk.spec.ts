import { addTeammate, expect, sandboxName, test } from "./fixtures"

// The e2e build's scripted agent (internal/e2e/acp.go) asks to run make test on every prompt,
// and once allowed says so, with a table, where the app runs and a picture. A row's line is
// the last paragraph in prose.
const done = "The app runs at http://localhost:5173/login."

// The teammate's desk lists its threads as one list grouped by what needs you
// (docs/design/agent-work-and-review.md, section 8): a thread an ask holds up is under Needs
// you, its card above decides in place, and the others are rows with their last line.
test("the teammate's desk groups its threads by what needs you", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const name = `Inbox ${Math.random().toString(36).slice(2, 6)}`
  const teammate = await addTeammate(api, env, name)
  const sandbox = sandboxName("inbox")
  const id = await api.createSandbox(sandbox, teammate)
  await api.guestReady(id)
  for (const text of ["Tidy the docs", "Bump the version"]) {
    const chat = (await api.json<{ id: string }>(
      "POST",
      `/api/environments/${env}/sandboxes/${id}/chats`
    ))!
    await api.json("POST", `/api/environments/${env}/chats/${chat.id}/prompt`, {
      text,
    })
  }

  await page.goto(`/e/${env}/teammates/${teammate}`)
  const main = page.getByRole("main")
  const needs = main.getByRole("region", { name: "Needs you" })
  const threads = main.getByRole("region", { name: `Threads with ${name}` })
  const waiting = threads.getByRole("group", { name: /^Needs you/ })
  const earlier = threads.getByRole("group", { name: /^Earlier/ })
  const tidy = /^Tidy the docs/
  const bump = /^Bump the version/
  await expect(waiting.getByRole("heading")).toHaveText("Needs you · 2", {
    timeout: 20_000,
  })
  await expect(threads.getByRole("heading", { level: 2 })).toContainText(
    "Threads · 2"
  )
  for (const title of [tidy, bump])
    await expect(waiting.getByRole("button", { name: title })).toContainText(
      "Asks to run make test"
    )
  await expect(earlier).toHaveCount(0)

  // The card above names its thread and decides in place: the thread leaves Needs you for
  // Earlier, with its last line.
  await expect(needs.getByRole("heading")).toHaveText("Needs you · 2")
  await needs
    .getByTestId("approval-card")
    .filter({ hasText: "in “Tidy the docs”" })
    .getByRole("button", { name: "Allow", exact: true })
    .click()
  const row = earlier.getByRole("button", { name: tidy })
  await expect(row).toContainText(done, { timeout: 20_000 })
  await expect(row).not.toContainText("Asks to run")
  await expect(waiting.getByRole("heading")).toHaveText("Needs you · 1")
  await expect(needs.getByRole("heading")).toHaveText("Needs you · 1")
  await expect(page).not.toHaveURL(/thread=/)

  // Up and Down move between the rows; a row opens its thread.
  await waiting.getByRole("button", { name: bump }).focus()
  await page.keyboard.press("ArrowDown")
  await expect(row).toBeFocused()
  await page.keyboard.press("ArrowUp")
  await expect(waiting.getByRole("button", { name: bump })).toBeFocused()
  await page.keyboard.press("ArrowDown")
  await page.keyboard.press("Enter")
  await expect(page).toHaveURL(/thread=/)

  // On a phone the rows fit the page, and the computers are a line of names.
  await page.setViewportSize({ width: 390, height: 844 })
  await page.goto(`/e/${env}/teammates/${teammate}`)
  await expect(row).toContainText(done)
  const box = (await row.boundingBox())!
  expect(box.x).toBeGreaterThanOrEqual(0)
  expect(box.x + box.width).toBeLessThanOrEqual(390)
  await expect(
    main
      .getByRole("complementary", { name: `${name}'s computers` })
      .getByRole("button", { name: `Open ${sandbox}` })
  ).toBeVisible()
})

test.describe("a phone", () => {
  test.use({
    viewport: { width: 390, height: 844 },
    hasTouch: true,
    isMobile: true,
  })

  // A pointer that can't hover sees Forget on what the teammate learned without hovering.
  test("Forget shows under Lately without a hover", async ({
    page,
    api,
    env,
  }) => {
    const teammate = await addTeammate(api, env, sandboxName("Forgetful"))
    await api.json("POST", `/api/environments/${env}/memory/facts`, {
      scope: `teammate:${teammate}`,
      kind: "fact",
      text: "The staging database is reset every Monday",
    })
    await page.goto(`/e/${env}/teammates/${teammate}`)
    const lately = page.getByRole("region", { name: "Lately" })
    await expect(lately).toContainText(
      "the staging database is reset every Monday"
    )
    const forget = lately.getByRole("button", { name: "Forget" })
    await expect(forget).toHaveCSS("opacity", "1")
    await forget.tap()
    await expect(
      lately.getByText("Forgot that the staging database is reset every Monday")
    ).toBeVisible()
  })
})
