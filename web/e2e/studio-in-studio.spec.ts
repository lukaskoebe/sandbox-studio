import type { Frame } from "@playwright/test"
import { expect, sandboxName, test } from "./fixtures"
import { startStudio, studioPort } from "./studio"

// A Studio that runs in a computer (internal/inner): its login link opens as a preview, in the
// chat's panel and in a tab, and the outer Studio's own login stays.
test("a Studio in a computer opens and signs in through its preview", async ({
  page,
  context,
  api,
  env,
  studio,
}, testInfo) => {
  const port = studioPort(testInfo.parallelIndex * 2 + 1)
  const inner = await startStudio(port, { inner: true })
  try {
    const id = await api.createSandbox(sandboxName("inner"))
    await api.guestReady(id)
    await api.json("PUT", `/api/e2e/sandboxes/${id}/forward`, { port })
    // What the chat does with a link to localhost: the path, its fragment included.
    const open = async (embed: boolean) => {
      const link = new URL(await inner.loginURL())
      const query = new URLSearchParams({ path: `/${link.hash}` })
      if (embed) query.set("embed", "true")
      return (await api.json<{ url: string }>(
        "POST",
        `/api/environments/${env}/sandboxes/${id}/previews/${port}/open?${query}`
      ))!.url
    }

    // In a frame of the outer Studio, as the preview panel shows it.
    await page.goto(studio.url)
    const framed = await open(true)
    await page.evaluate((src) => {
      const f = document.createElement("iframe")
      f.src = src
      f.id = "inner"
      f.style.cssText =
        "position:fixed;inset:0;width:100%;height:100%;z-index:99"
      document.body.append(f)
    }, framed)
    const origin = `http://${port}-${id}.localhost:${new URL(studio.url).port}`
    // Whether the inner API answers a page, writes included.
    const asked = (f: Frame | undefined) =>
      f
        ?.evaluate(async () => {
          const envs = await fetch("/api/environments")
          if (!envs.ok) return [envs.status, false]
          const [first] = (await envs.json()) as { id: string }[]
          const setup = await fetch(`/api/setup?env=${first.id}`, {
            method: "PUT",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ steps: {}, dismissed: true }),
          })
          return [envs.status, setup.ok]
        })
        // The page may still be on its way.
        .catch(() => undefined)
    await expect
      .poll(() => asked(page.frames().find((f) => f.url().startsWith(origin))))
      .toEqual([200, true])
    await page.screenshot({ path: testInfo.outputPath("framed.png") })

    // In a tab of its own, after a reload too.
    const tab = await context.newPage()
    await tab.goto(await open(false))
    await expect(tab).toHaveURL(new RegExp(`^${origin}/`))
    await expect.poll(() => asked(tab.mainFrame())).toEqual([200, true])
    await tab.reload()
    await expect.poll(() => asked(tab.mainFrame())).toEqual([200, true])
    await tab.screenshot({ path: testInfo.outputPath("tab.png") })
    expect((await context.cookies(studio.url)).map((c) => c.name)).toContain(
      "studio_session"
    )
    expect(
      (await context.request.get(`${studio.url}/api/environments`)).ok()
    ).toBe(true)
  } finally {
    await inner.stop()
  }
})
