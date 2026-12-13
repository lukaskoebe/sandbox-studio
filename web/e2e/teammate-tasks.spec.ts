import { addTeammate, expect, sandboxName, shoot, test } from "./fixtures"

test("a task is added in the profile's tasks and marked done, and the server keeps it", async ({
  page,
  api,
  env,
}) => {
  const name = sandboxName("Lister")
  const id = await addTeammate(api, env, name)
  const title = `Write the release notes ${name}`

  await page.goto(`/e/${env}/teammates/${id}?profile=tasks`)
  await page.getByRole("button", { name: "Add task", exact: true }).click()
  const dialog = page.getByRole("dialog", { name: /^(New|Edit) task$/ })
  await dialog.getByLabel("Title").fill(title)
  await dialog.getByLabel("Details").fill("Cover the tasks and the check-ins.")
  await dialog.getByRole("button", { name: "Add task", exact: true }).click()
  await expect(dialog).toBeHidden()

  const row = page.getByRole("listitem").filter({ hasText: title })
  await expect(row).toBeVisible()
  await expect(row).toContainText("Open")
  await row.getByRole("checkbox").click()
  await expect(row).toContainText("Done")

  const tasks = await api.json<{ title: string; status: string }[]>(
    "GET",
    `/api/environments/${env}/teammates/${id}/tasks`
  )
  expect(tasks?.find((t) => t.title === title)?.status).toBe("done")
})

test("check-ins start off, then save their schedule on the settings page", async ({
  page,
  api,
  env,
}) => {
  const name = sandboxName("Checker")
  const id = await addTeammate(api, env, name)
  const teammate = `/api/environments/${env}/teammates/${id}`
  const schedule = async () =>
    (await api.json<{ heartbeat?: { everyHours: number } }>("GET", teammate))
      ?.heartbeat

  await page.goto(`/e/${env}/teammates/${id}?profile=settings&open=checkins`)
  const toggle = page.getByRole("switch", { name: "Check in on open tasks" })
  await expect(toggle).not.toBeChecked()
  expect(await schedule()).toBeUndefined()

  await toggle.click()
  await expect(toggle).toBeChecked()
  await expect(page.getByLabel("Every (hours)")).toHaveValue("4")
  await page.getByLabel("Every (hours)").fill("2")
  // The times save as they are changed.
  await expect.poll(async () => (await schedule())?.everyHours).toBe(2)
  // The card's summary says the schedule.
  await expect(
    page.getByRole("button", {
      name: "Check-ins Every 2 hours, 09:00 to 18:00 local time",
    })
  ).toBeVisible()

  await toggle.click()
  await expect(toggle).not.toBeChecked()
  await expect.poll(schedule).toBeUndefined()
  await expect(
    page.getByRole("button", { name: "Check-ins Off" })
  ).toBeVisible()
})

test("a task gets a schedule in its dialog, its routine shows the next run, and Run now says why it can't start", async ({
  page,
  api,
  env,
}) => {
  const name = sandboxName("Planner")
  const id = await addTeammate(api, env, name)
  const title = `CI triage ${name}`
  type Listed = {
    id: string
    title: string
    schedule?: { repeat: string; days?: string[]; everyHours?: number }
    nextRunAt?: string
  }
  const listed = async () =>
    (
      await api.json<Listed[]>(
        "GET",
        `/api/environments/${env}/teammates/${id}/tasks`
      )
    )?.find((t) => t.title === title)

  await page.goto(`/e/${env}/teammates/${id}?profile=tasks`)
  await page.getByRole("button", { name: "Add task", exact: true }).click()
  const dialog = page.getByRole("dialog", { name: /^(New|Edit) task$/ })
  await dialog.getByLabel("Title").fill(title)
  await dialog.getByLabel("Schedule").click()
  await page.getByRole("option", { name: "Days" }).click()
  await expect(dialog.getByRole("button", { name: "Mon" })).toHaveAttribute(
    "aria-pressed",
    "true"
  )
  await dialog.getByLabel("Time").fill("09:30")
  await expect(
    dialog.getByText("Every weekday around 09:30, in this Studio's local time.")
  ).toBeVisible()
  await dialog.getByRole("button", { name: "Add task", exact: true }).click()
  await expect(dialog).toBeHidden()

  // The schedule is the task's routine; its task row only says it has one.
  const row = page
    .getByRole("listitem")
    .filter({ hasText: title })
    .filter({ has: page.getByRole("checkbox") })
  const routine = page
    .getByRole("region", { name: "Routines" })
    .getByRole("listitem", { name: `Scheduled task: ${title}` })
  await expect(row).toContainText("⟳ Routine")
  await expect(routine).toContainText(
    "every weekday at 09:30 · one thread · set by you · next "
  )
  const saved = await listed()
  expect(saved?.schedule?.days).toEqual(["mon", "tue", "wed", "thu", "fri"])
  expect(saved?.nextRunAt).toBeTruthy()
  // Up to ten minutes before its time, the same for the task every day.
  const minute = new Date(saved!.nextRunAt!).getMinutes()
  expect(minute).toBeGreaterThanOrEqual(20)
  expect(minute).toBeLessThanOrEqual(30)

  // The teammate has no sandbox, so Run now is refused with why.
  await routine.getByRole("button", { name: "Run now" }).click()
  await expect(page.getByText("The run did not start")).toBeVisible()
  await expect(page.getByText(/has no sandbox to work in/)).toBeVisible()

  // Every few hours instead, then no schedule at all.
  await row.getByRole("button", { name: title }).click()
  await dialog.getByLabel("Schedule").click()
  await page.getByRole("option", { name: "Every N hours" }).click()
  await expect(
    dialog.getByText(
      "Every 4 hours, 08:00–20:00, a few minutes past the hour, in this Studio's local time."
    )
  ).toBeVisible()
  await dialog.getByRole("button", { name: "Save" }).click()
  await expect(dialog).toBeHidden()
  await expect(routine).toContainText("every 4 hours, 08:00–20:00")
  await expect.poll(async () => (await listed())?.schedule?.everyHours).toBe(4)

  await row.getByRole("button", { name: title }).click()
  await dialog.getByLabel("Schedule").click()
  await page.getByRole("option", { name: "Off" }).click()
  await dialog.getByRole("button", { name: "Save" }).click()
  await expect(dialog).toBeHidden()
  await expect(row).not.toContainText("⟳")
  await expect.poll(async () => (await listed())?.schedule).toBeUndefined()
  await expect(routine).toHaveCount(0)
})

test("a schedule and the check-ins pick the model their runs start on, and Routines names it", async ({
  page,
  api,
  env,
}) => {
  const name = sandboxName("Picker")
  const id = await addTeammate(api, env, name, { models: ["claude-opus-5-5"] })
  const title = `Nightly sweep ${name}`
  const shots = process.env.STUDIO_E2E_SHOTS

  await page.goto(`/e/${env}/teammates/${id}?profile=tasks`)
  await page.getByRole("button", { name: "Add task", exact: true }).click()
  const dialog = page.getByRole("dialog", { name: /^(New|Edit) task$/ })
  await dialog.getByLabel("Title").fill(title)
  await dialog.getByLabel("Schedule").click()
  await page.getByRole("option", { name: "Days" }).click()
  const model = dialog.getByLabel("Model")
  await expect(model).toContainText("claude-sonnet-5-5 (default)")
  await model.click()
  await page.getByRole("option", { name: "claude-opus-5-5" }).click()
  await expect(model).toContainText("claude-opus-5-5")
  if (shots)
    for (const scheme of ["light", "dark"] as const)
      for (const width of [1280, 390]) {
        await page.emulateMedia({ colorScheme: scheme })
        await page.setViewportSize({ width, height: 900 })
        await model.scrollIntoViewIfNeeded()
        await page.screenshot({
          path: `${shots}/task-model-${width}-${scheme}.png`,
        })
      }
  await page.emulateMedia({ colorScheme: "light" })
  await page.setViewportSize({ width: 1280, height: 800 })
  await dialog.getByRole("button", { name: "Add task", exact: true }).click()
  await expect(dialog).toBeHidden()

  const tasks = await api.json<
    { title: string; schedule?: { model?: string } }[]
  >("GET", `/api/environments/${env}/teammates/${id}/tasks`)
  expect(tasks?.find((t) => t.title === title)?.schedule?.model).toBe(
    "claude-opus-5-5"
  )
  const routine = page
    .getByRole("region", { name: "Routines" })
    .getByRole("listitem", { name: `Scheduled task: ${title}` })
  await expect(routine).toContainText("· on claude-opus-5-5")

  // The check-ins have the same choice.
  await page.goto(`/e/${env}/teammates/${id}?profile=settings&open=checkins`)
  await page.getByRole("switch", { name: "Check in on open tasks" }).click()
  const checkins = page.getByLabel("Model", { exact: true })
  await checkins.click()
  await page.getByRole("option", { name: "claude-opus-5-5" }).click()
  await expect
    .poll(
      async () =>
        (
          await api.json<{ heartbeat?: { model?: string } }>(
            "GET",
            `/api/environments/${env}/teammates/${id}`
          )
        )?.heartbeat?.model
    )
    .toBe("claude-opus-5-5")
  if (shots)
    for (const scheme of ["light", "dark"] as const)
      for (const width of [1280, 390]) {
        await page.emulateMedia({ colorScheme: scheme })
        await page.setViewportSize({ width, height: 900 })
        await page.screenshot({
          path: `${shots}/checkin-model-${width}-${scheme}.png`,
        })
      }
})

test("a teammate's notes stay apart from the task's details and show in its dialog, newest first", async ({
  page,
  api,
  env,
}) => {
  const name = sandboxName("Noter")
  const id = await addTeammate(api, env, name)
  const sb = await api.createSandbox(sandboxName("notes"), id)
  await api.guestReady(sb)
  const title = `Watch the queue ${name}`
  const task = await api.agentCall<{ id: string }>(sb, "task_create", {
    title,
    details: "Check the queue and close duplicates.",
  })
  // Agents name the task's ID as they like.
  await api.agentCall(sb, "task_add_note", {
    id: task.id,
    note: "Closed two duplicates.",
  })
  await api.agentCall(sb, "task_add_note", {
    taskId: task.id,
    note: "Queue empty.",
  })

  await page.goto(`/e/${env}/teammates/${id}?profile=tasks`)
  await page
    .getByRole("listitem")
    .filter({ hasText: title })
    .getByRole("button", { name: title })
    .click()
  const dialog = page.getByRole("dialog", { name: "Edit task" })
  await expect(dialog.getByLabel("Details")).toHaveValue(
    "Check the queue and close duplicates."
  )
  const notes = dialog.getByRole("list", { name: "Notes" })
  await expect(notes.getByRole("listitem")).toHaveCount(2)
  await expect(notes.getByRole("listitem").first()).toContainText(
    "Queue empty."
  )
  await expect(notes.getByRole("listitem").last()).toContainText(
    "Closed two duplicates."
  )
  await shoot(page, "task-notes", () => notes.scrollIntoViewIfNeeded())
})
