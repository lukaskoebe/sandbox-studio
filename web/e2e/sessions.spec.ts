import { expect, request, test } from "@playwright/test"
import { logInTo, startStudio, studioPort } from "./studio"

// Browser sessions are rows (docs/design/remote-access.md, finding 2): logging out ends a
// cookie's copies too, and Sign out everywhere ends every session. A Studio of its own: the
// worker's shares one session between its tests.
test("logging out ends a copied cookie, and Sign out everywhere ends every browser session", async ({
  browser,
}, testInfo) => {
  test.setTimeout(90_000)
  const studio = await startStudio(studioPort(testInfo.parallelIndex * 2 + 1))
  const first = await browser.newContext({ baseURL: studio.url })
  const second = await browser.newContext({ baseURL: studio.url })
  const plain = await request.newContext({ baseURL: studio.url })
  const cli = await request.newContext({ baseURL: studio.url })
  const withCookie = (value: string) => ({
    headers: { Cookie: `studio_session=${value}` },
  })
  try {
    const env = await logInTo(studio, first)
    await logInTo(studio, second)

    // A copy of a session's cookie works until the session logs out.
    await logInTo(studio, cli)
    const cliCookie = (await cli.storageState()).cookies.find(
      (c) => c.name === "studio_session"
    )!
    expect(
      (
        await plain.get("/api/environments", withCookie(cliCookie.value))
      ).status()
    ).toBe(200)
    expect((await cli.post("/api/auth/logout")).status()).toBe(204)
    expect(
      (
        await plain.get("/api/environments", withCookie(cliCookie.value))
      ).status()
    ).toBe(401)

    // Settings → General lists the two browsers' sessions, and marks this one.
    const page = await first.newPage()
    await page.goto(`/e/${env}/settings/general`)
    const list = page.getByRole("list", { name: "Browser sessions" })
    await expect(list.getByRole("listitem")).toHaveCount(2)
    await expect(list.getByText("This one")).toHaveCount(1)
    await expect(list.getByRole("listitem").first()).toContainText(
      / · Chrome · signed in just now/
    )
    const other = await second.newPage()
    await other.goto(`/e/${env}`)
    await expect(
      other.getByRole("heading", { name: "Home", level: 1 })
    ).toBeVisible()
    const firstCookie = (await first.cookies()).find(
      (c) => c.name === "studio_session"
    )!

    // Sign out everywhere ends them all, this page's too.
    await page.getByRole("button", { name: "Sign out everywhere…" }).click()
    const dialog = page.getByRole("dialog")
    await expect(dialog).toContainText("Paired devices stay paired.")
    await dialog.getByRole("button", { name: "Sign out everywhere" }).click()
    await expect(
      page.getByRole("heading", { name: "Connect to Studio" })
    ).toBeVisible()
    await expect(page.getByText("You signed out everywhere.")).toBeVisible()
    // The other browser too, and a copy of a cookie.
    await other.reload()
    await expect(
      other.getByRole("heading", { name: "Connect to Studio" })
    ).toBeVisible()
    expect(
      (
        await plain.get("/api/environments", withCookie(firstCookie.value))
      ).status()
    ).toBe(401)

    // A new login link brings this browser back, with a new session.
    await page.goto("about:blank")
    await page.goto(await studio.loginURL())
    await expect(page).not.toHaveURL(/studio-login/)
    await page.goto(`/e/${env}/settings/general`)
    await expect(list.getByRole("listitem")).toHaveCount(1)
    await expect(list.getByText("This one")).toBeVisible()
  } finally {
    await first.close()
    await second.close()
    await plain.dispose()
    await cli.dispose()
    await studio.stop()
  }
})
