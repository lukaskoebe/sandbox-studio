import { expect, test } from "@playwright/test"
import { startStudio, studioPort } from "./studio"

test("the guided setup walks its steps, with skips, to a first sandbox", async ({
  browser,
}, testInfo) => {
  // A Studio of its own, empty, as on a first start.
  const studio = await startStudio(studioPort(testInfo.parallelIndex * 2 + 1))
  const context = await browser.newContext({ baseURL: studio.url })
  try {
    const page = await context.newPage()
    await page.goto("about:blank")
    await page.goto(await studio.loginURL())
    await expect(page).toHaveURL(/\/setup$/)

    // Each step is a row; the open one shows its body and the buttons to move on.
    // A step's row is named by its title and state, after its number until done ("3 Teammate To do",
    // "Teammate Done").
    const row = (title: string) =>
      page.getByRole("button", { name: new RegExp(`^(\\d+ )?${title} `) })
    const open = (title: string) =>
      expect(row(title)).toHaveAttribute("aria-expanded", "true")
    const next = () => page.getByRole("button", { name: "Next", exact: true })

    // Host check: done where the checks pass, as on a machine with the runtime; where they fail,
    // the step waits for a skip.
    await expect(row("Host check")).toBeVisible()
    if ((await row("Host check").getAttribute("aria-expanded")) === "true")
      await page.getByRole("button", { name: "Skip", exact: true }).click()

    // AI provider: a Claude subscription comes first, then an API key, which this takes. The
    // fake key is never sent anywhere in the e2e build.
    await open("AI provider")
    await expect(
      page.getByRole("radio", { name: /^Claude subscription/ })
    ).toBeChecked()
    await expect(
      page.getByRole("button", { name: "Use my Claude subscription" })
    ).toBeVisible()
    await page.getByRole("radio", { name: /^Anthropic API key/ }).check()
    await page.getByRole("button", { name: "Add an API key…" }).click()
    const provider = page.getByRole("dialog", { name: "Add provider" })
    await provider.getByLabel("Name", { exact: true }).fill("Anthropic")
    await provider
      .getByLabel("API key", { exact: true })
      .fill("sk-ant-e2e-fake")
    await provider.getByRole("button", { name: "Add provider" }).click()
    await expect(provider).toBeHidden()
    await expect(page.getByText("Anthropic", { exact: true })).toBeVisible()
    let held = false
    await page.route(/\/teammates$/, async (route) => {
      if (!held && route.request().method() === "GET") {
        held = true
        await new Promise((r) => setTimeout(r, 1_000))
      }
      await route.continue()
    })
    await next().click()

    // Teammate: the provider brought no one. The step offers Iris on its usual model, and
    // Change picks another; Iris's settings then lead back to this step. A list of teammates that
    // takes its time holds the offer back, so its empty answer can't outlast the one added.
    await open("Teammate")
    await expect(page.getByText("Iris", { exact: true })).toBeVisible()
    await expect(
      page.getByText("Generalist engineer · Claude Code · claude-sonnet-5-5")
    ).toBeVisible()
    await page.getByRole("button", { name: "Change", exact: true }).click()
    await page.getByLabel("Model").click()
    await page.getByRole("option", { name: "claude-opus-5-5" }).first().click()
    await page.getByRole("button", { name: "Add Iris", exact: true }).click()
    await page.getByRole("link", { name: "Edit", exact: true }).click()
    await expect(page).toHaveURL(/\/teammates\/[^/?]+\?.*profile=settings/)
    await expect(page).toHaveURL(/[?&]from=setup/)
    await page.getByRole("link", { name: "Back to setup" }).click()
    await open("Teammate")
    await next().click()

    // Git: no forge yet, so leave it. Going Home in the middle shows where the setup stands,
    // and Continue opens it again on this step.
    await open("Git")
    await expect(page.getByText(/SSH agent/).first()).toBeVisible()
    await page.getByRole("link", { name: "Finish later" }).click()
    await expect(
      page.getByRole("heading", { name: "Home", level: 1 })
    ).toBeVisible()
    const card = page.getByRole("region", { name: "Finish setup" })
    await expect(card).toContainText("/6")
    await card.getByRole("link", { name: "Continue" }).click()
    await open("Git")
    await page.getByRole("button", { name: "Skip", exact: true }).click()

    // Network level: new environments start at Guarded; choosing Locked is saved as it is made.
    await open("Network level")
    await expect(
      page.getByRole("radio", { name: "Guarded", exact: true })
    ).toBeChecked()
    await expect(page.getByRole("link", { name: "Learn more" })).toBeVisible()
    await page.getByRole("radio", { name: "Locked", exact: true }).click()
    await expect(
      page.getByRole("radio", { name: "Locked", exact: true })
    ).toBeChecked()
    await next().click()

    // First sandbox: created by Iris, with its progress shown until it can be opened, on Iris's
    // page.
    await open("First computer")
    await page.getByLabel("Name", { exact: true }).fill("first")
    await page.getByRole("button", { name: "Create computer" }).click()
    await expect(page.getByRole("link", { name: "Open computer" })).toBeVisible(
      {
        timeout: 30_000,
      }
    )
    await page.getByRole("link", { name: "Open computer" }).click()
    await expect(page).toHaveURL(/\/teammates\/[^/?]+\?.*computer=/)
    await expect(
      page.getByRole("region", { name: "first's screen" })
    ).toBeVisible()
    await page.getByRole("link", { name: "Back to setup" }).click()
    await open("First computer")

    // Every step is done or skipped now, so the setup is complete and Home has no card.
    await page.goto("/")
    await expect(
      page.getByRole("heading", { name: "Home", level: 1 })
    ).toBeVisible()
    await expect(
      page.getByRole("region", { name: "Finish setup" })
    ).toBeHidden()
    // The sidebar lists Iris, who has a computer now.
    const iris = page
      .locator('[data-sidebar="sidebar"]')
      .getByRole("link", { name: /^Iris/ })
    await expect(iris).toBeVisible()
    await expect(iris).not.toContainText("no computer")
  } finally {
    await context.close()
    await studio.stop()
  }
})
