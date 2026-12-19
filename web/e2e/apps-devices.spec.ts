import { devices, type Page } from "@playwright/test"
import {
  addTeammate,
  expect,
  sandboxName,
  test,
  type Api,
} from "./fixtures"
import { launchPhone, pair, pairingCode, turnOn } from "./remote-phone"

// Teammates' apps on a paired phone (docs/design/apps.md, "On paired devices"). A page opens
// there as on the computer. One that a program serves opens once the host lets devices open it,
// at the computer's address on a port of its own, and reaches neither Studio nor another app.

const remote = "https://git.studio.internal/studio/teammate.git"

async function picture(page: Page, name: string) {
  for (const scheme of ["light", "dark"] as const) {
    await page.emulateMedia({ colorScheme: scheme })
    await page.waitForTimeout(400)
    await page.screenshot({
      path: test.info().outputPath(`apps-${name}-${scheme}.png`),
    })
  }
  await page.emulateMedia({ colorScheme: "light" })
}

async function addApp(
  api: Api,
  env: string,
  sb: string,
  params: Record<string, unknown>
) {
  const p = await api.agentCall<{ approval: string }>(sb, "app_propose", {
    reason: "You asked for it.",
    ...params,
  })
  await api.json(
    "POST",
    `/api/environments/${env}/approvals/${p.approval}/decide`,
    { action: "allow", scope: "environment" }
  )
  const apps = await api.json<{ id: string; title: string }[]>(
    "GET",
    `/api/environments/${env}/apps`
  )
  return apps!.find((a) => a.title === params.title)!.id
}

/** What a page's script gets from an address, with the browser's cookies for it. */
function reach(page: Page, url: string) {
  return page.evaluate(async (u) => {
    try {
      const r = await fetch(u, { credentials: "include" })
      return `${r.status}`
    } catch {
      return "blocked"
    }
  }, url)
}

test("apps open on a paired phone, and one with a program only once the host says so", async ({
  page,
  api,
  env,
  studio,
}) => {
  test.setTimeout(180_000)
  await api.dismissApprovals()
  await api.json("PUT", "/api/system/previews", { enabled: true })
  const tag = Math.random().toString(36).slice(2, 6)
  const tm = await addTeammate(api, env, `Nora ${tag}`, {
    gitName: "Iris",
    gitEmail: "iris@sandbox.test", // as the fake guest commits
  })
  await api.json("PUT", `/api/environments/${env}/teammates/${tm}/repository`, {
    on: true,
  })
  const sb = await api.createSandbox(sandboxName("apps-phone"), tm)
  await api.guestReady(sb)
  const pushed = await api.push(sb, {
    url: remote,
    file: "projects/plan/index.html",
    content:
      "<!doctype html><title>Plan</title><h1>The week's plan</h1><p>Monday: paint the door.</p>",
    message: "The plan",
  })
  expect(pushed.error, pushed.output).toBeUndefined()
  const plan = await addApp(api, env, sb, {
    name: "plan",
    title: `Plan ${tag}`,
    icon: "calendar",
    page: "projects/plan/index.html",
  })
  const title = `Desk ${tag}`
  const desk = await addApp(api, env, sb, {
    name: "desk",
    title,
    icon: "list",
    command: "serve 8021",
    port: 8021,
  })
  const shed = await addApp(api, env, sb, {
    name: "shed",
    title: `Shed ${tag}`,
    command: "serve 8022",
    port: 8022,
  })

  // Without remote access there is nothing to open it to, and the dialog says so.
  await page.goto(`/e/${env}/apps/${desk}`)
  const bar = page.getByTestId("app-bar")
  const item = page.getByRole("menuitemcheckbox", {
    name: "Also on paired devices",
  })
  const ask = page.getByRole("alertdialog")
  const openTo = async () => {
    await bar.getByRole("button", { name: "App options" }).click()
    await expect(item).not.toBeChecked()
    await item.click()
    await ask.getByRole("button", { name: "Open to devices" }).click()
  }
  await openTo()
  await expect(ask.getByRole("alert")).toContainText("remote access is off")
  await picture(page, "devices-off")
  await ask.getByRole("button", { name: "Cancel" }).click()

  const origin = await turnOn(page, env, Number(new URL(studio.url).port) + 3)
  const code = await pairingCode(page)
  const phoneBrowser = await launchPhone()
  try {
    const phoneContext = await phoneBrowser.newContext({
      ...devices["iPhone 13"],
      ignoreHTTPSErrors: true,
    })
    const phone = await phoneContext.newPage()
    await pair(page, phone, origin, code, "Nora's test phone")
    await phone.getByRole("button", { name: "Not now" }).click()
    await expect(phone).toHaveURL(new RegExp(`^${origin}/e/${env}`))

    // A page needs nothing more.
    await phone.goto(`${origin}/e/${env}/apps/${plan}`)
    await expect(
      phone
        .frameLocator("main iframe")
        .getByRole("heading", { name: "The week's plan" })
    ).toBeVisible()
    await picture(phone, "phone-page")

    // A program's does: the phone says where the switch is, and can't turn it itself.
    await phone.goto(`${origin}/e/${env}/apps/${desk}`)
    const says = phone.getByTestId("app-says")
    await expect(says).toContainText("Open it on the computer running Studio")
    await picture(phone, "phone-closed")
    const own = (path: string, method: string, body?: string) =>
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
    const base = `/api/environments/${env}/apps`
    expect(await own(`${base}/${desk}/devices`, "PUT", '{"on":true}')).toBe(403)
    expect(await own(`${base}/${desk}/device-login`, "POST")).toBe(409)

    // The host opens it to devices.
    await page.goto(`/e/${env}/apps/${desk}`)
    await openTo()
    await expect(ask).toHaveCount(0)
    await bar.getByRole("button", { name: "App options" }).click()
    await expect(item).toBeChecked()
    await expect(
      page.getByText(/^Devices open it on port \d+\.$/)
    ).toBeVisible()
    await picture(page, "devices-menu")
    await page.keyboard.press("Escape")
    await api.json("PUT", `${base}/${shed}/devices`, { on: true })
    await page.goto(`/e/${env}/settings/remote`)
    await expect(
      page.getByText("so Studio answers by its name only")
    ).toBeVisible()

    // The phone opens it in a tab of its own, where it starts.
    await phone.reload()
    await expect(says).toContainText(`${title} opens in its own tab`)
    await picture(phone, "phone-open")
    const open = async () => {
      const tab = phoneContext.waitForEvent("page")
      await phone
        .getByTestId("app-says")
        .getByRole("button", { name: "Open" })
        .click()
      return tab
    }
    const app = await open()
    await expect(app.getByRole("heading", { name: "Desk" })).toBeVisible({
      timeout: 30_000,
    })
    const at = new URL(app.url())
    expect(at.protocol).toBe("https:")
    expect(at.hostname).toBe("127.0.0.2")
    expect(at.pathname + at.search).toBe("/")
    await picture(app, "phone-served")

    // The other app, on the next port.
    await phone.goto(`${origin}/e/${env}/apps/${shed}`)
    const other = await open()
    await expect(other.getByText("Served on port 8022")).toBeVisible({
      timeout: 30_000,
    })
    const otherAt = new URL(other.url())
    expect(otherAt.port).not.toBe(at.port)

    // What the app's own scripts can do: reach their program, and nothing else.
    const studioPort = new URL(origin).port
    expect(await reach(app, `${at.origin}/data`)).toBe("200")
    for (const url of [
      `${origin}/api/environments`,
      `https://${at.hostname}:${studioPort}/api/environments`,
      `${otherAt.origin}/`,
    ])
      expect(await reach(app, url), url).toBe("blocked")
    // No cookie is there to read or to leave for another app, though the browser keeps three.
    expect(
      await app.evaluate(() => {
        document.cookie = "left=behind; path=/"
        return document.cookie
      })
    ).toBe("")
    const all = await phoneContext.cookies()
    expect(all.map((c) => c.name)).not.toContain("left")
    const cookies = all.filter((c) => c.name.startsWith("__Host-"))
    expect(cookies.map((c) => c.name).sort()).toEqual(
      [
        "__Host-studio_device",
        `__Host-studio_app_${at.port}`,
        `__Host-studio_app_${otherAt.port}`,
      ].sort()
    )
    for (const c of cookies) {
      expect(c.httpOnly && c.secure && c.sameSite === "Strict", c.name).toBe(
        true
      )
      expect(c.domain).toBe(
        c.name === "__Host-studio_device"
          ? new URL(origin).hostname
          : at.hostname
      )
    }
    // It can't frame the other app, nor go there with the phone's sign-in.
    const framed = await app.evaluate(
      (u) =>
        new Promise<string>((done) => {
          const f = document.createElement("iframe")
          f.onload = () => {
            try {
              done(f.contentDocument?.body.textContent ?? "apart")
            } catch {
              done("apart")
            }
          }
          f.src = u
          document.body.append(f)
        }),
      `${otherAt.origin}/`
    )
    expect(framed).toBe("apart")
    await app.evaluate((u) => void (location.href = u), `${otherAt.origin}/`)
    await expect(app.getByText("Open this app from Studio.")).toBeVisible()
    await picture(app, "phone-refused")
    await app.goto(at.href)
    await expect(app.getByRole("heading", { name: "Desk" })).toBeVisible()

    // By the address, Studio says where it is.
    const lost = await phoneContext.newPage()
    await lost.goto(`https://${at.hostname}:${studioPort}/`)
    await expect(lost.getByRole("link", { name: origin })).toBeVisible()
    await picture(lost, "phone-by-address")

    // The host closes one: its tab loses it at once, the other stays.
    await page.goto(`/e/${env}/apps/${desk}`)
    await bar.getByRole("button", { name: "App options" }).click()
    await item.click()
    await expect(page.getByText(`${title} is closed to devices`)).toBeVisible()
    await expect.poll(() => reach(app, `${at.origin}/data`)).toBe("blocked")
    expect(await reach(other, `${otherAt.origin}/data`)).toBe("200")

    // A revoke ends the rest.
    await api.json("POST", "/api/remote/devices/revoke-all")
    await expect
      .poll(() => reach(other, `${otherAt.origin}/data`))
      .not.toBe("200")
  } finally {
    await phoneBrowser.close()
    for (const id of [desk, shed])
      await api.json("PUT", `/api/environments/${env}/apps/${id}/devices`, {
        on: false,
      })
    await api.json("POST", "/api/remote/devices/revoke-all")
    await api.dismissApprovals()
  }
})
