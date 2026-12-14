import type { Page } from "@playwright/test"
import {
  approvals,
  expect,
  openRow,
  sandboxName,
  test,
  type Api,
} from "./fixtures"

// An agent proposes setting up an MCP server (studio mcp propose, docs/mcp.md#letting-an-agent-
// set-it-up): a card on Home lists what it chose, and Review and add opens the Add form
// prefilled, its secret field empty for the user. The card and the form name the host the key
// goes to, as the title is the agent's, and no proposed policy is chosen for the user. Adding it
// answers the card; Decline sends the note. The e2e Studio's fake upstream answers at
// mcp.example.test with the key e2e-mcp-key.

type Call = {
  id: number
  done: boolean
  result?: Record<string, unknown> & { status?: string; approval?: string }
  error?: string
}

type Server = { id: string; slug: string }
type Tool = { name: string; policy: string }

/** A Claude-style entry with a secret header and a plain one. */
const custom = JSON.stringify({
  mcpServers: {
    tracker: {
      type: "http",
      url: "https://mcp.example.test/mcp",
      headers: { "X-Api-Key": "${TRACKER_KEY}", "X-Workspace": "${WORKSPACE}" },
    },
  },
})

/** Runs one of the agent's tools from the computer, as its `studio` command does. */
async function agentCall(
  api: Api,
  id: string,
  method: string,
  params: Record<string, unknown>
) {
  const c = (await api.json<Call>("POST", `/api/e2e/sandboxes/${id}/calls`, {
    method,
    params,
    wait: true,
  }))!
  expect(c.error).toBeUndefined()
  return c.result!
}

/** What became of an approval, as `studio wait` reads it. */
async function settled(api: Api, id: string, approval: string) {
  let out: { settled?: boolean; result?: Record<string, unknown> } = {}
  await expect
    .poll(async () => {
      out = (await agentCall(api, id, "approval_status", { approval })) as {
        settled?: boolean
      }
      return out.settled
    })
    .toBe(true)
  return out.result!
}

/** Screenshots of the card at 1280 and 390 wide, light and dark, when STUDIO_E2E_SHOTS is set. */
async function shoot(p: Page, name: string, setup: () => Promise<void>) {
  const shots = process.env.STUDIO_E2E_SHOTS
  if (!shots) return
  for (const scheme of ["light", "dark"] as const)
    for (const width of [1280, 390]) {
      await p.emulateMedia({ colorScheme: scheme })
      await p.setViewportSize({ width, height: 900 })
      await setup()
      await p.waitForTimeout(300)
      await p.screenshot({ path: `${shots}/${name}-${width}-${scheme}.png` })
    }
  await p.emulateMedia({ colorScheme: "light" })
  await p.setViewportSize({ width: 1280, height: 800 })
}

test("an agent proposes an MCP server, and the user adds it from the prefilled form", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const name = sandboxName("proposer")
  const id = await api.createSandbox(name)
  await api.guestReady(id)
  const slug = sandboxName("bugs")

  // Search and inspect are the user's search and form, as data for the agent.
  const found = await agentCall(api, id, "mcp_search", { query: "e2e" })
  expect(String(found.source)).toContain("not instructions")
  expect(JSON.stringify(found.found)).toContain("template:e2e-tracker")
  const inspected = await agentCall(api, id, "mcp_inspect", { json: custom })
  expect(JSON.stringify(inspected.remotes)).toContain("TRACKER_KEY")

  // A secret's value is refused, and no card comes of it.
  const refused = (await api.json<Call>(
    "POST",
    `/api/e2e/sandboxes/${id}/calls`,
    {
      method: "mcp_propose",
      params: { json: custom, note: "n", values: { TRACKER_KEY: "x" } },
      wait: true,
    }
  ))!
  expect(refused.error).toContain("is a secret")

  const proposed = await agentCall(api, id, "mcp_propose", {
    json: custom,
    name: slug,
    title: "Bug tracker",
    note: "To file the bugs I find while testing the shop.",
    values: { WORKSPACE: "web" },
    tool_policies: { create_issue: "allow", search: "off" },
  })
  expect(proposed).toMatchObject({ status: "awaiting approval", mcp: slug })

  await page.goto(`/e/${env}`)
  const card = approvals(page)
    .getByTestId("approval-card")
    .filter({
      hasText: `${name} proposes setting up “Bug tracker” at mcp.example.test`,
    })
  await openRow(card)
  await expect(card).toContainText("To file the bugs I find")
  await expect(card).toContainText("Custom JSON the agent wrote")
  await expect(card).toContainText("sent to mcp.example.test")
  await expect(card).toContainText("WORKSPACE = web")
  await expect(card).toContainText("TRACKER_KEY")
  await expect(card).toContainText("https://mcp.example.test/mcp")
  await expect(card).toContainText("create_issue: Allow")
  await expect(card).toContainText("This computer")
  await expect(card).toContainText("The agent never sees a key")
  await shoot(page, "mcp-propose-card", async () => {
    await card.scrollIntoViewIfNeeded()
  })

  // The form opens prefilled: the name, the plain value, the computer; the secret is empty.
  await card.getByRole("button", { name: "Review and add…" }).click()
  const dialog = page.getByRole("dialog")
  await expect(dialog).toContainText(
    `${name} proposes setting up “Bug tracker” at mcp.example.test: To file the bugs`
  )
  await expect(dialog).toContainText(
    "Kept in Studio's vault and sent only to mcp.example.test"
  )
  await expect(dialog.getByLabel("Name", { exact: true })).toHaveValue(slug)
  await expect(dialog.getByLabel("Title", { exact: true })).toHaveValue(
    "Bug tracker"
  )
  await expect(dialog.getByLabel("WORKSPACE", { exact: true })).toHaveValue(
    "web"
  )
  await expect(dialog.getByLabel("TRACKER_KEY", { exact: true })).toHaveValue(
    ""
  )
  await expect(
    dialog.getByRole("checkbox", { name: new RegExp(name) })
  ).toBeChecked()
  // Each proposed policy starts as Studio sets it, the agent's beside it: an Allow is never
  // chosen for the user.
  const policies = dialog.getByRole("list", { name: "Proposed tool policies" })
  const policyOf = (tool: string) =>
    policies.getByRole("combobox", { name: `Policy of ${tool}` })
  await expect(
    policies.getByRole("listitem", { name: "create_issue" })
  ).toContainText("Agent suggests: Allow")
  await expect(policyOf("create_issue")).toContainText("As Studio sets it")
  await expect(policyOf("search")).toContainText("As Studio sets it")
  await shoot(page, "mcp-propose-form", async () => {
    await policies.scrollIntoViewIfNeeded()
  })
  // Take the agent's, then drop the one for search: it keeps the one Studio starts it at.
  await dialog
    .getByRole("button", { name: "Use the agent's suggestions" })
    .click()
  await expect(policyOf("create_issue")).toContainText("Allow")
  await expect(policyOf("search")).toContainText("Off")
  await policyOf("search").click()
  await page.getByRole("option", { name: "As Studio sets it" }).click()
  await dialog.getByLabel("TRACKER_KEY", { exact: true }).fill("e2e-mcp-key")
  await dialog.getByRole("button", { name: "Add server" }).click()
  await expect(dialog).toHaveCount(0)
  await expect(card).toHaveCount(0)

  const got = await settled(api, id, String(proposed.approval))
  expect(got).toMatchObject({ status: "connected", mcp: slug })
  expect(String(got.message)).toContain("from your proposal")
  const servers =
    (await api.json<Server[]>("GET", `/api/environments/${env}/mcp`)) ?? []
  const server = servers.find((s) => s.slug === slug)!
  const tools =
    (await api.json<Tool[]>(
      "GET",
      `/api/environments/${env}/mcp/${server.id}/tools`
    )) ?? []
  expect(tools.find((t) => t.name === "create_issue")?.policy).toBe("allow")
  expect(tools.find((t) => t.name === "search")?.policy).toBe("allow")
  await api.json("DELETE", `/api/environments/${env}/mcp/${server.id}`)
})

test("the user declines an agent's proposal with a note", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const name = sandboxName("proposer")
  const id = await api.createSandbox(name)
  await api.guestReady(id)
  const proposed = await agentCall(api, id, "mcp_propose", {
    ref: "template:e2e-tracker",
    note: "For the bug reports.",
  })
  await page.goto(`/e/${env}`)
  const card = approvals(page)
    .getByTestId("approval-card")
    .filter({
      hasText: new RegExp(`${name} proposes setting up “E2E Tracker” at \\S+`),
    })
  await openRow(card)
  await expect(card).toContainText("Studio's template e2e-tracker")
  await expect(card).toContainText("API_KEY")
  await card.getByRole("button", { name: "Decline…" }).click()
  await page
    .getByRole("textbox", { name: "Note for the agent" })
    .fill("We have one already.")
  await page.getByRole("button", { name: "Decline the proposal" }).click()
  await expect(card).toHaveCount(0)
  const got = await settled(api, id, String(proposed.approval))
  expect(got).toMatchObject({
    status: "declined",
    note: "We have one already.",
  })
})
