import {
  addTracker,
  expect,
  freshHost,
  sandboxName,
  test,
  type Api,
} from "./fixtures"

// Also tell me in (docs/notifications.md#also-tell-me-in): Studio calls one tool of an MCP
// server with what needs you in a line and a link to it. The fake chat server at /chat
// (internal/e2e/mcp.go) records what its tools were called with.

type ChatCall = { tool: string; arguments: Record<string, unknown> }

const testText =
  "A test from Sandbox Studio: when something needs you, it says so here in a line like this one."

async function chatCalls(api: Api) {
  return (await api.json<ChatCall[]>("GET", "/api/e2e/mcp/chat/calls")) ?? []
}

test("a request that waits is told in the messenger the user picked, with a link to it", async ({
  page,
  api,
  env,
  baseURL,
}) => {
  const slug = sandboxName("messenger")
  const mcpId = await addTracker(api, env, slug, "Messenger", "chat")
  const chat = `me-${Math.random().toString(36).slice(2, 8)}@s.example`
  try {
    await page.goto(`/e/${env}/settings/notifications`)
    const group = page.getByRole("region", { name: "Also tell me in" })
    await group.getByRole("combobox", { name: "Server" }).click()
    await page.getByRole("option", { name: "Messenger" }).click()
    await group.getByRole("combobox", { name: "Tool" }).click()
    await page.getByRole("option", { name: "send_message" }).click()

    // The message field takes the line and the link; the chat to send to is the user's own.
    const form = group.getByRole("group", { name: "Arguments of send_message" })
    await expect(
      form.getByRole("group", { name: "message" }).getByRole("textbox")
    ).toHaveValue("{text}\nOpen: {link}")
    await form
      .getByRole("group", { name: "chat_jid" })
      .getByRole("textbox")
      .fill(chat)

    // A test goes before anything is kept, and says how it went.
    const messages = group.getByRole("group", { name: "Messages" })
    await messages.getByRole("button", { name: "Send a test" }).click()
    await expect(messages.getByRole("status")).toContainText("Sent.")
    await expect
      .poll(async () =>
        (await chatCalls(api)).find((c) => c.arguments.chat_jid === chat)
      )
      .toEqual({
        tool: "send_message",
        arguments: {
          chat_jid: chat,
          message: `${testText}\nOpen: ${baseURL}/e/${env}`,
        },
      })
    await expect(messages).toContainText("Test sent")

    await messages.getByRole("button", { name: "Save" }).click()
    await expect(messages.getByRole("button", { name: "Save" })).toBeDisabled()

    // A connection that waits for an answer is told, in the line the cards use.
    const computer = sandboxName("web")
    const id = await api.createSandbox(computer)
    const host = freshHost("api")
    await api.connect(id, host)
    await expect
      .poll(
        async () =>
          (await chatCalls(api)).find(
            (c) =>
              c.arguments.chat_jid === chat &&
              String(c.arguments.message).includes(host)
          )?.arguments,
        { timeout: 20_000 }
      )
      .toEqual({
        chat_jid: chat,
        message: `${computer} wants to reach ${host}.\nOpen: ${baseURL}/e/${env}`,
      })
    await expect(messages).toContainText("Last sent")

    // The server's call log says it was Studio's own call.
    await page.goto(`/e/${env}/settings/mcp/${mcpId}?tab=calls`)
    await expect(
      page.getByRole("cell", { name: "Studio notifications" }).first()
    ).toBeVisible()
  } finally {
    await api.json("PUT", `/api/environments/${env}/notifications/elsewhere`, {
      what: "needs",
    })
    await api.json("DELETE", `/api/environments/${env}/mcp/${mcpId}`)
  }
})

test("arguments without {text} can't be kept, and a failed test says why", async ({
  page,
  api,
  env,
}) => {
  const slug = sandboxName("notes")
  const mcpId = await addTracker(api, env, slug, "Notes", "chat")
  try {
    // The API refuses a template that says nothing.
    const res = await api.request.put(
      `/api/environments/${env}/notifications/elsewhere`,
      { data: { mcpId, tool: "post_note", arguments: { text: "hello" } } }
    )
    expect(res.status()).toBe(422)

    await page.goto(`/e/${env}/settings/notifications`)
    const group = page.getByRole("region", { name: "Also tell me in" })
    await group.getByRole("combobox", { name: "Server" }).click()
    await page.getByRole("option", { name: "Notes" }).click()
    await group.getByRole("combobox", { name: "Tool" }).click()
    await page.getByRole("option", { name: "post_note" }).click()
    const text = group
      .getByRole("group", { name: "Arguments of post_note" })
      .getByRole("group", { name: "text", exact: true })
      .getByRole("textbox")
    await text.fill("hello")
    await expect(group.getByRole("alert")).toContainText("Put {text} in one")
    const messages = group.getByRole("group", { name: "Messages" })
    await expect(messages.getByRole("button", { name: "Save" })).toBeDisabled()
    await expect(
      messages.getByRole("button", { name: "Send a test" })
    ).toBeDisabled()

    // Switched off, the server can't take the test: the row says why.
    await text.fill("{text}")
    await api.json("PATCH", `/api/environments/${env}/mcp/${mcpId}`, {
      off: true,
    })
    await messages.getByRole("button", { name: "Send a test" }).click()
    await expect(messages.getByRole("alert")).toContainText("Notes is off")
    await expect(messages).toContainText("failed: Notes is off")
  } finally {
    await api.json("DELETE", `/api/environments/${env}/mcp/${mcpId}`)
  }
})
