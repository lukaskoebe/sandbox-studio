import {
  addTeammate,
  approvals,
  expect,
  openRow,
  sandboxName,
  shoot,
  teammateWithChat,
  test,
  type Api,
} from "./fixtures"

// Schedules and reminders (docs/design/scheduled-tasks.md): a schedule's end and its quiet
// runs, schedules teammates propose on a card, the teammate's turns of the day, and the
// reminders agents set with `studio remind`. The e2e Studio looks for due runs and reminders
// every second, and POST /api/e2e/environments/{env}/due/{kind}/{id} makes one due now. The
// agents' calls come from the fake guest as the studio command makes them.

type Task = {
  id: string
  title: string
  schedule?: { runs?: number; quiet?: boolean; repeat: string; time?: string }
  scheduleRuns?: number
  scheduleBy?: string
  nextRunAt?: string
  sandboxId?: string
}

type Reminder = {
  id: string
  state: string
  note: string
  reason?: string
}

async function due(api: Api, env: string, kind: string, id: string) {
  await api.json("POST", `/api/e2e/environments/${env}/due/${kind}/${id}`)
}

async function tasksOf(api: Api, env: string, teammate: string) {
  return (await api.json<Task[]>(
    "GET",
    `/api/environments/${env}/teammates/${teammate}/tasks`
  ))!
}

test("a schedule ends after its runs, and a run that did nothing is marked quiet", async ({
  page,
  api,
  env,
}) => {
  const name = `Runner ${sandboxName("")}`
  const teammate = await addTeammate(api, env, name)
  const sb = await api.createSandbox(sandboxName("runs"), teammate)
  await api.guestReady(sb)
  // The agent answers in a line and runs nothing: Studio sees no card, call, push or change.
  await api.json("PUT", `/api/e2e/sandboxes/${sb}/quiet`, { on: true })
  const title = `Inbox sweep ${sandboxName("")}`

  await page.goto(`/e/${env}/teammates/${teammate}?profile=tasks`)
  await page.getByRole("button", { name: "Add task", exact: true }).click()
  const dialog = page.getByRole("dialog", { name: /^(New|Edit) task$/ })
  await dialog.getByLabel("Title").fill(title)
  await dialog.getByLabel("Schedule").click()
  await page.getByRole("option", { name: "Days" }).click()
  await dialog.getByLabel("Time").fill("09:30")
  await dialog.getByLabel("Ends").click()
  await page.getByRole("option", { name: "After a number of runs" }).click()
  await dialog.getByLabel("Runs").fill("1")
  await dialog.getByText("Only tell me when something changed").click()
  await dialog.getByRole("button", { name: "Add task", exact: true }).click()
  await expect(dialog).toBeHidden()

  // The task's routine, not its runs' rows below.
  const row = page
    .getByRole("region", { name: "Routines" })
    .getByRole("listitem", { name: `Scheduled task: ${title}` })
  await expect(row).toContainText("0 of 1 runs · quiet · set by you · next ")
  const task = (await tasksOf(api, env, teammate)).find(
    (t) => t.title === title
  )!
  expect(task.schedule).toMatchObject({ runs: 1, quiet: true })
  expect(task.scheduleBy).toBe("user")

  await due(api, env, "task", task.id)
  await expect
    .poll(
      async () =>
        (await tasksOf(api, env, teammate)).find((t) => t.id === task.id)
          ?.scheduleRuns,
      { timeout: 20_000 }
    )
    .toBe(1)
  // Its one run made, the schedule ended.
  await expect(row).toContainText("1 of 1 runs · quiet · set by you · ended")
  expect(
    (await tasksOf(api, env, teammate)).find((t) => t.id === task.id)?.nextRunAt
  ).toBeUndefined()

  // The run raised no card and changed nothing: Studio marks it quiet.
  await expect
    .poll(
      async () =>
        (
          await api.json<{ taskId: string; quiet?: boolean }[]>(
            "GET",
            `/api/environments/${env}/teammates/${teammate}/task-runs`
          )
        )?.find((r) => r.taskId === task.id)?.quiet,
      { timeout: 20_000 }
    )
    .toBe(true)
  await page.reload()
  await expect(page.getByText(`Ran “${title}”, quiet`)).toBeVisible()
  await expect(row).toContainText(/last: quiet /)
})

test("a teammate's proposed schedule waits on a card: Decline keeps none, Allow sets it, pinned to its computer", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const name = `Planner ${sandboxName("")}`
  const teammate = await addTeammate(api, env, name)
  const sb = await api.createSandbox(sandboxName("plans"), teammate)
  await api.guestReady(sb)
  const title = `Triage the queue ${sandboxName("")}`

  await page.goto(`/e/${env}`)
  const created = await api.agentCall<{ status: string; task: { id: string } }>(
    sb,
    "task_create",
    {
      title,
      details: "Label new issues and close duplicates.",
      repeat: "days",
      days: "weekdays",
      time: "09:00",
      runs: 10,
      reason: "New issues pile up overnight.",
    }
  )
  expect(created.status).toBe("awaiting approval")
  const taskId = created.task.id
  // Nothing is scheduled yet.
  let task = (await tasksOf(api, env, teammate)).find((t) => t.id === taskId)!
  expect(task.schedule).toBeUndefined()

  const card = () =>
    approvals(page)
      .getByTestId("approval-card")
      .filter({ hasText: `${name} wants to run “${title}” on a schedule` })
  await openRow(card())
  await expect(card()).toContainText("New issues pile up overnight.")
  await expect(card()).toContainText("Label new issues and close duplicates.")
  await expect(card()).toContainText("Every weekday at 09:00")
  await expect(card()).toContainText("10 runs")
  await expect(card()).toContainText("can add notes to it")
  // The proposals' frame: what it changes in the environment file, and the change as its lines.
  await expect(card().locator("[data-slot=proposed-chip]")).toBeVisible()
  await expect(card().getByTestId("proposal-path")).toContainText("Adds to")
  await expect(card().getByTestId("proposal-path")).toContainText(
    /teammates\.[a-z0-9-]+\.schedules/
  )
  await card()
    .getByRole("button", { name: "As a change to the environment file" })
    .click()
  await expect(
    card().getByTestId("proposal-patch").locator("[data-op=add]")
  ).toContainText([`+ - task: ${title}`, "+ repeat: days", "+ runs: 10"])
  await card().getByRole("button", { name: "Decline…" }).click()
  await page
    .getByRole("textbox", { name: `Note for ${name}` })
    .fill("Mornings are busy.")
  await page.getByRole("button", { name: "Decline the schedule" }).click()
  await expect(card()).toHaveCount(0)
  task = (await tasksOf(api, env, teammate)).find((t) => t.id === taskId)!
  expect(task.schedule).toBeUndefined()

  // Asked again, the user allows it.
  const again = await api.agentCall<{ status: string }>(sb, "task_schedule", {
    task_id: taskId,
    repeat: "days",
    days: "weekdays",
    time: "14:00",
    runs: 5,
    reason: "Afternoons, then.",
  })
  expect(again.status).toBe("awaiting approval")
  await openRow(card())
  await expect(card()).toContainText("Afternoons, then.")
  await card().getByRole("button", { name: "Apply", exact: true }).click()
  await expect(card()).toHaveCount(0)
  await expect
    .poll(async () => {
      const t = (await tasksOf(api, env, teammate)).find((x) => x.id === taskId)
      return [t?.schedule?.runs, t?.scheduleBy, t?.sandboxId]
    })
    .toEqual([5, "teammate", sb])

  await page.goto(`/e/${env}/teammates/${teammate}?profile=tasks`)
  const row = page
    .getByRole("region", { name: "Routines" })
    .getByRole("listitem", { name: `Scheduled task: ${title}` })
  await expect(row).toContainText("0 of 5 runs")
  await expect(row).toContainText(`set by ${name} on `)
})

// The user changes the task's schedule after the teammate proposed one: the card says why it
// can't be applied as it is, shows both, and asks the teammate to propose it again.
test("a proposed schedule the task's schedule changed under can't be applied as it is", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const name = `Planner ${sandboxName("")}`
  const teammate = await addTeammate(api, env, name)
  const sb = await api.createSandbox(sandboxName("plans"), teammate)
  await api.guestReady(sb)
  const title = `Update dependencies ${sandboxName("")}`
  const task = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/teammates/${teammate}/tasks`,
    {
      title,
      schedule: { repeat: "days", days: ["mon"], time: "09:00" },
    }
  ))!
  const proposed = await api.agentCall<{ status: string; approval: string }>(
    sb,
    "task_schedule",
    {
      task_id: task.id,
      repeat: "days",
      days: "mon,thu",
      time: "09:00",
      runs: 5,
      reason: "Twice a week keeps the diffs small.",
    }
  )
  expect(proposed.status).toBe("awaiting approval")
  // The user moves it to 07:00 meanwhile.
  await api.json(
    "PUT",
    `/api/environments/${env}/teammates/${teammate}/tasks/${task.id}`,
    { title, schedule: { repeat: "days", days: ["mon"], time: "07:00" } }
  )

  await page.goto(`/e/${env}`)
  const card = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: title })
  await openRow(card)
  await expect(card.getByTestId("proposal-path")).toContainText("Changes")
  await expect(card.getByTestId("proposal-stale")).toContainText(
    `Can't apply it as it is. The task's schedule changed after ${name} proposed this.`
  )
  await expect(card.getByRole("button", { name: "Apply" })).toHaveCount(0)
  // The schedule it was proposed against is no longer the task's.
  await expect(card).toContainText("When proposed")
  await card.getByRole("button", { name: "See both" }).click()
  const patch = card.getByTestId("proposal-patch")
  await expect(patch.locator("[data-op=del]")).toContainText([
    '- time: "07:00"',
    "- days: [mon]",
  ])
  await expect(patch.locator("[data-op=add]")).toContainText([
    '+ time: "09:00"',
    "+ days: [mon, thu]",
  ])
  await card.getByRole("button", { name: `Ask ${name} again` }).click()
  await expect(card).toHaveCount(0)
  const status = await api.agentCall<{
    status: string
    result?: { status: string; note?: string }
  }>(sb, "approval_status", { approval: proposed.approval })
  expect(status.status).toBe("denied")
  expect(status.result?.note).toContain("propose the change again")
  const after = (await tasksOf(api, env, teammate)).find(
    (t) => t.id === task.id
  )
  expect(after?.schedule?.time).toBe("07:00")
})

test("past its turns of the day a teammate's reminder waits for a card, and Allow lets it through", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const { name, teammate, sb, chat, main } = await teammateWithChat(
    page,
    api,
    env,
    `Budget ${sandboxName("")}`
  )
  // One turn a day without the user.
  await api.json(
    "PUT",
    `/api/environments/${env}/teammates/${teammate}/turns`,
    {
      perDay: 1,
    }
  )
  const remind = async (note: string) =>
    (
      await api.agentCall<{ reminder: string }>(
        sb,
        "remind",
        { note, in: "20m" },
        chat
      )
    ).reminder
  const reminder = async (id: string) =>
    (
      await api.json<Reminder[]>(
        "GET",
        `/api/environments/${env}/reminders?chatId=${chat}`
      )
    )?.find((r) => r.id === id)

  // The first reminder spends the day's one turn.
  const first = await remind("check the build")
  await due(api, env, "reminder", first)
  await expect
    .poll(async () => (await reminder(first))?.state, { timeout: 20_000 })
    .toBe("sent")
  await expect(main).toContainText("Reminder you set at")

  // The second waits for the card.
  const second = await remind("check it again")
  await due(api, env, "reminder", second)
  await page.goto(`/e/${env}`)
  const card = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: `${name} has used its 1 turn of the day` })
  await expect(card).toBeVisible({ timeout: 20_000 })
  expect((await reminder(second))?.state).toBe("pending")
  expect((await reminder(second))?.reason).toContain("1 turn of the day")
  await card.getByRole("button", { name: "Allow 24 more" }).click()
  await expect(card).toHaveCount(0)
  await expect
    .poll(async () => (await reminder(second))?.state, { timeout: 20_000 })
    .toBe("sent")

  // The teammate's settings show the day's turns.
  const turns = (await api.json<{ used: number; extra: number }>(
    "GET",
    `/api/environments/${env}/teammates/${teammate}/turns`
  ))!
  expect(turns).toMatchObject({ used: 2, extra: 24 })
})

test("a reminder shows in its chat, on its computer and in Activity, and comes back as Studio's message; Cancel drops one", async ({
  page,
  api,
  env,
}) => {
  const { sb, chat, main } = await teammateWithChat(
    page,
    api,
    env,
    `Reminder ${sandboxName("")}`
  )
  const note = `check the deploy ${sandboxName("")}`
  const set = await api.agentCall<{
    reminder: string
    due: string
    message: string
  }>(sb, "remind", { note, in: "20m" }, chat)
  // The answer echoes the time in Studio's local time.
  expect(set.due).toMatch(
    /^\d\d:\d\d \(.+\)$|^\w{3} \d+ \w{3} \d\d:\d\d \(.+\)$/
  )
  expect(set.message).toContain("Studio writes")

  // The chat's reminders show above its composer, each with Cancel.
  const banner = main.getByRole("region", {
    name: "Reminders in this chat",
    exact: true,
  })
  await expect(banner).toContainText(note)
  await expect(banner).toContainText("Studio writes it here at")

  // The computer's Details list it.
  await page.goto(`/e/${env}/sandboxes/${sb}?tab=details`)
  const card = page.getByRole("region", { name: "Reminders", exact: true })
  await expect(card).toContainText(note)
  await expect(
    card.getByRole("button", { name: /^Cancel the reminder of / })
  ).toBeVisible()

  // Its time comes: Studio writes the note into the chat as its own message.
  await due(api, env, "reminder", set.reminder)
  await page.goto(`/e/${env}/chats/${chat}`)
  await expect(page.getByTestId("sent-message").last()).toContainText(
    new RegExp(`Reminder you set at \\d\\d:\\d\\d: ${note}`),
    { timeout: 20_000 }
  )
  await expect(main).toContainText("Studio, from the agent's reminder")
  await expect(banner).toHaveCount(0)
  // The agent is told it is Studio's message, not the user's.
  await expect
    .poll(async () => {
      const agents = (await api.guest(sb)).acp.filter((a) => a.chat === chat)
      return JSON.stringify(agents.at(-1)?.prompts.at(-1) ?? "")
    })
    .toContain("This message is from Studio, not the user")

  // Another, cancelled from the chat.
  const other = `look at the logs ${sandboxName("")}`
  await api.agentCall(sb, "remind", { note: other, in: "1h" }, chat)
  await expect(banner).toContainText(other)
  await banner.getByRole("button", { name: /^Cancel the reminder of / }).click()
  await expect(banner).toHaveCount(0)

  // Activity has them: set, sent, and the one cancelled by the user.
  await page.goto(`/e/${env}/activity`)
  const rows = page.getByRole("row")
  await expect(
    rows.filter({ hasText: other }).filter({ hasText: "Cancelled by you" })
  ).toBeVisible()
  await expect(
    rows.filter({ hasText: note }).filter({ hasText: "Told the chat" })
  ).toBeVisible()
})

test("a chat holds several reminders: each shows with Cancel, and two due together come in one message", async ({
  page,
  api,
  env,
}) => {
  const { sb, chat, main } = await teammateWithChat(
    page,
    api,
    env,
    `Planner ${sandboxName("")}`
  )
  const packing = `DM about the packing list ${sandboxName("")}`
  const voucher = `DM about the voucher ${sandboxName("")}`
  const later = `look at the logs ${sandboxName("")}`
  const a = await api.agentCall<{ reminder: string }>(
    sb,
    "remind",
    { note: packing, in: "2h" },
    chat
  )
  const b = await api.agentCall<{
    reminder: string
    replaced?: string
    pending: { reminder: string; note: string }[]
  }>(sb, "remind", { note: voucher, in: "3h" }, chat)
  // The second adds to the first, and the answer lists both.
  expect(b.replaced).toBeUndefined()
  expect(b.pending.map((p) => p.note)).toEqual([packing, voucher])
  const c = await api.agentCall<{ reminder: string }>(
    sb,
    "remind",
    { note: later, in: "5h" },
    chat
  )

  const banner = main.getByRole("region", {
    name: "Reminders in this chat",
    exact: true,
  })
  await expect(banner).toContainText("3 reminders")
  await expect(banner.getByRole("listitem")).toHaveCount(3)
  await expect(
    banner.getByRole("button", { name: /^Cancel the reminder of / })
  ).toHaveCount(3)
  await shoot(page, "chat-reminders", async () => {
    await banner.scrollIntoViewIfNeeded()
  })

  // Cancel drops only its own.
  await banner
    .getByRole("listitem")
    .filter({ hasText: later })
    .getByRole("button", { name: /^Cancel the reminder of / })
    .click()
  await expect(banner.getByRole("listitem")).toHaveCount(2)
  await expect(banner).not.toContainText(later)

  // The two left come due together: one message carries both notes.
  await due(api, env, "reminder", `${a.reminder},${b.reminder}`)
  const sent = page.getByTestId("sent-message").last()
  await expect(sent).toContainText("2 reminders you set came due", {
    timeout: 20_000,
  })
  await expect(sent).toContainText(packing)
  await expect(sent).toContainText(voucher)
  await expect(banner).toHaveCount(0)
  const list = await api.json<Reminder[]>(
    "GET",
    `/api/environments/${env}/reminders?chatId=${chat}`
  )
  expect(Object.fromEntries((list ?? []).map((r) => [r.id, r.state]))).toEqual({
    [a.reminder]: "sent",
    [b.reminder]: "sent",
    [c.reminder]: "cancelled",
  })
})

test("work nobody started that hit the model's limit says when Studio tries it again, until the user writes", async ({
  page,
  api,
  env,
}, testInfo) => {
  const teammate = await addTeammate(api, env, `Limit ${sandboxName("")}`)
  const sb = await api.createSandbox(sandboxName("limit"), teammate)
  await api.guestReady(sb)
  // The agent's first prompt fails as Claude Code does at its limit, and the next one answers.
  await api.json("PUT", `/api/e2e/sandboxes/${sb}/quiet`, {
    on: true,
    fail: "You've hit your 5-hour limit · resets 11:10am (UTC)",
  })
  const chat = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/sandboxes/${sb}/chats`
  ))!.id
  await page.goto(`/e/${env}/chats/${chat}`)
  const main = page.getByRole("main")
  const { reminder } = await api.agentCall<{ reminder: string }>(
    sb,
    "remind",
    { note: "look at the build", in: "1h" },
    chat
  )
  await due(api, env, "reminder", reminder)

  await expect(main).toContainText("You've hit your 5-hour limit", {
    timeout: 20_000,
  })
  const again = main.getByText(
    /Studio tries this again at .+, unless you write here first\./
  )
  await expect(again).toBeVisible()
  await shoot(
    page,
    "chat-retry",
    async () => {
      await again.scrollIntoViewIfNeeded()
    },
    testInfo.outputDir
  )

  // The user's own message goes at once.
  await main.getByRole("textbox", { name: "Message" }).fill("Anything new?")
  await main.getByRole("button", { name: "Send" }).click()
  await expect(main).toContainText("Nothing new since the last run.")
})
