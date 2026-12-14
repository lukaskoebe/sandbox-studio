import { devices, request } from "@playwright/test"
import {
  addTeammate,
  approvals,
  expect,
  sandboxName,
  shoot,
  test,
} from "./fixtures"
import {
  fetchIn,
  homeWifi,
  launchPhone,
  pair,
  pairingCode,
  turnOn,
} from "./remote-phone"

// The phone is in an iPhone's viewport here.

test("a phone pairs with the code, follows and approves, and a revoke ends it", async ({
  page,
  api,
  env,
  studio,
}) => {
  test.setTimeout(150_000)
  await api.dismissApprovals()
  const origin = await turnOn(page, env, Number(new URL(studio.url).port) + 3)

  // Add a device: QR 1 for the certificate, then QR 2 and the code.
  await page.getByRole("button", { name: "Add a device" }).click()
  const dialog = page.getByRole("dialog")
  await expect(
    dialog.getByRole("img", { name: "QR code of the certificate page" })
  ).toBeVisible()
  const words = (await dialog.getByLabel("Certificate words").textContent())!
  expect(words.split(" ")).toHaveLength(6)
  await dialog.getByRole("button", { name: "Next" }).click()
  await expect(
    dialog.getByRole("img", { name: "QR code to pair the phone" })
  ).toBeVisible()
  const code = (await dialog.getByLabel("Pairing code").textContent())!
  expect(code).toMatch(/^[0-9A-Z]{4}-[0-9A-Z]{4}$/)

  const phoneBrowser = await launchPhone()
  const hostDevices = page.getByRole("list", { name: "Devices" })
  try {
    const phoneContext = await phoneBrowser.newContext({
      ...devices["iPhone 13"],
      ignoreHTTPSErrors: true,
    })
    const phone = await phoneContext.newPage()

    // The certificate page shows the same words as the host.
    await phone.goto(`${origin}/ca`)
    await expect(phone.getByLabel("Certificate words")).toHaveText(words)
    const crt = await fetchIn(phone, "/ca.crt")
    expect(crt.status).toBe(200)
    expect(crt.type).toBe("application/x-x509-ca-cert")
    expect(crt.text).toContain("BEGIN CERTIFICATE")

    // Unpaired, the API answers 401.
    expect((await fetchIn(phone, "/api/environments")).status).toBe(401)

    // The phone types the code; the host sees who asks and the match words.
    await phone.goto(`${origin}/pair`)
    await phone.getByLabel("Code").fill(code.toLowerCase().replace("-", ""))
    await phone.getByLabel("This device's name").fill("Test iPhone")
    await phone.getByRole("button", { name: "Pair" }).click()
    const match = (await phone.getByLabel("Match words").textContent())!
    expect(match.split(" ")).toHaveLength(2)
    await expect(dialog.getByRole("heading")).toHaveText("Allow this device?")
    // The phone's address: loopback here, as the "LAN" is.
    await expect(dialog).toContainText(
      /Test iPhone \(iPhone · Safari, 127\.0\.0\.\d+\) wants to pair/
    )
    await expect(dialog.getByLabel("Match words")).toHaveText(match)
    // No device before the host allows it.
    expect((await fetchIn(phone, "/api/environments")).status).toBe(401)
    await dialog.getByRole("button", { name: "Allow" }).click()
    await expect(dialog).toBeHidden()
    await expect(hostDevices).toContainText("Test iPhone")

    // The phone is offered a passkey, and lands on Home without one.
    await expect(
      phone.getByRole("heading", { name: "Paired. Add a passkey?" })
    ).toBeVisible()
    await phone.getByRole("button", { name: "Not now" }).click()
    await expect(phone).toHaveURL(new RegExp(`^${origin}/e/${env}`))
    await expect(phone.getByRole("main")).toBeVisible()

    // It reads a chat.
    const teammate = await addTeammate(
      api,
      env,
      `Remote ${Math.random().toString(36).slice(2, 6)}`
    )
    const id = await api.createSandbox(sandboxName("remote"), teammate)
    await api.guestReady(id)
    const chat = (await api.json<{ id: string }>(
      "POST",
      `/api/environments/${env}/sandboxes/${id}/chats`
    ))!
    await api.json("POST", `/api/environments/${env}/chats/${chat.id}/prompt`, {
      text: "Please run the tests from the phone test",
    })
    await phone.goto(`${origin}/e/${env}/chats/${chat.id}`)
    await expect(phone.getByRole("main")).toContainText(
      "Please run the tests from the phone test"
    )
    await expect(phone.getByRole("main")).toContainText(
      "Hello from the scripted agent."
    )

    // It approves a held connection, for the exact host.
    await api.dismissApprovals()
    const host = `phone-${Math.random().toString(36).slice(2, 8)}.example.org`
    await phone.goto(`${origin}/e/${env}`)
    await api.connect(id, host)
    const card = approvals(phone)
      .getByTestId("approval-card")
      .filter({ hasText: host })
    await expect(card).toBeVisible()
    await card.getByRole("button", { name: "Allow", exact: true }).click()
    await expect(card).toBeHidden()
    await expect
      .poll(async () =>
        (await api.guest(id)).connections.find((c) => c.host === host)
      )
      .toMatchObject({ done: true, status: 200 })

    // What needs a passkey or the host is off on the phone, with the reason, and refused if
    // asked.
    await phone.goto(`${origin}/e/${env}/secrets`)
    await expect(
      phone.getByRole("button", { name: "Add secret" }).first()
    ).toBeDisabled()
    await expect(phone.getByRole("note")).toContainText(
      "Add and change secrets on the computer running Studio, or add a passkey to this device."
    )
    const refused = await fetchIn(
      phone,
      `/api/environments/${env}/secrets/any/value`
    )
    expect(refused.status).toBe(403)
    expect(refused.text).toContain("Do this on the computer running Studio")

    const cookie = (await phoneContext.cookies()).find(
      (c) => c.name === "__Host-studio_device"
    )!
    expect(
      cookie.secure && cookie.httpOnly && cookie.sameSite === "Strict"
    ).toBe(true)
    // With the phone's cookie, but from another site or under another name: refused before
    // Studio sees it. The request goes to the "LAN" address under the certificate's name.
    const lan = await request.newContext({
      baseURL: `https://127.0.0.2:${new URL(origin).port}`,
      ignoreHTTPSErrors: true,
    })
    const asPhone = {
      Host: new URL(origin).host,
      Cookie: `__Host-studio_device=${cookie.value}`,
    }
    expect(
      (await lan.get("/api/environments", { headers: asPhone })).status()
    ).toBe(200)
    expect(
      (
        await lan.post(`/api/environments/${env}/chats/${chat.id}/prompt`, {
          headers: { ...asPhone, Origin: "https://evil.example" },
          data: { text: "hi" },
        })
      ).status()
    ).toBe(403)
    expect(
      (
        await lan.get("/api/environments", {
          headers: { ...asPhone, "Sec-Fetch-Site": "cross-site" },
        })
      ).status()
    ).toBe(403)
    expect(
      (
        await lan.get("/api/environments", {
          headers: { ...asPhone, Host: `localhost:${new URL(origin).port}` },
        })
      ).status()
    ).toBe(421)
    await lan.dispose()

    // The device's cookie means nothing on loopback, even beside the host's session.
    const loopback = await request.newContext({ baseURL: studio.url })
    expect(
      (
        await loopback.get("/api/environments", {
          headers: { Cookie: `__Host-studio_device=${cookie.value}` },
        })
      ).status()
    ).toBe(403)
    await loopback.dispose()

    // The host revokes it: its next request fails, and it's back at pairing.
    await page.reload()
    await page.getByRole("button", { name: "Revoke Test iPhone" }).click()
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
    // It was paired before, so the page says the pairing ended, not how to start.
    await expect(phone.getByText("This device's pairing ended")).toBeVisible()
  } finally {
    await phoneBrowser.close()
    // Revoke all turns remote access off again, for the worker's other tests.
    await api.json("POST", "/api/remote/devices/revoke-all")
    await api.dismissApprovals()
  }
})

test("a phone pairs though the host takes 30 seconds to allow it, and the passkey offer waits for an answer", async ({
  page,
  api,
  env,
  studio,
}) => {
  test.setTimeout(120_000)
  const origin = await turnOn(page, env, Number(new URL(studio.url).port) + 3)
  const code = await pairingCode(page)
  const phoneBrowser = await launchPhone()
  try {
    const phone = await (
      await phoneBrowser.newContext({
        ...devices["iPhone 13"],
        ignoreHTTPSErrors: true,
      })
    ).newPage()
    await phone.goto(`${origin}/pair`)
    await phone.getByLabel("Code").fill(code)
    await phone.getByLabel("This device's name").fill("Slow iPhone")
    await phone.getByRole("button", { name: "Pair" }).click()
    const dialog = page.getByRole("dialog")
    await expect(dialog.getByRole("heading")).toHaveText("Allow this device?")
    // The phone asks all the while; none of it counts against it.
    await page.waitForTimeout(30_000)
    await expect(phone.getByRole("alert")).toHaveCount(0)
    await dialog.getByRole("button", { name: "Allow" }).click()
    await expect(dialog).toBeHidden()
    const offer = phone.getByRole("heading", { name: "Paired. Add a passkey?" })
    await expect(offer).toBeVisible()
    // Paired, the phone stays on the offer until it's answered.
    await phone.waitForTimeout(7_000)
    await expect(offer).toBeVisible()
    await phone.getByRole("button", { name: "Not now" }).click()
    await expect(phone).toHaveURL(new RegExp(`^${origin}/e/${env}`))
    expect((await fetchIn(phone, "/api/environments")).status).toBe(200)
  } finally {
    await phoneBrowser.close()
    await api.json("POST", "/api/remote/devices/revoke-all")
  }
})

test("on a new network Studio stops listening until that network is ticked", async ({
  page,
  api,
  env,
  studio,
}) => {
  test.setTimeout(120_000)
  const port = Number(new URL(studio.url).port) + 3
  const origin = await turnOn(page, env, port)
  const code = await pairingCode(page)
  const phoneBrowser = await launchPhone()
  try {
    const phone = await (
      await phoneBrowser.newContext({
        ...devices["iPhone 13"],
        ignoreHTTPSErrors: true,
      })
    ).newPage()
    await pair(page, phone, origin, code, "Café iPhone")
    await phone.getByRole("button", { name: "Not now" }).click()
    // The phone has to be in Studio before the laptop leaves: the offer's own page has a main
    // too, and a page still loading when Studio goes away ends on the browser's error page.
    await expect(phone).toHaveURL(new RegExp(`^${origin}/e/${env}`))
    await expect(phone.getByRole("main")).toBeVisible()

    // The laptop joins a café's Wi-Fi on the same interface: the phone loses Studio there.
    await api.json("PUT", "/api/e2e/remote/wifi", { away: true })
    await expect(fetchIn(phone, "/api/environments")).rejects.toThrow()

    // Home says so, with the network the laptop is on now, until it is dismissed.
    await page.goto(`/e/${env}`)
    const notice = page.getByRole("region", { name: "Remote access" })
    await expect(notice).toContainText(
      "Remote access listens on no network now: this computer is on 127.0.1.0/24 (Wi-Fi, wlan0), which isn't ticked"
    )
    await shoot(page, "remote-idle-home", async () => {
      await notice.scrollIntoViewIfNeeded()
    })
    await notice.getByRole("button", { name: "Dismiss" }).click()
    await expect(notice).toHaveCount(0)
    await page.reload()
    await expect(
      page.getByRole("heading", { name: "Home", level: 1 })
    ).toBeAttached()
    await expect(notice).toHaveCount(0)

    await page.goto(`/e/${env}/settings/remote`)
    await expect(
      page.getByText("Off. Studio answers only on this computer.")
    ).toBeVisible()
    const cafe = page.getByRole("checkbox", {
      name: "Wi-Fi (wlan0) on 127.0.1.0/24",
    })
    await expect(cafe).not.toBeChecked()
    await expect(page.getByText(/^New network 127\.0\.1\.0\/24/)).toContainText(
      "Studio isn't listening here."
    )
    // Home stays ticked, though the laptop isn't on it now.
    await expect(page.getByRole("checkbox", { name: homeWifi })).toBeChecked()
    await expect(page.getByText(/^Network 127\.0\.0\.0\/24/)).toContainText(
      "not connected now"
    )

    // A tick listens on the new network too.
    await cafe.click()
    await page.getByRole("button", { name: "Save" }).click()
    await expect(page.getByText(`Listening on 127.0.1.2:${port}`)).toBeVisible()

    // Back home, it listens there again, and the phone is back.
    await api.json("PUT", "/api/e2e/remote/wifi", { away: false })
    await page.reload()
    await expect(page.getByText(`Listening on 127.0.0.2:${port}`)).toBeVisible()
    expect((await fetchIn(phone, "/api/environments")).status).toBe(200)
  } finally {
    await phoneBrowser.close()
    await api.json("PUT", "/api/e2e/remote/wifi", { away: false })
    await api.json("POST", "/api/remote/devices/revoke-all")
  }
})
