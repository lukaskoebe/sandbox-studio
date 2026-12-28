import type { Page } from "@playwright/test"
import { addTeammate, expect, sandboxName, test, type Api } from "./fixtures"

// Jobs (docs/agent-cli.md#jobs) come from the fake guest: `studio job start` calls it as the
// agent's CLI does (POST /api/e2e/sandboxes/{id}/calls), and a started job writes a line or two
// and runs until it is stopped or the test ends it (POST /api/e2e/sandboxes/{id}/jobs/{name}).
// A harness's background tasks are session updates its agent sends on its own
// (POST /api/e2e/sandboxes/{id}/acp/{chat}/update), as Studio's Claude shim does.

const done = "The tests passed."

/** A computer with a teammate, and a chat whose scripted agent has answered once. */
async function chatWithATurn(
  page: Page,
  api: Api,
  env: string,
  more: Record<string, unknown> = {}
) {
  await api.dismissApprovals()
  const teammate = await addTeammate(
    api,
    env,
    `Jobs ${Math.random().toString(36).slice(2, 6)}`,
    more
  )
  const name = sandboxName("jobs")
  const id = await api.createSandbox(name, teammate)
  await api.guestReady(id)
  const chat = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/sandboxes/${id}/chats`
  ))!
  await page.goto(`/e/${env}/chats/${chat.id}`)
  const main = page.getByRole("main")
  await main.getByRole("textbox", { name: "Message" }).fill("Run the tests")
  await main.getByRole("button", { name: "Send" }).click()
  await main.getByRole("button", { name: "Allow once", exact: true }).click()
  await expect(main).toContainText(done)
  await expect(main.getByRole("button", { name: "Send" })).toBeVisible()
  return { id, chat: chat.id, main }
}

async function startJob(
  api: Api,
  id: string,
  chat: string,
  params: Record<string, unknown>
) {
  const res = await api.json<{ result?: { name: string }; error?: string }>(
    "POST",
    `/api/e2e/sandboxes/${id}/calls`,
    { method: "job_start", params, chat, wait: true }
  )
  expect(res?.error).toBeUndefined()
  return res!.result!
}

test("a chat's jobs show above the composer, with logs and Stop, and their end in the chat", async ({
  page,
  api,
  env,
}) => {
  const { id, chat, main } = await chatWithATurn(page, api, env)
  await startJob(api, id, chat, {
    name: "dev",
    command: ["npm run dev"],
    port: 5173,
  })
  await startJob(api, id, chat, {
    name: "typecheck",
    command: ["npm", "run", "typecheck"],
  })

  const strip = main.getByRole("region", { name: "Background work" })
  await expect(strip).toContainText("2 running in the background")
  await expect(strip).toContainText("2 jobs")
  // The sidebar marks the chat: its turn is over, and its jobs still run.
  await expect(
    page.getByRole("link", { name: /Run the tests\s*in the background/ })
  ).toBeVisible({ timeout: 15_000 })
  // The strip says it in the thread: the top bar has no chip saying it again.
  await expect(page.getByTestId("thread-status")).toHaveCount(0)
  await strip.getByRole("button", { name: /Show/ }).click()
  const dev = strip.locator('[data-job="dev"]')
  await expect(dev).toContainText("npm run dev")
  await expect(dev).toContainText(/Job · since .+ · port 5173/)
  await expect(strip.locator('[data-job="typecheck"]')).toContainText(
    "npm run typecheck"
  )
  // No harness task, so nothing for End background work to end.
  await expect(
    strip.getByRole("button", { name: "End background work" })
  ).toHaveCount(0)

  // Logs: what it wrote, and more as it writes.
  await dev.getByRole("button", { name: "Logs of the job dev" }).click()
  const dialog = page.getByRole("dialog")
  const log = dialog.getByTestId("job-log")
  await expect(log).toContainText("Ready in 412 ms")
  await api.json("POST", `/api/e2e/sandboxes/${id}/jobs/dev`, {
    output: "GET /login 200\n",
  })
  await expect(log).toContainText("GET /login 200")
  await dialog.getByRole("button", { name: "Close" }).click()

  // Stop: the strip counts one, and the chat has a line.
  await dev.getByRole("button", { name: "Stop the job dev" }).click()
  await expect(strip).toContainText("1 running in the background")
  const ended = main.getByTestId("job-ended")
  await expect(ended).toContainText(/Job dev stopped by the user, after/)
  // Its Logs read the stopped job's output.
  await ended.getByRole("button", { name: "Logs of the job dev" }).click()
  await expect(dialog.getByTestId("job-log")).toContainText("Stopping")
  await expect(dialog).toContainText("Stopped")
  await dialog.getByRole("button", { name: "Close" }).click()

  // A job that exits tells its chat, as Studio's message, and the agent takes it up.
  await api.json("POST", `/api/e2e/sandboxes/${id}/jobs/typecheck`, {
    output: "src/app.ts:4: error: type mismatch\n",
    exit: 2,
  })
  await expect(strip).toHaveCount(0)
  const news = main.getByTestId("sent-message")
  await expect(news).toContainText("typecheck")
  await expect(news).toContainText("type mismatch")
  await expect(
    main.getByText(
      "Studio, from the agent's job typecheck, which exited with code 2"
    )
  ).toBeVisible()

  // The computer's Details list its jobs, with their chat.
  await page.goto(`/e/${env}/sandboxes/${id}?tab=details`)
  const card = page.getByRole("region", { name: "Background work" })
  await expect(card).toContainText("No job runs now.")
  await card.getByRole("button", { name: "2 ended this week" }).click()
  await expect(card.locator('[data-job="typecheck"]')).toContainText("Exit 2")
  await expect(card.locator('[data-job="dev"]')).toContainText("Stopped by you")
  await expect(card.locator('[data-job="dev"]')).toContainText("in “")
})

test("a job with a restart policy starts again when it fails, and tells its chat once at the end", async ({
  page,
  api,
  env,
}) => {
  const { id, chat, main } = await chatWithATurn(page, api, env)
  await startJob(api, id, chat, {
    name: "api",
    command: ["serve"],
    restart: "on-failure",
    retries: 1,
  })
  const strip = main.getByRole("region", { name: "Background work" })
  await strip.getByRole("button", { name: /Show/ }).click()
  const job = strip.locator('[data-job="api"]')
  await expect(job).toContainText("restarts on failure")
  const exits = () =>
    api.json("POST", `/api/e2e/sandboxes/${id}/jobs/api`, {
      output: "no such table: prices\n",
      exit: 1,
    })
  await exits()
  await expect(main.getByTestId("job-ended")).toContainText(
    /Job api exited with code 1, after .+; it starts again, 1 of 1/
  )
  await expect(job).toContainText("restarts on failure, 1 of 1")
  await expect(main.getByTestId("sent-message")).toHaveCount(0)
  await page.screenshot({ path: test.info().outputPath("job-restart.png") })

  // The last retry fails too: one message, with what it wrote.
  await expect(job).toContainText(/since /)
  await exits()
  const news = main.getByTestId("sent-message").last()
  await expect(news).toContainText("Studio had started it again once in a row")
  await expect(news).toContainText("no such table: prices")
})

test("a job with a restart policy starts again with its computer, until it is stopped", async ({
  page,
  api,
  env,
}) => {
  const { id, chat, main } = await chatWithATurn(page, api, env)
  await startJob(api, id, chat, {
    name: "listen",
    command: ["listen"],
    restart: "always",
  })
  await page.goto(`/e/${env}/sandboxes/${id}?tab=details`)
  const card = page.getByRole("region", { name: "Background work" })
  const job = card.locator('[data-job="listen"]')
  await expect(job).toContainText("Since")

  const power = (what: "stop" | "start") =>
    api.json("POST", `/api/environments/${env}/sandboxes/${id}/${what}`)
  await power("stop")
  await expect(job).toContainText("Starts with the computer")
  await power("start")
  await expect(job).toContainText("Since")
  // Its runs are one job in the list.
  await expect(card).not.toContainText("ended this week")

  // Stopped while the computer is off, it stays so.
  await power("stop")
  await expect(job.first()).toContainText("Starts with the computer")
  await job.getByRole("button", { name: "Stop the job listen" }).click()
  await expect(card).toContainText("No job runs now.")

  await page.goto(`/e/${env}/chats/${chat}`)
  await expect(main.getByTestId("job-ended").first()).toContainText(
    "it starts again with the computer"
  )
})

test("a harness's background tasks have no Stop, and End background work ends them", async ({
  page,
  api,
  env,
}) => {
  const { id, chat, main } = await chatWithATurn(page, api, env)
  await api.json("POST", `/api/e2e/sandboxes/${id}/acp/${chat}/update`, {
    sessionUpdate: "async_task_spawned",
    asyncTaskId: "bg-1",
    taskType: "background",
    name: "Search the codebase for retries",
  })
  await startJob(api, id, chat, { name: "dev", command: ["npm run dev"] })

  const strip = main.getByRole("region", { name: "Background work" })
  await expect(strip).toContainText("2 running in the background")
  await strip.getByRole("button", { name: /Show/ }).click()
  const task = strip.locator('[data-task="bg-1"]')
  await expect(task).toContainText("Search the codebase for retries")
  await expect(task.getByRole("button")).toHaveText(["Output"])

  // It shuts the idle agent down: the task ends with it, the job runs on.
  await strip.getByRole("button", { name: "End background work" }).click()
  await expect(strip).toContainText("1 running in the background")
  await expect(strip.locator('[data-task="bg-1"]')).toHaveCount(0)
  await expect(main.getByTestId("job-ended")).toContainText(
    /task “?"?Search the codebase for retries"?”? ended with the agent/
  )
  await expect(strip.locator('[data-job="dev"]')).toBeVisible()
})

test("a Claude Code background task opens with what it runs and its output as it grows", async ({
  page,
  api,
  env,
}) => {
  const provider = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/providers`,
    { name: "Tasks", kind: "anthropic_api", apiKey: "sk-ant-e2e-fake" }
  ))!
  const { id, chat, main } = await chatWithATurn(page, api, env, {
    harness: "claude",
    providerId: provider.id,
  })
  const update = (body: Record<string, unknown>) =>
    api.json("POST", `/api/e2e/sandboxes/${id}/acp/${chat}/update`, body)
  const writes = (task: string, log: Record<string, unknown>) =>
    api.json("POST", `/api/e2e/sandboxes/${id}/tasks/${task}`, log)
  const spawn = (asyncTaskId: string, name: string, description?: string) =>
    update({
      sessionUpdate: "async_task_spawned",
      asyncTaskId,
      taskType: "background",
      name,
      description,
    })
  await writes("bg-1", { output: "Building\n" })
  await spawn("bg-1", "Build the site", "npm run build -- --watch")
  await writes("ag-1", {
    output: "Looking for retries.\n→ Grep retry\n",
    subagent: true,
    cut: true,
  })
  await spawn("ag-1", "Search for retries")
  await spawn("bg-2", "Watch the logs")

  const strip = main.getByRole("region", { name: "Background work" })
  await expect(strip).toContainText("3 running in the background")
  await strip.getByRole("button", { name: /Show/ }).click()
  await expect(strip.locator('[data-task="bg-1"]')).toContainText(
    "npm run build -- --watch"
  )
  const output = (name: string) =>
    strip.getByRole("button", { name: `Output of the task ${name}` }).click()
  const dialog = page.getByRole("dialog")
  const log = dialog.getByTestId("job-log")

  // A subagent's messages and tools, of which only the end is kept.
  await output("Search for retries")
  await expect(log).toContainText("Grep retry")
  await expect(dialog).toContainText("Claude Code's own subagent, since")
  await expect(dialog).toContainText("Only the end of its output is shown.")
  await dialog.getByRole("button", { name: "Close" }).click()

  // One without output says so.
  await output("Watch the logs")
  await expect(dialog).toContainText(
    "Claude Code keeps no output of this task."
  )
  await expect(log).toHaveCount(0)
  await dialog.getByRole("button", { name: "Close" }).click()

  // A command, whose output grows while it is open and stays when it ends.
  await output("Build the site")
  await expect(dialog).toContainText("npm run build -- --watch")
  await expect(dialog).toContainText("Running")
  await expect(log).toContainText("Building")
  await writes("bg-1", { output: "Building\nBuilt in 3 s\n" })
  await expect(log).toContainText("Built in 3 s")
  await page.screenshot({ path: test.info().outputPath("task-output.png") })
  for (const asyncTaskId of ["bg-1", "ag-1", "bg-2"])
    await update({
      sessionUpdate: "async_task_state_update",
      asyncTaskId,
      taskType: "background",
      state: "completed",
    })
  await expect(dialog).toContainText("Ended")
  await expect(log).toContainText("Built in 3 s")
  await dialog.getByRole("button", { name: "Close" }).click()
  await expect(strip).toHaveCount(0)
})

test("a command's row says what it runs, whatever its harness calls it", async ({
  page,
  api,
  env,
}) => {
  const { id, chat, main } = await chatWithATurn(page, api, env)
  await main.getByRole("textbox", { name: "Message" }).fill("Once more")
  await main.getByRole("button", { name: "Send" }).click()
  const allow = main.getByRole("button", { name: "Allow once", exact: true })
  await expect(allow).toBeVisible()
  const call = (body: Record<string, unknown>) =>
    api.json("POST", `/api/e2e/sandboxes/${id}/acp/${chat}/update`, {
      sessionUpdate: "tool_call",
      kind: "execute",
      ...body,
    })
  // The tool's name alone, with the command in the input.
  await call({
    toolCallId: "named-1",
    title: "bash",
    status: "completed",
    rawInput: { command: "pnpm build --filter web" },
  })
  // No input at all, and the turn ends before it comes.
  await call({ toolCallId: "named-2", title: "Run", status: "pending" })
  await allow.click()
  await expect(main.getByRole("button", { name: "Send" })).toBeVisible()
  const folds = main.getByRole("button", { name: /^Worked for/ })
  await folds.last().click()
  await expect(main).toContainText("Run pnpm build --filter web")
  await expect(main).toContainText("A command it didn't finish writing")
})
