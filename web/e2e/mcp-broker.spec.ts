import { expect, sandboxName, shoot, test } from "./fixtures"

// A local MCP server Studio owns, through the API and the fake guests (docs/mcp.md#local-servers).
// Studio installs its package in a broker VM of its own, then runs a process of it for each
// computer that calls it. The broker's fake guest (internal/e2e/broker.go) reaches the registry
// during the install without a card, and its server is a scripted stdio one: search names the
// computer it serves, and lookup asks mcp.example.test with the process's TRACKER_KEY, which
// only the right key gets a 200 from.

type Command = {
  install: string[]
  hosts: string[]
  run: string
  env?: Record<string, string>
}

type Server = {
  id: string
  status: string
  statusNote?: string
  transport: string
  installing: boolean
  command?: Command
  install?: {
    registry: string
    package: string
    version: string
    integrity?: string
  }
  tools: { allow: number; review: number }
}

type ToolResult = {
  content: { type: string; text: string }[]
  isError?: boolean
}

type MCPCall = {
  id: number
  done: boolean
  tools?: string[]
  result?: ToolResult
  error?: string
}

type Approval = {
  id: string
  kind: string
  sandboxId: string
  network?: { host: string; port: number; sandboxName: string }
}

type BrokerState = {
  mcpInstalls: {
    package: string
    version: string
    program: string
    integrity: string
  }[]
  mcpProcesses: {
    server: string
    computer: string
    command: string[]
    env: Record<string, string>
    running: boolean
  }[]
}

const entry = (pkg: string) =>
  JSON.stringify({
    mcpServers: {
      tracker: {
        command: "npx",
        args: ["-y", pkg, "--project", "${PROJECT}"],
        env: { TRACKER_KEY: "${TRACKER_KEY}" },
      },
    },
  })

test("a computer calls a local MCP server, which runs in a broker VM with the key as a placeholder", async ({
  api,
  env,
}) => {
  await api.dismissApprovals()
  const base = `/api/environments/${env}/mcp`

  // Before anything is installed, the parse shows the commands Studio will run.
  const parsed = (await api.json<{
    packages: {
      command?: Command
      fields: { name: string; secret: boolean }[]
    }[]
  }>("POST", `${base}/parse`, { json: entry("@e2e/tracker@1.4.2") }))!
  expect(parsed.packages[0].command).toMatchObject({
    install: [
      expect.stringContaining("npm install --prefix /opt/mcp/tracker "),
    ],
    hosts: ["registry.npmjs.org"],
    run: "/opt/mcp/tracker/node_modules/.bin/tracker --project '{PROJECT}'",
  })
  expect(parsed.packages[0].fields).toEqual([
    expect.objectContaining({ name: "PROJECT", secret: false }),
    expect.objectContaining({ name: "TRACKER_KEY", secret: true }),
  ])

  const slug = sandboxName("local")
  const res = await api.request.post(base, {
    data: {
      json: entry("@e2e/tracker@1.4.2"),
      slug,
      values: { PROJECT: "core", TRACKER_KEY: "e2e-mcp-key" },
      placeholders: { TRACKER_KEY: ["mcp.example.test"] },
    },
  })
  expect(res.status(), await res.text()).toBe(201)
  expect(await res.text()).not.toContain("e2e-mcp-key")
  const created = (await res.json()) as Server
  expect(created).toMatchObject({ status: "installing", transport: "stdio" })
  expect(created.command!.run).toBe(
    `/opt/mcp/${slug}/node_modules/.bin/tracker --project core`
  )
  // The page shows the placeholder the broker gets, never the key.
  expect(created.command!.env!.TRACKER_KEY).toMatch(/^studio-/)

  // The install reached the registry without a card, and pinned what it found.
  const server = await api.mcpInstalled<Server>(created.id)
  expect(server).toMatchObject({
    status: "ready",
    tools: { allow: 2, review: 0 },
  })
  expect(server.install).toMatchObject({
    package: "@e2e/tracker",
    version: "1.4.2",
    integrity: "sha512-e2e-@e2e/tracker@1.4.2",
  })
  const log = (await api.json<{ install: string }>(
    "GET",
    `${base}/${created.id}/log`
  ))!
  expect(log.install).toContain(`npm install --prefix /opt/mcp/${slug} `)
  expect(log.install).toContain("added 1 package")
  const pending = async () =>
    (await api.json<Approval[]>(
      "GET",
      `/api/environments/${env}/approvals?status=pending`
    )) ?? []
  expect(
    (await pending()).filter((a) => a.network?.host === "registry.npmjs.org")
  ).toEqual([])

  const id = await api.createSandbox(sandboxName("mcp"))
  await api.guestReady(id)
  await expect
    .poll(async () => (await api.guest(id)).systemFiles)
    .toContain("/etc/claude-code/managed-settings.json")
  const call = async (tool: string, args?: object, wait = true) =>
    (await api.json<MCPCall>("POST", `/api/e2e/sandboxes/${id}/mcp`, {
      slug,
      tool,
      arguments: args,
      wait,
    }))!

  expect((await call("")).tools?.sort()).toEqual(["lookup", "search"])
  const found = await call("search", { query: "login" })
  expect(found.error).toBeUndefined()
  expect(found.result?.content[1].text).toBe(
    `found 1 issue for login, in the process of ${id}`
  )

  // The broker's first request to the server's host asks, on a card that names the server.
  const lookup = await call("lookup", {}, false)
  let card: Approval | undefined
  await expect
    .poll(async () => {
      card = (await pending()).find(
        (a) => a.kind === "network" && a.network?.host === "mcp.example.test"
      )
      return card?.network?.sandboxName
    })
    .toBe("tracker MCP server")
  await api.json(
    "POST",
    `/api/environments/${env}/approvals/${card!.id}/decide`,
    { action: "allow" }
  )
  // The broker sent the placeholder; the gateway swapped in the key.
  await expect
    .poll(async () => {
      const c = (await api.json<MCPCall>(
        "GET",
        `/api/e2e/sandboxes/${id}/mcp/${lookup.id}`
      ))!
      return c.done ? (c.error ?? c.result?.content[1].text) : undefined
    })
    .toBe("200 hello from mcp.example.test")

  // The rule is the broker's alone, and the broker is no computer.
  const rules = (await api.json<{ host: string; sandboxId?: string }[]>(
    "GET",
    `/api/environments/${env}/rules`
  ))!
  expect(rules.find((r) => r.host === "mcp.example.test")?.sandboxId).toBe(
    card!.sandboxId
  )
  const computers = (await api.json<{ id: string }[]>(
    "GET",
    `/api/environments/${env}/sandboxes`
  ))!
  expect(computers.map((c) => c.id)).not.toContain(card!.sandboxId)

  // The broker runs the installed program for the computer, with the placeholder.
  const broker = (await api.json<BrokerState>(
    "GET",
    `/api/e2e/sandboxes/${card!.sandboxId}`
  ))!
  const program = `/opt/mcp/${slug}/node_modules/.bin/tracker`
  expect(broker.mcpInstalls.map((i) => i.program)).toContain(program)
  const proc = broker.mcpProcesses.find((p) => p.computer === id && p.running)
  expect(proc?.command).toEqual([program, "--project", "core"])
  expect(proc?.env.TRACKER_KEY).toBe(created.command!.env!.TRACKER_KEY)

  // A reinstall finds the same files and keeps the server ready.
  const again = await api.request.post(`${base}/${created.id}/install`)
  expect(again.status(), await again.text()).toBe(202)
  expect(await api.mcpInstalled<Server>(created.id)).toMatchObject({
    status: "ready",
  })

  await api.json("DELETE", `${base}/${created.id}`)
  await expect
    .poll(async () => (await api.guest(id)).systemFiles)
    .not.toContain("/etc/claude-code/managed-settings.json")
  await api.dismissApprovals()
})

test("a local MCP server is set up from Custom JSON in Settings, and its page shows the install", async ({
  page,
  api,
  env,
}) => {
  const slug = sandboxName("local")
  await page.goto(`/e/${env}/settings/mcp`)
  await page.getByRole("button", { name: "Add server" }).first().click()
  const dialog = page.getByRole("dialog")
  await dialog.getByRole("tab", { name: "Custom JSON" }).click()
  await dialog
    .getByRole("textbox", { name: "Custom JSON" })
    .fill(entry("@e2e/tracker-slow@1.4.2"))
  await dialog.getByRole("button", { name: "Next" }).click()

  // Before anything runs, the form shows the exact commands.
  await expect(dialog).toContainText("Studio runs this in a VM of its own")
  await expect(dialog).toContainText(
    "/opt/mcp/tracker/node_modules/.bin/tracker-slow --project '{PROJECT}'"
  )
  await expect(dialog).toContainText("npm install --prefix /opt/mcp/tracker ")
  await dialog.getByLabel("Name", { exact: true }).fill(slug)
  await dialog.getByLabel("PROJECT", { exact: true }).fill("core")
  await dialog.getByLabel("TRACKER_KEY", { exact: true }).fill("e2e-mcp-key")
  // The key as a placeholder, which needs the hosts it goes to.
  await dialog
    .getByRole("combobox", { name: "Where the server's VM gets TRACKER_KEY" })
    .click()
  await page
    .getByRole("listbox")
    .getByRole("option", { name: "Give it a placeholder" })
    .click()
  const add = dialog.getByRole("button", { name: "Add server" })
  await expect(add).toBeDisabled()
  await dialog
    .getByLabel("Studio swaps in the real value only on requests to:")
    .fill("mcp.example.test")
  await add.click()

  // The page shows the install as it goes, then the server ready, with its command.
  await expect(page).toHaveURL(new RegExp(`/e/${env}/settings/mcp/[0-9a-z]+$`))
  await page.getByRole("tab", { name: "Runtime" }).click()
  const install = page.getByRole("region", { name: "Install" })
  // Any of its steps: under load the page can refresh around the 3-second one.
  await expect(install).toContainText(
    /Starting the broker VM|Installing|Listing the tools/
  )
  await expect(page.getByTestId("server-status")).toContainText("Ready", {
    timeout: 30_000,
  })
  await expect(install).toContainText("Installed")
  await expect(install).toContainText("npm @e2e/tracker-slow 1.4.2")
  await expect(install).toContainText(
    `/opt/mcp/${slug}/node_modules/.bin/tracker-slow --project core`
  )
  await expect(install).toContainText("TRACKER_KEY=studio-")
  await expect(page.locator("body")).not.toContainText("e2e-mcp-key")
  await install.getByRole("button", { name: "Log" }).click()
  await expect(install).toContainText("added 1 package")

  // Its key back in the VM, as the setup saves it.
  const setup = page.getByRole("region", { name: "Setup" })
  await setup
    .getByRole("combobox", { name: "Where the server's VM gets TRACKER_KEY" })
    .click()
  await page
    .getByRole("listbox")
    .getByRole("option", { name: "Keep the real value in the server's VM" })
    .click()
  await setup.getByRole("button", { name: "Save" }).click()
  await expect(install).toContainText("TRACKER_KEY=****")

  const list =
    (await api.json<(Server & { slug: string })[]>(
      "GET",
      `/api/environments/${env}/mcp`
    )) ?? []
  const made = list.find((s) => s.slug === slug)!
  await api.json("DELETE", `/api/environments/${env}/mcp/${made.id}`)
})

test("a Claude-style entry's written-out values stay values, and Setup switches a field between a value and a secret", async ({
  page,
  api,
  env,
}) => {
  const slug = sandboxName("mail")
  await page.goto(`/e/${env}/settings/mcp`)
  await page.getByRole("button", { name: "Add server" }).first().click()
  const dialog = page.getByRole("dialog")
  await dialog.getByRole("tab", { name: "Custom JSON" }).click()
  await dialog.getByRole("textbox", { name: "Custom JSON" }).fill(
    JSON.stringify({
      mcpServers: {
        mail: {
          command: "npx",
          args: ["-y", "@e2e/tracker@1.4.2", "--project", "${PROJECT}"],
          env: {
            MAIL_ACCOUNT_NAME: "work",
            MAIL_PASSWORD: "${MAIL_PASSWORD}",
            MAIL_IMAP_HOST: "${MAIL_IMAP_HOST}",
            MAIL_IMAP_PORT: "993",
            MAIL_IMAP_SSL: "true",
          },
        },
      },
    })
  )
  await dialog.getByRole("button", { name: "Next" }).click()

  // What is written out is the variable's own; each ${VAR} is a field, a secret by its name.
  await expect(dialog).toContainText("MAIL_IMAP_PORT=993")
  await expect(dialog).toContainText("MAIL_IMAP_SSL=true")
  await expect(dialog).toContainText("MAIL_ACCOUNT_NAME=work")
  await expect(dialog).not.toContainText("The JSON already holds")
  const host = dialog.getByRole("combobox", {
    name: "What MAIL_IMAP_HOST holds",
  })
  await expect(host).toContainText("Value")
  await expect(
    dialog.getByRole("combobox", { name: "What MAIL_PASSWORD holds" })
  ).toContainText("Secret")
  await expect(
    dialog.getByRole("combobox", { name: "What PROJECT holds" })
  ).toHaveCount(0)
  await dialog.getByLabel("Name", { exact: true }).fill(slug)
  await dialog.getByLabel("PROJECT", { exact: true }).fill("core")
  await dialog.getByLabel("MAIL_PASSWORD", { exact: true }).fill("e2e-mail-pw")
  await dialog
    .getByLabel("MAIL_IMAP_HOST", { exact: true })
    .fill("imap.example.com")
  await shoot(page, "mcp-literal-form", () => host.scrollIntoViewIfNeeded())
  await dialog.getByRole("button", { name: "Add server" }).click()

  await expect(page).toHaveURL(new RegExp(`/e/${env}/settings/mcp/[0-9a-z]+$`))
  await page.getByRole("tab", { name: "Runtime" }).click()
  await expect(page.getByTestId("server-status")).toContainText("Ready", {
    timeout: 30_000,
  })
  const install = page.getByRole("region", { name: "Install" })
  await expect(install).toContainText("MAIL_IMAP_HOST=imap.example.com")
  await expect(install).toContainText("MAIL_IMAP_SSL=true")
  await expect(install).toContainText("MAIL_PASSWORD=****")

  // Setup makes the host a secret: its value moves into the vault.
  const setup = page.getByRole("region", { name: "Setup" })
  const switchHost = setup.getByRole("combobox", {
    name: "What MAIL_IMAP_HOST holds",
  })
  await switchHost.click()
  await page
    .getByRole("listbox")
    .getByRole("option", { name: "Secret" })
    .click()
  await expect(setup).toContainText(
    "Saving moves its value into Studio's vault"
  )
  await setup.getByRole("button", { name: "Save" }).click()
  await expect(install).toContainText("MAIL_IMAP_HOST=****")

  // A secret whose name isn't a secret's, as servers set up before kept a host or a port,
  // says it might rather be a value; back to Value, it takes the value Studio kept.
  await expect(setup).toContainText(
    "MAIL_IMAP_HOST is kept as a secret, though its name isn't a secret's"
  )
  await shoot(page, "mcp-setup-hint", () => switchHost.scrollIntoViewIfNeeded())
  await switchHost.click()
  await page.getByRole("listbox").getByRole("option", { name: "Value" }).click()
  await setup.getByRole("button", { name: "Save" }).click()
  await expect(install).toContainText("MAIL_IMAP_HOST=imap.example.com")
  await expect(setup.getByLabel("MAIL_IMAP_HOST", { exact: true })).toHaveValue(
    "imap.example.com"
  )
  await expect(setup).not.toContainText("is kept as a secret")
  await expect(page.locator("body")).not.toContainText("e2e-mail-pw")

  const list =
    (await api.json<(Server & { slug: string })[]>(
      "GET",
      `/api/environments/${env}/mcp`
    )) ?? []
  const made = list.find((s) => s.slug === slug)!
  const secrets =
    (await api.json<{ name: string }[]>(
      "GET",
      `/api/environments/${env}/secrets`
    )) ?? []
  expect(secrets.map((s) => s.name).filter((n) => n.includes("IMAP"))).toEqual(
    []
  )
  await api.json("DELETE", `/api/environments/${env}/mcp/${made.id}`)
})

test("a PyPI package that needs a newer Python gets one from uv, and one no Python fits says what it needs", async ({
  page,
  env,
}) => {
  const uvx = (pkg: string) =>
    JSON.stringify({ mcpServers: { hub: { command: "uvx", args: [pkg] } } })
  await page.goto(`/e/${env}/settings/mcp`)
  await page.getByRole("button", { name: "Add server" }).first().click()
  const dialog = page.getByRole("dialog")
  await dialog.getByRole("tab", { name: "Custom JSON" }).click()
  const json = dialog.getByRole("textbox", { name: "Custom JSON" })
  await json.fill(uvx("home-hub-mcp==9.4.0"))
  await dialog.getByRole("button", { name: "Next" }).click()
  // The fake PyPI's release needs Python >=3.14,<3.15 (internal/e2e/index.go).
  await expect(dialog).toContainText("uv python install --no-bin 3.14.10")
  await expect(dialog).toContainText(
    "uv venv --python 3.14.10 /opt/mcp/hub/venv"
  )

  await dialog.getByRole("button", { name: "Back" }).click()
  await dialog.getByRole("tab", { name: "Custom JSON" }).click()
  await json.fill(uvx("future-mcp==1.0.0"))
  await dialog.getByRole("button", { name: "Next" }).click()
  await expect(dialog).toContainText(
    "future-mcp 1.0.0 needs Python >=3.99, which neither the image's Python 3.13.5"
  )
  await expect(
    dialog.getByRole("button", { name: "Add server" })
  ).toBeDisabled()
})

test("a server no registry lists is found on npm or by its link, and drafted from what its repository says", async ({
  page,
  env,
}) => {
  await page.goto(`/e/${env}/settings/mcp`)
  await page.getByRole("button", { name: "Add server" }).first().click()
  const dialog = page.getByRole("dialog")
  await dialog.getByRole("tab", { name: "Registry" }).click()
  const search = dialog.getByLabel("Search the MCP Registry")
  await search.fill("chat")
  // The fake registry has no chat server; npm's search finds one (internal/e2e/index.go).
  await expect(dialog).toContainText(
    "The registry has no server whose name holds “chat”."
  )
  await dialog.getByRole("button", { name: "Look up chat-mcp-server" }).click()
  // Its README links to a document whose mcpServers entry runs it @latest: pinned, and the
  // example's token a field to fill in, not a value.
  const found = dialog.getByRole("region", { name: "Looked up" })
  await expect(found).toContainText("npm chat-mcp-server 1.0.0")
  await expect(found).toContainText("Option 1: a user token")
  await expect(found).toContainText(
    "npx -y chat-mcp-server@1.0.0 --transport stdio"
  )
  await expect(found).toContainText("From docs/usage.md · takes CHAT_TOKEN")
  await expect(found).toContainText(
    "Pinned chat-mcp-server to 1.0.0: the example runs latest."
  )
  await expect(found).not.toContainText("docker")
  await found.getByRole("button", { name: "Set up", exact: true }).click()
  await expect(dialog).toContainText("npm install --prefix /opt/mcp/chat ")
  await expect(dialog.getByLabel("CHAT_TOKEN", { exact: true })).toHaveValue("")

  // A GitHub link: its server.json, opened in Custom JSON to change first.
  await dialog.getByRole("button", { name: "Back" }).click()
  await dialog.getByRole("tab", { name: "Registry" }).click()
  await search.fill("https://github.com/example/weather")
  await expect(found).toContainText("github.com/example/weather")
  await expect(found).toContainText("From server.json · takes WEATHER_KEY")
  await found.getByRole("button", { name: "Edit JSON" }).click()
  await expect(
    dialog.getByRole("textbox", { name: "Custom JSON" })
  ).toHaveValue(/@example\/weather-mcp/)
  await dialog.getByRole("button", { name: "Next" }).click()
  await expect(dialog).toContainText("npm install --prefix /opt/mcp/weather ")

  // A link to another site searches the registry for what the site published, and one that
  // published nothing says which links Studio reads.
  await dialog.getByRole("button", { name: "Back" }).click()
  await dialog.getByRole("tab", { name: "Registry" }).click()
  await search.fill("https://git.forge.invalid/team/tool")
  await expect(dialog).toContainText(
    "The registry has no server published by git.forge.invalid."
  )
  await expect(dialog).toContainText(
    "paste a link to its GitHub repository, npm package or PyPI project"
  )
  await expect(found).toHaveCount(0)

  // A repository whose server runs from its checkout says so, and offers its README's entry in
  // Custom JSON and a search of the registry for the repository's name.
  await search.fill("https://github.com/example/notes-local")
  const fromSource = found.getByTestId("mcp-from-source")
  await expect(fromSource).toContainText(
    "This server runs from its source, which Studio can't install yet."
  )
  await expect(found).toContainText("/path/to/notes-local/build/index.js")
  await expect(found).toContainText("it runs node")
  await fromSource.getByRole("button", { name: "Edit in Custom JSON" }).click()
  const custom = dialog.getByRole("textbox", { name: "Custom JSON" })
  await expect(custom).toHaveValue(/"NOTES_TOKEN": "\$\{NOTES_TOKEN\}"/)
  await expect(custom).not.toHaveValue(/tok-/)
  await dialog.getByRole("tab", { name: "Registry" }).click()
  await search.fill("https://github.com/example/notes-local")
  await fromSource
    .getByRole("button", { name: "Search the registry for “notes-local”" })
    .click()
  await expect(search).toHaveValue("notes-local")
  await expect(dialog).toContainText(
    "The registry has no server whose name holds “notes-local”."
  )
})

test("a local server's page shows its VM, how long it may sit idle, and Stop now", async ({
  page,
  api,
  env,
}) => {
  const base = `/api/environments/${env}/mcp`
  const slug = sandboxName("idle")
  const res = await api.request.post(base, {
    data: {
      json: entry("@e2e/tracker@1.4.2"),
      slug,
      values: { PROJECT: "core", TRACKER_KEY: "e2e-mcp-key" },
    },
  })
  expect(res.status(), await res.text()).toBe(201)
  const created = (await res.json()) as Server
  expect(await api.mcpInstalled<Server>(created.id)).toMatchObject({
    status: "ready",
  })

  await page.goto(`/e/${env}/settings/mcp/${created.id}?tab=runtime`)
  const vm = page.getByRole("region", { name: "VM" })
  await expect(vm).toContainText("Stopped")
  await expect(vm.getByRole("term").nth(1)).toHaveText("Starts")
  await expect(vm.getByRole("definition").nth(1)).toHaveText(
    "At the next call that needs it."
  )
  await expect(vm.getByRole("button", { name: "Stop now" })).toHaveCount(0)

  // A computer's call starts it.
  const id = await api.createSandbox(sandboxName("idle"))
  await api.guestReady(id)
  const found = (await api.json<MCPCall>(
    "POST",
    `/api/e2e/sandboxes/${id}/mcp`,
    { slug, tool: "search", arguments: { query: "login" }, wait: true }
  ))!
  expect(found.error).toBeUndefined()
  await expect(vm).toContainText("Running, with 1 process for computers")
  await expect(vm).toContainText(/At (\w{3} \d{1,2} )?\d?\d:\d\d/)

  // How long it may sit idle: the default, then 2 minutes, then never.
  const idle = vm.getByLabel("Stop when idle for")
  await expect(idle).toContainText("10 minutes")
  await idle.click()
  await page.getByRole("option", { name: "2 minutes" }).click()
  await expect(idle).toContainText("2 minutes")
  await expect
    .poll(
      async () =>
        (await api.json<{ stopIdleMinutes: number }>(
          "GET",
          `${base}/${created.id}`
        ))!.stopIdleMinutes
    )
    .toBe(2)
  await idle.click()
  await page.getByRole("option", { name: "Never" }).click()
  await expect(vm).toContainText("Never: it keeps running until Studio stops.")

  // Stop now stops it with its processes; the next call starts it again.
  await vm.getByRole("button", { name: "Stop now" }).click()
  await expect(vm).toContainText("Stopped")
  const again = (await api.json<MCPCall>(
    "POST",
    `/api/e2e/sandboxes/${id}/mcp`,
    {
      slug,
      tool: "search",
      arguments: { query: "deploy" },
      wait: true,
    }
  ))!
  expect(again.error).toBeUndefined()
  await expect(vm).toContainText("Running")
  await api.json("DELETE", `${base}/${created.id}`)
})
