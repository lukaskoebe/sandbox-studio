import { connect } from "node:tls"
import path from "node:path"
import { devices, expect, test } from "@playwright/test"
import { logInTo, startStudio, studioPort } from "./studio"
import {
  fetchIn,
  launchPhone,
  pair,
  remoteName,
  tailnetName,
  turnOn,
} from "./remote-phone"

/** The certificate the listener serves on the fake Wi-Fi to a device that asks for name. */
function served(port: number, name: string) {
  return new Promise<{ subject: string; issuer: string }>((resolve, reject) => {
    const socket = connect(
      { host: "127.0.0.2", port, servername: name, rejectUnauthorized: false },
      () => {
        const c = socket.getPeerCertificate()
        socket.end()
        resolve({
          subject: String(c.subject.CN ?? ""),
          issuer: String(c.issuer.O ?? ""),
        })
      }
    )
    socket.on("error", reject)
  })
}

// Your own certificate (docs/design/remote-access.md, "Bring your own"), such as tailscale
// cert's for a tailnet name: the listener serves it for that name, and devices that open it
// need no Studio CA. A Studio of its own, so the worker's keeps its URL.
test("your own certificate: a phone pairs by its name without Studio's CA", async ({
  browser,
}, testInfo) => {
  test.setTimeout(150_000)
  const studio = await startStudio(studioPort(testInfo.parallelIndex * 2 + 1))
  const port = Number(new URL(studio.url).port) + 3
  const context = await browser.newContext({ baseURL: studio.url })
  const phoneBrowser = await launchPhone()
  try {
    const env = await logInTo(studio, context)
    const page = await context.newPage()
    const origin = await turnOn(page, env, port)
    const tailOrigin = `https://${tailnetName}:${port}`

    // The e2e build writes a certificate as tailscale cert would, signed by a stand-in CA.
    const make = async (dir: string, names: string[], days = 90) =>
      (await (
        await context.request.post("/api/e2e/remote/own-cert", {
          data: { dir: path.join(studio.home, "certs", dir), names, days },
        })
      ).json()) as { certFile: string; keyFile: string }
    const use = async (certFile: string, keyFile: string) => {
      await page.getByLabel("Certificate file").fill(certFile)
      await page.getByLabel("Key file").fill(keyFile)
      await page.getByRole("button", { name: "Use this certificate" }).click()
    }

    // Studio refuses what it can't use, and says why.
    const elsewhere = await make("elsewhere", ["studio.example.com"])
    await use(elsewhere.certFile, elsewhere.keyFile)
    await expect(page.getByRole("alert")).toHaveText(
      "Its name, studio.example.com, doesn't resolve to an address remote access listens on (127.0.0.2). Tick the network it's on first, such as tailscale0 for a tailnet name."
    )
    const expired = await make("expired", [tailnetName], -1)
    await use(expired.certFile, expired.keyFile)
    await expect(page.getByRole("alert")).toContainText(
      "The certificate expired on"
    )
    const good = await make("good", [tailnetName])
    await use(good.certFile, elsewhere.keyFile)
    await expect(page.getByRole("alert")).toHaveText(
      "The key doesn't belong to the certificate. Choose the key file that came with it."
    )

    // The right pair: devices get it for its name, and the URL moves to it.
    await use(good.certFile, good.keyFile)
    await expect(page.getByLabel("Certificate names")).toHaveText(tailnetName)
    await expect(
      page.getByText(
        /^Signed by E2E Encrypt E1, good until .+\. Devices that open one of its names get it\.$/
      )
    ).toBeVisible()
    await expect(
      page.getByText(`On at ${tailOrigin} · 0 devices`)
    ).toBeVisible()
    await expect(
      page.getByText(
        `Empty uses ${tailnetName}, your own certificate's name, which devices open without Studio's CA.`
      )
    ).toBeVisible()
    expect(await served(port, tailnetName)).toEqual({
      subject: tailnetName,
      issuer: "E2E Encrypt",
    })
    expect((await served(port, remoteName)).issuer).not.toBe("E2E Encrypt")

    // Add a device skips the CA step.
    await page.getByRole("button", { name: "Add a device" }).click()
    const dialog = page.getByRole("dialog")
    await expect(dialog.getByRole("heading")).toHaveText("Add a device")
    await expect(dialog).toContainText(
      "Your own certificate covers this name, so the phone needs no Studio CA."
    )
    await expect(dialog.getByLabel("Certificate words")).toHaveCount(0)
    await expect(
      dialog.getByRole("img", { name: "QR code to pair the phone" })
    ).toBeVisible()
    await expect(dialog.getByText(`${tailOrigin}/pair`)).toBeVisible()
    const code = (await dialog.getByLabel("Pairing code").textContent())!

    // The phone opens the tailnet name: no hint to install Studio's certificate.
    const phoneContext = await phoneBrowser.newContext({
      ...devices["iPhone 13"],
      ignoreHTTPSErrors: true,
    })
    const phone = await phoneContext.newPage()
    await phone.goto(`${tailOrigin}/ca`)
    await expect(phone.getByRole("note")).toContainText(
      "This name has a certificate your browser already trusts"
    )
    await phone.goto(`${tailOrigin}/pair`)
    await expect(phone.getByLabel("This device's name")).toBeVisible()
    await expect(phone.getByText("First time?")).toHaveCount(0)
    await pair(page, phone, tailOrigin, code, "Sam's iPhone")
    await expect
      .poll(async () => (await fetchIn(phone, "/api/environments")).status)
      .toBe(200)

    // Its pairing belongs to that name: by the router's name it isn't paired.
    await phone.goto(`${origin}/pair`)
    await expect(phone.getByText("First time?")).toBeVisible()
    expect((await fetchIn(phone, "/api/environments")).status).toBe(401)

    // Stop using it: Studio's own certificate for every name again.
    await page.getByRole("button", { name: "Stop using it…" }).click()
    await page
      .getByRole("alertdialog")
      .getByRole("button", { name: "Stop using it" })
      .click()
    await expect(page.getByText(`On at ${origin} · 1 device`)).toBeVisible()
    await expect(page.getByLabel("Certificate file")).toHaveValue("")
    expect((await served(port, tailnetName)).issuer).not.toBe("E2E Encrypt")
  } finally {
    await phoneBrowser.close()
    await context.close()
    await studio.stop()
  }
})
