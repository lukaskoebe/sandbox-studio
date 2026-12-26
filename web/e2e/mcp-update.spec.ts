import { expect, sandboxName, test } from "./fixtures"

// A package server moves to another version in place (docs/mcp.md#updates). The fake npm's
// packages ending in -outdated have 1.1.0 as their latest, and version 6.6.6 of any fails to
// install (internal/e2e/index.go, broker.go).

type Server = {
  id: string
  slug: string
  status: string
  assignAll: boolean
  install?: { version: string; path?: string }
}

test("a package server is updated in place, and goes back when a version fails", async ({
  page,
  api,
  env,
}, info) => {
  test.setTimeout(120_000)
  const slug = sandboxName("update")
  const made = (await api.json<Server>("POST", `/api/environments/${env}/mcp`, {
    json: JSON.stringify({
      mcpServers: {
        tracker: {
          command: "npx",
          args: ["-y", `@acme/${slug}-outdated@1.0.0`],
          env: { TRACKER_TOKEN: "" },
        },
      },
    }),
    slug,
    values: { TRACKER_TOKEN: "update-key-1" },
    assignAll: true,
  }))!
  await page.goto(`/e/${env}/settings/mcp/${made.id}`)
  await page.getByRole("tab", { name: "Runtime" }).click()
  const status = page.getByTestId("server-status")
  await expect(status).toContainText("Ready", { timeout: 30_000 })
  const install = page.getByRole("region", { name: "Install" })

  // The newest is shown beside the version it runs, and nothing changes before Update.
  await install.getByRole("button", { name: "Check for updates" }).click()
  const found = install.getByRole("group", { name: "Update" })
  await expect(found).toContainText("A newer version is available.")
  await expect(found).toContainText("1.0.0")
  await expect(found).toContainText("1.1.0")
  for (const [scheme, width] of [
    ["light", 1280],
    ["dark", 1280],
    ["light", 390],
  ] as const) {
    await page.emulateMedia({ colorScheme: scheme })
    await page.setViewportSize({ width, height: 900 })
    await found.scrollIntoViewIfNeeded()
    expect(
      await page.evaluate(
        () => document.documentElement.scrollWidth - window.innerWidth
      )
    ).toBeLessThanOrEqual(0)
    await page.screenshot({
      path: info.outputPath(`update-${scheme}-${width}.png`),
    })
  }
  await page.emulateMedia({ colorScheme: "light" })
  await page.setViewportSize({ width: 1280, height: 800 })
  await found.getByRole("button", { name: "Update", exact: true }).click()
  await expect(found).toHaveCount(0)
  await expect(install).toContainText(`@acme/${slug}-outdated 1.1.0`, {
    timeout: 30_000,
  })
  await expect(status).toContainText("Ready", { timeout: 30_000 })
  await expect(install).toContainText("TRACKER_TOKEN=****")
  await install.getByRole("button", { name: "Check for updates" }).click()
  await expect(install.getByRole("status")).toContainText(
    "No newer version: the server runs 1.1.0"
  )

  // A version that fails to install: the server runs the one before again, and says so.
  await install.getByRole("button", { name: "Choose a version" }).click()
  await install.getByLabel("Version", { exact: true }).fill("6.6.6")
  await install.getByRole("button", { name: "Look it up" }).click()
  await found.getByRole("button", { name: "Update", exact: true }).click()
  const problem = page
    .getByText(
      `The update to @acme/${slug}-outdated 6.6.6 failed, and the server runs @acme/${slug}-outdated 1.1.0 again`
    )
    .first()
  await expect(problem).toBeVisible({ timeout: 30_000 })
  await problem.scrollIntoViewIfNeeded()
  await page.screenshot({ path: info.outputPath("update-failed.png") })
  const now = (await api.json<Server>(
    "GET",
    `/api/environments/${env}/mcp/${made.id}`
  ))!
  expect(now.install?.version).toBe("1.1.0")
  expect(now.install?.path).toBeTruthy()
  expect(now.assignAll).toBe(true)

  // Reinstalling it clears the note. An older version is one the user chooses.
  await install.getByRole("button", { name: "Reinstall" }).click()
  await expect(status).toContainText("Ready", { timeout: 30_000 })
  await install.getByRole("button", { name: "Choose a version" }).click()
  await install.getByLabel("Version", { exact: true }).fill("1.0.0")
  await install.getByRole("button", { name: "Look it up" }).click()
  await expect(found).toContainText("This is an older version")
  await found.getByRole("button", { name: "Change to 1.0.0" }).click()
  await expect(install).toContainText(`@acme/${slug}-outdated 1.0.0`, {
    timeout: 30_000,
  })
  await api.json("DELETE", `/api/environments/${env}/mcp/${made.id}`)
})
