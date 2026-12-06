import { devices } from "@playwright/test"
import { expect, test } from "./fixtures"
import {
  fetchIn,
  launchPhone,
  pair,
  pairingCode,
  remoteName,
  turnOn,
} from "./remote-phone"

type DeviceRow = { id: string; name: string; passkeys?: unknown[] | null }

test("a phone adds a passkey, checks it for a change, signs in with it again, and a revoke ends it", async ({
  page,
  api,
  env,
  studio,
}) => {
  test.setTimeout(150_000)
  const origin = await turnOn(page, env, Number(new URL(studio.url).port) + 3)
  const code = await pairingCode(page)

  const phoneBrowser = await launchPhone()
  const hostDevices = page.getByRole("list", { name: "Devices" })
  const level = (name: string) =>
    phone.getByRole("radio", { name, exact: true })
  const phoneContext = await phoneBrowser.newContext({
    ...devices["Pixel 7"],
    ignoreHTTPSErrors: true,
  })
  const phone = await phoneContext.newPage()
  try {
    // The phone's own passkey provider: Chromium's virtual authenticator, which checks the
    // user each time as a fingerprint would.
    const cdp = await phoneContext.newCDPSession(phone)
    await cdp.send("WebAuthn.enable")
    const { authenticatorId } = await cdp.send(
      "WebAuthn.addVirtualAuthenticator",
      {
        options: {
          protocol: "ctap2",
          transport: "internal",
          hasResidentKey: true,
          hasUserVerification: true,
          isUserVerified: true,
        },
      }
    )

    // Paired, the phone is offered a passkey, and the offer waits for it.
    await pair(page, phone, origin, code, "Test Pixel")
    const offer = phone.getByRole("heading", { name: "Paired. Add a passkey?" })
    await expect(offer).toBeVisible()
    await phone.waitForTimeout(4_000)
    await expect(offer).toBeVisible()
    await phone.getByRole("button", { name: "Add a passkey" }).click()
    await expect(phone).toHaveURL(new RegExp(`^${origin}/e/${env}`))
    const { credentials } = await cdp.send("WebAuthn.getCredentials", {
      authenticatorId,
    })
    expect(credentials).toHaveLength(1)
    expect(credentials[0].rpId).toBe(remoteName)
    expect(credentials[0].isResidentCredential).toBe(true)
    await page.reload()
    await expect(hostDevices).toContainText("1 passkey")
    const device = (await api.json<DeviceRow[]>("GET", "/api/remote/devices"))!
      .filter((d) => d.name === "Test Pixel")
      .at(0)!

    // The check that came with the new passkey has run out: a change asks for another.
    await api.json("POST", `/api/e2e/remote/devices/${device.id}/age`, {
      days: 1,
    })
    await phone.goto(`${origin}/e/${env}/network`)
    await expect(level("Guarded")).toBeChecked()
    await level("Assisted").click()
    const ask = phone.getByRole("alertdialog")
    await expect(ask.getByRole("heading")).toHaveText("Check your passkey")
    await ask.getByRole("button", { name: "Use passkey" }).click()
    await expect(ask).toBeHidden()
    await expect(level("Assisted")).toBeChecked()
    await expect
      .poll(
        async () =>
          (
            await api.json<{ id: string; securityLevel: string }[]>(
              "GET",
              "/api/environments"
            )
          )?.find((e) => e.id === env)?.securityLevel
      )
      .toBe("assisted")
    // What only the host may do stays the host's, passkey or not.
    const secret = await fetchIn(
      phone,
      `/api/environments/${env}/secrets/any/value`
    )
    expect(secret.status).toBe(403)
    expect(secret.text).toContain("Do this on the computer running Studio")

    // Unused for 15 days, the pairing expires: the phone signs in again with its passkey.
    const before = (await phoneContext.cookies()).find(
      (c) => c.name === "__Host-studio_device"
    )!.value
    await api.json("POST", `/api/e2e/remote/devices/${device.id}/age`, {
      days: 15,
    })
    expect((await fetchIn(phone, "/api/environments")).status).toBe(401)
    await phone.reload()
    await expect(
      phone.getByRole("heading", { name: "Sign in again" })
    ).toBeVisible()
    await phone.getByRole("button", { name: "Sign in with passkey" }).click()
    await expect(phone.getByRole("main")).toBeVisible()
    await expect(level("Assisted")).toBeChecked()
    const after = (await phoneContext.cookies()).find(
      (c) => c.name === "__Host-studio_device"
    )!.value
    expect(after).not.toBe(before)
    expect((await fetchIn(phone, "/api/environments")).status).toBe(200)

    // Another passkey takes two taps: a check with the one it has, then the new one. Here the
    // new one goes to another keychain, as the old one would refuse to make a second.
    await phone.goto(`${origin}/e/${env}/settings/remote`)
    const add = phone.getByRole("button", { name: "Add a passkey" })
    await add.click()
    await expect(
      phone.getByText(
        "Check passed. Tap Add a passkey again to make the new one."
      )
    ).toBeVisible()
    await cdp.send("WebAuthn.clearCredentials", { authenticatorId })
    await add.click()
    await expect(phone.getByRole("list", { name: "Passkeys" })).toContainText(
      remoteName
    )
    await expect(
      phone.getByRole("list", { name: "Passkeys" }).getByRole("listitem")
    ).toHaveCount(2)

    // The host's log has the passkey's story.
    await page.reload()
    const log = page.getByRole("list", { name: "Remote access log" })
    await expect(log).toContainText("Passkey added")
    await expect(log).toContainText("Passkey check")
    await expect(log).toContainText("Signed in with its passkey")

    // A revoke ends it, passkeys and all: the phone is back at pairing.
    await page.getByRole("button", { name: "Revoke Test Pixel" }).click()
    await page
      .getByRole("alertdialog")
      .getByRole("button", { name: "Revoke", exact: true })
      .click()
    await expect(hostDevices).toHaveCount(0)
    expect((await fetchIn(phone, "/api/environments")).status).toBe(401)
    await phone.reload()
    await expect(
      phone.getByRole("heading", { name: "Pair this device" })
    ).toBeVisible()
    // Its passkey signs nothing in any more.
    const signIn = await phone.evaluate(async () => {
      const r = await fetch("/api/auth/passkey/options", {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ use: "sign-in" }),
      })
      return r.status
    })
    expect(signIn).toBe(401)
  } finally {
    await phoneBrowser.close()
    // Revoke all turns remote access off again, for the worker's other tests.
    await api.json("POST", "/api/remote/devices/revoke-all")
    await api.json("PUT", `/api/environments/${env}/security-level`, {
      level: "guarded",
    })
  }
})
