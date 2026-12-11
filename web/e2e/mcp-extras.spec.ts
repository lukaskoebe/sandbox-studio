import type { Page } from "@playwright/test"
import { expect, sandboxName, test, type Api } from "./fixtures"

// Extra settings (docs/mcp.md#extra-settings): environment variables of a package server's
// processes, or headers Studio sends a remote server, that its registry entry doesn't declare.
// The fake registry's test.example/home-hub is an npm package and test.example/open-tracker a
// remote at the fake MCP server, which wants X-Api-Key; neither entry declares anything
// (internal/e2e/registry.go).

type Field = {
  name: string
  secret: boolean
  value?: string
  secretId?: string
}

type Server = {
  id: string
  slug: string
  status: string
  auth: string
  installing: boolean
  brokerSandboxId?: string
  extras: { kind: string; name: string; secret: boolean }[]
  fields: Field[]
  command?: { env?: Record<string, string> }
  tools: { allow: number; review: number }
}

type BrokerState = {
  mcpProcesses: { server: string; env: Record<string, string> }[]
}

const token = "hub-token-e2e-4821"

/** Waits for a server's install to end, and returns the server. */
async function installed(api: Api, env: string, id: string) {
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
  return server!
}

/** The environment of the latest process the server's broker VM started. */
async function lastProcessEnv(api: Api, server: Server) {
  const broker = (await api.json<BrokerState>(
    "GET",
    `/api/e2e/sandboxes/${server.brokerSandboxId}`
  ))!
  const procs = broker.mcpProcesses.filter((p) => p.server === server.slug)
  return procs[procs.length - 1]?.env ?? {}
}

/** Opens the registry entry's setup form in Add server. */
async function setUpFromRegistry(
  page: Page,
  env: string,
  search: string,
  title: RegExp
) {
  await page.goto(`/e/${env}/settings/mcp`)
  await page.getByRole("button", { name: "Add server" }).first().click()
  const dialog = page.getByRole("dialog")
  await dialog.getByRole("tab", { name: "Registry" }).click()
  await dialog.getByLabel("Search the MCP Registry").fill(search)
  await dialog.getByRole("button", { name: title }).click()
  await dialog.getByRole("button", { name: "Set up", exact: true }).click()
  return dialog
}

test("a registry package that declares nothing gets extra variables, a value and a secret", async ({
  page,
  api,
  env,
}) => {
  const dialog = await setUpFromRegistry(page, env, "home-hub", /Home Hub/)
  await expect(dialog).toContainText(
    "This server's registry entry declares no settings. If its docs name environment variables (such as an URL or token), add them below."
  )
  const slug = sandboxName("hub")
  await dialog.getByLabel("Name", { exact: true }).fill(slug)
  const vars = dialog.getByRole("group", { name: "Environment variables" })

  // A name Studio sets itself is refused, and says why.
  await vars.getByRole("button", { name: "Add variable" }).click()
  await vars.getByLabel("Variable name").fill("PATH")
  await vars.getByLabel("The value of PATH").fill("/tmp")
  await dialog.getByRole("button", { name: "Add server" }).click()
  await expect(dialog).toContainText("Studio sets PATH itself")

  // A value and a secret.
  await vars.getByLabel("Variable name").fill("HUB_URL")
  await vars
    .getByLabel("The value of HUB_URL")
    .fill("https://homeassistant.example:8123")
  await vars.getByRole("button", { name: "Add variable" }).click()
  const second = vars.getByRole("group", { name: "New variable" })
  await second.getByLabel("Variable name").fill("HUB_TOKEN")
  await vars.getByRole("combobox", { name: "What HUB_TOKEN holds" }).click()
  await page.getByRole("option", { name: "Secret" }).click()
  await vars.getByLabel("The value of HUB_TOKEN").fill(token)
  await dialog.getByRole("button", { name: "Add server" }).click()
  await expect(page.getByRole("heading", { name: "Home Hub" })).toBeVisible()

  const list = (await api.json<Server[]>(
    "GET",
    `/api/environments/${env}/mcp`
  ))!
  const id = list.find((s) => s.slug === slug)!.id
  let server = await installed(api, env, id)
  const raw = await (
    await api.request.get(`/api/environments/${env}/mcp/${id}`)
  ).text()
  expect(raw).not.toContain(token)
  expect(server.extras).toEqual([
    { kind: "env", name: "HUB_URL", secret: false },
    { kind: "env", name: "HUB_TOKEN", secret: true },
  ])
  expect(server.fields).toEqual([
    expect.objectContaining({
      name: "env:HUB_URL",
      value: "https://homeassistant.example:8123",
    }),
    expect.objectContaining({
      name: "env:HUB_TOKEN",
      secret: true,
      secretId: expect.any(String),
    }),
  ])
  expect(server.command?.env).toMatchObject({
    HUB_URL: "https://homeassistant.example:8123",
    HUB_TOKEN: "****",
  })
  // The process that listed the tools got both.
  expect(await lastProcessEnv(api, server)).toMatchObject({
    HUB_URL: "https://homeassistant.example:8123",
    HUB_TOKEN: token,
  })

  // The page shows the value, and the secret Studio keeps by name only, as a declared one's.
  await page.getByRole("tab", { name: "Runtime" }).click()
  const setup = page.getByRole("region", { name: "Setup" })
  const group = setup.getByRole("group", { name: "Environment variables" })
  await expect(group.getByLabel("The value of HUB_URL")).toHaveValue(
    "https://homeassistant.example:8123"
  )
  await expect(
    group.getByRole("combobox", { name: "Where HUB_TOKEN comes from" })
  ).toContainText(/MCP_HUB_[A-Z0-9_]+_ENV_HUB_TOKEN/)
  await expect(group.getByLabel("The value of HUB_TOKEN")).toHaveCount(0)
  await group
    .getByRole("combobox", { name: "Where HUB_TOKEN comes from" })
    .click()
  await page.getByRole("option", { name: "A new value" }).click()
  await expect(group.getByLabel("The value of HUB_TOKEN")).toHaveValue("")
  expect(await page.content()).not.toContain(token)
  await page.reload()

  // A change saves, and a reinstall keeps the extras.
  await group
    .getByLabel("The value of HUB_URL")
    .fill("https://hub.example.com:8123")
  await setup.getByRole("button", { name: "Save" }).click()
  await expect
    .poll(async () => {
      const s = (await api.json<Server>(
        "GET",
        `/api/environments/${env}/mcp/${id}`
      ))!
      return s.fields.find((f) => f.name === "env:HUB_URL")?.value
    })
    .toBe("https://hub.example.com:8123")
  const again = await api.request.post(
    `/api/environments/${env}/mcp/${id}/install`
  )
  expect(again.status(), await again.text()).toBe(202)
  server = await installed(api, env, id)
  expect(server.extras.map((e) => e.name)).toEqual(["HUB_URL", "HUB_TOKEN"])
  await expect
    .poll(() => lastProcessEnv(api, server))
    .toMatchObject({
      HUB_URL: "https://hub.example.com:8123",
      HUB_TOKEN: token,
    })

  // Remove drops a variable and its value.
  await page.reload()
  await group.getByRole("button", { name: "Remove HUB_URL" }).click()
  await setup.getByRole("button", { name: "Save" }).click()
  await expect
    .poll(
      async () =>
        (await api.json<Server>("GET", `/api/environments/${env}/mcp/${id}`))!
          .extras
    )
    .toEqual([{ kind: "env", name: "HUB_TOKEN", secret: true }])
  await api.json("DELETE", `/api/environments/${env}/mcp/${id}`)
})

test("a registry remote that declares nothing gets its key as an extra header", async ({
  page,
  api,
  env,
}) => {
  const dialog = await setUpFromRegistry(
    page,
    env,
    "open-tracker",
    /Open Tracker/
  )
  await expect(dialog).toContainText(
    "This server's registry entry declares no settings."
  )
  const slug = sandboxName("open")
  await dialog.getByLabel("Name", { exact: true }).fill(slug)
  const headers = dialog.getByRole("group", { name: "Headers" })
  await headers.getByRole("button", { name: "Add header" }).click()
  await headers.getByLabel("Header name").fill("X-Api-Key")
  await headers.getByRole("combobox", { name: "What X-Api-Key holds" }).click()
  await page.getByRole("option", { name: "Secret" }).click()
  await headers.getByLabel("The value of X-Api-Key").fill("e2e-mcp-key")
  // The fake server answers only with its key: the server is set up once the header reached it.
  await dialog.getByRole("button", { name: "Add server" }).click()
  await expect(
    page.getByRole("heading", { name: "Open Tracker" })
  ).toBeVisible()

  const list = (await api.json<Server[]>(
    "GET",
    `/api/environments/${env}/mcp`
  ))!
  const server = list.find((s) => s.slug === slug)!
  // A secret header other than Authorization leaves the sign-in to OAuth.
  expect(server).toMatchObject({
    auth: "none",
    status: "ready",
    extras: [{ kind: "header", name: "X-Api-Key", secret: true }],
  })
  expect(server.tools.allow + server.tools.review).toBeGreaterThan(0)
  const raw = await (
    await api.request.get(`/api/environments/${env}/mcp/${server.id}`)
  ).text()
  expect(raw).not.toContain("e2e-mcp-key")

  // Studio manages Host itself: the API refuses it.
  const refused = await api.request.patch(
    `/api/environments/${env}/mcp/${server.id}`,
    {
      data: {
        extras: [
          { kind: "header", name: "X-Api-Key", secret: true },
          { kind: "header", name: "Host", secret: false },
        ],
        values: { "header:Host": "example.com" },
      },
    }
  )
  expect(refused.status()).toBe(422)
  expect(await refused.text()).toContain("Studio sets Host itself")
  await api.json("DELETE", `/api/environments/${env}/mcp/${server.id}`)
})
