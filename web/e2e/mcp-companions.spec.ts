import { expect, sandboxName, terminal, test, type Api } from "./fixtures"
import type { Locator } from "@playwright/test"

// Companion programs of a local MCP server (docs/mcp.md#companion-programs), through the API,
// the server's page and the broker's fake guest (internal/e2e/companion.go). The install
// downloads a companion from its host through the gateway and checks it against its checksum
// file; the fake guest runs a scripted program in its place, which waits a second before its
// ready port answers, answers each typed line with "linked: <line>", and exits with code 3 on
// "quit".

type Companion = {
  name: string
  program?: string
  url?: string
  checksumUrl?: string
  args: string[]
  env: Record<string, string>
  secrets: Record<string, string>
  readyPort?: number
  readyTimeout?: number
  mode: "server" | "keep"
}

type CompanionState = {
  name: string
  state: string
  code?: number
  restarts: number
  sha256?: string
  program?: string
}

type Server = {
  id: string
  slug: string
  status: string
  installing: boolean
  companions: Companion[]
  companionStates: CompanionState[]
}

type Broker = {
  sandboxId: string
  connected: boolean
  mcpCompanions: {
    name: string
    command: string[]
    env: Record<string, string>
    state: string
    restarts: number
    lines: string[]
  }[]
}

const entry = JSON.stringify({
  mcpServers: {
    tracker: { command: "npx", args: ["-y", "@e2e/tracker@1.4.2"] },
  },
})

const bridge: Companion = {
  name: "bridge",
  url: "https://releases.example.test/bridge-{os}-{arch}",
  checksumUrl: "https://releases.example.test/bridge-{os}-{arch}.sha256",
  args: ["-port", "8080"],
  env: { BRIDGE_LOG: "info" },
  secrets: {},
  readyPort: 8080,
  readyTimeout: 20,
  mode: "keep",
}

const indexer: Companion = {
  name: "indexer",
  program: "tracker-indexer",
  args: [],
  env: {},
  secrets: {},
  mode: "server",
}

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
    .not.toBe("installing")
  return server!
}

async function broker(api: Api, slug: string) {
  return (await api.json<Broker>("GET", `/api/e2e/mcp/${slug}/broker`))!
}

test("a local MCP server's companion programs install pinned, run, and take keys on their terminal", async ({
  page,
  api,
  env,
}) => {
  const base = `/api/environments/${env}/mcp`
  const slug = sandboxName("companion")
  const res = await api.request.post(base, {
    data: { json: entry, slug, companions: [bridge, indexer] },
  })
  expect(res.status(), await res.text()).toBe(201)
  const created = (await res.json()) as Server
  expect(created.companions.map((c) => c.name)).toEqual(["bridge", "indexer"])

  // The install downloaded the bridge from its host, checked it against its checksum file,
  // and the server's program started once the bridge's port answered.
  const server = await installed(api, env, created.id)
  expect(server.status).toBe("ready")
  const log = (await api.json<{ install: string }>(
    "GET",
    `${base}/${created.id}/log`
  ))!
  expect(log.install).toMatch(
    /Companion bridge: SHA-256 [0-9a-f]{64}, as expected/
  )
  expect(log.install).toContain("Companion indexer: tracker-indexer")
  const states = new Map(server.companionStates.map((s) => [s.name, s]))
  expect(states.get("bridge")?.sha256).toMatch(/^[0-9a-f]{64}$/)
  expect(states.get("bridge")?.program).toMatch(
    new RegExp(
      `^/opt/mcp/${slug}/companions/bridge/bridge-linux-(amd64|arm64)$`
    )
  )

  // A companion that keeps running keeps the broker VM up after the install.
  const vm = await broker(api, slug)
  expect(vm.connected).toBe(true)
  await expect
    .poll(async () =>
      (await broker(api, slug)).mcpCompanions.map((c) => `${c.name}:${c.state}`)
    )
    .toEqual(["bridge:running", "indexer:running"])
  const running = (await broker(api, slug)).mcpCompanions
  expect(running[0].command.slice(1)).toEqual(["-port", "8080"])
  expect(running[0].env.BRIDGE_LOG).toBe("info")
  expect(running[1].command).toEqual([
    `/opt/mcp/${slug}/node_modules/.bin/tracker-indexer`,
  ])

  // The page shows each, and the settings list has nothing to warn of.
  await page.goto(`/e/${env}/settings/mcp/${created.id}?tab=runtime`)
  const section = page.getByRole("region", { name: "Companion programs" })
  const bridgeRow = section.getByRole("listitem", { name: "bridge" })
  const indexerRow = section.getByRole("listitem", { name: "indexer" })
  await expect(bridgeRow).toContainText("Running")
  await expect(bridgeRow).toContainText(
    "Keeps running, ready on 127.0.0.1:8080"
  )
  await expect(bridgeRow).toContainText(
    "https://releases.example.test/bridge-{os}-{arch}"
  )
  await expect(indexerRow).toContainText("tracker-indexer of the package")

  // Its terminal shows the program's screen and passes keys to it.
  await bridgeRow.getByRole("button", { name: "Open terminal" }).click()
  const dialog = page.getByRole("dialog")
  await expect(dialog).toContainText("There is no shell here.")
  const term = terminal(page)
  await expect(term.rows).toContainText("Listening on 127.0.0.1:8080")
  await dialog.locator(".xterm").click()
  await page.keyboard.type("pair-1234")
  await page.keyboard.press("Enter")
  await expect(term.rows).toContainText("linked: pair-1234")
  await expect
    .poll(async () => (await broker(api, slug)).mcpCompanions[0].lines)
    .toEqual(["pair-1234"])

  // When the program exits the terminal says so, and Studio starts it again.
  await page.keyboard.type("quit")
  await page.keyboard.press("Enter")
  await expect(term.rows).toContainText(
    "bridge exited with code 3. Studio starts it again in 1s."
  )
  await expect
    .poll(async () => (await broker(api, slug)).mcpCompanions[0].restarts)
    .toBe(1)
  await dialog.getByRole("button", { name: "Close" }).click()
  await expect(dialog).toBeHidden()
  await expect(bridgeRow).toContainText("1 restart")
  await expect(bridgeRow).toContainText("Running")

  // Restart starts it again at once; the log keeps its output.
  await indexerRow.getByRole("button", { name: "Restart" }).click()
  await expect(indexerRow).toContainText("1 restart")
  await bridgeRow.getByRole("button", { name: "Log", exact: true }).click()
  await expect(bridgeRow).toContainText("linked: pair-1234")

  // A QR code a bridge draws shows whole once the terminal is maximized, on a laptop's
  // screen and on a phone's, and so does the log's.
  await bridgeRow.getByRole("button", { name: "Open terminal" }).click()
  await expect(term.rows).toContainText("linked: pair-1234")
  await dialog.getByRole("button", { name: "Maximize" }).click()
  await expect(dialog.getByRole("button", { name: "Restore" })).toBeVisible()
  await expect(term.rows).toContainText("linked: pair-1234")
  await dialog.locator(".xterm").click()
  await page.keyboard.type("qr")
  await page.keyboard.press("Enter")
  await expectWholeQR(term.rows)
  expect((await dialog.boundingBox())!.width).toBe(page.viewportSize()!.width)
  const laptop = page.viewportSize()!
  await page.setViewportSize({ width: 412, height: 915 })
  await expectWholeQR(term.rows)
  await page.setViewportSize(laptop)
  await dialog.getByRole("button", { name: "Restore" }).click()
  await expect(dialog.getByRole("button", { name: "Maximize" })).toBeVisible()
  await dialog.getByRole("button", { name: "Close" }).click()

  await bridgeRow.getByRole("button", { name: "Log", exact: true }).click()
  await bridgeRow.getByRole("button", { name: "Log", exact: true }).click()
  await bridgeRow.getByRole("button", { name: "Maximize the log" }).click()
  const logScreen = page.getByRole("dialog").getByLabel("Log")
  await expect(logScreen).toContainText("█".repeat(64))
  for (const size of [laptop, { width: 412, height: 915 }]) {
    await page.setViewportSize(size)
    // Unwrapped, and the code fits the screen whole, without scrolling sideways; the
    // install's longer lines may.
    await expect
      .poll(() =>
        logScreen.evaluate((el) => {
          const text = el.firstChild
          const edge = "█".repeat(64)
          const start = el.textContent.indexOf(edge)
          if (!text || start < 0) return [false, false, 0]
          const code = document.createRange()
          code.setStart(text, start)
          code.setEnd(text, el.textContent.lastIndexOf(edge) + 64)
          const box = code.getBoundingClientRect()
          const screen = el.getBoundingClientRect()
          return [
            box.right <= screen.right,
            box.height <= screen.height,
            el.textContent.split("\n").filter((l) => l.startsWith("█")).length,
          ]
        })
      )
      .toEqual([true, true, 33])
  }
  await page.setViewportSize(laptop)
  await page.keyboard.press("Escape")

  await page.goto(`/e/${env}/settings/mcp`)
  const row = page.getByRole("row").filter({ hasText: slug })
  await expect(row).toContainText("Ready")
  await expect(row).not.toContainText("Companion")

  await api.json("DELETE", `${base}/${created.id}`)
})

/**
 * Whether all of the fake bridge's QR code shows in the terminal: its 33 rows at once, each
 * of its 64 columns on one row (internal/e2e fakeQR).
 */
async function expectWholeQR(rows: Locator) {
  const qrRows = rows.locator("> div").filter({ hasText: /^[█▀▄ ]{64}\s*$/ })
  await expect(qrRows).toHaveCount(33)
  await expect(qrRows.first()).toHaveText(/^█{64}\s*$/)
  await expect(qrRows.last()).toHaveText(/^█{64}\s*$/)
}

test("a companion's new download waits for a reinstall, which pins it, and a wrong checksum fails the install", async ({
  page,
  api,
  env,
}) => {
  const base = `/api/environments/${env}/mcp`
  const slug = sandboxName("companion")
  const created = (await api.json<Server>("POST", base, {
    json: entry,
    slug,
    companions: [indexer],
  }))!
  expect((await installed(api, env, created.id)).status).toBe("ready")
  // With companions that run only with the server, the install stops the VM.
  await expect.poll(async () => (await broker(api, slug)).connected).toBe(false)

  // A download added on the page waits for a reinstall, which pins its hash.
  await page.goto(`/e/${env}/settings/mcp/${created.id}?tab=runtime`)
  const section = page.getByRole("region", { name: "Companion programs" })
  await section.getByRole("button", { name: "Edit" }).click()
  await section.getByRole("button", { name: "Add companion program" }).click()
  await section
    .getByRole("group", { name: "Companion program 2" })
    .getByLabel("Name", { exact: true })
    .fill("daemon")
  const added = section.getByRole("group", { name: "daemon", exact: true })
  await added.getByRole("combobox", { name: "Program", exact: true }).click()
  await page.getByRole("option", { name: "A download" }).click()
  await added
    .getByLabel("Download", { exact: true })
    .fill("https://downloads.example.test/daemon-{arch}")
  // A secret's value pasted here goes into a studio-only secret, which no computer gets.
  await added.getByRole("button", { name: "Add secret" }).click()
  await added
    .getByRole("textbox", { name: "Variable", exact: true })
    .fill("DAEMON_KEY")
  await added.getByLabel("The value of DAEMON_KEY").fill("e2e-daemon-key")
  await section.getByRole("button", { name: "Save" }).click()
  const ask = page.getByRole("alertdialog")
  await expect(ask).toContainText(
    "daemon has a new program, which a reinstall installs."
  )
  await ask.getByRole("button", { name: "Later" }).click()
  const saved = (await api.json<Server>("GET", `${base}/${created.id}`))!
  const daemonSaved = saved.companions.find((c) => c.name === "daemon")!
  const keyId = daemonSaved.secrets.DAEMON_KEY
  expect(keyId).toBeTruthy()
  expect((daemonSaved as Companion & { kept?: string[] }).kept).toEqual([
    "DAEMON_KEY",
  ])
  const listed = (await api.json<
    { id: string; name: string; studioOnly: boolean }[]
  >("GET", `/api/environments/${env}/secrets`))!
  const key = listed.find((x) => x.id === keyId)!
  expect(key.studioOnly).toBe(true)
  expect(key.name).toMatch(/^MCP_COMPANION_[A-Z0-9_]+_DAEMON_DAEMON_KEY$/)
  await section.getByRole("button", { name: "Edit" }).click()
  const editing = section.getByRole("group", { name: "daemon", exact: true })
  await expect(
    editing.getByRole("combobox", { name: "Where DAEMON_KEY comes from" })
  ).toContainText("A new value")
  await expect(editing.getByLabel("The value of DAEMON_KEY")).toHaveValue("")
  await section.getByRole("button", { name: "Cancel" }).click()
  const daemonRow = section.getByRole("listitem", { name: "daemon" })
  await expect(daemonRow).toContainText("Waits for a reinstall")
  await expect(
    daemonRow.getByRole("button", { name: "Open terminal" })
  ).toBeDisabled()
  await page.goto(`/e/${env}/settings/mcp`)
  await expect(page.getByRole("row").filter({ hasText: slug })).toContainText(
    "Companion daemon waits for a reinstall"
  )
  await page.goto(`/e/${env}/settings/mcp/${created.id}?tab=runtime`)
  await page
    .getByRole("region", { name: "Install" })
    .getByRole("button", { name: "Reinstall" })
    .click()
  const server = await installed(api, env, created.id)
  expect(server.status).toBe("ready")
  const daemon = server.companionStates.find((s) => s.name === "daemon")
  expect(daemon?.state).not.toBe("not-installed")
  expect(daemon?.sha256).toMatch(/^[0-9a-f]{64}$/)
  await expect(daemonRow).toContainText(
    `SHA-256 ${daemon!.sha256}, pinned at the first install`
  )
  const log = (await api.json<{ install: string }>(
    "GET",
    `${base}/${created.id}/log`
  ))!
  expect(log.install).toContain(
    `Companion daemon: SHA-256 ${daemon!.sha256}, which Studio pins`
  )

  // A checksum file that lists another hash fails the install, and says why.
  const wrong = (await api.json<Server>("POST", base, {
    json: entry,
    slug: sandboxName("companion"),
    companions: [
      {
        ...bridge,
        checksumUrl: "https://releases.example.test/bridge-wrong.sha256",
        mode: "server",
      },
    ],
  }))!
  const failed = await installed(api, env, wrong.id)
  expect(failed.status).toBe("failed")
  const failedLog = (await api.json<{ install: string }>(
    "GET",
    `${base}/${wrong.id}/log`
  ))!
  expect(failedLog.install).toContain(
    "Expected the SHA-256 its checksum file lists"
  )

  await api.json("DELETE", `${base}/${created.id}`)
  await api.json("DELETE", `${base}/${wrong.id}`)
})

test("companion programs fit a phone's screen, with long names, paths and arguments", async ({
  page,
  api,
  env,
}) => {
  const base = `/api/environments/${env}/mcp`
  const name = "indexer-with-a-rather-long-name"
  const created = (await api.json<Server>("POST", base, {
    json: entry,
    slug: sandboxName("companion"),
    companions: [
      {
        ...indexer,
        name,
        args: [
          "--data-directory",
          "/home/agent/companions/indexer/some/rather/long/path/to/its/store",
        ],
      },
    ],
  }))!
  await installed(api, env, created.id)
  await page.setViewportSize({ width: 390, height: 844 })
  await page.goto(`/e/${env}/settings/mcp/${created.id}?tab=runtime`)
  const section = page.getByRole("region", { name: "Companion programs" })
  const overflow = () => section.evaluate((n) => n.scrollWidth - n.clientWidth)
  await expect(section.getByRole("listitem", { name })).toContainText(
    "of the package"
  )
  expect(await overflow()).toBeLessThanOrEqual(1)
  await section.getByRole("button", { name: "Edit" }).click()
  await expect(section.getByRole("group", { name })).toBeVisible()
  expect(await overflow()).toBeLessThanOrEqual(1)
  await section.getByRole("button", { name: "Cancel" }).click()

  await api.json("DELETE", `${base}/${created.id}`)
})
