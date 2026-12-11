import { addTeammate, expect, test } from "./fixtures"

// Settings → Diagnostics (docs/diagnostics.md): the host checks in a line, and a report that
// is anonymized before the user sees it and sent nowhere.

test("the host checks run again, and the report replaces names and paths", async ({
  page,
  api,
  env,
  studio,
}) => {
  const name = `Quillon${Math.random().toString(36).slice(2, 6)}`
  await addTeammate(api, env, name)

  await page.goto(`/e/${env}/settings/diagnostics`)
  const checks = page.getByRole("group", { name: "Checks on this machine" })
  await expect(checks).toContainText(/\d+ checks? passed/)
  const doctor = page.waitForResponse(
    (r) => r.url().endsWith("/api/system/doctor") && r.ok()
  )
  await checks.getByRole("button", { name: "Run again" }).click()
  await doctor

  const row = page.getByRole("region", { name: "Created report" })
  await page.getByRole("button", { name: "Create report" }).click()
  const report = row.getByLabel("Report text")
  await expect(report).toContainText("Sandbox Studio diagnostics report")
  const text = (await report.textContent()) ?? ""
  expect(text).toMatch(/Host checks: \d+ checks? passed/)
  expect(text).toMatch(/teammates \d+/)
  expect(text).toMatch(/Log: the last \d+ lines/)
  // Studio logs its data directory as it starts: the report has a stand-in for it.
  expect(text).not.toContain(studio.home)
  expect(text).toMatch(/<path-\d+>/)
  expect(text).not.toContain(name)
  await expect(row).toContainText(/things? replaced/)

  // Copy puts it on the clipboard as shown.
  await page.context().grantPermissions(["clipboard-read", "clipboard-write"])
  await row.getByRole("button", { name: "Copy" }).click()
  await expect(row.getByRole("button", { name: "Copied" })).toBeVisible()
  expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(text)

  // Save… downloads it as a text file.
  const download = page.waitForEvent("download")
  await row.getByRole("button", { name: "Save…" }).click()
  expect((await download).suggestedFilename()).toMatch(
    /^studio-diagnostics-\d{4}-\d{2}-\d{2}-\d{4}\.txt$/
  )
})
