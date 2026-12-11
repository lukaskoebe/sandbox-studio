import {
  approvals,
  expect,
  openRow,
  sandboxName,
  test,
  type Api,
} from "./fixtures"

// An agent asks for an MCP server it doesn't have (request_mcp, docs/mcp.md), and the user
// answers on Home: Give access assigns a server Studio has, Set up adds one from a template
// first. The key never passes through the agent. Servers also come from Studio's templates
// and the MCP Registry in Settings. The e2e Studio has a template e2e-tracker and a fake
// registry (internal/e2e/registry.go), both at the fake upstream's MCP server, and holds a
// request 30 s.

type Call = {
  id: number
  done: boolean
  result?: {
    status: string
    approval?: string
    mcp?: string
    message: string
  }
  error?: string
}

type Server = { id: string; title: string; slug: string; sandboxIds: string[] }

/** Asks for a server from the computer, as `studio mcp request` does, without waiting. */
async function request(api: Api, id: string, name: string, reason: string) {
  return (await api.json<Call>("POST", `/api/e2e/sandboxes/${id}/calls`, {
    method: "request_mcp",
    params: { name, reason },
    wait: false,
  }))!
}

/** The answer of a request once the call ends. */
async function answer(api: Api, id: string, n: number) {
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
  return c!.result!
}

/** Deletes the servers whose slug starts with prefix, or that came from a template. */
async function cleanUp(api: Api, env: string, match: (s: Server) => boolean) {
  const list =
    (await api.json<Server[]>("GET", `/api/environments/${env}/mcp`)) ?? []
  for (const s of list.filter(match))
    await api.json("DELETE", `/api/environments/${env}/mcp/${s.id}`)
}

test("an agent asks for an MCP server, and Give access gives it the one Studio has", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const slug = sandboxName("bugbase")
  const server = (await api.json<Server>(
    "POST",
    `/api/environments/${env}/mcp`,
    {
      json: JSON.stringify({
        mcpServers: {
          bugbase: {
            type: "http",
            url: "https://mcp.example.test/mcp",
            headers: { "X-Api-Key": "e2e-mcp-key" },
          },
        },
      }),
      slug,
      title: "Bugbase",
      assignAll: false,
    }
  ))!
  const name = sandboxName("asker")
  const id = await api.createSandbox(name)
  await api.guestReady(id)
  expect((await api.guest(id)).systemFiles).not.toContain(
    "/etc/claude-code/managed-settings.json"
  )

  await page.goto(`/e/${env}`)
  const call = await request(api, id, slug, "To read the bug I'm fixing.")
  const card = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: `${name} asks for ${slug}` })
  await openRow(card)
  await expect(card).toContainText("To read the bug I'm fixing.")
  await expect(card).toContainText("The agent never sees the key")
  // The proposals' frame: the computer added to the server's computers in the environment file.
  await expect(card.locator("[data-slot=proposed-chip]")).toBeVisible()
  await expect(card.getByTestId("proposal-path")).toContainText(
    `mcp.servers.${slug}.computers`
  )
  await card
    .getByRole("button", { name: "As a change to the environment file" })
    .click()
  await expect(
    card.getByTestId("proposal-patch").locator("[data-op=add]")
  ).toHaveText(`+ - ${name}`)
  const match = card.getByRole("listitem", { name: "Bugbase" })
  await expect(match).toContainText("Your server")
  await match.getByRole("button", { name: "Give access" }).click()
  await expect(card).toHaveCount(0)
  await expect(
    page.getByRole("listitem").filter({ hasText: `${name} has Bugbase` })
  ).toContainText("Restart to apply")

  // The held call answers connected, and says the agent needs a restart.
  const got = await answer(api, id, call.id)
  expect(got).toMatchObject({ status: "connected", mcp: slug })
  expect(got.message).toContain("Restart to apply")
  // The computer has it: assigned, and in its config.
  const after = (await api.json<Server>(
    "GET",
    `/api/environments/${env}/mcp/${server.id}`
  ))!
  expect(after.sandboxIds).toEqual([id])
  await expect
    .poll(async () => (await api.guest(id)).systemFiles)
    .toContain("/etc/claude-code/managed-settings.json")

  // Declined, the agent hears the note.
  const again = await request(api, id, "zzz-nothing", "Just in case.")
  const second = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: `${name} asks for zzz-nothing` })
  await openRow(second)
  await expect(second).toContainText("Studio has no server")
  await second.getByRole("button", { name: "Decline…" }).click()
  await page
    .getByRole("textbox", { name: "Note for the agent" })
    .fill("Not for this task.")
  await page.getByRole("button", { name: "Decline the request" }).click()
  await expect(second).toHaveCount(0)
  const declined = await answer(api, id, again.id)
  expect(declined.status).toBe("declined")
  expect(declined.message).toContain("Not for this task.")

  await cleanUp(api, env, (s) => s.id === server.id)
})

test("Set up on an agent's request adds a server from a template, and the computer gets it", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  await cleanUp(api, env, (s) => s.slug.startsWith("e2e-tracker"))
  const name = sandboxName("asker")
  const id = await api.createSandbox(name)
  await api.guestReady(id)
  await page.goto(`/e/${env}`)
  // "bugs" is one of the template's other names.
  const call = await request(api, id, "bugs", "To file the bug I found.")
  const card = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: `${name} asks for bugs` })
  await openRow(card)
  const match = card.getByRole("listitem", { name: "E2E Tracker" })
  await expect(match).toContainText("Template")
  await match.getByRole("button", { name: "Set up…" }).click()

  // The form opens at the template, with what key it takes, for the computer that asked.
  const dialog = page.getByRole("dialog")
  await expect(dialog).toContainText(
    `asks for “bugs”: To file the bug I found.`
  )
  await expect(dialog).toContainText("The fake upstream's key is e2e-mcp-key.")
  // Back goes to the sources, not to a spinner, and the template opens again from there.
  await dialog.getByRole("button", { name: "Back" }).click()
  await expect(dialog.getByRole("tab", { name: "Templates" })).toBeVisible()
  await dialog.getByRole("button", { name: "E2E Tracker", exact: true }).click()
  await expect(dialog).toContainText("The fake upstream's key is e2e-mcp-key.")
  await expect(
    dialog.getByRole("checkbox", { name: new RegExp(name) })
  ).toBeChecked()
  const slug = sandboxName("e2e-tracker")
  await dialog.getByLabel("Name", { exact: true }).fill(slug)
  await dialog.getByLabel("API_KEY", { exact: true }).fill("e2e-mcp-key")
  await dialog.getByRole("button", { name: "Add server" }).click()
  await expect(dialog).toHaveCount(0)
  await expect(card).toHaveCount(0)

  const got = await answer(api, id, call.id)
  if (got.status === "awaiting approval") {
    // The setup took longer than the hold: studio wait has the answer.
    await expect
      .poll(async () => {
        const c = await api.json<{ result: unknown }>(
          "POST",
          `/api/e2e/sandboxes/${id}/calls`,
          {
            method: "approval_status",
            params: { approval: got.approval },
            wait: true,
          }
        )
        return c!.result
      })
      .toMatchObject({ settled: true, result: { status: "connected" } })
  } else expect(got).toMatchObject({ status: "connected", mcp: slug })
  await expect
    .poll(async () => (await api.guest(id)).systemFiles)
    .toContain("/etc/claude-code/managed-settings.json")
  await cleanUp(api, env, (s) => s.slug === slug)
})

test("Add server sets servers up from a template and from the MCP Registry", async ({
  page,
  api,
  env,
}) => {
  await page.goto(`/e/${env}/settings/mcp`)
  await page.getByRole("button", { name: "Add server" }).first().click()
  const dialog = page.getByRole("dialog")

  // Templates: each says what key it takes; the form says where to make it.
  await expect(dialog.getByRole("tab", { name: "Templates" })).toHaveAttribute(
    "aria-selected",
    "true"
  )
  await expect(dialog.getByRole("button", { name: "GitHub" })).toContainText(
    "Personal access token"
  )
  await dialog.getByLabel("Filter templates").fill("e2e")
  await expect(dialog.getByRole("button", { name: "GitHub" })).toHaveCount(0)
  await dialog.getByRole("button", { name: "E2E Tracker" }).click()
  await expect(dialog).toContainText("The fake upstream's key is e2e-mcp-key.")
  const slug = sandboxName("e2e-tracker")
  await dialog.getByLabel("Title", { exact: true }).fill("Template tracker")
  await dialog.getByLabel("Name", { exact: true }).fill(slug)
  await dialog.getByRole("checkbox", { name: /All my computers/ }).click()
  await dialog.getByLabel("API_KEY", { exact: true }).fill("e2e-mcp-key")
  await dialog.getByRole("button", { name: "Add server" }).click()
  await expect(page).toHaveURL(new RegExp(`/e/${env}/settings/mcp/[0-9a-z]+$`))
  await expect(
    page.getByRole("heading", { name: "Template tracker" })
  ).toBeVisible()
  await expect(
    page.getByRole("region", { name: "Tools" }).getByRole("listitem", {
      name: "search",
    })
  ).toBeVisible()

  // The registry: an npm package runs in a VM of its own, an OCI image not at all; a remote
  // server is set up here.
  await page.getByRole("link", { name: "MCP servers" }).first().click()
  await page.getByRole("button", { name: "Add server" }).first().click()
  await dialog.getByRole("tab", { name: "Registry" }).click()
  // A link to a publisher's site finds what it published, named after its domain reversed.
  await dialog
    .getByLabel("Search the MCP Registry")
    .fill("https://docs.example.test/mcp")
  await expect(dialog).toContainText("Published by example.test")
  await expect(
    dialog.getByRole("button", { name: /Open Tracker/ })
  ).toBeVisible()
  await expect(
    dialog.getByRole("button", { name: "Not listed? Search npm" })
  ).toHaveCount(0)
  await dialog.getByLabel("Search the MCP Registry").fill("acme")
  await dialog.getByRole("button", { name: /Acme Local/ }).click()
  await expect(dialog).toContainText("npm @acme/local-mcp 0.3.1")
  await expect(dialog).toContainText(
    "Studio installs it and runs it in a VM of its own"
  )
  await dialog.getByRole("button", { name: /Acme Image/ }).click()
  await expect(dialog).toContainText(
    "Studio can't run it: Studio doesn't run OCI images yet"
  )
  await expect(dialog).toContainText("Studio can't set this server up")
  await dialog.getByRole("button", { name: /Acme Tracker/ }).click()
  await expect(dialog).toContainText("takes X-Api-Key")
  await dialog.getByRole("button", { name: "Set up", exact: true }).click()
  await expect(dialog).toContainText(
    "From the MCP Registry: test.example/acme-tracker 1.2.0"
  )
  const fromRegistry = sandboxName("acme")
  await dialog.getByLabel("Name", { exact: true }).fill(fromRegistry)
  await dialog.getByRole("checkbox", { name: /All my computers/ }).click()
  await dialog.getByLabel("X-Api-Key", { exact: true }).fill("e2e-mcp-key")
  await dialog.getByRole("button", { name: "Add server" }).click()
  await expect(
    page.getByRole("heading", { name: "Acme Tracker" })
  ).toBeVisible()

  const list =
    (await api.json<(Server & { source: string })[]>(
      "GET",
      `/api/environments/${env}/mcp`
    )) ?? []
  expect(list.find((s) => s.slug === slug)?.source).toBe("template")
  expect(list.find((s) => s.slug === fromRegistry)?.source).toBe("registry")
  await cleanUp(api, env, (s) => s.slug === slug || s.slug === fromRegistry)
})
