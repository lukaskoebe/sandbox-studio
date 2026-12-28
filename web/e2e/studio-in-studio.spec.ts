import { request as requests, type Frame } from "@playwright/test"
import { addTeammate, Api, expect, sandboxName, test } from "./fixtures"
import { logInTo, startStudio, studioPort } from "./studio"

// A Studio that runs in a computer (internal/inner): its login link opens as a preview, in the
// chat's panel and in a tab, its artifacts show in both, and the outer Studio's own login stays.
test("a Studio in a computer opens and signs in through its preview", async ({
  page,
  context,
  api,
  env,
  studio,
}, testInfo) => {
  const port = studioPort(testInfo.parallelIndex * 2 + 1)
  const inner = await startStudio(port, { inner: true })
  const innerRequest = await requests.newContext({ baseURL: inner.url })
  try {
    // A page that a teammate of the inner Studio made.
    const innerEnv = await logInTo(inner, innerRequest)
    const innerAPI = new Api(innerRequest, innerEnv)
    const tm = await addTeammate(innerAPI, innerEnv, "Iris", {
      gitName: "Iris",
      gitEmail: "iris@sandbox.test",
    })
    const pages = await innerAPI.createSandbox(sandboxName("pages"), tm)
    await innerAPI.guestReady(pages)
    await innerAPI.json(
      "PUT",
      `/api/environments/${innerEnv}/teammates/${tm}/repository`,
      { on: true }
    )
    const pushed = await innerAPI.push(pages, {
      url: "https://git.studio.internal/studio/teammate.git",
      file: "projects/hello/index.html",
      content: "<!doctype html><title>Hello</title><h1>Hello from inside</h1>",
      message: "A page",
    })
    expect(pushed.error, pushed.output).toBeUndefined()
    const artifact = `/e/${innerEnv}/teammates/${tm}?tab=artifacts&artifact=${encodeURIComponent("projects/hello/index.html")}`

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
    const framedStudio = () =>
      page
        .frames()
        .find(
          (f) =>
            f.url().startsWith(origin) && f.parentFrame() === page.mainFrame()
        )
    await expect.poll(() => asked(framedStudio())).toEqual([200, true])
    await framedStudio()!.goto(`${origin}${artifact}`)
    await expect(
      page
        .frameLocator("#inner")
        .frameLocator('iframe[title="Hello"]')
        .getByText("Hello from inside")
    ).toBeVisible()
    await page.screenshot({ path: testInfo.outputPath("framed.png") })

    // In a tab of its own, after a reload too.
    const tab = await context.newPage()
    await tab.goto(await open(false))
    await expect(tab).toHaveURL(new RegExp(`^${origin}/`))
    await expect.poll(() => asked(tab.mainFrame())).toEqual([200, true])
    await tab.reload()
    await expect.poll(() => asked(tab.mainFrame())).toEqual([200, true])
    await tab.goto(`${origin}${artifact}`)
    await expect(
      tab.frameLocator('iframe[title="Hello"]').getByText("Hello from inside")
    ).toBeVisible()
    await tab.screenshot({ path: testInfo.outputPath("tab.png") })
    expect((await context.cookies(studio.url)).map((c) => c.name)).toContain(
      "studio_session"
    )
    expect(
      (await context.request.get(`${studio.url}/api/environments`)).ok()
    ).toBe(true)
  } finally {
    await innerRequest.dispose()
    await inner.stop()
  }
})
