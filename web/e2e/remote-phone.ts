import { chromium, type Page } from "@playwright/test"
import { expect } from "./fixtures"

// The e2e build gives remote access a fake Wi-Fi, wlan0 at 127.0.0.2 on 127.0.0.0/24, and
// names the computer studio-e2e.lan (cmd/studio/remote_e2e.go). The "phone" is a
// Chromium of its own that resolves that name to 127.0.0.2.
export const remoteName = "studio-e2e.lan"
/** The computer's tailnet name, which a test has its own certificate for. */
export const tailnetName = "studio-e2e.tail0e2e.ts.net"
export const homeWifi = "Wi-Fi (wlan0) on 127.0.0.0/24"

/** A request from the phone's page itself, with its cookies and its browser's headers. */
export function fetchIn(page: Page, path: string, method = "GET") {
  return page.evaluate(
    async ([p, m]) => {
      const r = await fetch(p, { method: m, credentials: "same-origin" })
      return {
        status: r.status,
        type: r.headers.get("content-type") ?? "",
        text: await r.text(),
      }
    },
    [path, method] as const
  )
}

/** Turns remote access on from Settings, making the CA, and returns the origin devices use. */
export async function turnOn(page: Page, env: string, port: number) {
  const origin = `https://${remoteName}:${port}`
  await page.goto(`/e/${env}/settings/remote`)
  await expect(
    page.getByText("Off. Studio answers only on this computer.")
  ).toBeVisible()
  // Docker's bridges wait under Show all.
  await expect(page.getByText("br-5f3a9c")).toHaveCount(0)
  await page.getByRole("checkbox", { name: homeWifi }).click()
  // The worker's Studio keeps the CA an earlier test made, and then there's no suffix to set.
  const makeCA = page.getByRole("button", { name: "Make the CA and turn on" })
  if (await makeCA.isVisible()) {
    await expect(page.getByLabel("Your network's DNS suffix")).toHaveValue(
      "lan"
    )
    await makeCA.click()
  } else {
    await page.getByRole("button", { name: "Save" }).click()
  }
  await expect(page.getByText(`On at ${origin} · 0 devices`)).toBeVisible()
  return origin
}

/** Opens Add a device on the host and returns the pairing code it shows. */
export async function pairingCode(page: Page) {
  await page.getByRole("button", { name: "Add a device" }).click()
  const dialog = page.getByRole("dialog")
  await dialog.getByRole("button", { name: "Next" }).click()
  const code = (await dialog.getByLabel("Pairing code").textContent())!
  expect(code).toMatch(/^[0-9A-Z]{4}-[0-9A-Z]{4}$/)
  return code
}

/** Pairs the phone with the code: it types it, and the host allows it. */
export async function pair(
  page: Page,
  phone: Page,
  origin: string,
  code: string,
  name: string
) {
  await phone.goto(`${origin}/pair`)
  await phone.getByLabel("Code").fill(code)
  await phone.getByLabel("This device's name").fill(name)
  await phone.getByRole("button", { name: "Pair" }).click()
  const dialog = page.getByRole("dialog")
  await expect(dialog.getByRole("heading")).toHaveText("Allow this device?")
  await dialog.getByRole("button", { name: "Allow" }).click()
  await expect(dialog).toBeHidden()
}

/**
 * The phone's own Chromium, which resolves Studio's names to the fake Wi-Fi's address. trusted has
 * it take Studio's certificate as a phone with Studio's CA does: a service worker needs that.
 */
export function launchPhone({ trusted = false } = {}) {
  return chromium.launch({
    executablePath: process.env.PW_CHROMIUM || undefined,
    args: [
      `--host-resolver-rules=MAP ${remoteName} 127.0.0.2, MAP ${tailnetName} 127.0.0.2`,
      ...(trusted ? ["--ignore-certificate-errors"] : []),
    ],
  })
}
