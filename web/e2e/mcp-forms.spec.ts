import type { Page } from "@playwright/test"
import {
  addTeammate,
  approvals,
  expect,
  openRow,
  sandboxName,
  test,
  type Api,
} from "./fixtures"

// An MCP call's card as a form made from the tool's schema, Allow with changes, and drafts
// (docs/mcp.md#editing-a-call). The fake upstream is internal/e2e/mcp.go, whose create_issue
// has a field of each kind, an api_token that looks like a secret, and openWorldHint; its
// answer names the title, the priority and the labels it got. The e2e Studio holds a call 5 s.

type Call = { id: number; done: boolean; result?: unknown; error?: string }

type ToolResult = {
  content: { type: string; text: string }[]
  isError?: boolean
}

type CallPayload = {
  arguments: Record<string, unknown>
  asked?: Record<string, unknown>
  edited?: boolean
  draft?: boolean
  note?: string
  changes?: { op: string; path: string }[]
}

/** Adds the fake tracker as an MCP server for every computer, and returns its ID. */
async function addTracker(api: Api, env: string, slug: string, title: string) {
  const server = (await api.json<{ id: string }>(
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
      title,
      values: { TRACKER_KEY: "e2e-mcp-key" },
    }
  ))!
  return server.id
}

/** A call from the computer to Studio, as the studio command makes it, and its outcome. */
function caller(api: Api, id: string) {
  const start = async (method: string, params: object) =>
    (await api.json<Call>("POST", `/api/e2e/sandboxes/${id}/calls`, {
      method,
      params,
    }))!.id
  const outcome = async <T>(n: number) => {
    let c: Call | undefined
    await expect
      .poll(
        async () => {
          c = await api.json<Call>("GET", `/api/e2e/sandboxes/${id}/calls/${n}`)
          return c!.done
        },
        { timeout: 40_000 }
      )
      .toBe(true)
    expect(c!.error).toBeUndefined()
    return c!.result as T
  }
  return { start, outcome }
}

/** The ID of the pending mcp.call card for a call of tool. */
async function pendingCall(api: Api, env: string, tool: string) {
  let id: string | undefined
  await expect
    .poll(async () => {
      const list =
        (await api.json<
          { id: string; kind: string; mcpCall?: { tool: string } }[]
        >("GET", `/api/environments/${env}/approvals?status=pending`)) ?? []
      id = list.find(
        (a) => a.kind === "mcp.call" && a.mcpCall?.tool === tool
      )?.id
      return id !== undefined
    })
    .toBe(true)
  return id!
}

/** An approval's mcp.call payload, by its ID. */
async function payload(api: Api, env: string, approval: string) {
  const a = await api.json<{ status: string; mcpCall: CallPayload }>(
    "GET",
    `/api/environments/${env}/approvals/${approval}`
  )
  return a!
}

test("a call's card is a form, and Allow with changes runs the call as edited", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const name = sandboxName("forms")
  const slug = sandboxName("tracker")
  const mcpId = await addTracker(api, env, slug, "Issue tracker")
  const id = await api.createSandbox(name)
  await api.guestReady(id)

  await page.goto(`/e/${env}`)
  await api.json("POST", `/api/e2e/sandboxes/${id}/mcp`, {
    slug,
    tool: "create_issue",
    arguments: {
      title: "Fix login",
      body: "Users can't sign in after the update.\nIt started on Monday.",
      priority: "normal",
      labels: ["bug"],
      due: "2026-12-24",
      assignee: { name: "Sam", email: "sam@example.com" },
      project_id: 15550100,
      api_token: "agent-typed-token",
    },
    wait: false,
  })
  const approval = await pendingCall(api, env, "create_issue")
  const card = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: `${name} wants to call create_issue on Issue tracker` })
  await openRow(card)

  // Read only: each argument with its key and the server's words; unset ones named as such.
  const form = card.getByRole("group", { name: "Arguments of create_issue" })
  await expect(form).toContainText("Titles and descriptions are Issue tracker")
  const title = form.getByRole("group", { name: "title", exact: true })
  await expect(title).toContainText("Title")
  await expect(title).toContainText("A one-line summary of the issue.")
  await expect(title).toContainText("Fix login")
  await expect(form.getByRole("group", { name: "priority" })).toContainText(
    "normal"
  )
  await expect(form.getByRole("group", { name: "due" })).toContainText(
    "2026-12-24"
  )
  await expect(
    form
      .getByRole("group", { name: "assignee" })
      .getByRole("group", { name: "name" })
  ).toContainText("Sam")
  await expect(form).toContainText(/Not set:\s*notify/)
  await expect(card.getByText("Open world", { exact: true })).toBeVisible()
  await expect(form.getByRole("textbox")).toHaveCount(0)

  // Edit: fields turn into controls; the secret-like one stays locked and points to Secrets.
  await card.getByRole("button", { name: "Edit" }).click()
  const token = form.getByRole("group", { name: "api_token" })
  await expect(token.getByRole("textbox")).toHaveCount(0)
  await expect(token.getByRole("link", { name: "Secrets" })).toBeVisible()
  await expect(
    card.getByRole("button", { name: "Always allow this tool" })
  ).toHaveCount(0)
  const allow = card.getByRole("button", { name: "Allow with changes" })
  await expect(allow).toBeDisabled()

  await title.getByRole("textbox", { name: "title" }).fill("Fix sign-in")
  await expect(title).toContainText("Changed")
  await form.getByRole("combobox", { name: "priority" }).click()
  await page.getByRole("option", { name: "high" }).click()
  await form.getByRole("button", { name: "Add to labels" }).click()
  await form.getByRole("textbox", { name: "labels 2" }).fill("auth")
  // A number that isn't one is caught before it is sent.
  const project = form.getByRole("textbox", { name: "project_id" })
  await project.fill("abc")
  await expect(form).toContainText("Needs a whole number")
  await expect(allow).toBeDisabled()
  await form
    .getByRole("group", { name: "project_id" })
    .getByRole("button", { name: "Undo the change of project_id" })
    .click()
  await expect(project).toHaveValue("15550100")

  // A stored secret's value typed in is refused by Studio, which doesn't say the value.
  const body = form.getByRole("textbox", { name: "body" })
  await body.fill("The key is e2e-mcp-key")
  await allow.click()
  const refused = card.getByRole("alert")
  await expect(refused).toContainText(/is the secret MCP_\w+_TRACKER_KEY/)
  await expect(refused).not.toContainText("e2e-mcp-key")
  await form
    .getByRole("group", { name: "body" })
    .getByRole("button", { name: "Undo the change of body" })
    .click()

  await card
    .getByRole("textbox", { name: "Note for the agent" })
    .fill("Sign-in is the word we use")
  await allow.click()
  await expect(card).toHaveCount(0)
  await expect(
    page.getByRole("listitem").filter({ hasText: "create_issue ran" })
  ).toContainText("created issue: Fix sign-in (high) [bug, auth]")

  // The agent hears what changed, with the note and the server's answer (approval_status, which
  // studio wait and studio mcp --wait print; held, the call's answer says it first).
  const { start, outcome } = caller(api, id)
  const status = await outcome<{
    status: string
    result: {
      edited: boolean
      note: string
      changes: { path: string }[]
      result: ToolResult
    }
  }>(await start("approval_status", { approval }))
  expect(status.result).toMatchObject({
    edited: true,
    note: "Sign-in is the word we use",
  })
  expect(status.result.result.content[0].text).toBe(
    "created issue: Fix sign-in (high) [bug, auth]"
  )

  // Studio keeps both: what the agent asked and what ran, every untouched value as it was.
  const decided = await payload(api, env, approval)
  expect(decided.mcpCall).toMatchObject({
    edited: true,
    note: "Sign-in is the word we use",
    asked: { title: "Fix login", priority: "normal", labels: ["bug"] },
    arguments: {
      title: "Fix sign-in",
      priority: "high",
      labels: ["bug", "auth"],
      project_id: 15550100,
      api_token: "agent-typed-token",
    },
  })
  expect(decided.mcpCall.changes?.map((c) => c.path).sort()).toEqual([
    "/labels/1",
    "/priority",
    "/title",
  ])

  await page.goto(`/e/${env}/activity`)
  await expect(
    page
      .getByRole("row")
      .filter({ hasText: `${name} wants to call create_issue` })
  ).toContainText("Allowed with your edits · ran")
  await page.goto(`/e/${env}/settings/mcp/${mcpId}?tab=calls`)
  await expect(
    page
      .getByRole("region", { name: "Recent calls" })
      .getByRole("row")
      .filter({ hasText: "create_issue" })
      .first()
  ).toContainText("Edited")
  await api.json("DELETE", `/api/environments/${env}/mcp/${mcpId}`)
})

test("an agent's draft opens as a form, and Send runs it as the user left it", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const name = sandboxName("draft")
  const slug = sandboxName("tracker")
  const mcpId = await addTracker(api, env, slug, "Draft tracker")
  await api.json("PATCH", `/api/environments/${env}/mcp/${mcpId}`, {
    scripting: true,
  })
  // A draft waits for the user even for a tool at Allow.
  await api.json(
    "PATCH",
    `/api/environments/${env}/mcp/${mcpId}/tools/create_issue`,
    { policy: "allow" }
  )
  const teammate = `Atlas ${slug.slice(-4)}`
  const id = await api.createSandbox(
    name,
    await addTeammate(api, env, teammate)
  )
  await api.guestReady(id)
  const { start, outcome } = caller(api, id)

  await page.goto(`/e/${env}`)
  const asked = await start("mcp_call", {
    server: slug,
    tool: "create_issue",
    arguments: { title: "Dark mode for the settings page" },
    draft: true,
  })
  const card = approvals(page)
    .getByTestId("approval-card")
    .filter({
      hasText: `${teammate} drafted a call of create_issue on Draft tracker`,
    })
  // Folded: Decline, or Open for the form.
  await card.getByRole("button", { name: "Open", exact: true }).click()
  await expect(card.getByRole("note")).toContainText(`${teammate}’s draft`)
  await expect(card.getByRole("note")).toContainText(
    `${teammate} sees your edits`
  )
  const form = card.getByRole("group", { name: "Arguments of create_issue" })
  await form
    .getByRole("textbox", { name: "title" })
    .fill("Dark mode for the settings and profile pages")
  await form.getByRole("button", { name: "priority" }).click()
  await form.getByRole("combobox", { name: "priority" }).click()
  await page.getByRole("option", { name: "low" }).click()
  await card.getByRole("button", { name: "Send", exact: true }).click()
  await expect(card).toHaveCount(0)
  await expect(
    page.getByRole("listitem").filter({ hasText: "create_issue ran" })
  ).toContainText(
    "created issue: Dark mode for the settings and profile pages (low)"
  )

  // The agent hears the edit: at once if it was still held, else from approval_status.
  type Answer = {
    status: string
    approval?: string
    result?: ToolResult
    edited?: { changes: { path: string }[] }
  }
  const got = await outcome<Answer>(asked)
  if (got.status === "done") {
    expect(got.edited?.changes.map((c) => c.path).sort()).toEqual([
      "/priority",
      "/title",
    ])
    expect(got.result?.content[0].text).toContain("(low)")
  } else {
    expect(got.status).toBe("awaiting approval")
    const status = await outcome<{
      result: { edited: boolean; draft: boolean; changes: unknown[] }
    }>(await start("approval_status", { approval: got.approval }))
    expect(status.result).toMatchObject({ edited: true, draft: true })
    expect(status.result.changes).toHaveLength(2)
  }
  await page.goto(`/e/${env}/activity`)
  await expect(
    page
      .getByRole("row")
      .filter({ hasText: `${teammate} drafted a call of create_issue` })
  ).toContainText("Sent with your edits · ran")
  await api.json("DELETE", `/api/environments/${env}/mcp/${mcpId}`)
})

/**
 * A pending call of create_issue with args, its card open on Home in Edit: its form, and the
 * server's ID. The tool's schema gets lists of whole numbers, ids and other_ids, which the
 * fake's lacks.
 */
async function editCall(
  page: Page,
  api: Api,
  env: string,
  args: Record<string, unknown>
) {
  await api.dismissApprovals()
  const name = sandboxName("lists")
  const slug = sandboxName("tracker")
  const mcpId = await addTracker(api, env, slug, "List tracker")
  const id = await api.createSandbox(name)
  await api.guestReady(id)
  await page.route(/\/api\/approvals\?/, async (route) => {
    try {
      const r = await route.fetch()
      const list = (await r.json()) as
        | { mcpCall?: { tool: string; schema?: { properties?: object } } }[]
        | null
      for (const a of list ?? []) {
        const props = a.mcpCall?.schema?.properties
        if (a.mcpCall?.tool === "create_issue" && props)
          Object.assign(props, {
            ids: { type: "array", items: { type: "integer" } },
            other_ids: { type: "array", items: { type: "integer" } },
          })
      }
      await route.fulfill({ response: r, json: list })
    } catch {
      // A read still on its way when the test ends loses its response as the page closes:
      // there is nobody to answer. A read that fails earlier leaves the page without its
      // list, and the test fails on what it then doesn't see.
    }
  })
  await page.goto(`/e/${env}`)
  await api.json("POST", `/api/e2e/sandboxes/${id}/mcp`, {
    slug,
    tool: "create_issue",
    arguments: args,
    wait: false,
  })
  await pendingCall(api, env, "create_issue")
  const card = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: `${name} wants to call create_issue on List tracker` })
  await openRow(card)
  await card.getByRole("button", { name: "Edit" }).click()
  return {
    form: card.getByRole("group", { name: "Arguments of create_issue" }),
    mcpId,
  }
}

test("a list holding a number too long for JavaScript stays as the agent wrote it", async ({
  page,
  api,
  env,
}) => {
  // Past 2^53 a number reads rounded; removing one item and adding another would send it.
  const { form, mcpId } = await editCall(page, api, env, {
    title: "Fix login",
    ids: [2 ** 53 + 2, 5],
    other_ids: [1, 2],
  })
  const ids = form.getByRole("group", { name: "ids", exact: true })
  await expect(ids).toContainText("the list goes as the agent wrote it")
  await expect(ids.getByRole("textbox")).toHaveCount(0)
  await expect(
    form.getByRole("button", { name: "Add to ids", exact: true })
  ).toHaveCount(0)
  // A list of numbers that fit stays editable.
  await expect(form.getByRole("textbox", { name: "other_ids 2" })).toHaveValue(
    "2"
  )
  await expect(
    form.getByRole("button", { name: "Add to other_ids" })
  ).toBeVisible()
  await api.dismissApprovals()
  await api.json("DELETE", `/api/environments/${env}/mcp/${mcpId}`)
})

test("removing an item moves the rest up without marks of their own", async ({
  page,
  api,
  env,
}) => {
  const { form, mcpId } = await editCall(page, api, env, {
    title: "Fix login",
    steps: [{ name: "Write the test" }, { name: "Fix the bug" }],
    other_ids: [1, 2],
  })
  // The item left is the second one moved up, not the first one changed: the list as a whole
  // shows changed, and its Undo puts it back.
  const steps = form.getByRole("group", { name: "steps", exact: true })
  await steps.getByRole("button", { name: "Remove item 1" }).click()
  await expect(steps.getByRole("textbox", { name: "name" })).toHaveValue(
    "Fix the bug"
  )
  await expect(steps.locator("[data-changed]")).toHaveCount(0)
  await expect(
    steps.getByRole("button", { name: "Undo the change of name" })
  ).toHaveCount(0)
  await expect(steps).toHaveAttribute("data-changed", "true")
  await form
    .getByRole("button", { name: "Undo the change of steps", exact: true })
    .click()
  await expect(steps.getByRole("textbox", { name: "name" })).toHaveCount(2)

  // A number's field shows what now stands in its place, typed text too.
  await form.getByRole("textbox", { name: "other_ids 2" }).fill("abc")
  await form.getByRole("button", { name: "Remove other_ids 1" }).click()
  await expect(form.getByRole("textbox", { name: "other_ids 1" })).toHaveValue(
    "abc"
  )
  await api.dismissApprovals()
  await api.json("DELETE", `/api/environments/${env}/mcp/${mcpId}`)
})
