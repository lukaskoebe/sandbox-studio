import type { Page } from "@playwright/test"
import { addTeammate, expect, sandboxName, test } from "./fixtures"

// Over HTTP/1.1 a browser keeps six connections to Studio for all its tabs. Each tab held one
// for its change stream and one for each chat it showed, so a few tabs took them all, and the
// next tab's chat stopped updating. A tab's one socket (lib/live.ts) now carries both, and
// browsers keep sockets apart from the six.

// The e2e build's guest answers every prompt with the same scripted turn (internal/e2e/acp.go).
const greeting = "Hello from the scripted agent. I need to run the tests first."

/** Opens a chat in a page and waits until it shows. */
async function openChat(page: Page, env: string, chat: string) {
  await page.goto(`/e/${env}/chats/${chat}`)
  await expect(
    page.getByRole("main").getByRole("textbox", { name: "Message" })
  ).toBeVisible()
}

test("a chat open in two tabs updates in both, beside more Studio tabs", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const teammate = await addTeammate(api, env, "Twice")
  const id = await api.createSandbox(sandboxName("tabs"), teammate)
  await api.guestReady(id)
  const chat = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/sandboxes/${id}/chats`
  ))!

  // Tabs of one browser share its connections to Studio.
  const context = page.context()
  for (let i = 0; i < 2; i++) await (await context.newPage()).goto(`/e/${env}`)
  const other = await context.newPage()
  await openChat(page, env, chat.id)
  await openChat(other, env, chat.id)

  const main = page.getByRole("main")
  await main.getByRole("textbox", { name: "Message" }).fill("Run the tests")
  await main.getByRole("button", { name: "Send" }).click()
  await expect(main).toContainText(greeting)
  await expect(other.getByRole("main")).toContainText("Run the tests")
  await expect(other.getByRole("main")).toContainText(greeting)
})

test("more chats open in tabs than the browser has connections all update", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const teammate = await addTeammate(api, env, "Many")
  const id = await api.createSandbox(sandboxName("many"), teammate)
  await api.guestReady(id)
  const pages = [page]
  for (let i = 1; i < 4; i++) pages.push(await page.context().newPage())
  const chats: string[] = []
  for (const p of pages) {
    const chat = (await api.json<{ id: string }>(
      "POST",
      `/api/environments/${env}/sandboxes/${id}/chats`
    ))!
    chats.push(chat.id)
    await openChat(p, env, chat.id)
  }

  for (const [i, chat] of chats.entries())
    await api.json("POST", `/api/environments/${env}/chats/${chat}/prompt`, {
      text: `Task ${i}`,
    })
  for (const [i, p] of pages.entries()) {
    await expect(p.getByRole("main")).toContainText(`Task ${i}`)
    await expect(p.getByRole("main")).toContainText(greeting)
  }
})
