import { addTeammate, expect, sandboxName, test, type Api } from "./fixtures"

// Routines (docs/teammates.md#routines): one list of what starts a teammate's turns without
// the user, from four places: its check-ins, a scheduled task, a reminder its agent set and an
// MCP watch its agent started. A scheduled run that can't start for a reason the user can fix
// shows on Home as one line with the fix and Run now. The e2e Studio looks for due runs every
// second, and POST /api/e2e/environments/{env}/due/{kind}/{id} makes one due now.

async function call<T>(
  api: Api,
  sb: string,
  method: string,
  params: Record<string, unknown>,
  chat = ""
) {
  const res = (await api.json<{ result?: T; error?: string }>(
    "POST",
    `/api/e2e/sandboxes/${sb}/calls`,
    { method, params, wait: true, chat }
  ))!
  expect(res.error).toBeUndefined()
  return res.result!
}

type Routine = {
  kind: string
  id: string
  state: string
  problem?: { fix?: string; retryUntil?: string }
}

test("a teammate's routines list its check-ins, schedule, reminder and watch with their actions, and a skipped run shows on Home", async ({
  page,
  api,
  env,
}) => {
  const suffix = sandboxName("")
  const name = `Router ${suffix}`
  const teammate = await addTeammate(api, env, name)
  const sb = await api.createSandbox(sandboxName("routines"), teammate)
  await api.guestReady(sb)
  const chat = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/sandboxes/${sb}/chats`
  ))!.id

  // Check-ins, set by the user.
  await api.json(
    "PUT",
    `/api/environments/${env}/teammates/${teammate}/heartbeat`,
    {
      everyHours: 4,
      fromHour: 9,
      toHour: 18,
    }
  )
  // A scheduled task.
  const title = `CI triage ${suffix}`
  const task = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/teammates/${teammate}/tasks`,
    {
      title,
      schedule: {
        repeat: "days",
        days: ["mon", "tue", "wed", "thu", "fri"],
        time: "09:00",
      },
    }
  ))!
  // A reminder its agent set.
  const note = `check the deploy ${suffix}`
  await call(api, sb, "remind", { note, in: "3h" }, chat)
  // A watch its agent started on a tracker.
  const slug = sandboxName("tracker")
  const mcpId = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/mcp`,
    {
      json: JSON.stringify({
        mcpServers: {
          tracker: {
            type: "http",
            url: "https://mcp.example.test/mcp",
            headers: { "X-Api-Key": "${TRACKER_KEY}" },
          },
        },
      }),
      slug,
      title: `Tracker ${suffix}`,
      values: { TRACKER_KEY: "e2e-mcp-key" },
    }
  ))!.id
  await api.json("PATCH", `/api/environments/${env}/mcp/${mcpId}`, {
    scripting: true,
  })
  const watched = await call<{ status: string }>(
    api,
    sb,
    "mcp_watch",
    {
      server: slug,
      tool: "search",
      arguments: { query: "login" },
      everySeconds: 300,
      forSeconds: 7200,
    },
    chat
  )
  expect(watched.status).toBe("watching")

  // The teammate moves to a subscription that isn't signed in: the run can't start.
  const provider = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/providers`,
    { name: `Max ${suffix}`, kind: "claude_subscription" }
  ))!
  await api.json("PUT", `/api/environments/${env}/teammates/${teammate}`, {
    name,
    harness: "claude",
    providerId: provider.id,
    model: "claude-sonnet-5-5",
  })

  // The run comes due: the provider has no sign-in, so it is skipped and tried again.
  await api.json("POST", `/api/e2e/environments/${env}/due/task/${task.id}`)
  const routines = async () =>
    (await api.json<Routine[]>(
      "GET",
      `/api/environments/${env}/routines?teammateId=${teammate}`
    ))!
  await expect
    .poll(
      async () =>
        (await routines()).find((r) => r.id === task.id)?.problem?.fix,
      { timeout: 20_000 }
    )
    .toBe("sign-in")
  expect((await routines()).map((r) => r.kind).sort()).toEqual([
    "checkin",
    "reminder",
    "schedule",
    "watch",
  ])

  // The teammate's Tasks sheet has the one list.
  await page.goto(`/e/${env}/teammates/${teammate}?profile=tasks`)
  const list = page.getByRole("region", { name: "Routines" })
  const checkins = list.getByRole("listitem", { name: "Check-ins: Check-ins" })
  await expect(checkins).toContainText(
    "every 4 h, 09:00–18:00 · set by you · next "
  )
  const run = list.getByRole("listitem", { name: `Scheduled task: ${title}` })
  await expect(run).toContainText("every weekday at 09:00 · set by you")
  await expect(run).toContainText("needs a sign-in; Studio tries again until")
  await expect(run.getByRole("link", { name: "Sign in" })).toHaveAttribute(
    "href",
    new RegExp(`/settings/providers\\?signIn=${provider.id}`)
  )
  await expect(run.getByRole("button", { name: "Run now" })).toBeVisible()
  const reminder = list.getByRole("listitem", { name: `Reminder: ${note}` })
  await expect(reminder).toContainText(`reminder set by ${name}`)
  const watch = list.getByRole("listitem", { name: "Watch: search" })
  await expect(watch).toContainText(
    `watch on Tracker ${suffix} · every 5 min · set by ${name}`
  )
  // The task row says it has a routine, without saying it again.
  await expect(
    page
      .getByRole("listitem")
      .filter({ hasText: title })
      .filter({ has: page.getByRole("checkbox") })
  ).toContainText("⟳ Routine")

  // Each acts through its own kind: Cancel, Stop, Edit.
  await reminder.getByRole("button", { name: /^Cancel/ }).click()
  await expect(reminder).toHaveCount(0)
  await watch.getByRole("button", { name: /^Stop/ }).click()
  await expect(watch).toHaveCount(0)
  await checkins.getByRole("button", { name: /^Edit/ }).click()
  await expect(page).toHaveURL(/profile=settings/)
  await expect(page).toHaveURL(/open=checkins/)

  // Home has the skipped run as one line with its fix and Run now.
  await page.goto(`/e/${env}`)
  const line = page.getByTestId("skipped-run").filter({ hasText: title })
  await expect(line).toContainText(`${title} · ${name} didn't start at`)
  await expect(line).toContainText("needs a sign-in")
  await expect(line).toContainText("It starts once that's fixed, until")
  // Run now makes the checks and says why it can't start yet.
  await line.getByRole("button", { name: "Run now" }).click()
  await expect(page.getByText("The run did not start")).toBeVisible()
  await expect(page.getByText(/needs a sign-in/).last()).toBeVisible()
  await line.getByRole("link", { name: "Sign in" }).click()
  await expect(page).toHaveURL(/\/settings\/providers/)

  // Closed, the line stays away.
  await page.goto(`/e/${env}`)
  await line
    .getByRole("button", { name: `Dismiss the run of ${title}` })
    .click()
  await expect(line).toHaveCount(0)
  await page.reload()
  await expect(page.getByRole("main")).toBeVisible()
  await expect(line).toHaveCount(0)
})
