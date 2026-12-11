import type { Locator, Page } from "@playwright/test"
import { addTeammate, expect, sandboxName, test, type Api } from "./fixtures"

// The browser window's view fits the frame into the room it has, so it never scrolls: not
// while watching, not with the keyboard controls under the frame while driving, and not once
// the wheel is handed back, on the teammate's screen and on a phone's, which opens over the
// conversation.

/** A teammate with a sandbox and a running browser on the login page. */
async function running(api: Api, env: string) {
  // A long name makes the toolbar's words as wide as they get.
  const name = `Maximiliane-Theodora von Hohenzollern ${Math.random().toString(36).slice(2, 6)}`
  const tm = await addTeammate(api, env, name)
  await api.createSandbox(sandboxName("layout"), tm)
  const base = `/api/environments/${env}/teammates/${tm}/browser`
  await api.startBrowser(base)
  return { name, tm }
}

/** How far the view's content reaches past its box, across and down. */
function overflow(view: Locator) {
  return view.evaluate((el) => ({
    x: el.scrollWidth - el.clientWidth,
    y: el.scrollHeight - el.clientHeight,
  }))
}

/**
 * Takes the wheel, opens the keyboard controls and hands back, checking after each step,
 * once the view has settled, that the view can't scroll. A phone shows the controls from the
 * start.
 */
async function takeAndHandBack(
  page: Page,
  within: Locator,
  name: string,
  phone = false
) {
  const view = within.getByTestId("browser-view")
  const settled = async (step: string) => {
    // The controls' height is measured after they render, and the frame fits itself to it.
    await page.waitForTimeout(400)
    expect(await overflow(view), step).toEqual({ x: 0, y: 0 })
  }
  await expect(within.getByLabel("Live view of the browser")).toBeVisible()
  await settled("watching")
  const address = within.getByLabel("Browser address")
  expect((await address.boundingBox())!.width).toBeGreaterThan(60)

  await address.fill("https://example.com/login")
  await address.press("Enter")
  // The long name truncates: Hand back stays inside its chip, and the address keeps its room,
  // the most in a wide window.
  const chip = within.getByTitle(/^You're driving/)
  await expect(chip).toBeVisible()
  await expect(chip.getByRole("button", { name: /^Hand back/ })).toBeVisible()
  expect(await chip.evaluate((el) => el.scrollWidth - el.clientWidth)).toBe(0)
  expect((await address.boundingBox())!.width).toBeGreaterThan(
    phone ? 30 : page.viewportSize()!.width >= 1280 ? 120 : 60
  )
  if (!phone) {
    await expect(
      within.getByRole("button", { name: "Keyboard controls" })
    ).toBeVisible()
    await settled("driving")
    await within.getByRole("button", { name: "Keyboard controls" }).click()
  }
  await expect(
    within.getByRole("group", { name: "Remote browser keyboard controls" })
  ).toBeVisible()
  await settled("driving with the keyboard controls open")

  await within.getByRole("button", { name: `Hand back to ${name}` }).click()
  await expect(
    within.getByTitle(`${name} isn't using the browser`)
  ).toBeVisible()
  await expect(
    within.getByRole("button", { name: /Keyboard controls/ })
  ).toHaveCount(0)
  await settled("handed back")

  // The hint about notes shows on hover; the canvas itself takes no pointer while watching,
  // and the toolbar offers the wheel.
  const box = (await within
    .getByLabel("Live view of the browser")
    .boundingBox())!
  await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2)
  await expect(
    within.getByText(`Right-click to add a note for ${name}`)
  ).toBeVisible()
  await expect(
    within.getByRole("button", { name: "Take the wheel" })
  ).toBeVisible()
  await settled("hovered after handing back")
}

const windows = [
  { width: 1280, height: 800 },
  { width: 1600, height: 1000 },
  { width: 1100, height: 640 },
  { width: 900, height: 1000 },
  // Narrower than a tablet, but with a keyboard and a mouse: the keys stay behind the toggle.
  { width: 700, height: 900 },
]

for (const size of windows) {
  test.describe(`a ${size.width}×${size.height} window`, () => {
    test.use({ viewport: size })

    test("the screen's browser view never scrolls", async ({
      page,
      api,
      env,
    }) => {
      const { name, tm } = await running(api, env)
      await page.goto(`/e/${env}/teammates/${tm}?tab=browser`)
      await takeAndHandBack(page, page.locator("main"), name)
    })
  })
}

test.describe("a phone", () => {
  test.use({
    viewport: { width: 390, height: 844 },
    hasTouch: true,
    isMobile: true,
  })

  test("the screen's browser view never scrolls", async ({
    page,
    api,
    env,
  }) => {
    const { name, tm } = await running(api, env)
    await page.goto(`/e/${env}/teammates/${tm}?tab=browser`)
    await takeAndHandBack(page, page.locator("main"), name, true)
  })
})
