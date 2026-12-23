import { devices, type Page } from "@playwright/test"
import { expect, sandboxName, test } from "./fixtures"
import { launchPhone, pair, pairingCode, turnOn } from "./remote-phone"

// Previews on a paired phone (docs/design/apps.md, "Previews"): off until the host turns them on,
// then each in a tab of its own, at the computer's address on a port of its own.

async function picture(page: Page, name: string) {
  for (const scheme of ["light", "dark"] as const) {
    await page.emulateMedia({ colorScheme: scheme })
    await page.waitForTimeout(400)
    await page.screenshot({
      path: test.info().outputPath(`previews-${name}-${scheme}.png`),
    })
  }
  await page.emulateMedia({ colorScheme: "light" })
}

test("previews open on a paired phone once the host lets them", async ({
  page,
  api,
  env,
  studio,
}) => {
  test.setTimeout(120_000)
  await api.json("PUT", "/api/system/previews", { enabled: true })
  const id = await api.createSandbox(sandboxName("phone-preview"))
  await api.guestReady(id)
  await api.json("PUT", `/api/e2e/sandboxes/${id}/ports`, {
    ports: [3000, 5173],
  })
  const origin = await turnOn(page, env, Number(new URL(studio.url).port) + 3)
  const code = await pairingCode(page)
  const phoneBrowser = await launchPhone()
  try {
    const context = await phoneBrowser.newContext({
      ...devices["iPhone 13"],
      ignoreHTTPSErrors: true,
    })
    const phone = await context.newPage()
    await pair(page, phone, origin, code, "Nora's test phone")
    await phone.getByRole("button", { name: "Not now" }).click()
    await expect(phone).toHaveURL(new RegExp(`^${origin}/e/${env}`))

    // Off: the phone says where the switch is, and can't turn it itself.
    const tab = `${origin}/e/${env}/sandboxes/${id}?tab=preview&port=3000`
    await phone.goto(tab)
    const open = phone.getByRole("button", { name: "Open in new tab" })
    await expect(open).toBeDisabled()
    await expect(
      phone.getByText("turn on “Open previews on your devices”")
    ).toBeVisible()
    await picture(phone, "phone-off")
    const ask = (path: string, method: string, body?: string) =>
      phone.evaluate(
        async (r) => {
          const got = await fetch(r.path, {
            method: r.method,
            headers: { "Content-Type": "application/json" },
            body: r.body,
          })
          return got.status
        },
        { path, method, body }
      )
    const login = `/api/environments/${env}/sandboxes/${id}/previews/3000/device-login`
    expect(await ask(login, "POST")).toBe(409)
    expect(await ask("/api/remote/previews", "PUT", '{"on":true}')).toBe(403)

    // The host turns them on.
    const toggle = page.getByRole("checkbox", {
      name: "Open previews on your devices",
    })
    await expect(toggle).not.toBeChecked()
    await toggle.click()
    await expect(toggle).toBeChecked()
    await expect(
      page.getByText("so Studio answers by its name only")
    ).toBeVisible()
    await toggle.scrollIntoViewIfNeeded()
    await picture(page, "settings")

    // The phone opens one in a tab of its own.
    await phone.goto(tab)
    await expect(open).toBeEnabled()
    await picture(phone, "phone-on")
    const opened = async () => {
      const next = context.waitForEvent("page")
      await open.click()
      return next
    }
    const preview = await opened()
    await expect(preview.getByText(/Preview of sandbox/)).toBeVisible()
    const at = new URL(preview.url())
    expect(at.protocol).toBe("https:")
    expect(at.hostname).toBe("127.0.0.2")
    expect(at.pathname + at.search).toBe("/")

    // Another port is another origin, and neither reaches the other or Studio.
    await phone.goto(tab.replace("port=3000", "port=5173"))
    const other = await opened()
    await expect(other.getByText(/Preview of sandbox/)).toBeVisible()
    const otherAt = new URL(other.url())
    expect(otherAt.port).not.toBe(at.port)
    const reach = (from: Page, url: string) =>
      from.evaluate(async (u) => {
        try {
          return `${(await fetch(u, { credentials: "include" })).status}`
        } catch {
          return "blocked"
        }
      }, url)
    expect(await reach(preview, `${at.origin}/`)).toBe("200")
    for (const url of [
      `${origin}/api/environments`,
      `https://${at.hostname}:${new URL(origin).port}/api/environments`,
      `${otherAt.origin}/`,
    ])
      expect(await reach(preview, url), url).toBe("blocked")

    // Off again: what the phone has open ends.
    await toggle.click()
    await expect(toggle).not.toBeChecked()
    await expect.poll(() => reach(preview, `${at.origin}/`)).toBe("blocked")
  } finally {
    await phoneBrowser.close()
    await api.json("PUT", "/api/remote/previews", { on: false })
    await api.json("POST", "/api/remote/devices/revoke-all")
    await api.json("PUT", "/api/system/previews", { enabled: false })
  }
})
