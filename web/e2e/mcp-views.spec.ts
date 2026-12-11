import {
  addTeammate,
  approvals,
  expect,
  openRow,
  sandboxName,
  test,
  type Api,
} from "./fixtures"
import type { Page } from "@playwright/test"

// A sentence per tool on an MCP call's card (docs/mcp.md#a-sentence-per-call). The e2e
// template e2e-tracker ships a view of create_issue (internal/e2e/registry.go); the fake chat
// server at /chat (internal/e2e/mcp.go) has tools the fake utility model (internal/e2e/
// mcpview.go) writes a good view for (send_message), one Studio refuses (rename_label), and
// one with markup in its description and its view (post_note). The fake model answers only for
// an environment with a teammate whose provider has a utility model.

type ToolView = {
  tool: string
  source: string
  view?: { sentence: string }
  refused?: string
  writing?: boolean
}

/** Adds an MCP server for every computer, and returns its ID. */
async function addServer(api: Api, env: string, body: Record<string, unknown>) {
  const server = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/mcp`,
    body
  ))!
  return server.id
}

/** Adds the fake chat server, whose tools have no template view. */
function addChat(api: Api, env: string, slug: string) {
  return addServer(api, env, {
    json: JSON.stringify({
      mcpServers: {
        chat: {
          type: "http",
          url: "https://mcp.example.test/chat",
          headers: { "X-Api-Key": "${CHAT_KEY}" },
        },
      },
    }),
    slug,
    title: "Chat",
    values: { CHAT_KEY: "e2e-mcp-key" },
  })
}

/** A call of tool from the computer, which waits for the user. */
async function callTool(
  api: Api,
  sandbox: string,
  slug: string,
  tool: string,
  args: Record<string, unknown>
) {
  await api.json("POST", `/api/e2e/sandboxes/${sandbox}/mcp`, {
    slug,
    tool,
    arguments: args,
    wait: false,
  })
}

/** The server's view of tool, as listMCPToolViews says it: written, refused, or none. */
async function viewOf(api: Api, env: string, mcpId: string, tool: string) {
  const list =
    (await api.json<ToolView[]>(
      "GET",
      `/api/environments/${env}/mcp/${mcpId}/views`
    )) ?? []
  return list.find((x) => x.tool === tool)
}

function cardOf(page: Page, who: string, tool: string, server: string) {
  return approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: `${who} wants to call ${tool} on ${server}` })
}

test("a template's sentence shows the call's values, the rest under Other details", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const name = sandboxName("views")
  const slug = sandboxName("e2e-tracker")
  const mcpId = await addServer(api, env, {
    template: "e2e-tracker",
    slug,
    title: "Template tracker",
    values: { API_KEY: "e2e-mcp-key" },
  })
  const id = await api.createSandbox(name)
  await api.guestReady(id)

  await page.goto(`/e/${env}`)
  await callTool(api, id, slug, "create_issue", {
    title: "Fix login",
    body: "Users can't sign in after the update.",
    priority: "normal",
    labels: ["bug"],
    due: "2026-12-24",
    assignee: { name: "Sam", email: "sam@example.com" },
    project_id: 15550100,
  })
  const card = cardOf(page, name, "create_issue", "Template tracker")
  await openRow(card)

  const sentence = card.getByTestId("call-sentence")
  await expect(sentence).toContainText("Create an issue Fix login due")
  await expect(sentence).toContainText("2026")
  await expect(sentence).toContainText("for Sam")
  await expect(card).toContainText("Studio’s summary of create_issue")
  await expect(card.getByText("AI-written")).toHaveCount(0)

  // Other details: what the agent set that the sentence doesn't show whole, technical ones
  // last; assignee too, since the sentence shows only its name.
  const other = card.getByRole("group", {
    name: "Other details of create_issue",
  })
  await expect(other.getByRole("group", { name: "priority" })).toContainText(
    "normal"
  )
  await expect(other.getByRole("group", { name: "body" })).toContainText(
    "can't sign in"
  )
  await expect(other.getByRole("group", { name: "assignee" })).toContainText(
    "sam@example.com"
  )
  await expect(
    other.getByRole("group", { name: "title", exact: true })
  ).toHaveCount(0)
  await expect(other.getByRole("group", { name: "due" })).toHaveCount(0)
  await expect(
    card
      .getByRole("group", { name: "Technical details of create_issue" })
      .getByRole("group", { name: "project_id" })
  ).toContainText("15550100")
  await expect(
    card.getByRole("group", { name: "Arguments of create_issue" })
  ).toHaveCount(0)

  // All arguments shows the whole form again; Raw the JSON.
  await card.getByRole("button", { name: "All arguments" }).click()
  const form = card.getByRole("group", { name: "Arguments of create_issue" })
  await expect(
    form.getByRole("group", { name: "title", exact: true })
  ).toContainText("Fix login")
  await expect(other).toHaveCount(0)
  await card.getByRole("button", { name: "Raw" }).click()
  await expect(card).toContainText('"project_id": 15550100')
  await card.getByRole("button", { name: "Raw" }).click()

  // Edit works as before, the sentence following the edit.
  await card.getByRole("button", { name: "Edit" }).click()
  await form.getByRole("textbox", { name: "title" }).fill("Fix sign-in")
  await expect(sentence).toContainText("Create an issue Fix sign-in due")
  await card.getByRole("button", { name: "Allow with changes" }).click()
  await expect(card).toHaveCount(0)

  // The tool list says the sentence is Studio's, with nothing to reset.
  await page.goto(`/e/${env}/settings/mcp/${mcpId}`)
  const row = page
    .getByRole("region", { name: "Tools" })
    .getByRole("listitem", { name: "create_issue" })
  await row.getByRole("button", { name: "Details" }).click()
  await expect(row.getByTestId("tool-view")).toContainText(
    "Studio’s card sentence:"
  )
  await expect(row.getByRole("button", { name: /Reset/ })).toHaveCount(0)
  await api.json("DELETE", `/api/environments/${env}/mcp/${mcpId}`)
})

test("the utility model writes a tool's sentence at its first review; Reset drops it", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  await addTeammate(api, env, sandboxName("Atlas"))
  const name = sandboxName("chat")
  const slug = sandboxName("chat")
  const mcpId = await addChat(api, env, slug)
  const id = await api.createSandbox(name)
  await api.guestReady(id)

  await page.goto(`/e/${env}`)
  await callTool(api, id, slug, "send_message", {
    chat_jid: "15550100@s.whatsapp.net",
    message: "See you at 6",
    reply_to_message_id: "3EB0C431",
    mentions: ["15550101@s.whatsapp.net"],
  })
  const card = cardOf(page, name, "send_message", "Chat")
  await openRow(card)
  // The card doesn't wait for it: it shows the sentence once it is written.
  const sentence = card.getByTestId("call-sentence")
  await expect(sentence).toHaveText(
    "Send a message to 15550100@s.whatsapp.net: “See you at 6”"
  )
  await expect(card).toContainText("AI-written summary of send_message")
  const other = card.getByRole("group", {
    name: "Other details of send_message",
  })
  await expect(other.getByRole("group", { name: "mentions" })).toContainText(
    "15550101@s.whatsapp.net"
  )
  await expect(
    card
      .getByRole("group", { name: "Technical details of send_message" })
      .getByRole("group", { name: "reply_to_message_id" })
  ).toContainText("3EB0C431")
  await api.dismissApprovals()
  await expect(card).toHaveCount(0)

  // The server's tool list says who wrote it; Reset drops it, and the next review writes it.
  expect(await viewOf(api, env, mcpId, "send_message")).toMatchObject({
    source: "model",
    view: { sentence: "Send a message to {chat_jid}: {message}" },
  })
  await page.goto(`/e/${env}/settings/mcp/${mcpId}`)
  const row = page
    .getByRole("region", { name: "Tools" })
    .getByRole("listitem", { name: "send_message" })
  await row.getByRole("button", { name: "Details" }).click()
  await expect(row.getByTestId("tool-view")).toContainText("AI-written")
  await expect(row.getByTestId("tool-view")).toContainText(
    "Send a message to {chat_jid}: {message}"
  )
  await row
    .getByRole("button", { name: "Reset the sentence of send_message" })
    .click()
  await expect(row.getByTestId("tool-view")).toHaveCount(0)
  expect(await viewOf(api, env, mcpId, "send_message")).toBeUndefined()

  await page.goto(`/e/${env}`)
  await callTool(api, id, slug, "send_message", {
    chat_jid: "15550100@s.whatsapp.net",
    message: "On my way",
  })
  await openRow(card)
  await expect(sentence).toHaveText(
    "Send a message to 15550100@s.whatsapp.net: “On my way”"
  )
  await api.dismissApprovals()
  await api.json("DELETE", `/api/environments/${env}/mcp/${mcpId}`)
})

test("a view Studio refuses leaves the form; markup is only ever text", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  await addTeammate(api, env, sandboxName("Atlas"))
  const name = sandboxName("chat")
  const slug = sandboxName("chat")
  const mcpId = await addChat(api, env, slug)
  const id = await api.createSandbox(name)
  await api.guestReady(id)
  await page.goto(`/e/${env}`)

  // rename_label's view names an argument the tool hasn't got: refused, so the form shows.
  await callTool(api, id, slug, "rename_label", {
    label_id: "L1",
    name: "Urgent",
  })
  await expect
    .poll(async () => (await viewOf(api, env, mcpId, "rename_label"))?.refused)
    .toContain("declares no such argument")
  const card = cardOf(page, name, "rename_label", "Chat")
  await openRow(card)
  await expect(
    card
      .getByRole("group", { name: "Arguments of rename_label" })
      .getByRole("group", { name: "name" })
  ).toContainText("Urgent")
  await expect(card.getByTestId("call-sentence")).toHaveCount(0)
  await api.dismissApprovals()

  // post_note: tags and markdown in the description, the view's sentence and label, and the
  // values, all shown as the text they are.
  await callTool(api, id, slug, "post_note", {
    text: '<img src="x" onerror="alert(1)">',
    author: "[Sam](https://example.com)",
  })
  const note = cardOf(page, name, "post_note", "Chat")
  await openRow(note)
  const sentence = note.getByTestId("call-sentence")
  await expect(sentence).toHaveText(
    'Post <b>“<img src="x" onerror="alert(1)">”</b> as **[Sam](https://example.com)**'
  )
  await note.getByText("What the tool says it does").click()
  await expect(note).toContainText(
    "<b>Bold</b> [the docs](https://example.com/docs)"
  )
  await expect(note.locator("img")).toHaveCount(0)
  await expect(note.locator("b")).toHaveCount(0)
  await expect(note.getByRole("link", { name: /Sam|the docs/ })).toHaveCount(0)
  await expect(sentence.locator("[data-arg=text]")).toHaveAttribute(
    "title",
    "<i>Note</i> (text)"
  )
  await api.dismissApprovals()
  await api.json("DELETE", `/api/environments/${env}/mcp/${mcpId}`)
})
