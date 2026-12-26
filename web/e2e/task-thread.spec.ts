import type { Page } from "@playwright/test"
import {
  addTeammate,
  browsing,
  clickPage,
  expect,
  sandboxName,
  signInPage,
  test,
  type Api,
} from "./fixtures"

// A task's scheduled runs continue one thread (docs/teammates.md#scheduled-tasks): each run
// starts with a divider, a quiet run folds to it, and the agent keeps the conversation until its
// context is half full, when Studio compacts it, or starts a new session in the same thread. The
// fake guest's quiet agents answer each prompt in a line and say how full their context is.

type Task = { id: string; runChatId?: string }
type FromRun = {
  runId: string
  dueAt?: string
  quiet?: boolean
  compact?: boolean
  fresh?: boolean
}
type Log = {
  chat: { id: string; state: string; quiet?: boolean; title: string }
  items: { kind: string; user?: { text: string; run?: FromRun } }[]
}

/** Screenshots of the page at both widths and in both schemes. */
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

/** A teammate with a computer whose agents answer quietly, using context tokens of 200000. */
async function quietTeammate(api: Api, env: string, context: number) {
  const name = sandboxName("Keeper")
  const teammate = await addTeammate(api, env, name)
  const sb = await api.createSandbox(sandboxName("web"), teammate)
  await api.guestReady(sb)
  await api.json("PUT", `/api/e2e/sandboxes/${sb}/quiet`, { on: true, context })
  return { name, teammate, sb }
}

function taskRuns(api: Api, env: string, teammate: string, taskId: string) {
  const task = async () =>
    (await api.json<Task[]>(
      "GET",
      `/api/environments/${env}/teammates/${teammate}/tasks`
    ))!.find((t) => t.id === taskId)!
  const log = async (chat: string) =>
    (await api.json<Log>("GET", `/api/environments/${env}/chats/${chat}`))!
  /** The run marks of the thread's messages, once its turns are over. */
  const marks = async (chat: string) => {
    const l = await log(chat)
    if (l.chat.state !== "idle") return undefined
    return l.items.flatMap((i) => (i.user?.run ? [i.user.run] : []))
  }
  /** Makes the task's next run due now, and waits until it ran in the thread. */
  const due = async (thread: string | undefined, runs: number) => {
    await api.json("POST", `/api/e2e/environments/${env}/due/task/${taskId}`)
    let id = thread
    await expect
      .poll(
        async () => {
          id ??= (await task()).runChatId
          const m = id ? await marks(id) : undefined
          return m?.filter((r) => !r.compact).length
        },
        { timeout: 30_000 }
      )
      .toBe(runs)
    return id!
  }
  return { task, log, marks, due }
}

test("a task's runs continue one thread: each starts with a divider, and a quiet run folds to it", async ({
  page,
  api,
  env,
}) => {
  const { name, teammate } = await quietTeammate(api, env, 30_000)
  const title = `Inbox sweep ${name}`
  const task = (await api.json<Task>(
    "POST",
    `/api/environments/${env}/teammates/${teammate}/tasks`,
    {
      title,
      schedule: {
        repeat: "days",
        days: ["mon", "tue", "wed", "thu", "fri", "sat", "sun"],
        time: "09:00",
        quiet: true,
      },
    }
  ))!
  const runs = taskRuns(api, env, teammate, task.id)
  // The first visit: threads that start after it are new until opened.
  await page.goto(`/e/${env}/teammates/${teammate}`)
  const row = page.locator("[data-inbox-row]").filter({ hasText: title })
  const news = row.getByTitle("New since you last looked")

  // Two scheduled runs, both quiet, go into one thread named after the task.
  const thread = await runs.due(undefined, 1)
  await expect.poll(async () => (await runs.log(thread)).chat.quiet).toBe(true)
  expect(await runs.due(thread, 2)).toBe(thread)
  await expect.poll(async () => (await runs.log(thread)).chat.quiet).toBe(true)
  const log = await runs.log(thread)
  expect(log.chat.title).toBe(title)
  const marks = (await runs.marks(thread))!
  expect(marks.map((r) => [!!r.dueAt, !!r.quiet, !!r.fresh])).toEqual([
    [true, true, false],
    [true, true, false],
  ])
  // The second run went on in the conversation.
  expect(log.items.filter((i) => i.kind === "user")[1].user?.text).toContain(
    "your earlier runs are above"
  )
  // Quiet runs aren't news.
  await page.reload()
  await expect(row).toBeVisible()
  await expect(news).toHaveCount(0)
  // Away from the page, which would see the runs it follows as they work.
  await page.goto("about:blank")

  // Run now is the user's ask: it is news, and isn't folded.
  await api.json(
    "POST",
    `/api/environments/${env}/teammates/${teammate}/tasks/${task.id}/run`
  )
  // Its turn is over (marks waits for the thread to be idle), and it ended the thread's quiet.
  await expect
    .poll(async () => (await runs.marks(thread))?.length, { timeout: 30_000 })
    .toBe(3)
  expect((await runs.log(thread)).chat.quiet).toBeFalsy()
  // A quiet run after it doesn't hide that news, which nobody saw yet.
  await runs.due(thread, 4)
  await expect.poll(async () => (await runs.log(thread)).chat.quiet).toBe(true)
  await page.goto(`/e/${env}/teammates/${teammate}`)
  await expect(row).toBeVisible()
  await expect(news).toHaveCount(1)

  await page.goto(`/e/${env}/chats/${thread}`)
  const main = page.getByRole("main")
  const starts = main.getByTestId("run-start")
  await expect(starts).toHaveCount(4)
  const folded = starts.getByRole("button", {
    name: /^Scheduled run · .* · quiet$/,
  })
  await expect(folded).toHaveCount(3)
  await expect(folded.first()).toHaveAttribute("aria-expanded", "false")
  await expect(starts.nth(2)).toContainText(/^Run now · /)
  // The quiet runs show their dividers alone; Run now's answer shows.
  await expect(main.getByText("Nothing new since the last run.")).toHaveCount(1)
  await shoot(page, "thread-runs", async () => {
    await starts.first().scrollIntoViewIfNeeded()
  })
  await folded.first().click()
  await expect(folded.first()).toHaveAttribute("aria-expanded", "true")
  await expect(main.getByText("Nothing new since the last run.")).toHaveCount(2)
  await starts
    .first()
    .getByRole("button", { name: "Studio's message to the agent" })
    .click()
  await expect(starts.first()).toContainText("This chat is the task's thread")

  // The Routines row says the runs share a thread; the dialog makes each run its own.
  await page.goto(`/e/${env}/teammates/${teammate}?profile=tasks`)
  const routine = page
    .getByRole("region", { name: "Routines" })
    .getByRole("listitem", { name: `Scheduled task: ${title}` })
  await expect(routine).toContainText("every day at 09:00 · one thread")
  await shoot(page, "routines-thread", async () => {
    await routine.scrollIntoViewIfNeeded()
  })
  await page
    .getByRole("listitem")
    .filter({ hasText: title })
    .filter({ has: page.getByRole("checkbox") })
    .getByRole("button", { name: title })
    .click()
  const dialog = page.getByRole("dialog", { name: "Edit task" })
  const same = dialog.getByRole("switch", { name: /Continue in one thread/ })
  await expect(same).toBeChecked()
  await shoot(page, "task-thread", async () => {
    await same.scrollIntoViewIfNeeded()
  })
  await same.click()
  await expect(dialog).toContainText("Every run opens a thread of its own")
  await dialog.getByRole("button", { name: "Save" }).click()
  await expect(dialog).toBeHidden()
  await expect(routine).toContainText("every day at 09:00 · a thread per run")
})

test("a thread whose context is half full is compacted after its run, and the next run starts a new session there", async ({
  page,
  api,
  env,
}) => {
  const { name, teammate, sb } = await quietTeammate(api, env, 120_000)
  const title = `Release notes ${name}`
  const task = (await api.json<Task>(
    "POST",
    `/api/environments/${env}/teammates/${teammate}/tasks`,
    {
      title,
      schedule: { repeat: "hours", everyHours: 1, fromHour: 0, toHour: 24 },
    }
  ))!
  const runs = taskRuns(api, env, teammate, task.id)
  const thread = await runs.due(undefined, 1)
  // Studio's /compact follows the run that left the context at 120000 of 200000 tokens.
  await expect
    .poll(async () => (await runs.marks(thread))?.map((r) => !!r.compact), {
      timeout: 30_000,
    })
    .toEqual([false, true])
  // The fake agent's context stays as full: the next run starts a new session, with the last
  // run's final message.
  await runs.due(thread, 2)
  const marks = (await runs.marks(thread))!.filter((r) => !r.compact)
  expect(marks.map((r) => !!r.fresh)).toEqual([false, true])
  const prompt = (await runs.log(thread)).items
    .filter((i) => i.user?.run && !i.user.run.compact)
    .at(-1)?.user?.text
  expect(prompt).toContain(
    "<studio-last-run>\nNothing new since the last run.\n</studio-last-run>"
  )
  const guest = await api.guest(sb)
  expect(
    guest.acp.some((a) =>
      a.prompts.some((p) => JSON.stringify(p).includes("/compact"))
    )
  ).toBe(true)

  await page.goto(`/e/${env}/chats/${thread}`)
  const main = page.getByRole("main")
  await expect(main.getByTestId("run-compact").first()).toBeVisible()
  await expect(main.getByTestId("run-start").last()).toContainText(
    " · new session"
  )
  await shoot(page, "thread-compact", async () => {
    await main.getByTestId("run-compact").first().scrollIntoViewIfNeeded()
  })
})

test("a teammate's check-ins continue one thread, with a divider each, and the settings give each its own", async ({
  page,
  api,
  env,
}) => {
  const { teammate } = await quietTeammate(api, env, 30_000)
  const base = `/api/environments/${env}/teammates/${teammate}`
  await api.json("POST", `${base}/tasks`, { title: "Sort the inbox" })
  // Quiet check-ins every hour, all day; they continue one thread by default.
  await api.json("PUT", `${base}/heartbeat`, {
    everyHours: 1,
    fromHour: 0,
    toHour: 24,
    quiet: true,
  })
  type Beat = { chatId?: string; outcome: string; quiet?: boolean }
  const beats = async () =>
    (await api.json<Beat[]>("GET", `${base}/heartbeats`)) ?? []
  const log = async (chat: string) =>
    (await api.json<Log>("GET", `/api/environments/${env}/chats/${chat}`))!
  /** Makes the next check-in due now, and waits until its turn in the thread is over. */
  const due = async (count: number) => {
    await api.json(
      "POST",
      `/api/e2e/environments/${env}/due/checkin/${teammate}`
    )
    await expect
      .poll(
        async () => {
          const chat = (await beats())[0]?.chatId
          const l = chat ? await log(chat) : undefined
          if (l?.chat.state !== "idle") return undefined
          return l.items.filter((i) => i.user?.run && !i.user.run.compact)
            .length
        },
        { timeout: 30_000 }
      )
      .toBe(count)
    return (await beats())[0].chatId!
  }

  const thread = await due(1)
  expect(await due(2)).toBe(thread)
  await expect.poll(async () => (await log(thread)).chat.quiet).toBe(true)
  const l = await log(thread)
  expect(l.chat.title).toBe("Check-ins")
  const users = l.items.filter((i) => i.kind === "user")
  expect(users[0].user?.text).toContain("This chat is your check-in thread")
  expect(users[1].user?.text).toContain("your earlier check-ins are above")
  expect((await beats()).map((b) => [b.chatId, b.quiet])).toEqual([
    [thread, true],
    [thread, true],
  ])

  await page.goto(`/e/${env}/chats/${thread}`)
  const main = page.getByRole("main")
  const starts = main.getByTestId("run-start")
  await expect(starts).toHaveCount(2)
  const folded = starts.getByRole("button", { name: /^Check-in · .* · quiet$/ })
  await expect(folded).toHaveCount(2)
  await expect(main.getByText("Nothing new since the last run.")).toHaveCount(0)
  await shoot(page, "checkin-thread", async () => {
    await starts.first().scrollIntoViewIfNeeded()
  })
  await folded.first().click()
  await expect(main.getByText("Nothing new since the last run.")).toHaveCount(1)

  // The Routines row says the check-ins share a thread and are quiet.
  await page.goto(`/e/${env}/teammates/${teammate}?profile=tasks`)
  const routine = page
    .getByRole("region", { name: "Routines" })
    .getByRole("listitem", { name: "Check-ins: Check-ins" })
  await expect(routine).toContainText(
    "every 1 h, 00:00–24:00 · one thread · quiet"
  )
  await expect(page.getByText("2 quiet check-ins")).toBeVisible()
  await shoot(page, "routines-checkins", async () => {
    await routine.scrollIntoViewIfNeeded()
  })

  // The settings give each check-in a thread of its own.
  await page.goto(
    `/e/${env}/teammates/${teammate}?profile=settings&open=checkins`
  )
  const same = page.getByRole("switch", { name: /Continue in one thread/ })
  await expect(same).toBeChecked()
  await expect(
    page.getByRole("switch", { name: /Only tell me when something changed/ })
  ).toBeChecked()
  await shoot(page, "checkin-settings", async () => {
    await same.scrollIntoViewIfNeeded()
  })
  await same.click()
  await expect(
    page.getByText("Every check-in opens a thread of its own")
  ).toBeVisible()
  await expect
    .poll(
      async () =>
        (await api.json<{ heartbeat?: { thread?: string } }>("GET", base))
          ?.heartbeat?.thread
    )
    .toBe("new")
  const other = await due(1)
  expect(other).not.toBe(thread)
  await page.goto(`/e/${env}/teammates/${teammate}?profile=tasks`)
  await expect(routine).toContainText("· a thread per check-in · quiet")
})

// A routine's thread, a task's or the check-ins', is a chat the user takes part in: browser
// notes can go to it and @ mentions name it. A run's chat of its own stays out of the notes.
test("a task's and the check-in thread take browser notes and mentions", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const { name, tm, sb, base } = await browsing(page, api, env)
  await api.json("PUT", `/api/e2e/sandboxes/${sb}/quiet`, {
    on: true,
    context: 30_000,
  })
  const tasks = `/api/environments/${env}/teammates/${tm}/tasks`
  const every = {
    repeat: "days",
    days: ["mon", "tue", "wed", "thu", "fri", "sat", "sun"],
    time: "09:00",
  }
  const mark = Math.random().toString(36).slice(2, 8)
  const sweep = `Inbox sweep ${mark}`
  const own = `Label sweep ${Math.random().toString(36).slice(2, 6)}`
  const thread = (await api.json<Task>("POST", tasks, {
    title: sweep,
    schedule: every,
  }))!
  const single = (await api.json<Task>("POST", tasks, {
    title: own,
    schedule: { ...every, thread: "new" },
  }))!
  await api.json("POST", tasks, { title: "Sort the inbox" })
  const threadId = await taskRuns(api, env, tm, thread.id).due(undefined, 1)
  // A run of its own: its chat is the task's, titled after the task and the time.
  await api.json("POST", `/api/e2e/environments/${env}/due/task/${single.id}`)
  const ownChat = async () =>
    (
      await api.json<
        { id: string; title: string; taskId?: string; state: string }[]
      >("GET", `/api/environments/${env}/sandboxes/${sb}/chats`)
    )?.find((c) => c.taskId === single.id && c.state === "idle")
  await expect.poll(async () => (await ownChat())?.title).toMatch(/ · /)
  // A check-in: the thread it opens is "Check-ins". One due while a turn runs is left out, so the
  // runs end first.
  await expect
    .poll(
      async () =>
        (
          await api.json<{ state: string }[]>(
            "GET",
            `/api/environments/${env}/sandboxes/${sb}/chats`
          )
        )?.some((c) => c.state === "running"),
      { timeout: 30_000 }
    )
    .toBe(false)
  await api.json("PUT", `/api/environments/${env}/teammates/${tm}/heartbeat`, {
    everyHours: 1,
    fromHour: 0,
    toHour: 24,
  })
  await api.json("POST", `/api/e2e/environments/${env}/due/checkin/${tm}`)
  await expect
    .poll(
      async () =>
        (
          await api.json<{ chatId?: string; outcome: string }[]>(
            "GET",
            `/api/environments/${env}/teammates/${tm}/heartbeats`
          )
        )?.[0]?.chatId,
      { timeout: 30_000 }
    )
    .toBeTruthy()

  // Browser notes go to either thread, not to the run's chat of its own.
  await signInPage(page, api, base)
  await clickPage(page, 320, 40, "right")
  await page.getByRole("textbox", { name: "Note 1" }).fill("This heading")
  await page
    .getByRole("dialog")
    .filter({ has: page.getByRole("textbox", { name: "Note 1" }) })
    .getByRole("button", { name: "Done" })
    .click()
  await page.getByRole("combobox", { name: "Send the notes to" }).click()
  const list = page.getByRole("listbox")
  await expect(list.getByRole("option", { name: sweep })).toBeVisible()
  await expect(list.getByRole("option", { name: "Check-ins" })).toBeVisible()
  await expect(list.getByRole("option", { name: own })).toHaveCount(0)
  await page.keyboard.press("Escape")
  await page.getByRole("button", { name: "Clear" }).click()

  // @ mentions name the check-in thread, as they name the task's.
  const other = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/sandboxes/${sb}/chats`
  ))!.id
  await page.goto(`/e/${env}/teammates/${tm}?thread=${other}&tab=changes`)
  const box = page.getByRole("textbox", { name: "Message" })
  await box.click()
  await box.pressSequentially("See @Check")
  const chats = page
    .getByRole("listbox", { name: "Files and chats to mention" })
    .getByRole("group", { name: "Other chats" })
  // Other teammates' check-in threads may be listed too: this one is the teammate's.
  await expect(chats.getByRole("option").filter({ hasText: name })).toHaveText([
    /^Check-ins/,
  ])
  await box.fill("")
  await box.pressSequentially(`See @${mark}`)
  await expect(chats.getByRole("option")).toHaveText([new RegExp(`^${sweep}`)])
  await chats.getByRole("option").click()
  await expect(box).toHaveValue(`See @"${sweep}" `)
  expect(threadId).toBeTruthy()
})
