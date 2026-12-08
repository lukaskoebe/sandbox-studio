import { expect, sandboxName, test, type Api } from "./fixtures"

// An MCP server's broker VM has network rules of its own (docs/mcp.md#local-servers), which
// the Network page names by the server, filters as "MCP server", and edits like any rule.

type Server = {
  id: string
  title: string
  status: string
  installing: boolean
  brokerSandboxId?: string
}

type Rule = {
  id: string
  host: string
  note: string
  sandboxId?: string
  helper?: { kind: string; name: string; mcpServerId?: string }
}

const entry = JSON.stringify({
  mcpServers: {
    tracker: {
      command: "npx",
      args: ["-y", "@e2e/tracker@1.4.2", "--project", "${PROJECT}"],
      env: { TRACKER_KEY: "${TRACKER_KEY}" },
    },
  },
})

/** Installs a local MCP server and returns it once its broker VM exists. */
async function localServer(api: Api, env: string, slug: string) {
  const res = await api.request.post(`/api/environments/${env}/mcp`, {
    data: {
      json: entry,
      slug,
      values: { PROJECT: "core", TRACKER_KEY: "e2e-mcp-key" },
    },
  })
  expect(res.status(), await res.text()).toBe(201)
  const { id } = (await res.json()) as Server
  let server: Server | undefined
  await expect
    .poll(
      async () => {
        server = await api.json<Server>(
          "GET",
          `/api/environments/${env}/mcp/${id}`
        )
        return server!.installing ? "installing" : server!.status
      },
      { timeout: 30_000 }
    )
    .toBe("ready")
  expect(server!.brokerSandboxId).toBeTruthy()
  return server!
}

test("an MCP server's own rules show, filter and edit on the Network page", async ({
  page,
  api,
  env,
}) => {
  const slug = sandboxName("rules")
  const server = await localServer(api, env, slug)
  const host = `${slug}.example.test`
  const rules = `/api/environments/${env}/rules`
  const created = (await api.json<Rule>("POST", rules, {
    host,
    ports: [443],
    action: "allow",
    sandboxId: server.brokerSandboxId,
  }))!
  expect(created.helper).toEqual({
    kind: "mcp-server",
    name: server.title,
    mcpServerId: server.id,
  })
  const other = `${slug}-env.example.test`
  await api.json("POST", rules, { host: other, action: "allow" })

  // The rule names its server, and the MCP server filter keeps only such rules.
  await page.goto(`/e/${env}/network?scope=mcp&q=${slug}`)
  const row = page.getByRole("row").filter({ hasText: host })
  await expect(row).toContainText(server.title)
  await expect(page.getByRole("row").filter({ hasText: other })).toHaveCount(0)

  // Editing it keeps its scope; the browser-only switch isn't offered for a VM with no browser.
  await row.getByTitle("Edit rule").click()
  const dialog = page.getByRole("dialog", { name: "Edit rule" })
  await expect(dialog.getByLabel("Scope")).toContainText(
    `MCP server ${server.title}`
  )
  await expect(dialog.getByText("Only in the browser")).toHaveCount(0)
  await dialog.getByLabel("Note").fill("login page")
  await dialog.getByRole("button", { name: "Save" }).click()
  await expect(dialog).toBeHidden()
  await expect
    .poll(async () => {
      const list = (await api.json<Rule[]>("GET", rules))!
      const r = list.find((r) => r.id === created.id)
      return [r?.note, r?.sandboxId]
    })
    .toEqual(["login page", server.brokerSandboxId])

  // A new rule can be scoped to the server from the dialog.
  await page.goto(`/e/${env}/network`)
  await page.getByRole("button", { name: "Add rule" }).click()
  const add = page.getByRole("dialog", { name: "Add rule" })
  const added = `${slug}-new.example.test`
  await add.getByLabel("Host").fill(added)
  await add.getByLabel("Scope").click()
  await page
    .getByRole("option", { name: `MCP server ${server.title}`, exact: true })
    .click()
  await add.getByRole("button", { name: "Add rule" }).click()
  await expect(add).toBeHidden()
  await expect
    .poll(async () => {
      const list = (await api.json<Rule[]>("GET", rules))!
      return list.find((r) => r.host === added)?.sandboxId
    })
    .toBe(server.brokerSandboxId)

  await api.json("DELETE", `/api/environments/${env}/mcp/${server.id}`)
})
