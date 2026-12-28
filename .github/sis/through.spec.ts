import { test as base, expect } from "@playwright/test"

const test = base.extend({
  // eslint-disable-next-line no-empty-pattern
  storageState: async ({}, use) =>
    use(JSON.parse(process.env.STUDIO_LIVE_STATE ?? "{}")),
})

test("the inner Studio, its computers' preview and its artifacts through the connection", async ({ page, baseURL }) => {
  const port = new URL(baseURL!).port
  await page.goto("/studios/dev")
  await expect(page).toHaveURL(new RegExp(`^http://studio-dev.localhost:${port}/`))
  const call = (method: string, path: string, body?: unknown) =>
    page.evaluate(async ([m, p, b]) => {
      const r = await fetch(p, { method: m, headers: { "Content-Type": "application/json" }, body: b || undefined })
      const t = await r.text()
      if (!r.ok) throw new Error(`${m} ${p}: ${r.status} ${t}`)
      return t ? JSON.parse(t) : undefined
    }, [method, path, body === undefined ? "" : JSON.stringify(body)] as const)
  const env = (await call("GET", "/api/environments"))[0].id
  const sb = await call("POST", `/api/environments/${env}/sandboxes`, { name: `inner${Date.now() % 1000}` })
  await expect.poll(async () => (await call("GET", `/api/environments/${env}/sandboxes/${sb.id}`)).status, { timeout: 60_000 }).toBe("running")
  await page.screenshot({ path: `${process.env.OUT}/through.png` })
  const { url } = await call("POST", `/api/environments/${env}/sandboxes/${sb.id}/previews/3000/open`)
  console.log("preview at", new URL(url).origin)
  await page.goto(url)
  await expect(page.getByText(/Preview of sandbox/)).toBeVisible()
  await page.screenshot({ path: `${process.env.OUT}/through-preview.png` })
})
