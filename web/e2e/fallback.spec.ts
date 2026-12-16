import { addTeammate, expect, sandboxName, test } from "./fixtures"

// A teammate's fallback (docs/teammates.md#fallback): the fake agent's first prompt fails as a
// provider at its limit does, and its second answers.

test("a chat whose model is at its limit goes on with the fallback, and the settings switch back", async ({
  page,
  api,
  env,
}) => {
  const name = `Spare ${sandboxName("")}`
  const teammate = await addTeammate(api, env, name)
  const sb = await api.createSandbox(sandboxName("spare"), teammate)
  await api.guestReady(sb)
  await api.json("PUT", `/api/e2e/sandboxes/${sb}/quiet`, {
    on: true,
    fail: "API Error: 429 rate limit reached",
  })

  // Another model of the same provider.
  const { providerId } = (await api.json<{ providerId: string }>(
    "GET",
    `/api/environments/${env}/teammates/${teammate}`
  ))!
  const provider = (await api.json<{ id: string; name: string }[]>(
    "GET",
    `/api/environments/${env}/providers`
  ))!.find((p) => p.id === providerId)!
  const settings = `/e/${env}/teammates/${teammate}?profile=settings&open=fallback`
  await page.goto(settings)
  await page.getByRole("combobox", { name: "Fallback provider" }).click()
  await page.getByRole("option", { name: provider.name }).first().click()
  await page.getByLabel("Fallback model").fill("claude-haiku-5-5")
  const saved = async () =>
    (await api.json<{ model: string; until?: string }>(
      "GET",
      `/api/environments/${env}/teammates/${teammate}/fallback`
    ))!
  // The settings save the change themselves.
  await expect.poll(async () => (await saved()).model).toBe("claude-haiku-5-5")

  const chat = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/sandboxes/${sb}/chats`
  ))!
  await page.goto(`/e/${env}/chats/${chat.id}`)
  const main = page.getByRole("main")
  await main.getByRole("textbox", { name: "Message" }).fill("Anything new?")
  await main.getByRole("button", { name: "Send" }).click()
  await expect(main).toContainText("Nothing new since the last run.")
  await expect(main).toContainText(
    `${provider.name} reached its limit. Going on with claude-haiku-5-5, until`
  )
  await expect(main).not.toContainText("The request failed")

  await page.goto(settings)
  await page.getByRole("button", { name: "Use its own model" }).click()
  await expect(
    page.getByRole("button", { name: "Use its own model" })
  ).toHaveCount(0)
  expect((await saved()).until).toBeUndefined()
})
