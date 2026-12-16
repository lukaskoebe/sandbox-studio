import {
  addTeammate,
  approvals,
  expect,
  sandboxName,
  teammateWithChat,
  test,
} from "./fixtures"

// Questions between teammates (docs/teammates.md#questions-between-teammates): the agent's
// `studio ask` comes from the fake guest, and the fake agent answers the question's turn.

test("a teammate asks another once you allow it, the answer comes back, and the pair can be revoked", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const { name, sb, chat, main } = await teammateWithChat(
    page,
    api,
    env,
    `Asker ${sandboxName("")}`
  )
  const other = `Expert ${sandboxName("")}`
  const id = await addTeammate(api, env, other)
  const otherBox = await api.createSandbox(sandboxName("expert"), id)
  await api.guestReady(otherBox)
  await api.json("PUT", `/api/e2e/sandboxes/${otherBox}/quiet`, { on: true })

  const ask = (question: string) =>
    api.agentCall<{ status: string }>(
      sb,
      "ask_teammate",
      { teammate: other, question },
      chat
    )
  expect((await ask("Is staging migrated?")).status).toBe("awaiting approval")

  // The card shows the question and what Allow does.
  await page.goto(`/e/${env}`)
  const card = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: `${name} wants to ask ${other}` })
  await expect(card).toBeVisible({ timeout: 20_000 })
  await expect(card).toContainText("Is staging migrated?")
  await card.getByRole("button", { name: "Allow", exact: true }).click()
  await expect(card).toHaveCount(0)

  // The answer comes into the chat that asked, with a link to the other's chat.
  await page.goto(`/e/${env}/chats/${chat}`)
  await expect(main).toContainText(`${other} answered`, { timeout: 30_000 })
  await main.getByRole("link", { name: "Its chat" }).click()
  await expect(main).toContainText("Is staging migrated?")
  await expect(main).toContainText(`${name} asks`)

  // The pair is a standing answer, so the next question goes without a card; revoked, it asks.
  expect((await ask("And production?")).status).toBe("sent")
  const grants = (await api.json<{ id: string; what: string }[]>(
    "GET",
    `/api/environments/${env}/grants`
  ))!
  const grant = grants.find((g) => g.what === `asking ${other}`)!
  await api.json(
    "DELETE",
    `/api/environments/${env}/grants?id=${encodeURIComponent(grant.id)}`
  )
  expect((await ask("Once more?")).status).toBe("awaiting approval")
})
