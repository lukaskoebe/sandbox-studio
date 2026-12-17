import { addTeammate, expect, sandboxName, shoot, test } from "./fixtures"

// A teammate that removes much of its memory (docs/memory.md, "Many memories removed"): Home
// says so, lists what went, and brings one or all of it back, or leaves it removed.
test("Home warns when a teammate removes many memories and brings them back", async ({
  page,
  api,
  env,
}) => {
  const name = `Tidier ${Math.random().toString(36).slice(2, 8)}`
  const tm = await addTeammate(api, env, name)
  const scope = `teammate:${tm}`
  const desk = await api.createSandbox(sandboxName("tidy"), tm)
  await api.guestReady(desk)
  const texts = [
    "Deploys run with make ship, after the checks are green",
    "The staging database is copied from production every Sunday night",
    "Invoices leave on the first Monday of the month",
    "Answers stay short and plain",
    "The printer on the second floor needs the old driver",
    "Visitors sign in at the reception desk",
    "Plants get water every Thursday morning",
  ]
  const ids: string[] = []
  for (const text of texts)
    ids.push(
      (await api.json<{ id: string }>(
        "POST",
        `/api/environments/${env}/memory/facts`,
        { scope, kind: "fact", text }
      ))!.id
    )
  const live = async () =>
    (await api.json<unknown[]>(
      "GET",
      `/api/environments/${env}/memory/facts?scope=${encodeURIComponent(scope)}&status=active`
    ))!.length
  const notice = page.getByRole("region", { name: `${name} removed memories` })
  for (const id of ids.slice(0, 6))
    await api.agentCall(desk, "forget", { fact_id: id })

  await page.goto(`/e/${env}`)
  await expect(notice).toContainText(`${name} removed 6 facts from its memory`)
  await expect(notice).toContainText("1 is left")
  await shoot(page, "memory-removals", () => notice.scrollIntoViewIfNeeded())
  await notice.getByRole("button", { name: "Review" }).click()
  const dialog = page.getByRole("dialog", { name: `What ${name} removed` })
  await expect(
    dialog.getByRole("list", { name: "Removed memories" }).getByRole("listitem")
  ).toHaveCount(6)
  await shoot(page, "memory-removals-list", () => expect(dialog).toBeVisible())
  // With more than fits, the list scrolls and the answers stay in the dialog.
  const size = page.viewportSize()!
  await page.setViewportSize({ width: 390, height: 360 })
  const all = dialog.getByRole("button", { name: "Bring all back" })
  await expect(all).toBeInViewport({ ratio: 1 })
  const [outer, inner] = [await dialog.boundingBox(), await all.boundingBox()]
  expect(inner!.y + inner!.height).toBeLessThanOrEqual(outer!.y + outer!.height)
  await page.setViewportSize(size)

  await dialog.getByRole("button", { name: `Bring back ${texts[0]}` }).click()
  await expect(dialog.getByRole("listitem")).toHaveCount(5)
  await expect.poll(live).toBe(2)
  await dialog.getByRole("button", { name: "Bring all back" }).click()
  await expect(dialog).toHaveCount(0)
  await expect(notice).toHaveCount(0)
  await expect.poll(live).toBe(7)

  // Left removed, the warning goes and the facts stay gone. It shows over its memory too.
  for (const id of ids.slice(0, 5))
    await api.agentCall(desk, "forget", { fact_id: id })
  await page.goto(`/e/${env}/teammates/${tm}?profile=memory`)
  await notice.getByRole("button", { name: "Review" }).click()
  await dialog.getByRole("button", { name: "Leave them removed" }).click()
  await expect(notice).toHaveCount(0)
  expect(await live()).toBe(2)
})
