import type { Page } from "@playwright/test"
import { approvals, expect, sandboxName, test, type Api } from "./fixtures"

// An MCP server that wants an OAuth sign-in (docs/mcp.md#signing-in): Studio sets it up waiting
// for one, registers itself at the server's authorization server, and signs in from a new tab;
// the provider sends the tab back to Studio's callback. Computers never see a token. A refresh
// that fails raises a card on Home, whose Sign in again starts a new sign-in. The fake server
// and its authorization server are internal/e2e/oauth.go; the browser can't reach them, so the
// test answers the authorize page for them, as a user who signs in would.

type MCPCall = {
  id: number
  done: boolean
  tools?: string[]
  result?: { content: { type: string; text: string }[]; isError?: boolean }
  error?: string
}

/** Has the fake authorization server's page answer a sign-in at once, with a code. */
async function answerSignIns(page: Page, api: Api) {
  await page.context().route("https://auth.example.test/**", async (route) => {
    const answer = await api.json<{ location: string }>(
      "POST",
      "/api/e2e/oauth/authorize",
      { url: route.request().url() }
    )
    await route.fulfill({
      status: 302,
      headers: { location: answer!.location },
    })
  })
}

/** Clicks a Sign in button and waits for the tab it opens to land on Studio's callback. */
async function signIn(page: Page, click: () => Promise<void>, title: string) {
  const tab = page.waitForEvent("popup")
  await click()
  const callback = await tab
  await expect(
    callback.getByRole("heading", { name: `Signed in to ${title}` })
  ).toBeVisible()
  // The address held the code: the page drops it from the history.
  expect(callback.url()).not.toContain("code=")
  await callback.close()
}

test("an MCP server that wants an OAuth sign-in: Sign in, refresh fails, Sign in again from Home", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  await answerSignIns(page, api)
  const name = sandboxName("mcp-login")
  const id = await api.createSandbox(name)
  await api.guestReady(id)
  const slug = sandboxName("notes")
  const title = "Login tracker"
  const call = async (tool: string, args?: object) =>
    (await api.json<MCPCall>("POST", `/api/e2e/sandboxes/${id}/mcp`, {
      slug,
      tool,
      arguments: args,
      wait: true,
    }))!

  // Custom JSON with no key: Studio finds the sign-in it asks for, and sets it up waiting.
  await page.goto(`/e/${env}/settings/mcp`)
  await page.getByRole("button", { name: "Add server" }).first().click()
  const dialog = page.getByRole("dialog")
  await dialog.getByRole("tab", { name: "Custom JSON" }).click()
  await dialog.getByRole("textbox", { name: "Custom JSON" }).fill(
    JSON.stringify({
      mcpServers: {
        notes: { type: "http", url: "https://mcp-login.example.test/mcp" },
      },
    })
  )
  await dialog.getByRole("button", { name: "Next" }).click()
  await expect(dialog).toContainText("This server takes no key")
  await dialog.getByLabel("Title", { exact: true }).fill(title)
  await dialog.getByLabel("Name", { exact: true }).fill(slug)
  await dialog.getByRole("checkbox", { name: /All my computers/ }).click()
  await dialog.getByRole("checkbox", { name: new RegExp(name) }).click()
  await dialog.getByRole("button", { name: "Add server" }).click()

  // Its page opens, waiting for the sign-in.
  await expect(page).toHaveURL(new RegExp(`/e/${env}/settings/mcp/[0-9a-z]+$`))
  await expect(page.getByRole("heading", { name: title })).toBeVisible()
  const status = page.getByTestId("server-status")
  await expect(status).toContainText("Needs sign-in")
  // The sign-in it needs is on top, with its button, whatever the tab.
  const problems = page.getByRole("region", { name: "Problems" })
  await expect(problems).toContainText(`Sign in to ${title}`)
  await expect(
    problems.getByRole("button", { name: "Sign in", exact: true })
  ).toBeVisible()
  await page.getByRole("tab", { name: "Access" }).click()
  const signInRegion = page.getByRole("region", { name: "Sign-in" })
  await expect(signInRegion).toContainText("Not signed in")
  await expect(signInRegion).toContainText(
    "Studio registers itself at the provider"
  )

  // Sign in: a new tab goes to the provider, which sends it back to Studio's callback.
  await signIn(
    page,
    () =>
      signInRegion
        .getByRole("button", { name: "Sign in", exact: true })
        .click(),
    title
  )
  await expect(status).toContainText("Ready")
  await expect(problems).toHaveCount(0)
  await expect(signInRegion).toContainText("Signed in")
  await expect(signInRegion).toContainText("https://auth.example.test")
  await expect(signInRegion).toContainText("tracker")
  await expect(signInRegion).toContainText("Studio renews it before")
  await expect(signInRegion).toContainText(
    "Studio registered itself at the provider"
  )
  await page.getByRole("tab", { name: /^Tools/ }).click()
  await expect(
    page.getByRole("region", { name: "Tools" }).getByRole("listitem")
  ).toHaveCount(2)

  // The computer calls a tool: Studio sends its token, the computer never has one.
  await expect
    .poll(async () => (await call("")).tools?.sort())
    .toEqual(["create_issue", "search"])
  const found = await call("search", { query: "login" })
  expect(found.error).toBeUndefined()
  expect(found.result?.content[1].text).toBe("found 1 issue for login")

  // The grant is revoked at the provider: the refresh fails, the agent gets an error that
  // names Studio, not a 401, and a card on Home asks for a new sign-in.
  await api.json("PUT", "/api/e2e/oauth", { expire: true })
  const refused = await call("search", { query: "again" })
  expect(
    refused.error ?? refused.result?.content[0].text ?? "",
    JSON.stringify(refused)
  ).toContain("Studio")
  await page.goto(`/e/${env}`)
  const card = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: `Sign in again to ${title}` })
  await expect(card).toBeVisible()
  await signIn(
    page,
    () =>
      card.getByRole("button", { name: "Sign in again", exact: true }).click(),
    title
  )
  await expect(card).toHaveCount(0)
  const again = await call("search", { query: "back" })
  expect(again.error).toBeUndefined()
  expect(again.result?.content[1].text).toBe("found 1 issue for back")

  // Sign out: the server waits for a sign-in again.
  await page.goto(`/e/${env}/settings/mcp`)
  await page
    .getByRole("link", { name: new RegExp(title) })
    .first()
    .click()
  await page.getByRole("tab", { name: "Access" }).click()
  await signInRegion.getByRole("button", { name: "Sign out" }).click()
  await page
    .getByRole("alertdialog")
    .getByRole("button", { name: "Sign out" })
    .click()
  await expect(status).toContainText("Needs sign-in")
  await expect(signInRegion).toContainText("Not signed in")
  await expect(
    signInRegion.getByRole("button", { name: "Sign in", exact: true })
  ).toBeVisible()

  const server = await api.json<{ id: string }[]>(
    "GET",
    `/api/environments/${env}/mcp`
  )
  for (const s of server ?? [])
    if ((s as { slug?: string }).slug === slug)
      await api.json("DELETE", `/api/environments/${env}/mcp/${s.id}`)
  await api.dismissApprovals()
})

// A server's own link is enough: pasted into the registry search, or alone in Custom JSON.
test("an MCP server is set up from the link it answers at", async ({
  page,
  env,
}) => {
  const link = "https://mcp-login.example.test/mcp"
  await page.goto(`/e/${env}/settings/mcp`)
  await page.getByRole("button", { name: "Add server" }).first().click()
  const dialog = page.getByRole("dialog")
  await dialog.getByRole("tab", { name: "Registry" }).click()
  await dialog
    .getByRole("textbox", { name: "Search the MCP Registry" })
    .fill(link)
  const address = dialog.getByTestId("mcp-address")
  await expect(address).toContainText(link)
  await address.getByRole("button", { name: "Set up from this link" }).click()
  await expect(dialog).toContainText("This server takes no key")
  await expect(dialog.getByLabel("Name", { exact: true })).toHaveValue(
    "mcp-login"
  )
  await page.keyboard.press("Escape")
  await expect(dialog).toBeHidden()

  await page.getByRole("button", { name: "Add server" }).first().click()
  await dialog.getByRole("tab", { name: "Custom JSON" }).click()
  await dialog.getByRole("textbox", { name: "Custom JSON" }).fill(link)
  await dialog.getByRole("button", { name: "Next" }).click()
  await expect(dialog).toContainText("This server takes no key")
})
