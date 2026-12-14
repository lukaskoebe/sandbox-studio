import { expect, request, test } from "@playwright/test"
import { shoot } from "./fixtures"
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

    // A login link opened again in a browser with a session replaces it: no third row.
    await logInTo(studio, first)
    // A command line program's session, named as one, and a third browser's.
    const curl = await request.newContext({
      baseURL: studio.url,
      userAgent: "curl/8.5.0",
    })
    await logInTo(studio, curl)
    const third = await browser.newContext({ baseURL: studio.url })
    await logInTo(studio, third)

    // Settings → General lists the sessions, this browser's first and marked, the others by
    // their last use, each with Sign out.
    const page = await first.newPage()
    await page.goto(`/e/${env}/settings/general`)
    const list = page.getByRole("list", { name: "Browser sessions" })
    await expect(list.getByRole("listitem")).toHaveCount(4)
    await expect(list.getByText("This browser")).toHaveCount(1)
    await expect(list.getByRole("listitem").first()).toContainText(
      /Chrome\s*This browser\s*signed in just now/
    )
    await expect(list.getByRole("listitem").first()).not.toContainText(
      "Sign out"
    )
    await expect(list.getByRole("listitem").nth(1)).toContainText(
      "last used just now"
    )
    await expect(list).toContainText("Command line · curl")
    await shoot(page, "browser-sessions", async () => {
      await list.scrollIntoViewIfNeeded()
    })

    // Sign out on a row ends that session only.
    await list
      .getByRole("listitem")
      .filter({ hasText: "Command line · curl" })
      .getByRole("button", { name: /^Sign out / })
      .click()
    await expect(list.getByRole("listitem")).toHaveCount(3)
    expect((await curl.get("/api/environments")).status()).toBe(401)
    expect((await third.request.get("/api/environments")).status()).toBe(200)
    await curl.dispose()
    await third.close()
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
      page.getByRole("heading", { name: "Your login ended" })
    ).toBeVisible()
    await expect(
      page.getByText("You signed out everywhere, this browser too.")
    ).toBeVisible()
    // The other browser too, which is told why, and a copy of a cookie.
    await other.reload()
    await expect(
      other.getByRole("heading", { name: "Your login ended" })
    ).toBeVisible()
    await expect(
      other.getByText("It was signed out, as Sign out everywhere does.")
    ).toBeVisible()
    const copied = await plain.get(
      "/api/environments",
      withCookie(firstCookie.value)
    )
    expect(copied.status()).toBe(401)
    expect(((await copied.json()) as { ended?: string }).ended).toBe(
      "signed-out"
    )

    // A new login link brings this browser back, with a new session.
    await page.goto("about:blank")
    await page.goto(await studio.loginURL())
    await expect(page).not.toHaveURL(/studio-login/)
    await page.goto(`/e/${env}/settings/general`)
    await expect(list.getByRole("listitem")).toHaveCount(1)
    await expect(list.getByText("This browser")).toBeVisible()
  } finally {
    await first.close()
    await second.close()
    await plain.dispose()
    await cli.dispose()
    await studio.stop()
  }
})

// A browser that never logged in is greeted; one whose login ended is told so, and why
// (internal/webauth endedReason), with the way back in.
test("the login page tells a browser that never logged in from one whose login ended", async ({
  browser,
}, testInfo) => {
  test.setTimeout(90_000)
  const studio = await startStudio(studioPort(testInfo.parallelIndex * 2 + 1))
  const ctx = await browser.newContext({ baseURL: studio.url })
  const status = "**/api/auth/status"
  const gone = [
    { name: "studio_session", value: "gone.secret", url: studio.url },
  ]
  try {
    const page = await ctx.newPage()
    await page.goto("/")
    await expect(
      page.getByRole("heading", { name: "Connect to Studio" })
    ).toBeVisible()
    await page.getByRole("button", { name: "Retry status" }).click()
    await expect(
      page.getByText("This browser isn't logged in to Studio yet.")
    ).toBeVisible()

    // Logged in once, then its cookie went, as when the browser drops one that ran out.
    const env = await logInTo(studio, ctx)
    await page.goto(`/e/${env}`)
    await expect(
      page.getByRole("heading", { name: "Home", level: 1 })
    ).toBeVisible()
    await ctx.clearCookies()
    await page.reload()
    await expect(
      page.getByRole("heading", { name: "Your login ended" })
    ).toBeVisible()
    await expect(
      page.getByText("Logins last 30 days, or until they're signed out.")
    ).toBeVisible()
    await expect(page.getByText("To log in again, run")).toContainText(
      "studio login-url"
    )

    // A cookie that names no session: it was signed out.
    await ctx.addCookies(gone)
    await page.reload()
    await expect(
      page.getByText("It was signed out, as Sign out everywhere does.")
    ).toBeVisible()
    await page.getByRole("button", { name: "Retry status" }).click()
    await expect(
      page.getByText("This browser is still logged out.")
    ).toBeVisible()

    // A login from before sessions were kept in a table, which Studio recognizes by its
    // signature (internal/webauth): the page only needs its answer.
    await page.route(status, (route) =>
      route.fulfill({
        json: { authenticated: false, tier: "local", ended: "update" },
      })
    )
    await page.reload()
    await expect(
      page.getByText(
        "Studio was updated, and the update ended the logins from before it."
      )
    ).toBeVisible()
    await page.unroute(status)

    // While a page is open, a 401 shows the same, once Studio says why.
    await ctx.clearCookies()
    await logInTo(studio, ctx)
    await page.goto(`/e/${env}`)
    await expect(
      page.getByRole("heading", { name: "Home", level: 1 })
    ).toBeVisible()
    await ctx.clearCookies()
    await ctx.addCookies(gone)
    await page.evaluate(() =>
      window.dispatchEvent(new Event("studio-auth-expired"))
    )
    await expect(
      page.getByRole("heading", { name: "Your login ended" })
    ).toBeVisible()
    await expect(
      page.getByText("It was signed out, as Sign out everywhere does.")
    ).toBeVisible()
    // The 401s of requests still under way after Studio's answer keep it.
    await page.evaluate(() =>
      window.dispatchEvent(new Event("studio-auth-expired"))
    )
    await expect(
      page.getByText("It was signed out, as Sign out everywhere does.")
    ).toBeVisible()
    await expect(
      page.getByText("Logins last 30 days, or until they're signed out.")
    ).toHaveCount(0)
  } finally {
    await ctx.close()
    await studio.stop()
  }
})
