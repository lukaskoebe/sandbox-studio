import type { Locator, Page } from "@playwright/test"
import { expect, test, type Api } from "./fixtures"

// A phone's toasts leave when swiped up, or sideways as its own notifications do. The swipes
// are a finger's, through the browser's touch input, so its own handling of touches applies.

test.use({
  viewport: { width: 412, height: 915 },
  hasTouch: true,
  isMobile: true,
})

/** Shows a toast: Settings → General's Show tips again says so in one. */
async function showToast(page: Page, api: Api, env: string, toast: Locator) {
  await api.json("PUT", `/api/onboarding?env=${env}`, {
    seen: [],
    dismissed: true,
    tipsOff: true,
    notes: [],
  })
  await page.goto(`/e/${env}/settings/general`)
  await page.getByRole("button", { name: "Show tips again" }).click()
  await expect(toast).toHaveCount(1)
  await expect(toast).toHaveAttribute("data-mounted", "true")
  // Settled on top of the screen.
  await expect.poll(async () => (await toast.boundingBox())?.y).toBe(16)
  // A toast leaves by itself after a few seconds too: the root notes one a swipe sent off.
  await page.evaluate(() => {
    new MutationObserver((_, observer) => {
      if (!document.querySelector('[data-sonner-toast][data-swipe-out="true"]'))
        return
      document.documentElement.dataset.swipedOut = "true"
      observer.disconnect()
    }).observe(document.body, {
      attributes: true,
      subtree: true,
      attributeFilter: ["data-swipe-out"],
    })
  })
}

/**
 * Swipes a finger from the middle of target: first to start, a thumb's few pixels, then on by
 * `by` in ten steps, a frame apart.
 */
async function swipe(
  page: Page,
  target: Locator,
  start: [number, number],
  by: [number, number]
) {
  const box = (await target.boundingBox())!
  const x = box.x + box.width / 2
  const y = box.y + box.height / 2
  const cdp = await page.context().newCDPSession(page)
  const touch = (type: "touchStart" | "touchMove", dx: number, dy: number) =>
    cdp.send("Input.dispatchTouchEvent", {
      type,
      touchPoints: [{ x: x + dx, y: y + dy }],
    })
  await touch("touchStart", 0, 0)
  await touch("touchMove", ...start)
  for (let i = 1; i <= 10; i++) {
    await page.waitForTimeout(16)
    await touch(
      "touchMove",
      start[0] + (by[0] * i) / 10,
      start[1] + (by[1] * i) / 10
    )
  }
  await cdp.send("Input.dispatchTouchEvent", {
    type: "touchEnd",
    touchPoints: [],
  })
  await cdp.detach()
}

test("a phone's toast leaves when swiped up, though the thumb starts sideways, or sideways", async ({
  page,
  api,
  env,
}) => {
  const toast = page.locator("[data-sonner-toast]")
  const root = page.locator("html")

  // Up, from a start a few pixels to the side, as a thumb's is. Sonner took the swipe's way
  // from its first pixels, sideways, and the toast stayed.
  await showToast(page, api, env, toast)
  await expect(toast).toContainText("The tips show again")
  await swipe(page, toast, [3, -1], [0, -120])
  await expect(root).toHaveAttribute("data-swiped-out", "true")
  await expect(toast).toHaveCount(0)

  // Sideways, as a phone's own notifications go.
  await showToast(page, api, env, toast)
  await swipe(page, toast, [2, 0], [160, 0])
  await expect(root).toHaveAttribute("data-swiped-out", "true")
  await expect(toast).toHaveCount(0)

  // Down, into the page, it stays.
  await showToast(page, api, env, toast)
  await swipe(page, toast, [0, 2], [0, 120])
  await expect(toast).toHaveAttribute("data-swiping", "false")
  await expect(root).not.toHaveAttribute("data-swiped-out")
  await expect(toast).toHaveCount(1)
})
