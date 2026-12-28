import type { Page } from "@playwright/test"

import { addTeammate, expect, sandboxName, test, type Api } from "./fixtures"

// The fake upstream stands in for npm and GitHub: Claude Code 2.1.340 and OpenCode 2.5.0 came out
// three days ago, OpenCode 2.6.0 an hour ago. This build's Studio looks for releases only once a
// mode is set, and then looks at the computers twice a second (cmd/studio/runtime_e2e.go).
const updates = "/api/system/harness-updates"

const setMode = (api: Api, mode: "off" | "tell" | "install") =>
  api.json("PUT", updates, { mode })

/** Pictures of the page wide in light and dark, and on a phone, where nothing overflows. */
async function look(page: Page, name: string, phone = true) {
  for (const [width, scheme] of [
    [390, "dark"],
    [1280, "dark"],
    [1280, "light"],
  ] as const) {
    // A phone's layout takes the place of the page, and of a dialog on it.
    if (width === 390 && !phone) continue
    await page.emulateMedia({ colorScheme: scheme })
    await page.setViewportSize({ width, height: 800 })
    await expect
      .poll(() =>
        page.evaluate(
          () =>
            document.documentElement.scrollWidth -
            document.documentElement.clientWidth
        )
      )
      .toBeLessThanOrEqual(0)
    await page.screenshot({
      path: test.info().outputPath(`${name}-${width}-${scheme}.png`),
      animations: "disabled",
    })
  }
}

/** A teammate on an Anthropic key, whose provider is named as other specs name theirs. */
async function agent(api: Api, env: string, harness: string) {
  const path = `/api/environments/${env}/providers`
  const providers = await api.json<{ id: string; kind: string }[]>("GET", path)
  const provider =
    providers?.find((p) => p.kind === "anthropic_api") ??
    (await api.json<{ id: string }>("POST", path, {
      name: "Anthropic",
      kind: "anthropic_api",
      apiKey: "sk-ant-e2e-fake",
    }))!
  return addTeammate(api, env, `Vera ${sandboxName("")}`, {
    harness,
    providerId: provider.id,
  })
}

// The mode is Studio's, which later specs on this worker share: Home would tell them too.
test.afterEach(({ api }) => setMode(api, "off"))

test("coding agents: Studio tells of a new version, keeps one, and installs it when idle", async ({
  page,
  api,
  env,
}) => {
  test.slow() // computers of other specs may be updated first, one at a time
  const teammate = await agent(api, env, "claude")
  const name = sandboxName("agents")
  const id = await api.createSandbox(name, teammate)
  await api.guestReady(id)

  await page.goto(`/e/${env}/settings/general`)
  const row = page.getByRole("group", { name: "Update coding agents" })
  const select = row.getByRole("combobox", { name: "Update coding agents" })
  await select.click()
  await page.getByRole("option", { name: "Tell me" }).click()
  await expect(select).toContainText("Tell me")
  await expect(row).toContainText("Claude Code 2.1.340", { timeout: 15_000 })
  const line = row.getByRole("listitem").filter({ hasText: name })
  await expect(line).toContainText("Claude Code 2.1.325", { timeout: 15_000 })

  await line.scrollIntoViewIfNeeded()
  await look(page, "updates-settings")

  // Home has a line about it until it's dismissed.
  await page.goto(`/e/${env}`)
  const release = page.getByRole("region", { name: "Claude Code release" })
  await expect(release).toContainText("2.1.340 is out")
  // It names three computers at most, those of other specs among them.
  await expect(
    release.getByRole("link", {
      name: new RegExp(`^(${name}|\\d+ more)$`),
    })
  ).toBeVisible()
  await look(page, "updates-home")
  await release.getByRole("button", { name: "Dismiss" }).click()
  await expect(release).toBeHidden()

  // The computer keeps its version, also with Studio installing.
  await page.goto(`/e/${env}/sandboxes/${id}`)
  const screen = page.getByRole("region", { name: `${name}'s screen` })
  await screen.getByRole("tab", { name: "Details" }).click()
  const harnesses = screen.getByRole("list", { name: "Harnesses" })
  await expect(harnesses).toContainText("2.1.340 is out.", { timeout: 15_000 })
  await screen.getByRole("button", { name: "Update Claude Code…" }).click()
  const dialog = page.getByRole("alertdialog", {
    name: `Update Claude Code on ${name}?`,
  })
  const keep = dialog.getByRole("switch", { name: "Keep this version" })
  await keep.click()
  await expect(keep).toBeChecked()
  await look(page, "updates-dialog", false)
  await dialog.getByRole("button", { name: "Cancel" }).click()
  await expect(harnesses).toContainText("This computer keeps its version.")
  await setMode(api, "install")
  const state = async () =>
    (await api.json<{
      computers: { sandboxId: string; state: string; version?: string }[]
    }>("GET", updates))!.computers.find((c) => c.sandboxId === id)
  await expect
    .poll(async () => (await state())?.state, { timeout: 15_000 })
    .toBe("kept")

  // No longer kept, it is updated by itself, and nothing asked for an approval.
  await screen.getByRole("button", { name: "Update Claude Code…" }).click()
  await keep.click()
  await expect(keep).not.toBeChecked()
  await dialog.getByRole("button", { name: "Cancel" }).click()
  await expect
    .poll(async () => (await state())?.version, { timeout: 45_000 })
    .toBe("2.1.340")
  await page.reload()
  await screen.getByRole("tab", { name: "Details" }).click()
  await expect(harnesses).toContainText("Claude Code2.1.340", {
    timeout: 15_000,
  })
})

test("coding agents: a version that doesn't work is put back, and Home says so", async ({
  page,
  api,
  env,
}) => {
  const teammate = await agent(api, env, "opencode")
  const name = sandboxName("broken")
  const id = await api.createSandbox(name, teammate)
  await api.guestReady(id)
  await api.json("PUT", `/api/e2e/sandboxes/${id}/tools`, {
    tools: {
      keeps: true,
      broken: "2.5.0",
      harnesses: [{ harness: "opencode", version: "2.4.5" }],
      mise: [],
    },
  })
  await setMode(api, "install")
  await page.goto(`/e/${env}`)
  const failed = page.getByRole("region", { name: "OpenCode update" })
  await expect(failed).toContainText(
    `OpenCode 2.5.0 didn't work on ${name}, so Studio put 2.4.5 back and skips this version.`,
    { timeout: 45_000 }
  )
  await look(page, "updates-failed")
  const tools = (await api.json<{
    harnesses: { harness: string; version: string }[]
  }>("GET", `/api/environments/${env}/sandboxes/${id}/tools`))!
  expect(tools.harnesses[0].version).toBe("2.4.5")
  await failed.getByRole("button", { name: "Dismiss" }).click()
  await expect(failed).toBeHidden()
})

test("a computer gets any exact version from its Tools", async ({
  page,
  api,
  env,
}) => {
  const name = sandboxName("version")
  const id = await api.createSandbox(name)
  await page.goto(`/e/${env}/sandboxes/${id}`)
  const screen = page.getByRole("region", { name: `${name}'s screen` })
  await screen.getByRole("tab", { name: "Details" }).click()
  await screen
    .getByRole("button", { name: "Update Codex…" })
    .click({ timeout: 15_000 })
  const dialog = page.getByRole("alertdialog", {
    name: `Update Codex on ${name}?`,
  })
  const version = dialog.getByRole("textbox", { name: "Another version" })
  await version.fill("latest")
  await expect(
    dialog.getByRole("button", { name: "Install latest" })
  ).toBeDisabled()
  await version.fill("0.161.0")
  await dialog.getByRole("button", { name: "Install 0.161.0" }).click()
  await expect(screen.getByRole("list", { name: "Harnesses" })).toContainText(
    "Codex0.161.0"
  )
})
