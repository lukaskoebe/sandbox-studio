import {
  addTeammate,
  approvals,
  expect,
  openRow,
  sandboxName,
  test,
  type Api,
} from "./fixtures"

type Status = {
  status: string
  settled: boolean
  result?: Record<string, unknown>
}

async function call<T>(
  api: Api,
  sb: string,
  method: string,
  params: Record<string, unknown>
) {
  return (await api.json<{ result: T }>(
    "POST",
    `/api/e2e/sandboxes/${sb}/calls`,
    { method, params, wait: true }
  ))!.result
}

async function propose(api: Api, sb: string, soul: string, reason: string) {
  const res = await call<{ status: string; approval: string }>(
    api,
    sb,
    "soul_propose",
    { soul, reason }
  )
  expect(res.status).toBe("awaiting approval")
  return res.approval
}

async function soulOf(api: Api, env: string, teammate: string) {
  return (await api.json<{ soul: string }>(
    "GET",
    `/api/environments/${env}/teammates/${teammate}`
  ))!.soul
}

// A teammate proposes new instructions for itself: the card shows the change word by word
// beside its reason, nothing changes until the user saves, and the user's edit is what Studio
// saves and the agent reads back.
test("a teammate's soul proposal shows as a diff, and the user's edit is saved", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const who = `Soul ${sandboxName("")}`
  const teammate = await addTeammate(api, env, who, {
    soul: "Careful and terse.",
  })
  const id = await api.createSandbox(sandboxName("soul"), teammate)
  await api.guestReady(id)

  await page.goto(`/e/${env}`)
  const approval = await propose(
    api,
    id,
    "Careful and terse.\n\nAsk before renaming public APIs.",
    "You corrected two renames of public APIs today."
  )
  const card = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: `${who} wants to change its instructions` })
  await expect(card.getByRole("button", { name: "Review" })).toBeVisible()
  await openRow(card)
  await expect(card).toContainText(
    "You corrected two renames of public APIs today."
  )
  const changes = card.getByLabel("Changes")
  await expect(changes.locator("ins")).toContainText(
    "Ask before renaming public APIs."
  )
  await expect(changes.locator("del")).toHaveCount(0)
  expect(await soulOf(api, env, teammate)).toBe("Careful and terse.")

  // The user edits the proposal: the diff follows the edit, and Save says it saves the edit.
  await card.getByRole("button", { name: "Edit" }).click()
  const text = card.getByRole("textbox", { name: `${who}'s new instructions` })
  await expect(text).toHaveValue(
    "Careful and terse.\n\nAsk before renaming public APIs."
  )
  await text.fill(
    "Careful and brief.\n\nAsk before renaming public or exported APIs."
  )
  await card.getByRole("button", { name: "Show changes" }).click()
  await expect(changes.locator("del")).toHaveText("terse.")
  await card.getByRole("button", { name: "Save with my edits" }).click()
  await expect(card).toHaveCount(0)

  await expect
    .poll(() => soulOf(api, env, teammate))
    .toBe("Careful and brief.\n\nAsk before renaming public or exported APIs.")
  const status = await call<Status>(api, id, "approval_status", { approval })
  expect(status).toMatchObject({
    status: "approved",
    settled: true,
    result: {
      status: "saved",
      edited: true,
      soul: "Careful and brief.\n\nAsk before renaming public or exported APIs.",
    },
  })
})

// One proposal per teammate waits: a newer one from another of its computers takes the old
// card's place, and declining keeps the instructions and passes the user's note on.
test("a newer soul proposal replaces the card, and declining sends the note", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const who = `Soul ${sandboxName("")}`
  const teammate = await addTeammate(api, env, who, { soul: "Quiet." })
  const first = await api.createSandbox(sandboxName("soul"), teammate)
  const second = await api.createSandbox(sandboxName("soul"), teammate)
  await api.guestReady(first)
  await api.guestReady(second)

  await page.goto(`/e/${env}`)
  const cards = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: `${who} wants to change its instructions` })
  const old = await propose(api, first, "Loud.", "You asked me to speak up.")
  await expect(cards).toHaveCount(1)
  const newer = await propose(
    api,
    second,
    "Quiet, but say when you're blocked.",
    "You found out late that I was stuck."
  )
  await expect(cards).toHaveCount(1)
  await openRow(cards)
  await expect(cards).toContainText("You found out late that I was stuck.")
  expect(
    await call<Status>(api, first, "approval_status", { approval: old })
  ).toMatchObject({
    status: "dismissed",
    settled: true,
    result: { status: "replaced" },
  })

  await cards.getByRole("button", { name: "Decline…" }).click()
  await page
    .getByRole("textbox", { name: `Note for ${who}` })
    .fill("That was one task only.")
  await page.getByRole("button", { name: "Decline the change" }).click()
  await expect(cards).toHaveCount(0)
  expect(
    await call<Status>(api, second, "approval_status", { approval: newer })
  ).toMatchObject({
    status: "denied",
    settled: true,
    result: { status: "declined", note: "That was one task only." },
  })
  expect(await soulOf(api, env, teammate)).toBe("Quiet.")

  await page.goto(`/e/${env}/activity`)
  const row = page.getByRole("row").filter({ hasText: who })
  await expect(row.filter({ hasText: "Declined" })).toContainText(
    "Note: That was one task only."
  )
})

// A soul saved from a proposal while the teammate's settings are open shows in its Instructions,
// and the settings' save as you type doesn't put the old soul back.
test("open settings take a saved soul proposal instead of saving the old soul back", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const who = `Soul ${sandboxName("")}`
  const teammate = await addTeammate(api, env, who, { soul: "Quiet." })
  const id = await api.createSandbox(sandboxName("soul"), teammate)
  await api.guestReady(id)

  await page.goto(`/e/${env}/teammates/${teammate}?profile=settings&open=soul`)
  const field = page.getByRole("textbox", { name: "Instructions" })
  await expect(field).toHaveValue("Quiet.")
  const approval = await propose(
    api,
    id,
    "Quiet, but say when you're blocked.",
    "You found out late that I was stuck."
  )
  await api.json(
    "POST",
    `/api/environments/${env}/approvals/${approval}/decide`,
    { action: "allow", scope: "environment" }
  )
  await expect(field).toHaveValue("Quiet, but say when you're blocked.")
  // Past the settings' pause before they save, the saved soul is still the approved one.
  await page.waitForTimeout(2_500)
  expect(await soulOf(api, env, teammate)).toBe(
    "Quiet, but say when you're blocked."
  )
})
