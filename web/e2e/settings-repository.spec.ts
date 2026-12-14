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

const remote = "https://git.studio.internal/studio/teammate.git"
const iris = { gitName: "Iris", gitEmail: "iris@sandbox.test" }

/** Screenshots of what the locator shows, at both widths and in both schemes. */
async function shoot(page: Page, name: string, at: () => Promise<void>) {
  const shots = process.env.STUDIO_E2E_SHOTS
  if (!shots) return
  for (const scheme of ["light", "dark"] as const)
    for (const width of [1280, 390]) {
      await page.emulateMedia({ colorScheme: scheme })
      await page.setViewportSize({ width, height: 900 })
      await at()
      await page.screenshot({ path: `${shots}/${name}-${width}-${scheme}.png` })
    }
  await page.emulateMedia({ colorScheme: "light" })
  await page.setViewportSize({ width: 1280, height: 800 })
}

async function teammateOf(api: Api, env: string, id: string) {
  return (await api.json<{ soul: string; settingsStorage: string }>(
    "GET",
    `/api/environments/${env}/teammates/${id}`
  ))!
}

// Settings in the Studio repository (docs/design/studio-repository.md, phase 3): moved there
// from the teammate's settings, soul.md and a task's schedule are files the teammate changes
// only by a branch propose/<name>, which shows on Home with each file as its type reads, and
// which Merge merges and Studio applies, or Decline closes. A merged schedule file is what the
// teammate's Routines list runs.
test("a teammate's settings in its repository: proposals merge or are declined, and Routines read a schedule file", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const suffix = sandboxName("")
  const who = `Props ${suffix}`
  const tm = await addTeammate(api, env, who, {
    ...iris,
    soul: "Careful and terse.",
  })
  const sb = await api.createSandbox(sandboxName("props"), tm)
  await api.guestReady(sb)
  await api.json("PUT", `/api/environments/${env}/teammates/${tm}/repository`, {
    on: true,
  })

  // The move, from the teammate's settings.
  await page.goto(`/e/${env}/teammates/${tm}?profile=settings&open=repository`)
  const where = page.getByRole("region", { name: "Where its settings live" })
  await where
    .getByRole("button", { name: "Move settings into the repository" })
    .click()
  await expect(
    where.getByRole("button", { name: "Move back to the database…" })
  ).toBeVisible()
  expect((await teammateOf(api, env, tm)).settingsStorage).toBe("repository")
  await shoot(page, "settings-storage", () => where.scrollIntoViewIfNeeded())
  // Studio applied main as the move committed it: nothing waits.
  const applied = await api.json<{ commit: string; pending: string[] }>(
    "GET",
    `/api/environments/${env}/teammates/${tm}/settings/applied`
  )
  expect(applied!.commit).not.toBe("")
  expect(applied!.pending).toEqual([])
  await expect(where.getByRole("status", { name: "Not applied" })).toHaveCount(
    0
  )
  // A file that didn't apply shows with why (the answer stands in for one Studio recorded).
  await page.route("**/settings/applied", (route) =>
    route.fulfill({
      json: {
        commit: applied!.commit,
        pending: ["tasks/digest/schedule", "tasks/digest/task.md"],
        problem:
          "tasks: tasks/digest: invalid: a teammate has at most 20 scheduled tasks",
      },
    })
  )
  await page.reload()
  const notApplied = where.getByRole("status", { name: "Not applied" })
  await expect(notApplied).toContainText(
    "Not applied: tasks/digest/schedule, tasks/digest/task.md"
  )
  await expect(notApplied).toContainText("at most 20 scheduled tasks")
  await shoot(page, "settings-not-applied", () =>
    notApplied.scrollIntoViewIfNeeded()
  )
  await page.unroute("**/settings/applied")

  // soul.md on main is the user's: a push of it says how to propose it instead.
  const refused = await api.push(sb, {
    url: remote,
    file: "soul.md",
    content: "Careful, terse and kind.\n",
    message: "Be kind too",
  })
  expect(refused.output).toContain("propose/<name>")

  // A proposal of the soul: a word diff, and Merge applies it.
  const soul = await api.push(sb, {
    url: remote,
    branch: "propose/kind",
    from: "main",
    file: "soul.md",
    content: "Careful, terse and kind.\n",
    message: "Be kind too\n\nThe user thanked me for a gentle review today.",
  })
  expect(soul.error, soul.output).toBeUndefined()
  expect(soul.output).toContain("proposal waiting for the user")
  await page.goto(`/e/${env}`)
  const card = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: `${who} proposes: Be kind too` })
  await expect(card.getByRole("button", { name: "Review" })).toBeVisible()
  await openRow(card)
  await expect(card).toContainText("The user thanked me for a gentle review")
  await expect(card.getByLabel("Changes").locator("ins").last()).toContainText(
    "kind."
  )
  await expect(card.getByTestId("proposal-file")).toContainText("soul.md")
  await shoot(page, "proposal-soul", () => card.scrollIntoViewIfNeeded())
  await card.getByRole("button", { name: "Merge" }).click()
  await expect(card).toHaveCount(0)
  await expect
    .poll(async () => (await teammateOf(api, env, tm)).soul)
    .toBe("Careful, terse and kind.\n")

  // A new task with a schedule: the card reads the cron line, and Decline closes it.
  const task = {
    file: "tasks/digest/task.md",
    content: "---\ntitle: Weekly digest\n---\nSum up the week's merges.\n",
    message: "Weekly digest task",
  }
  const declined = await api.push(sb, {
    url: remote,
    branch: "propose/digest",
    from: "main",
    earlier: [task],
    file: "tasks/digest/schedule",
    content: "0 9 * * 1\nuntil=2027-06-30\n",
    message: "Run the weekly digest on Mondays",
  })
  expect(declined.error, declined.output).toBeUndefined()
  const digest = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: `${who} proposes: Run the weekly digest on Mondays` })
  await openRow(digest)
  const schedule = digest.getByTestId("proposal-schedule")
  await expect(schedule).toContainText("at 09:00 on Monday")
  await expect(schedule).toContainText("0 9 * * 1")
  await expect(digest).toContainText("tasks/digest/task.md")
  await shoot(page, "proposal-schedule", () => digest.scrollIntoViewIfNeeded())
  await digest.getByRole("button", { name: "Decline…" }).click()
  await page
    .getByRole("textbox", { name: `Note for ${who}` })
    .fill("Not on Mondays, please.")
  await page.getByRole("button", { name: "Decline the proposal" }).click()
  await expect(digest).toHaveCount(0)

  // Proposed again, on weekdays, and merged: the routine runs what the file says.
  const merged = await api.push(sb, {
    url: remote,
    branch: "propose/digest-2",
    from: "main",
    earlier: [task],
    file: "tasks/digest/schedule",
    content: "30 7 * * 1-5\nruns=20\n",
    message: "Run the weekly digest on weekday mornings",
  })
  expect(merged.error, merged.output).toBeUndefined()
  const again = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: "Run the weekly digest on weekday mornings" })
  await openRow(again)
  await again.getByRole("button", { name: "Merge" }).click()
  await expect(again).toHaveCount(0)

  await page.goto(`/e/${env}/teammates/${tm}?profile=tasks`)
  const routine = page
    .getByRole("region", { name: "Routines" })
    .getByRole("listitem", { name: "Scheduled task: Weekly digest" })
  await expect(routine).toContainText(
    "at 07:30 on Monday to Friday, 0 of 20 runs"
  )
  await expect(routine).toContainText(`set by ${who}`)
  await shoot(page, "routines-cron", () => routine.scrollIntoViewIfNeeded())

  // The task's dialog shows the file's schedule, which the file is where it changes.
  await page
    .getByRole("listitem")
    .filter({ hasText: "Weekly digest" })
    .filter({ has: page.getByRole("checkbox") })
    .getByRole("button", { name: "Weekly digest" })
    .click()
  const dialog = page.getByRole("dialog", { name: "Edit task" })
  const cron = dialog.getByTestId("task-cron")
  await expect(cron).toContainText("At 07:30 on Monday to Friday, 20 runs")
  await expect(cron).toContainText("tasks/digest/schedule")
  await shoot(page, "task-cron", () => cron.scrollIntoViewIfNeeded())
  // Saving the task's other fields leaves the schedule as the file says it.
  await dialog.getByLabel("Title").fill("Weekly digest of merges")
  await dialog.getByRole("button", { name: "Save" }).click()
  await expect(dialog).toBeHidden()
  await expect(
    routine.or(
      page.getByRole("listitem", {
        name: "Scheduled task: Weekly digest of merges",
      })
    )
  ).toContainText("at 07:30 on Monday to Friday")
})

// A task the user made (docs/design/studio-repository.md#the-users-tasks): its title and
// brief are the user's. A push of them to main is refused with the way to propose them; the
// proposal shows the change, with Always approve beside Merge, which merges it and turns the
// setting on; then such a push lands at once, recorded in Activity, and the setting turns off
// in the teammate's settings, under Tasks.
test("a teammate proposes changes to the user's tasks, and Always approve lets them land", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const who = `Tasker ${sandboxName("")}`
  const tm = await addTeammate(api, env, who, iris)
  const sb = await api.createSandbox(sandboxName("tasker"), tm)
  await api.guestReady(sb)
  const teammate = `/api/environments/${env}/teammates/${tm}`
  await api.json("PUT", `${teammate}/repository`, { on: true })
  await api.json("PUT", `${teammate}/settings/storage`, {
    storage: "repository",
  })
  await api.json("POST", `${teammate}/tasks`, {
    title: "Weekly digest",
    details: "Sum up the week.",
  })
  const file = "tasks/weekly-digest/task.md"
  const md = (title: string, brief: string) =>
    `---\ntitle: ${title}\nstatus: open\n---\n${brief}\n`

  const refused = await api.push(sb, {
    url: remote,
    file,
    content: md("Weekly digest", "Sum up the week's merges."),
    message: "Sharper brief",
  })
  expect(refused.output).toContain("the user made this task")
  expect(refused.output).toContain("propose/<name>")

  const proposed = await api.push(sb, {
    url: remote,
    branch: "propose/brief",
    from: "main",
    file,
    content: md("Weekly digest", "Sum up the week's merges."),
    message: "Sharper brief\n\nYou asked for the merges only.",
  })
  expect(proposed.error, proposed.output).toBeUndefined()
  await page.goto(`/e/${env}`)
  const card = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: `${who} proposes: Sharper brief` })
  await openRow(card)
  await expect(card.getByTestId("proposal-user-tasks")).toContainText(
    "a task you made"
  )
  await expect(card.getByTestId("proposal-file")).toContainText(file)
  await expect(
    card.getByLabel(`The change to ${file}`).locator("[data-op=add]")
  ).toContainText("Sum up the week's merges.")
  await shoot(page, "proposal-user-task", () => card.scrollIntoViewIfNeeded())
  await card.getByRole("button", { name: "Always approve" }).click()
  await expect(card).toHaveCount(0)
  await expect
    .poll(
      async () =>
        (await api.json<{ alwaysApproveTasks: boolean }>("GET", teammate))!
          .alwaysApproveTasks
    )
    .toBe(true)

  // Now such a push lands at once, and Activity records it.
  const landed = await api.push(sb, {
    url: remote,
    file,
    content: md("Weekly digest of merges", "Sum up the week's merges."),
    message: "Name the digest after the merges",
  })
  expect(landed.error, landed.output).toBeUndefined()
  await expect
    .poll(async () => {
      const tasks = await api.json<{ title: string }[]>(
        "GET",
        `${teammate}/tasks`
      )
      return tasks!.map((t) => t.title)
    })
    .toContain("Weekly digest of merges")
  await page.goto(`/e/${env}/activity`)
  const row = page
    .getByRole("row")
    .filter({ hasText: `${who} changed your tasks: Name the digest` })
  await expect(row).toContainText("Always approved")
  await shoot(page, "activity-always-approved", () =>
    row.scrollIntoViewIfNeeded()
  )

  // The teammate's settings, under Tasks, show it on and turn it off.
  await page.goto(`/e/${env}/teammates/${tm}?profile=settings&open=tasks`)
  const always = page.getByRole("switch", {
    name: "Always approve changes to your tasks",
  })
  await expect(always).toBeChecked()
  await shoot(page, "settings-always-approve", () =>
    always.scrollIntoViewIfNeeded()
  )
  await always.click()
  await expect(always).not.toBeChecked()
  await expect
    .poll(
      async () =>
        (await api.json<{ alwaysApproveTasks: boolean }>("GET", teammate))!
          .alwaysApproveTasks
    )
    .toBe(false)
})
