import type { Locator, Page } from "@playwright/test"
import {
  addTeammate,
  expect,
  sandboxName,
  terminal,
  test,
  computerScreen,
} from "./fixtures"

/** The session the URL names; the router quotes a name that reads as a number. */
function termOf(page: Page) {
  const term = new URL(page.url()).searchParams.get("term") ?? ""
  return term.replace(/^"(.*)"$/, "$1")
}

/** The screen's Details tab, which holds what the computer's ⋯ menu doesn't. */
async function detailsOf(screen: Locator, name: string) {
  await screen.getByRole("tab", { name: "Details" }).click()
  const details = screen.getByRole("region", { name: `${name}'s details` })
  await expect(details).toBeVisible()
  return details
}

test("a computer opens on its screen, with its facts in its menu and its Details", async ({
  page,
  api,
  env,
}) => {
  const name = sandboxName("pages")
  const id = await api.createSandbox(name)
  const screen = await computerScreen(page, env, id, name)
  await expect(page).toHaveURL(new RegExp(`/sandboxes/${id}$`))
  await expect(screen.getByRole("tab", { name: "Terminal" })).toHaveAttribute(
    "aria-selected",
    "true"
  )
  const term = terminal(page)
  await term.run("echo workspace")
  await expect(term.line("workspace")).toHaveCount(1)

  await screen.getByRole("button", { name: `More for ${name}` }).click()
  const menu = page.getByRole("menu")
  await expect(menu).toContainText(/\d+ CPU · [\d.]+ GiB/)
  await menu
    .getByRole("menuitem", { name: /Everything else is in Details/ })
    .click()
  const details = screen.getByRole("region", { name: `${name}'s details` })
  await expect(screen.getByRole("tab", { name: "Details" })).toHaveAttribute(
    "aria-selected",
    "true"
  )
  for (const card of [
    "State",
    "Disks",
    "Ports and previews",
    "Reach it",
    "Checkpoints",
    "History",
    "Maintenance",
  ])
    await expect(details.getByRole("region", { name: card })).toBeVisible()
  await expect(
    details.getByRole("region", { name: "State" }).getByText("Memory", {
      exact: true,
    })
  ).toBeVisible()
  await expect(details.getByRole("region", { name: "History" })).toContainText(
    id
  )
})

// The strip over the terminal lists its sessions by what runs in them, opens a new shell,
// switches, renames and closes them, and the URL names the one in view.
test("the terminal's tabs open, switch, rename and close sessions", async ({
  page,
  api,
  env,
}) => {
  const name = sandboxName("terms")
  const id = await api.createSandbox(name)
  const screen = await computerScreen(page, env, id, name)
  const sessions = screen.getByRole("tablist", { name: "Terminal sessions" })
  await terminal(page).run("echo first")
  // A shell is named for its directory, the fake guest's /workspace.
  await expect(
    sessions.getByRole("tab", { name: "workspace" })
  ).toHaveAttribute("aria-selected", "true")
  await sessions.getByRole("button", { name: "New shell" }).click()
  await expect.poll(() => termOf(page)).toBe("2")
  await terminal(page).run("echo second")
  const second = sessions.getByRole("tab", { name: "workspace 2" })
  await expect(second).toHaveAttribute("aria-selected", "true")
  await expect(
    screen.getByRole("tab", { name: "Terminal, 2 sessions" })
  ).toBeVisible()

  await sessions.getByRole("tab", { name: "workspace", exact: true }).click()
  await expect.poll(() => termOf(page)).toBe("main")
  await expect(terminal(page).line("first")).toHaveCount(1)
  await page.keyboard.press("Alt+Shift+BracketRight")
  await expect.poll(() => termOf(page)).toBe("2")
  // The session switched to has the keys, so they go on switching.
  await page.keyboard.press("Alt+Shift+BracketRight")
  await expect.poll(() => termOf(page)).toBe("main")
  await page.keyboard.press("Alt+Shift+BracketLeft")
  await expect.poll(() => termOf(page)).toBe("2")
  await expect(page.locator(".xterm-helper-textarea:focus")).toHaveCount(1)

  // A program in the foreground names the tab, until the user names it.
  await api.setTerminal(id, "2", {
    command: "npm",
    foreground: ["npm run dev"],
  })
  const dev = sessions.getByRole("tab", { name: "npm run dev" })
  await expect(dev).toBeVisible({ timeout: 10_000 })
  await expect(dev.getByLabel("a program runs")).toBeVisible()
  await dev.dblclick()
  const field = sessions.getByRole("textbox", { name: "Name of npm run dev" })
  await field.fill("dev server")
  await field.press("Enter")
  await expect(sessions.getByRole("tab", { name: "dev server" })).toBeVisible()
  expect(termOf(page)).toBe("2")

  // Closing a session a program runs in asks first.
  await sessions.getByRole("tab", { name: "dev server" }).hover()
  await sessions.getByRole("button", { name: "Close dev server" }).click()
  const ask = page.getByRole("alertdialog", { name: "Close dev server?" })
  await expect(ask).toContainText("npm run dev runs in it")
  await ask.getByRole("button", { name: "Close" }).click()
  await expect(sessions.getByRole("tab")).toHaveCount(1)
  await expect.poll(() => termOf(page)).toBe("main")
  await expect(screen.getByLabel("2 sessions")).toHaveCount(0)
})

test("Connections opens from the computer's Details as a sheet", async ({
  page,
  api,
  env,
}) => {
  const name = sandboxName("conns")
  const id = await api.createSandbox(name)
  const details = await detailsOf(
    await computerScreen(page, env, id, name),
    name
  )
  await details.getByRole("button", { name: "Show its connections…" }).click()
  const sheet = page.getByRole("dialog", { name: "Connections" })
  await expect(sheet).toBeVisible()
  await page.keyboard.press("Escape")
  await expect(sheet).toBeHidden()
})

// The fake guest reports each disk's use (internal/e2e), and a test can set it.
// A strip that appears above the screen while the page loads must not leave it blank, as
// Chromium did in about one load of three (components/strips.tsx).
test("a computer whose disk is nearly full shows its screen under the strip", async ({
  page,
  api,
  env,
}) => {
  const name = sandboxName("strip")
  const id = await api.createSandbox(name)
  await api.guestReady(id)
  const strip = page.getByRole("status", { name: "Disk space" })
  const docker = {
    name: "docker",
    used: 19 * 2 ** 30,
    free: 300 * 2 ** 20,
    total: 20 * 2 ** 30,
  }
  for (let i = 0; i < 6; i++) {
    await api.json("PUT", `/api/e2e/sandboxes/${id}/disks`, { disks: [docker] })
    await page.goto(`/e/${env}/sandboxes/${id}?tab=details`)
    await expect(strip).toBeVisible()
    const details = page.getByRole("region", { name: `${name}'s details` })
    await expect(details.getByRole("region", { name: "Disks" })).toContainText(
      "nearly full"
    )
    await expect(details.getByRole("heading", { name: "State" })).toBeVisible()
    await api.json("PUT", `/api/e2e/sandboxes/${id}/disks`, { disks: null })
    await expect(strip).toHaveCount(0)
  }
})

test("Details shows how full each disk is, and their sizes while it is off", async ({
  page,
  api,
  env,
}) => {
  const name = sandboxName("disk-use")
  const id = await api.createSandbox(name)
  const details = await detailsOf(
    await computerScreen(page, env, id, name),
    name
  )
  const disks = details.getByRole("region", { name: "Disks" })
  const meter = (disk: string) => disks.getByRole("meter", { name: disk })
  await expect(meter("Workspace")).toHaveAttribute(
    "aria-valuetext",
    "2.0 GB used, 18 GB free"
  )
  await expect(meter("Home")).toHaveAttribute(
    "aria-valuetext",
    "1.0 GB used, 3.0 GB free"
  )
  await expect(meter("Docker")).toHaveAttribute(
    "aria-valuetext",
    "5.0 GB used, 15 GB free"
  )
  await expect(meter("Root")).toHaveAttribute(
    "aria-valuetext",
    "1.0 GB used, 3.0 GB free"
  )
  await expect(
    disks.getByRole("listitem").filter({ hasText: "Root" })
  ).toContainText("4 GiB")

  // A nearly full disk says so in words as well as in its colour.
  await api.json("PUT", `/api/e2e/sandboxes/${id}/disks`, {
    disks: [
      {
        name: "workspace",
        used: 2 * 2 ** 30,
        free: 18 * 2 ** 30,
        total: 20 * 2 ** 30,
      },
      {
        name: "docker",
        used: 19 * 2 ** 30,
        free: 300 * 2 ** 20,
        total: 20 * 2 ** 30,
      },
    ],
  })
  await expect(meter("Docker")).toHaveAttribute(
    "aria-valuetext",
    "19 GB used, 300 MB free, nearly full",
    { timeout: 15_000 }
  )
  await expect(
    disks.getByRole("listitem").filter({ hasText: "Docker" })
  ).toContainText("nearly full")
  await expect(
    disks.getByRole("listitem").filter({ hasText: "Workspace" })
  ).not.toContainText("nearly full")
  // A disk the guest didn't name keeps its size, without a bar.
  const root = disks.getByRole("listitem").filter({ hasText: "Root" })
  await expect(meter("Home")).toHaveCount(0)
  await expect(disks).toContainText("/home/agent")
  await expect(meter("Root")).toHaveCount(0)
  await expect(root).toContainText("4 GiB")

  await api.json("POST", `/api/environments/${env}/sandboxes/${id}/stop`)
  await expect(disks).toContainText("How full each is shows while it runs.")
  await expect(disks.getByRole("meter")).toHaveCount(0)
  for (const path of ["/workspace", "/home/agent", "/var/lib/docker"])
    await expect(disks).toContainText(path)
  await expect(root).toContainText("4 GiB")
})

// Several connections to one registrable domain are one row that opens to them, while what
// waits for an answer stays on top of the panel.
test("Connections group a domain's hosts, with what waits on top", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const name = sandboxName("by-domain")
  const id = await api.createSandbox(name)
  const label = Math.random().toString(36).slice(2, 8)
  // co.uk is a public suffix, so its hosts group under domain-<label>.co.uk.
  const domain = `domain-${label}.co.uk`
  const solo = `solo-${label}.example.net`
  const held = `held-${label}.example.org`
  for (const host of [`*.${domain}`, solo])
    await api.json("POST", `/api/environments/${env}/rules`, {
      host,
      action: "allow",
      sandboxId: id,
    })
  const details = await detailsOf(
    await computerScreen(page, env, id, name),
    name
  )
  for (const host of [`api.${domain}`, `www.${domain}`, `cdn.${domain}`, solo])
    await api.connect(id, host)
  await api.connect(id, held)

  await details.getByRole("button", { name: "Show its connections…" }).click()
  const sheet = page.getByRole("dialog", { name: "Connections" })
  const waiting = sheet
    .getByTestId("waiting-held")
    .getByTestId("waiting-request")
    .filter({ hasText: held })
  await expect(
    waiting.getByRole("button", { name: "Always allow", exact: true })
  ).toBeVisible()

  const group = sheet.getByRole("button", {
    name: new RegExp(
      `^${domain.replace(/\./g, "\\.")}, 3 connections, latest (allowed|open)$`
    ),
  })
  await expect(group).toBeVisible({ timeout: 15_000 })
  await expect(group).toHaveAttribute("aria-expanded", "false")
  await expect(group).toContainText(`api.${domain}:80`)
  const entries = sheet.getByRole("list", { name: `Connections to ${domain}` })
  await expect(entries).toBeHidden()
  await group.click()
  await expect(entries.getByRole("listitem")).toHaveCount(3)
  for (const host of [`api.${domain}`, `www.${domain}`, `cdn.${domain}`])
    await expect(entries).toContainText(`${host}:80`)
  // It stays open as the log refreshes.
  await page.waitForTimeout(2500)
  await expect(entries.getByRole("listitem")).toHaveCount(3)

  // A domain reached once is its connection's own row, and the held host is in no group.
  await expect(sheet.getByText(`${solo}:80`)).toBeVisible()
  await expect(
    sheet.getByRole("button", { name: new RegExp(solo) })
  ).toHaveCount(0)
  await expect(
    sheet.getByRole("button", { name: new RegExp(`^${held}`) })
  ).toHaveCount(0)
  await api.dismissApprovals()
})

// A name that resolves to a private address fails to resolve in the computer, which looks like a
// name that doesn't exist: its row says why, in the words of the gateway (internal/gateway/dns.go).
test("Connections say why a private name was refused", async ({
  page,
  api,
  env,
}) => {
  const name = sandboxName("dns-why")
  const id = await api.createSandbox(name)
  const host = "grafana.monitoring.internal.company-network.example"
  const reason =
    "the name resolves to 10.20.30.40, which isn't a public address, so the sandbox wasn't told it: it reaches the host once the name is on the local network list in Settings → Ports and LAN"
  // The e2e Studio starts no DNS resolvers (docs/frontend.md), so the log gets the refusal here.
  await page.route(/\/sandboxes\/[^/]+\/connections(\?.*)?$/, async (route) => {
    const response = await route.fetch()
    const list = ((await response.json()) as unknown[] | null) ?? []
    await route.fulfill({
      response,
      json: [
        {
          id: 999_999,
          started: new Date().toISOString(),
          ended: new Date().toISOString(),
          host,
          site: "company-network.example",
          port: 0,
          address: host,
          source: "dns",
          verdict: "denied",
          error: reason,
          sent: 0,
          received: 0,
        },
        ...list,
      ],
    })
  })
  const details = await detailsOf(
    await computerScreen(page, env, id, name),
    name
  )
  await details.getByRole("button", { name: "Show its connections…" }).click()
  const sheet = page.getByRole("dialog", { name: "Connections" })
  const why = sheet
    .getByRole("listitem")
    .filter({ hasText: host })
    .getByTestId("connection-reason")
  // In the row, not only on hover: the address and where to list the name.
  await expect(why).toBeVisible()
  await expect(why).toHaveText(
    "The name resolves to 10.20.30.40, which isn't a public address, so the sandbox wasn't told it: it reaches the host once the name is on the local network list in Settings → Ports and LAN."
  )
})

test("the computer's menu lists its actions", async ({ page, api, env }) => {
  const name = sandboxName("menu")
  const id = await api.createSandbox(name)
  const screen = await computerScreen(page, env, id, name)
  await screen.getByRole("button", { name: `More for ${name}` }).click()
  // Five actions, and a way to the rest.
  await expect(page.getByRole("menuitem")).toHaveText([
    "Checkpoint now",
    "Fork…",
    "Connect over SSH",
    "Suspend",
    `Delete ${name}…`,
    "Everything else is in Details",
  ])
  await page.keyboard.press("Escape")
})

// The fake runtime boots with room for twice its size, as Studio asks msb to.
test("a running computer takes what fits now and the rest on a restart", async ({
  page,
  api,
  env,
}) => {
  const name = sandboxName("resize")
  const id = await api.createSandbox(name)
  const details = await detailsOf(
    await computerScreen(page, env, id, name),
    name
  )
  const state = details.getByRole("region", { name: "State" })
  await state.getByRole("button", { name: "Resources…" }).click()
  const dialog = page.getByRole("dialog", { name: `Resources of ${name}` })
  await dialog.getByLabel("CPUs").fill("3")
  await dialog.getByLabel("Memory (MiB)").fill("12288")
  await expect(dialog.getByText("Has 2 now. 3 CPUs applies now.")).toBeVisible()
  await expect(
    dialog.getByText("Has 4 GiB now. 12 GiB needs a restart", { exact: false })
  ).toBeVisible()
  await expect(
    dialog.getByRole("button", { name: "Save and restart" })
  ).toBeVisible()
  await dialog.getByRole("button", { name: "Save", exact: true }).click()
  await expect(
    page.getByText(
      "The CPUs changed live. The memory applies on the next start."
    )
  ).toBeVisible()

  await expect(
    state.getByText("3 CPU · 4 GiB · 12 GiB after restart", { exact: true })
  ).toBeVisible()
  await state.getByRole("button", { name: "Resources…" }).click()
  await expect(
    dialog.getByText("Has 4 GiB now, 12 GiB after a restart.")
  ).toBeVisible()
  await dialog.getByRole("button", { name: "Save and restart" }).click()
  await expect(page.getByText("Restarted with 3 CPU · 12 GiB.")).toBeVisible()
  await expect(state.getByText("3 CPU · 12 GiB", { exact: true })).toBeVisible()
})

test("the computer's Details open fork and rebase, and link the export", async ({
  page,
  api,
  env,
}) => {
  const name = sandboxName("menu-dialogs")
  const id = await api.createSandbox(name)
  const details = await detailsOf(
    await computerScreen(page, env, id, name),
    name
  )
  const maintenance = details.getByRole("region", { name: "Maintenance" })
  // The fake runtime doesn't copy disks, so a fork or rebase is only checked to open its dialog.
  for (const action of ["Fork", "Rebase"]) {
    await maintenance.getByRole("button", { name: `${action}…` }).click()
    const dialog = page.getByRole("dialog", { name: `${action} ${name}` })
    await expect(dialog).toBeVisible()
    await page.keyboard.press("Escape")
    await expect(dialog).toBeHidden()
  }

  const exported = maintenance.getByRole("link", { name: "Export" })
  await expect(exported).toHaveAttribute(
    "href",
    `/api/environments/${env}/sandboxes/${id}/export`
  )
  await expect(exported).toHaveAttribute("download", `${name}.studio-sandbox`)
})

// microsandbox 0.8 answers every name under .local itself in a VM made by Studio 0.38 or older,
// so .local hosts behind a VPN on the local network list never resolve there. Such a computer says
// so once its environment lists such a name, and a rebase gives it a VM that looks them up.
test("a computer that can't look up .local names says so once the environment lists one", async ({
  page,
  api,
  env,
}) => {
  type Entry = { host: string; ports: number[] | null }
  const url = `/api/environments/${env}/private-hosts`
  const before = (await api.json<Entry[] | null>("GET", url)) ?? []
  const name = sandboxName("old-dns")
  const id = await api.createSandbox(name)
  const screen = await computerScreen(page, env, id, name)
  await api.json("PUT", `/api/e2e/sandboxes/${id}/resolver`, { old: true })
  const refused = async () =>
    (
      await api.json<{ localNamesRefused?: boolean }>(
        "GET",
        `/api/environments/${env}/sandboxes/${id}`
      )
    )?.localNamesRefused ?? false
  try {
    // Nothing to say while the environment lists no such name. Views read the list again
    // within ten seconds, and an earlier test of this Studio may have listed one.
    const others = before
      .filter((h) => !h.host.endsWith(".local"))
      .map((h) => ({ host: h.host, ports: h.ports ?? [] }))
    await api.json("PUT", url, { hosts: others })
    await expect.poll(refused, { timeout: 20_000 }).toBe(false)
    await api.json("PUT", url, {
      hosts: [...others, { host: "*.company.local", ports: [443] }],
    })
    await expect.poll(refused, { timeout: 20_000 }).toBe(true)
    await page.reload()
    const details = await detailsOf(screen, name)
    const note = details.getByRole("status").filter({
      hasText: "Can't look up .local names",
    })
    await expect(note).toContainText(
      "This computer was made by Studio 0.38 or older, where a name ending in .local never resolves, even one on the local network list. Rebase it once and it does."
    )
    await note.getByRole("button", { name: "Rebase…" }).click()
    const dialog = page.getByRole("dialog", { name: `Rebase ${name}` })
    await expect(
      dialog.getByRole("radio", { name: "The current base image" })
    ).toBeChecked()
    await page.keyboard.press("Escape")
    await expect(dialog).toBeHidden()

    // A VM that looks them up, as a new one and a rebased one do, says nothing.
    const fresh = sandboxName("new-dns")
    const freshID = await api.createSandbox(fresh)
    const other = await api.json<{ localNamesRefused?: boolean }>(
      "GET",
      `/api/environments/${env}/sandboxes/${freshID}`
    )
    expect(other?.localNamesRefused ?? false).toBe(false)
  } finally {
    await api.json("PUT", url, {
      hosts: before.map((h) => ({ host: h.host, ports: h.ports ?? [] })),
    })
  }
})

// A sandbox made by an older Studio runs that release's base image: its menu says so and
// rebases it onto the current one from its Details, and Home lists it until the notice is
// dismissed.
test("a computer on an older base says so and rebases onto the current one", async ({
  page,
  api,
  env,
}) => {
  const name = sandboxName("old-base")
  const id = await api.createSandbox(name)
  // Once it is up: the creation's last event would carry the base it was made with.
  const screen = await computerScreen(page, env, id, name)
  await api.json("PUT", `/api/e2e/sandboxes/${id}/base`, {
    image: "ghcr.io/lukaskoebe/sandbox-studio-base:v0.7.0",
    version: "v0.7.0",
  })
  await page.reload()
  const more = screen.getByRole("button", { name: `More for ${name}` })
  await expect(more).toHaveAttribute(
    "title",
    `More for ${name}: built on an older base`
  )
  const details = await detailsOf(screen, name)
  const older = details.getByRole("status").filter({
    hasText: "Built on an older base",
  })
  await expect(older).toContainText(
    "Built on an older base, v0.7.0. Rebase for the newer harness versions"
  )
  await older.getByRole("button", { name: "Rebase…" }).click()
  const dialog = page.getByRole("dialog", { name: `Rebase ${name}` })
  await expect(
    dialog.getByRole("radio", { name: "The current base image" })
  ).toBeChecked()
  await expect(dialog.getByText("Keeps its resources: 2 CPU")).toBeVisible()
  const lost = dialog.getByRole("region", { name: "What the rebase changes" })
  await expect(lost).toContainText("Docker images and volumes")
  // The tools mise use installed are kept unless the user unticks it.
  const keepTools = dialog.getByRole("checkbox", {
    name: /Keep the tools installed with mise use/,
  })
  await expect(keepTools).toBeChecked()
  await expect(lost).toContainText(
    "chats and checkpointstools from mise useLost"
  )
  await keepTools.click()
  await expect(lost).toContainText("apt packages, tools from mise use")
  await expect(dialog.getByRole("button", { name: "Rebase" })).toBeEnabled()
  await page.keyboard.press("Escape")
  await expect(dialog).toBeHidden()

  await page.goto(`/e/${env}`)
  const notice = page.getByRole("region", { name: "Base image" })
  await expect(notice.getByRole("link", { name })).toHaveAttribute(
    "href",
    `/e/${env}/sandboxes/${id}`
  )
  // Rebase all lists where each goes, with the same choices as one rebase.
  await notice.getByRole("button", { name: "Rebase all…" }).click()
  const all = page.getByRole("dialog", { name: /^Rebase \d+ computer/ })
  const row = all
    .getByRole("list", { name: "Computers to rebase" })
    .getByRole("listitem")
    .filter({ hasText: name })
  await expect(row).toContainText("onto current base")
  await expect(
    all.getByRole("checkbox", { name: /Keep the tools installed/ })
  ).toBeChecked()
  await expect(
    all.getByRole("checkbox", { name: /Keep Docker/ })
  ).not.toBeChecked()
  await expect(all.getByRole("button", { name: /^Rebase/ })).toBeEnabled()
  await page.keyboard.press("Escape")
  await expect(all).toBeHidden()
  await notice.getByRole("button", { name: "Dismiss" }).click()
  await expect(notice).toBeHidden()
  await page.reload()
  await expect(page.getByRole("heading").first()).toBeVisible()
  await expect(notice).toBeHidden()
})

// Suspend and Resume are in the screen's menu. (The bezel's power button, which stops it, is
// sandbox.spec.ts's.)
test("the screen's menu suspends and resumes a computer", async ({
  page,
  api,
  env,
}) => {
  const name = sandboxName("menu-state")
  const id = await api.createSandbox(name)
  const screen = await computerScreen(page, env, id, name)
  const choose = async (action: string) => {
    await screen.getByRole("button", { name: `More for ${name}` }).click()
    await page.getByRole("menuitem", { name: action, exact: true }).click()
  }

  await choose("Suspend")
  await expect(screen.getByText(`${name} is suspended`)).toBeVisible()
  await expect(
    screen.getByRole("button", { name: `Resume ${name}` })
  ).toBeVisible()
  await choose("Resume")
  await expect(
    screen.getByRole("tablist", { name: `${name}'s screen` })
  ).toBeVisible()
})

test("an old workspace link opens the screen on the terminal it named", async ({
  page,
  api,
  env,
}) => {
  const name = sandboxName("old")
  const id = await api.createSandbox(name)
  await page.goto(`/e/${env}/sandboxes/${id}/work?terminal=logs`)
  await expect(page).toHaveURL(new RegExp(`/sandboxes/${id}\\?`))
  expect(new URL(page.url()).searchParams.get("tab")).toBe("terminal")
  expect(termOf(page)).toBe("logs")
  await expect(
    page
      .getByRole("region", { name: `${name}'s screen` })
      .getByRole("tablist", { name: "Terminal sessions" })
      .getByRole("tab", { selected: true })
  ).toBeVisible()
  await expect
    .poll(async () => (await api.guest(id)).sessions.map((s) => s.name))
    .toContain("logs")
})

test("the screen fits a 390px screen", async ({ page, api, env }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  const name = sandboxName("narrow")
  const id = await api.createSandbox(name)
  const screen = await computerScreen(page, env, id, name)
  const fits = () =>
    page.evaluate(
      () => document.documentElement.scrollWidth <= window.innerWidth
    )
  await expect(screen.getByRole("tab", { name: "Changes" })).toBeVisible()
  expect(await fits()).toBe(true)
  await screen.getByRole("tab", { name: "Changes" }).click()
  await expect(screen.getByRole("tab", { name: "Changes" })).toHaveAttribute(
    "aria-selected",
    "true"
  )
  expect(await fits()).toBe(true)
})

test("the computer's Details show CPU and memory use while it runs", async ({
  page,
  api,
  env,
}) => {
  const name = sandboxName("usage")
  const id = await api.createSandbox(name)
  const use = await api.json<{
    cpuPercent: number
    cpus: number
    memoryBytes: number
    memoryTotalBytes: number
  }>("GET", `/api/environments/${env}/sandboxes/${id}/usage`)
  // The e2e runtime reports half a vCPU and 768 MiB for every running VM.
  expect(use!.cpuPercent).toBeCloseTo(50 / use!.cpus)
  expect(use!.memoryBytes).toBe(768 << 20)

  const screen = await computerScreen(page, env, id, name)
  const state = (await detailsOf(screen, name)).getByRole("region", {
    name: "State",
  })
  await expect(
    state.getByText(`${Math.round(use!.cpuPercent)} % of ${use!.cpus} cores`, {
      exact: true,
    })
  ).toBeVisible()
  await expect(state.getByText(/^0\.8 \/ [\d.]+ GiB$/)).toBeVisible()

  await screen
    .getByRole("button", { name: `Stop ${name}; its disk is kept` })
    .click()
  await expect(state).toContainText("Off")
  await expect(state.getByText("Memory", { exact: true })).toHaveCount(0)
  const stopped = await api.request.get(
    `/api/environments/${env}/sandboxes/${id}/usage`
  )
  expect(stopped.status()).toBe(409)
})

// A schedule takes its first checkpoint as soon as it is turned on, and marks it as its own.
test("a checkpoint schedule takes a checkpoint", async ({ page, api, env }) => {
  const name = sandboxName("sched")
  const id = await api.createSandbox(name)
  const screen = await computerScreen(page, env, id, name)
  const openHistory = async () => {
    await (
      await detailsOf(screen, name)
    )
      .getByRole("button", { name: "All checkpoints and history…" })
      .click()
  }
  await openHistory()
  const section = page.getByRole("region", { name: "Checkpoints" })
  await section.getByRole("combobox", { name: "Take checkpoints" }).click()
  await page.getByRole("option", { name: "Every 4 hours" }).click()
  await expect(section.getByText(/keeps the newest 3/)).toBeVisible()
  const auto = section.getByRole("listitem").filter({ hasText: /^Auto / })
  await expect(auto).toHaveCount(1)
  await expect(auto.getByText("auto", { exact: true })).toBeVisible()

  // After a reload the schedule is still on.
  await page.reload()
  await openHistory()
  await expect(
    section.getByRole("combobox", { name: "Take checkpoints" })
  ).toContainText("Every 4 hours")

  // After every task, it waits for an agent to change files.
  await section.getByRole("combobox", { name: "Take checkpoints" }).click()
  await page.getByRole("option", { name: "After every task" }).click()
  await expect(
    section.getByText(/when an agent finishes a task that changed files/)
  ).toBeVisible()
  await expect
    .poll(() =>
      api.json(
        "GET",
        `/api/environments/${env}/sandboxes/${id}/checkpoint-schedule`
      )
    )
    .toMatchObject({ everyHours: 0, afterTasks: true })
})

// The fake runtime doesn't copy disks, so a fork is checked up to the request it sends: the Go
// tests and the real VM run cover the copy.
test("a computer becomes a base, and new computers and forks start from it", async ({
  page,
  api,
  env,
}) => {
  // Another test's approvals stack in the corner, over the maintenance buttons.
  await api.dismissApprovals()
  const name = sandboxName("base")
  const id = await api.createSandbox(name)
  const screen = await computerScreen(page, env, id, name)
  const maintenance = (await detailsOf(screen, name)).getByRole("region", {
    name: "Maintenance",
  })

  await maintenance.getByRole("button", { name: "Use as a base…" }).click()
  const setup = page.getByRole("dialog", { name: `Use ${name} as a base` })
  await setup.getByRole("checkbox", { name: /on-fork\.sh/ }).click()
  await setup.getByRole("button", { name: "Use as a base" }).click()
  await expect(setup).toBeHidden()
  const mark = page.getByText("base", { exact: true })
  await expect(mark.first()).toBeVisible()

  // Docker needs the base stopped, so the fork dialog holds that choice while it runs.
  await maintenance.getByRole("button", { name: "Fork…" }).click()
  let fork = page.getByRole("dialog", { name: `Fork ${name}` })
  const docker = fork.getByRole("checkbox", { name: /Docker/ })
  await expect(docker).toBeDisabled()
  await expect(docker).not.toBeChecked()
  await expect(fork).toContainText(
    "Stop this computer to include its Docker images."
  )
  await expect(fork.getByRole("checkbox", { name: /mise use/ })).toBeChecked()
  await expect(fork.getByRole("checkbox", { name: /on-fork/ })).toBeChecked()
  await page.keyboard.press("Escape")

  await page
    .locator("[data-sidebar=sidebar]")
    .getByRole("button", { name: "New computer" })
    .click()
  await page.getByRole("menuitem", { name: /^New computer/ }).click()
  const create = page.getByRole("dialog", { name: "New computer" })
  await expect(create.getByLabel("Teammate")).toBeVisible()
  await create.getByLabel("Name").fill(`${name}-task`)
  await create.getByLabel("Start from").click()
  await page.getByRole("option", { name, exact: true }).click()
  // A base serves any teammate.
  await expect(create.getByLabel("Teammate")).toBeVisible()
  await expect(create).toContainText(`Stop ${name} to copy its Docker images.`)
  await expect(create.getByRole("button", { name: "Create" })).toBeDisabled()
  await page.keyboard.press("Escape")

  await screen
    .getByRole("button", { name: `Stop ${name}; its disk is kept` })
    .click()
  await expect(
    screen.getByRole("button", { name: `Start ${name}` })
  ).toBeVisible()

  // A stopped base can give its Docker images. The request says what the dialog says.
  await maintenance.getByRole("button", { name: "Fork…" }).click()
  fork = page.getByRole("dialog", { name: `Fork ${name}` })
  await expect(fork.getByRole("checkbox", { name: /Docker/ })).toBeChecked()
  await fork.getByRole("checkbox", { name: /mise use/ }).click()
  const forked = page.waitForRequest(/\/fork$/)
  await fork.getByRole("button", { name: "Fork", exact: true }).click()
  expect((await forked).postDataJSON()).toEqual({
    name: `${name}-fork`,
    docker: true,
    tools: false,
    script: true,
    teammateId: "",
  })
  await expect(fork.getByRole("alert")).toContainText(
    "this runtime cannot copy workspaces"
  )
  await page.keyboard.press("Escape")

  // New computer leaves the choices to the base.
  await page
    .locator("[data-sidebar=sidebar]")
    .getByRole("button", { name: "New computer" })
    .click()
  await page.getByRole("menuitem", { name: /^New computer/ }).click()
  await create.getByLabel("Name").fill(`${name}-task`)
  await create.getByLabel("Start from").click()
  await page.getByRole("option", { name, exact: true }).click()
  await expect(create).toContainText("Docker's data")
  const started = page.waitForRequest(/\/fork$/)
  await create.getByRole("button", { name: "Create" }).click()
  expect((await started).postDataJSON()).toEqual({
    name: `${name}-task`,
    teammateId: "",
  })
  await page.keyboard.press("Escape")

  await maintenance
    .getByRole("button", { name: "Change the base settings…" })
    .click()
  const settings = page.getByRole("dialog", {
    name: `Base settings for ${name}`,
  })
  await settings.getByRole("button", { name: "Stop using as a base" }).click()
  await expect(settings).toBeHidden()
  await expect(mark).toHaveCount(0)

  await page
    .locator("[data-sidebar=sidebar]")
    .getByRole("button", { name: "New computer" })
    .click()
  await page.getByRole("menuitem", { name: /^New computer/ }).click()
  await expect(create.getByLabel("Name")).toBeVisible()
  await expect(create.getByLabel("Start from")).toHaveCount(0)
})

// A computer's teammate changes while it is stopped: its Details say who owns it, and the dialog
// holds the choice while the computer runs.
test("a stopped computer gets another teammate from its Details", async ({
  page,
  api,
  env,
}) => {
  const teammate = `Owner ${Math.random().toString(36).slice(2, 6)}`
  const owner = await addTeammate(api, env, teammate)
  const name = sandboxName("owner")
  const id = await api.createSandbox(name)
  const screen = await computerScreen(page, env, id, name)
  const reach = (await detailsOf(screen, name)).getByRole("region", {
    name: "Reach it",
  })
  await expect(reach).toContainText("None, it is yours")

  await reach.getByRole("button", { name: "Change its teammate…" }).click()
  const dialog = page.getByRole("dialog", { name: `Teammate of ${name}` })
  await expect(dialog).toContainText(
    "Stop the computer to change its teammate."
  )
  await expect(dialog.getByLabel("Teammate")).toBeDisabled()
  await page.keyboard.press("Escape")

  await screen
    .getByRole("button", { name: `Stop ${name}; its disk is kept` })
    .click()
  await expect(
    screen.getByRole("button", { name: `Start ${name}` })
  ).toBeVisible()
  await reach.getByRole("button", { name: "Change its teammate…" }).click()
  await dialog.getByLabel("Teammate").click()
  await page.getByRole("option", { name: teammate }).click()
  await dialog.getByRole("button", { name: "Change" }).click()
  await expect(dialog).toBeHidden()
  // A teammate's computer is on the teammate's page, and its Details name the owner.
  await expect(page).toHaveURL(
    new RegExp(`/e/${env}/teammates/${owner}\\?.*computer=${id}`)
  )
  const theirs = page
    .getByRole("region", { name: `${name}'s details` })
    .getByRole("region", { name: "Reach it" })
  await expect(theirs).toContainText(teammate)
  await theirs.getByRole("button", { name: "Change its teammate…" }).click()
  await dialog.getByLabel("Teammate").click()
  await page.getByRole("option", { name: "None" }).click()
  await dialog.getByRole("button", { name: "Change" }).click()
  await expect(page).toHaveURL(new RegExp(`/e/${env}/sandboxes/${id}`))
})

// Nested virtualization is asked for when a computer is made, shows in its Details, and a rebase
// turns it off. The fake host has it; the fake runtime copies no disks, so the rebase is only
// checked to ask for it.
test("a computer made with nested virtualization says so, and a rebase can turn it off", async ({
  page,
  env,
}) => {
  const name = sandboxName("nested")
  await page.goto(`/e/${env}`)
  await page
    .locator("[data-sidebar=sidebar]")
    .getByRole("button", { name: "New computer" })
    .click()
  await page.getByRole("menuitem", { name: /^New computer/ }).click()
  const create = page.getByRole("dialog", { name: "New computer" })
  await create.getByLabel("Name").fill(name)
  const nested = create.getByRole("checkbox", {
    name: /Nested virtualization/,
  })
  await expect(nested).not.toBeChecked()
  await nested.click()
  const created = page.waitForRequest(
    (r) =>
      r.method() === "POST" &&
      new URL(r.url()).pathname === `/api/environments/${env}/sandboxes`
  )
  await create.getByRole("button", { name: "Create" }).click()
  expect((await created).postDataJSON()).toMatchObject({
    name,
    nestedVirt: true,
  })

  const screen = page.getByRole("region", { name: `${name}'s screen` })
  await expect(
    screen.getByRole("tablist", { name: `${name}'s screen` })
  ).toBeVisible()
  const details = await detailsOf(screen, name)
  await expect(details).toContainText("nested virtualization is on")

  await details
    .getByRole("region", { name: "Maintenance" })
    .getByRole("button", { name: "Rebase…" })
    .click()
  const dialog = page.getByRole("dialog", { name: `Rebase ${name}` })
  const keep = dialog.getByRole("checkbox", { name: /Nested virtualization/ })
  await expect(keep).toBeChecked()
  await keep.click()
  const rebased = page.waitForRequest(/\/rebase$/)
  await dialog.getByRole("button", { name: "Rebase", exact: true }).click()
  expect((await rebased).postDataJSON()).toMatchObject({ nestedVirt: false })
})
