import { chromium, devices, request, type Page } from "@playwright/test"
import { addTeammate, approvals, expect, sandboxName, test } from "./fixtures"

// The e2e build gives remote access a fake Wi-Fi, wlan0 at 127.0.0.2, and names the computer
// studio-e2e.fritz.box (cmd/studio/remote_e2e.go). The "phone" is a Chromium of its own that
// resolves that name to 127.0.0.2, in an iPhone's viewport.
const name = "studio-e2e.fritz.box"

/** A request from the phone's page itself, with its cookies and its browser's headers. */
function fetchIn(page: Page, path: string) {
  return page.evaluate(async (p) => {
    const r = await fetch(p, { credentials: "same-origin" })
    return {
      status: r.status,
      type: r.headers.get("content-type") ?? "",
      text: await r.text(),
    }
  }, path)
}

/** Turns remote access on from Settings, making the CA, and returns the origin devices use. */
async function turnOn(page: Page, env: string, port: number) {
  const origin = `https://${name}:${port}`
  await page.goto(`/e/${env}/settings/remote`)
  await expect(
    page.getByText("Off. Studio answers only on this computer.")
  ).toBeVisible()
  // Docker's bridges wait under Show all.
  await expect(page.getByText("br-5f3a9c")).toHaveCount(0)
  await page.getByRole("checkbox", { name: "Wi-Fi (wlan0)" }).click()
  await expect(page.getByLabel("Your network's DNS suffix")).toHaveValue(
    "fritz.box"
  )
  await page.getByRole("button", { name: "Make the CA and turn on" }).click()
  await expect(page.getByText(`On at ${origin} · 0 devices`)).toBeVisible()
  return origin
}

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

  const phoneBrowser = await chromium.launch({
    executablePath: process.env.PW_CHROMIUM || undefined,
    args: [`--host-resolver-rules=MAP ${name} 127.0.0.2`],
  })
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

    // The phone lands on Home.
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

    // What only the host may do is off on the phone, with the reason, and refused if asked.
    await phone.goto(`${origin}/e/${env}/secrets`)
    await expect(
      phone.getByRole("button", { name: "Add secret" }).first()
    ).toBeDisabled()
    await expect(phone.getByRole("note")).toContainText(
      "Add and change secrets on the computer running Studio."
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
  } finally {
    await phoneBrowser.close()
    // Revoke all turns remote access off again, for the worker's other tests.
    await api.json("POST", "/api/remote/devices/revoke-all")
    await api.dismissApprovals()
  }
})
