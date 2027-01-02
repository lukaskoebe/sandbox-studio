import {
  addTracker,
  approvals,
  expect,
  openRow,
  sandboxName,
  test,
} from "./fixtures"

// Rules for an MCP tool's calls by their arguments (docs/mcp.md#rules-by-argument): one made
// from a call's card lets calls like it through, and the server's page lists, adds and removes
// them. The fake upstream is internal/e2e/mcp.go.

test("a rule from a call's card, and a deny on the server's page", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const name = sandboxName("rules")
  const slug = sandboxName("tracker")
  const mcpId = await addTracker(api, env, slug, "Issue tracker")
  const id = await api.createSandbox(name)
  await api.guestReady(id)
  const create = (args: Record<string, unknown>) =>
    api.json("POST", `/api/e2e/sandboxes/${id}/mcp`, {
      slug,
      tool: "create_issue",
      arguments: args,
      wait: false,
    })
  const logged = async () =>
    (await api.json<{ status: string; decidedBy: string }[]>(
      "GET",
      `/api/environments/${env}/mcp/${mcpId}/calls`
    ))!.filter((c) => c.decidedBy === "rule")

  await page.goto(`/e/${env}`)
  await create({ title: "Daily report", body: "One\nTwo", labels: [] })
  await api.pendingMCPCall("create_issue")
  const card = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: `${name} wants to call create_issue on Issue tracker` })
  await openRow(card)
  await card
    .getByRole("button", { name: "Always allow calls like this…" })
    .click()
  const dialog = page.getByRole("dialog", {
    name: "Always allow calls of create_issue like this",
  })
  await expect(
    dialog.getByRole("textbox", { name: "Values for title" })
  ).toHaveValue("Daily report")
  await expect(dialog.getByRole("listitem", { name: "body" })).toContainText(
    "can be anything"
  )
  await expect(dialog.getByRole("listitem", { name: "labels" })).toContainText(
    "is empty"
  )
  await dialog.getByRole("button", { name: "Allow and save the rule" }).click()
  await expect(dialog).toHaveCount(0)
  await expect(card).toHaveCount(0)

  // A call like it runs; one with another argument asks.
  await create({ title: "Daily report", body: "Three" })
  await expect.poll(logged).toHaveLength(1)
  expect((await logged())[0].status).toBe("ok")
  await create({ title: "Daily report", priority: "high" })
  await api.pendingMCPCall("create_issue")
  await api.dismissApprovals()

  await page.goto(`/e/${env}/settings/mcp/${mcpId}`)
  const tool = page.getByRole("listitem", { name: "create_issue", exact: true })
  await expect(tool.getByText("1 rule", { exact: true })).toBeVisible()
  await tool.getByRole("button", { name: "Details" }).click()
  const rules = tool.getByRole("region", { name: "Rules for create_issue" })
  await expect(rules.getByRole("listitem")).toContainText(
    "title is Daily report; body is anything; labels is empty"
  )
  await rules.getByRole("button", { name: "Add a rule" }).click()
  const add = page.getByRole("dialog", { name: "Add a rule for create_issue" })
  await add.getByRole("button", { name: "Deny", exact: true }).click()
  await add.getByRole("button", { name: "Add a condition for title" }).click()
  await add.getByRole("combobox", { name: "What title has to be" }).click()
  await page.getByRole("option", { name: "matches" }).click()
  await add.getByRole("textbox", { name: "Values for title" }).fill("*report*")
  await add.getByRole("button", { name: "Add rule" }).click()
  await expect(add).toHaveCount(0)
  await expect(rules.getByRole("listitem")).toHaveCount(2)
  await create({ title: "Daily Report" })
  await expect
    .poll(async () => (await logged()).filter((c) => c.status === "denied"))
    .toHaveLength(1)

  await rules
    .getByRole("button", { name: "Remove the rule: title matches *report*" })
    .click()
  await expect(rules.getByRole("listitem")).toHaveCount(1)

  // A long value without spaces wraps in its row on a phone.
  await rules
    .getByRole("button", {
      name: "Edit the rule: title is Daily report; body is anything; labels is empty",
    })
    .click()
  const change = page.getByRole("dialog", {
    name: "Change the rule for create_issue",
  })
  await change
    .getByRole("textbox", { name: "Values for title" })
    .fill(`Daily report\n${"long".repeat(75)}`)
  await change.getByRole("button", { name: "Save rule" }).click()
  await expect(change).toHaveCount(0)
  await page.setViewportSize({ width: 390, height: 800 })
  await page.reload()
  await tool.getByRole("button", { name: "Details" }).click()
  const longRow = rules.getByRole("listitem").filter({ hasText: "longlong" })
  await expect(longRow).toBeVisible()
  expect(
    await longRow.evaluate((el) => el.scrollWidth - el.clientWidth)
  ).toBeLessThanOrEqual(1)

  // The worker's other tests share this Studio, and some count on it having no server.
  await api.json("DELETE", `/api/environments/${env}/mcp/${mcpId}`)
})
