import type { Page } from "@playwright/test"
import {
  addTeammate,
  approvalsButton,
  expect,
  freshHost,
  openRow,
  sandboxName,
  shoot as shootTo,
  test,
  type Api,
} from "./fixtures"

// How far a teammate goes without the user (docs/teammates.md#on-its-own): at Suggests the
// next step it names with `studio next` waits as a proposal until Apply starts it; at Acts it
// starts by itself, what nothing allows is refused at once while it works alone and shows as
// one line on Home; and one click turns it off. The fake guest's agents answer in a line after
// a pause, long enough to call studio next and connect while their turn runs.

/** Pictures of what the test sees, kept with its results. */
const shoot = (page: Page, name: string, at: () => Promise<void>) =>
  shootTo(page, name, at, test.info().outputDir)

type Teammate = { onItsOwn: string; ownTurns: number }

type Next = { status: string; note?: string }

const path = (env: string, id: string) =>
  `/api/environments/${env}/teammates/${id}`

/** A teammate with a computer whose agents' turns last `pause` milliseconds, and a chat on it. */
async function working(api: Api, env: string, pause: number) {
  const name = `Iris ${sandboxName("")}`
  const teammate = await addTeammate(api, env, name)
  const sb = await api.createSandbox(sandboxName("web"), teammate)
  await api.guestReady(sb)
  await api.json("PUT", `/api/e2e/sandboxes/${sb}/quiet`, { on: true, pause })
  const chat = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/sandboxes/${sb}/chats`
  ))!.id
  return { name, teammate, sb, chat }
}

test("Suggests: the next step an agent proposes waits without a notification, and Apply starts it in its chat", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const { name, teammate, sb, chat } = await working(api, env, 300)
  const step = {
    title: "Add a test for the empty cart",
    brief: "The total is wrong when the cart is empty.",
  }

  // Off, as every teammate starts: the agent is told, and nothing is proposed.
  const off = await api.json<{ error?: string }>(
    "POST",
    `/api/e2e/sandboxes/${sb}/calls`,
    { method: "next_step", params: step, wait: true, chat }
  )
  expect(off?.error).toContain("turned")

  // The setting says what happens at each level.
  await page.goto(
    `/e/${env}/teammates/${teammate}?profile=settings&open=on-its-own`
  )
  const own = page.getByRole("group", { name: "On its own" })
  await expect(own.getByRole("radio", { name: "Off" })).toBeChecked()
  await own.getByRole("radio", { name: "Suggests" }).click()
  await expect
    .poll(
      async () =>
        (await api.json<Teammate>("GET", path(env, teammate)))!.onItsOwn
    )
    .toBe("suggests")
  await expect(own.getByRole("radio", { name: "Suggests" })).toBeChecked()
  await shoot(page, "on-its-own-suggests", () => own.scrollIntoViewIfNeeded())

  const made = await api.agentCall<Next>(sb, "next_step", step, chat)
  expect(made.status).toBe("proposed")

  // Home: under Proposed, and not among what needs the user.
  await page.goto(`/e/${env}`)
  const proposed = page.getByRole("region", { name: "Proposed" })
  const row = proposed
    .getByTestId("approval-card")
    .filter({ hasText: step.title })
  await expect(row.locator("[data-slot=proposed-chip]")).toBeVisible()
  await expect(approvalsButton(page)).toHaveCount(0)
  await openRow(row)
  await expect(row).toContainText(step.brief)
  await expect(row).toContainText("Nothing runs until then.")
  await shoot(page, "next-step-card", () => row.scrollIntoViewIfNeeded())
  await row.getByRole("button", { name: "Apply" }).first().click()
  await expect(row).toHaveCount(0)

  // The chat has the step as its next message, with who it is from.
  await page.goto(`/e/${env}/chats/${chat}`)
  const main = page.getByRole("main")
  await expect(main.getByTestId("sent-message")).toContainText(step.title)
  await expect(main).toContainText("Next step you applied")
  await expect(main).toContainText("Nothing new since the last run.")
  await shoot(page, "next-step-applied", async () => {})

  // Declined with a note, the agent reads the note in the chat.
  await api.agentCall<Next>(
    sb,
    "next_step",
    { title: "Rewrite the cart", brief: "" },
    chat
  )
  await page.goto(`/e/${env}/teammates/${teammate}`)
  const second = page
    .getByTestId("approval-card")
    .filter({ hasText: "Rewrite the cart" })
  await second.getByRole("button", { name: "Decline…" }).click()
  await page
    .getByRole("textbox", { name: `Note for ${name}` })
    .fill("Too much for now.")
  await page.getByRole("button", { name: "Decline", exact: true }).click()
  await expect(second).toHaveCount(0)
  await page.goto(`/e/${env}/chats/${chat}`)
  await expect(main).toContainText("Too much for now.")
  await expect(main).toContainText("You declined the next step")
})

test("Acts: a next step starts by itself, what nothing allows is refused as one line on Home, and one click turns it off", async ({
  page,
  api,
  env,
}) => {
  // Two turns of twelve seconds, and the pictures.
  test.setTimeout(120_000)
  await api.dismissApprovals()
  const { name, teammate, sb, chat } = await working(api, env, 12_000)
  await page.goto(
    `/e/${env}/teammates/${teammate}?profile=settings&open=on-its-own`
  )
  const own = page.getByRole("group", { name: "On its own" })
  await own.getByRole("radio", { name: "Acts" }).click()
  await page.getByRole("spinbutton", { name: "Own turns a day" }).fill("4")
  // The settings save themselves.
  await expect
    .poll(async () => api.json<Teammate>("GET", path(env, teammate)))
    .toMatchObject({ onItsOwn: "acts", ownTurns: 4 })
  await expect(page.getByLabel("Own turns today")).toContainText(
    "0 of 4 own turns"
  )
  await shoot(page, "on-its-own-acts", () => own.scrollIntoViewIfNeeded())

  // The user's turn, in which the agent names its next step.
  await page.goto(`/e/${env}/chats/${chat}`)
  const main = page.getByRole("main")
  await main.getByRole("textbox", { name: "Message" }).fill("Fix the cart.")
  await main.getByRole("button", { name: "Send" }).click()
  await expect
    .poll(
      async () =>
        (await api.json<{ chat: { state: string } }>(
          "GET",
          `/api/environments/${env}/chats/${chat}`
        ))!.chat.state
    )
    .toBe("running")
  const title = "Run the tests again"
  const queued = await api.agentCall<Next>(sb, "next_step", { title }, chat)
  expect(queued.status).toBe("queued")

  // It starts once that turn ended, and says it isn't the user's.
  await expect(main).toContainText("Next step it set itself", {
    timeout: 20_000,
  })
  // While it runs, a host no rule allows is refused at once: nobody is there to ask.
  const host = freshHost("alone")
  await api.json("POST", `/api/e2e/sandboxes/${sb}/connect`, {
    host,
    port: 443,
  })
  type Pending = { subject: string; alone?: boolean }
  await expect
    .poll(async () =>
      (await api.json<Pending[]>(
        "GET",
        `/api/environments/${env}/approvals?status=pending`
      ))!.find((a) => a.subject.startsWith(host))
    )
    .toMatchObject({ alone: true })
  // The same step again is proposed rather than started: it would go round in circles.
  const again = await api.agentCall<Next>(sb, "next_step", { title }, chat)
  expect(again.status).toBe("proposed")
  // The teammate's threads say who wrote what: the step is the teammate's, not "You".
  await page.goto(`/e/${env}/teammates/${teammate}`)
  const last = page.getByRole("group", { name: /, its last lines$/ })
  await expect(last).toContainText("YouFix the cart.")
  await expect(last).toContainText(`${name}${title}`)
  await page.goto(`/e/${env}/chats/${chat}`)
  await expect(main).toContainText("Next step it set itself")
  await shoot(page, "next-step-own-turn", async () => {})

  // Home has one line of what was refused, which counts nowhere, and Allow in it.
  await page.goto(`/e/${env}`)
  const line = page.getByRole("region", {
    name: `Refused while ${name} worked on its own`,
  })
  await expect(line).toContainText("1 request")
  await expect(approvalsButton(page)).toHaveCount(0)
  await shoot(page, "refused-alone", () => line.scrollIntoViewIfNeeded())
  await line.getByRole("button", { name: /^Refused while/ }).click()
  const refused = line.getByTestId("approval-card").filter({ hasText: host })
  await expect(refused).toBeVisible()
  await shoot(page, "refused-alone-open", () => line.scrollIntoViewIfNeeded())
  await openRow(refused)
  await refused.getByRole("button", { name: "Always allow" }).click()
  await expect(line).toHaveCount(0)

  // One click on the teammate's page turns it off and drops the step that waits.
  await page.goto(`/e/${env}/teammates/${teammate}`)
  const now = page.getByRole("group", { name: `${name} on its own` })
  await expect(now).toContainText("1 of 4 own turns today")
  await expect(page.getByTestId("approval-card")).toHaveCount(1)
  await shoot(page, "on-its-own-line", () => now.scrollIntoViewIfNeeded())
  await now.getByRole("button", { name: "Turn off" }).click()
  await expect(now).toHaveCount(0)
  await expect(page.getByTestId("approval-card")).toHaveCount(0)
  expect((await api.json<Teammate>("GET", path(env, teammate)))!.onItsOwn).toBe(
    ""
  )
})
