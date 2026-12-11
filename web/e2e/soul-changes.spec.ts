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

/** Changes a teammate's instructions as its settings do. */
async function setSoul(api: Api, env: string, teammate: string, soul: string) {
  const { name, harness, providerId, model } = (await api.json<
    Record<string, string>
  >("GET", `/api/environments/${env}/teammates/${teammate}`))!
  await api.json("PUT", `/api/environments/${env}/teammates/${teammate}`, {
    name,
    harness,
    providerId,
    model,
    soul,
  })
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

  // The proposals' frame: what it changes in the environment file, and the change as its lines.
  await expect(card.locator("[data-slot=proposed-chip]")).toBeVisible()
  await expect(card.getByTestId("proposal-path")).toContainText(
    /teammates\.soul-[a-z0-9-]+\.instructions/
  )
  await card
    .getByRole("button", { name: "As a change to the environment file" })
    .click()
  const patch = card.getByTestId("proposal-patch")
  await expect(patch.locator("[data-op=key]").last()).toHaveText(
    "instructions: |"
  )
  await expect(patch.locator("[data-op=add]").last()).toHaveText(
    "+ Ask before renaming public APIs."
  )
  await expect(patch.locator("[data-op=del]")).toHaveCount(0)
  // A line that wraps goes on under its own indent, after the mark, never at column 0.
  const hang = await patch
    .locator("[data-op=add]")
    .last()
    .locator("span")
    .last()
    .evaluate((e) => {
      const s = getComputedStyle(e)
      return parseFloat(s.paddingLeft) + parseFloat(s.textIndent)
    })
  expect(hang).toBe(0)
  expect(
    await patch
      .locator("[data-op=add]")
      .last()
      .locator("span")
      .last()
      .evaluate((e) => parseFloat(getComputedStyle(e).paddingLeft))
  ).toBeGreaterThan(0)

  // The user edits the proposal: the diff follows the edit, and Apply says it saves the edit.
  await card.getByRole("button", { name: "Edit first" }).click()
  const text = card.getByRole("textbox", { name: `${who}'s new instructions` })
  await expect(text).toHaveValue(
    "Careful and terse.\n\nAsk before renaming public APIs."
  )
  await text.fill(
    "Careful and brief.\n\nAsk before renaming public or exported APIs."
  )
  await card.getByRole("button", { name: "Show changes" }).click()
  await expect(changes.locator("del")).toHaveText("terse.")
  await card.getByRole("button", { name: "Apply with my edits" }).click()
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

// The user's edit belongs to the teammate, not the card: a newer proposal opens with the edit
// kept beside what the newer one changes, and a Save that loses the race to another proposal
// says so and keeps the edit for the next card.
test("an edit in progress survives a newer soul proposal, and a Save that lost says so", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const who = `Soul ${sandboxName("")}`
  const teammate = await addTeammate(api, env, who, { soul: "Quiet." })
  const id = await api.createSandbox(sandboxName("soul"), teammate)
  await api.guestReady(id)

  await page.goto(`/e/${env}`)
  const card = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: `${who} wants to change its instructions` })
  const text = card.getByRole("textbox", { name: `${who}'s new instructions` })
  await propose(api, id, "Loud.", "You asked me to speak up.")
  await openRow(card)
  await card.getByRole("button", { name: "Edit first" }).click()
  await text.fill("Loud in reviews, quiet otherwise.")

  await propose(api, id, "Loud. Quick.", "You liked short answers.")
  await expect(card).toContainText("You liked short answers.")
  await expect(text).toHaveValue("Loud in reviews, quiet otherwise.")
  const newer = card.getByTestId("soul-newer")
  await expect(newer).toContainText(`${who} sent a newer proposal`)
  const changes = newer.getByLabel("The newer proposal's changes")
  await expect(changes.locator("ins")).toHaveText("Quick.")
  await expect(changes.locator("del")).toHaveCount(0)

  // Another proposal lands while the Save is on its way: Studio saves nothing, the toast says
  // why, and the newest card has the edit.
  await page.route("**/approvals/*/decide", async (route) => {
    await propose(api, id, "Loud. Quick. Kind.", "You thanked me.")
    await route.continue()
  })
  await card.getByRole("button", { name: "Apply with my edits" }).click()
  await expect(
    page
      .getByRole("listitem")
      .filter({ hasText: `Not saved: ${who} sent a newer proposal first` })
  ).toContainText("Your edit is kept on the newer one.")
  await page.unroute("**/approvals/*/decide")
  await expect(card).toContainText("You thanked me.")
  await expect(text).toHaveValue("Loud in reviews, quiet otherwise.")
  expect(await soulOf(api, env, teammate)).toBe("Quiet.")

  await card.getByRole("button", { name: "Apply with my edits" }).click()
  await expect(card).toHaveCount(0)
  await expect
    .poll(() => soulOf(api, env, teammate))
    .toBe("Loud in reviews, quiet otherwise.")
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

// The proposal was made against instructions the user changed since: applying it as it is
// would undo that change unseen, so the card says why it can't, Studio refuses it too, and the
// user's own edit of it, or asking for it again, is what is left.
test("a soul proposal against changed instructions can't be applied as it is", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const who = `Soul ${sandboxName("")}`
  const teammate = await addTeammate(api, env, who, { soul: "Quiet." })
  const id = await api.createSandbox(sandboxName("soul"), teammate)
  await api.guestReady(id)
  const approval = await propose(
    api,
    id,
    "Quiet, but say when you're blocked.",
    "You found out late that I was stuck."
  )
  // The user edits the instructions in the settings meanwhile.
  await setSoul(api, env, teammate, "Quiet. Never force-push.")

  await page.goto(`/e/${env}`)
  const card = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: `${who} wants to change its instructions` })
  await openRow(card)
  await expect(card.getByTestId("proposal-stale")).toContainText(
    `Can't apply it as it is. ${who}'s instructions changed after ${who} proposed this.`
  )
  await expect(card.getByRole("button", { name: /^Apply/ })).toHaveCount(0)
  const res = await api.request.post(
    `/api/environments/${env}/approvals/${approval}/decide`,
    { data: { action: "allow", scope: "environment" } }
  )
  expect(res.status()).toBe(409)
  expect(await soulOf(api, env, teammate)).toBe("Quiet. Never force-push.")

  // The stale box says it once: no second note above it. The word diff is already the
  // instructions now against the proposed ones, so there is no See both.
  await expect(card.getByRole("note")).toHaveCount(0)
  await expect(card).not.toContainText("The changes are against")
  await expect(card.getByRole("button", { name: "See both" })).toHaveCount(0)
  // The lines of the file, against the instructions as they are now.
  await card
    .getByRole("button", { name: "As a change to the environment file" })
    .click()
  const patch = card.getByTestId("proposal-patch")
  await expect(patch.locator("[data-op=del]")).toHaveText(
    "- Quiet. Never force-push."
  )
  await expect(patch.locator("[data-op=add]")).toHaveText(
    "+ Quiet, but say when you're blocked."
  )

  // The user's own edit, with both in view, applies.
  await card.getByRole("button", { name: "Edit first" }).click()
  await card
    .getByRole("textbox", { name: `${who}'s new instructions` })
    .fill("Quiet, but say when you're blocked. Never force-push.")
  await card.getByRole("button", { name: "Apply with my edits" }).click()
  await expect(card).toHaveCount(0)
  await expect
    .poll(() => soulOf(api, env, teammate))
    .toBe("Quiet, but say when you're blocked. Never force-push.")
})

test("Ask again declines a stale soul proposal with what changed", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const who = `Soul ${sandboxName("")}`
  const teammate = await addTeammate(api, env, who, { soul: "Quiet." })
  const id = await api.createSandbox(sandboxName("soul"), teammate)
  await api.guestReady(id)
  const approval = await propose(api, id, "Quiet and kind.", "You asked.")
  await setSoul(api, env, teammate, "Quiet. Never force-push.")

  await page.goto(`/e/${env}`)
  const card = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: `${who} wants to change its instructions` })
  await openRow(card)
  await card.getByRole("button", { name: `Ask ${who} again` }).click()
  await expect(card).toHaveCount(0)
  const status = await call<Status>(api, id, "approval_status", { approval })
  expect(status).toMatchObject({ status: "denied", settled: true })
  expect(String(status.result?.note)).toContain(
    `${who}'s instructions changed after ${who} proposed this.`
  )
  expect(String(status.result?.note)).toContain("propose the change again")
  expect(await soulOf(api, env, teammate)).toBe("Quiet. Never force-push.")
})
