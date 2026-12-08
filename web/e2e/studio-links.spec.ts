import { addTeammate, expect, sandboxName, test } from "./fixtures"

// An agent points at places in Studio with studio: links (docs/chat.md#links-into-studio):
// a chip labelled by Studio from the place, never the agent's own link text.

test("a studio: link in an agent's message is a chip that opens the place", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const teammate = await addTeammate(
    api,
    env,
    `Linker ${Math.random().toString(36).slice(2, 6)}`
  )
  const id = await api.createSandbox(sandboxName("links"), teammate)
  await api.guestReady(id)
  const chat = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/sandboxes/${id}/chats`
  ))!
  await page.goto(`/e/${env}/teammates/${teammate}?thread=${chat.id}`)
  const box = page.getByRole("textbox", { name: "Message" })
  await box.fill("Is the registry allowed?")
  await box.press("Enter")
  const message = page.getByRole("log").or(page.getByLabel("Messages"))
  await message.getByRole("button", { name: "Allow once", exact: true }).click()

  // The scripted reply: "… allowed by [this](studio:network/rule?host=registry.npmjs.org);
  // [the rest](studio:settings/nowhere) is elsewhere."
  const chip = message.getByRole("link", {
    name: "Network · registry.npmjs.org",
  })
  await expect(chip).toBeVisible()
  await expect(message.getByText("this", { exact: true })).toHaveCount(0)
  // A place Studio doesn't know stays the agent's text, not a link.
  await expect(message.getByText(/the rest is elsewhere/)).toBeVisible()
  await expect(message.getByRole("link", { name: "the rest" })).toHaveCount(0)

  await chip.click()
  await expect(page).toHaveURL(
    new RegExp(`/e/${env}/network/?\\?q=registry\\.npmjs\\.org$`)
  )
})
