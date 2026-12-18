import type { Page } from "@playwright/test"
import { addTeammate, expect, test } from "./fixtures"

// A teammate on a subscription can have a share of its week (docs/teammates.md#a-share-of-the-week):
// the field in its settings, kept across a reload, with what is known of the week under it.
test("a subscription teammate's settings take a share of the week", async ({
  page,
  api,
  env,
}, info) => {
  const existing = await api.json<{ id: string }[]>(
    "GET",
    `/api/environments/${env}/providers`
  )
  if (!existing?.length)
    await api.json("POST", `/api/environments/${env}/providers`, {
      name: "Anthropic",
      kind: "anthropic_api",
      apiKey: "sk-ant-e2e-fake",
    })
  const suffix = Math.random().toString(36).slice(2, 8)
  const provider = (await api.json<{ id: string }>(
    "POST",
    `/api/e2e/environments/${env}/legacy-claude`,
    { name: `Week Max ${suffix}` }
  ))!
  const name = `Weekly ${suffix} with a rather long name for its field`
  const id = await addTeammate(api, env, name, {
    providerId: provider.id,
    harness: "claude",
  })
  const shot = async (p: Page, what: string) => {
    const field = p.getByLabel("Share of the subscription's week, in percent")
    await field.scrollIntoViewIfNeeded()
    expect(
      await p.evaluate(
        () => document.documentElement.scrollWidth - window.innerWidth
      )
    ).toBeLessThanOrEqual(0)
    await p.screenshot({ path: info.outputPath(`${what}.png`) })
  }

  await page.goto(`/e/${env}/teammates/${id}?profile=settings&open=turns`)
  const share = page.getByLabel("Share of the subscription's week, in percent")
  await expect(share).toHaveValue("")
  await expect(page.getByLabel("This week")).toContainText(
    "not known until the subscription answers"
  )
  await share.fill("101")
  await expect(page.getByText("A whole number from 0 to 100.")).toBeVisible()
  // The settings save themselves.
  await share.fill("20")
  await expect
    .poll(
      async () =>
        (
          await api.json<{ weekShare: number }>(
            "GET",
            `/api/environments/${env}/teammates/${id}/turns`
          )
        )?.weekShare
    )
    .toBe(20)
  await page.reload()
  await expect(share).toHaveValue("20")
  await shot(page, "week-share")

  for (const [scheme, width, height] of [
    ["dark", 1280, 800],
    ["light", 390, 844],
  ] as const) {
    await page.emulateMedia({ colorScheme: scheme })
    await page.setViewportSize({ width, height })
    await shot(page, `week-share-${scheme}-${width}`)
  }
})
