import { approvals, expect, sandboxName, test, type Api } from "./fixtures"

// Studio's login window (docs/mcp.md#the-login-window). The broker's fake guest
// (internal/e2e/broker_login.go) runs a program that asks for a sign-in on a loopback port of
// its broker VM. Sign in here starts a browser VM for that one sign-in, whose fake browser
// (internal/e2e/browser.go) shows the fake provider's page. Signing in there sends the browser
// to localhost:<port>, which Studio forwards to the program in the broker on that port alone.
// The program takes the code, and the window closes itself.

type MCPCall = {
  id: number
  done: boolean
  tools?: string[]
  result?: { content: { type: string; text: string }[]; isError?: boolean }
}

type Approval = {
  kind: string
  mcpLogin?: { broker?: { attempt: string; host: string; port: number } }
}

type LoginWindow = {
  state: string
  ended?: string
  host: string
  sites: string[]
}

const entry = JSON.stringify({
  mcpServers: {
    tracker: { command: "npx", args: ["-y", "@e2e/tracker-login@1.0.0"] },
  },
})

async function brokerCards(api: Api, env: string) {
  const all =
    (await api.json<Approval[]>(
      "GET",
      `/api/environments/${env}/approvals?status=pending`
    )) ?? []
  return all.filter((a) => a.kind === "mcp.login" && a.mcpLogin?.broker)
}

test("a local MCP server's sign-in in Studio's login window: the provider, the redirect to the program, the window closes", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const base = `/api/environments/${env}/mcp`
  const slug = sandboxName("window")
  const title = "Window tracker"
  const created = (await api.json<{ id: string }>("POST", base, {
    json: entry,
    slug,
    title,
  }))!
  await expect
    .poll(
      async () =>
        (await api.json<{ status: string }>("GET", `${base}/${created.id}`))!
          .status,
      { timeout: 30_000 }
    )
    .toBe("ready")
  const id = await api.createSandbox(sandboxName("mcp"))
  await api.guestReady(id)
  const call = async (tool: string) =>
    (await api.json<MCPCall>("POST", `/api/e2e/sandboxes/${id}/mcp`, {
      slug,
      tool,
      wait: true,
    }))!
  await expect.poll(async () => (await call("")).tools).toContain("account")
  expect((await call("account")).result?.content[1].text).toBe(
    "not signed in: Studio asked the user to sign in"
  )
  await expect.poll(async () => (await brokerCards(api, env)).length).toBe(1)
  const attempt = (await brokerCards(api, env))[0].mcpLogin!.broker!.attempt
  const windowURL = `${base}/${created.id}/login/${attempt}/window`

  await page.goto(`/e/${env}`)
  const card = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: `${title} wants you to sign in at auth.example.test` })
  await expect(card).toBeVisible()
  await card.getByRole("button", { name: "Sign in", exact: true }).click()
  // The user's own browser stays the second way, for passkeys and trusted devices.
  await expect(
    card.getByRole("button", { name: "Open in my own browser" })
  ).toBeVisible()
  await card.getByRole("button", { name: "Sign in here" }).click()

  // Studio's own window: it names the server and the provider, around the page's frame.
  const win = page.getByRole("dialog", { name: `Sign in to ${title}` })
  await expect(win).toBeVisible()
  await expect(win.getByRole("banner")).toContainText("Studio's login window")
  await expect(win.getByTestId("login-window-host")).toHaveText(
    "auth.example.test"
  )
  const canvas = win.getByLabel("Live view of the browser")
  await expect(canvas).toBeVisible({ timeout: 30_000 })
  const open = (await api.json<LoginWindow>("GET", windowURL))!
  expect(open).toMatchObject({
    state: "open",
    host: "auth.example.test",
    sites: ["example.test"],
  })
  await expect(win).toContainText("Reaches the site example.test")
  // One window per sign-in: asking again gives the same one.
  expect((await api.json<LoginWindow>("POST", windowURL))!.state).toBe("open")

  // The fake provider's page is a sign-in form; "Sign in" spans (40,286)-(200,326) of its
  // 640x400 frame. Pressing it sends the browser to the program's localhost.
  await page.waitForTimeout(300)
  const box = (await canvas.boundingBox())!
  await page.mouse.click(
    box.x + (120 / 640) * box.width,
    box.y + (306 / 400) * box.height
  )

  // The program took the code: the window closed itself, the card closed, and the tool works.
  await expect(win).toHaveCount(0, { timeout: 15_000 })
  await expect(page.getByText(`Signed in to ${title}`)).toBeVisible()
  await expect(card).toHaveCount(0)
  expect((await brokerCards(api, env)).length).toBe(0)
  expect((await call("account")).result?.content[1].text).toMatch(
    /^signed in with token access-/
  )
  expect((await api.json<LoginWindow>("GET", windowURL))!).toMatchObject({
    state: "ended",
    ended: "signed-in",
  })
  // An ended window opens no second one.
  const again = await api.request.post(windowURL)
  expect(again.status()).toBe(422)

  await page.goto(`/e/${env}/settings/mcp/${created.id}?tab=access`)
  await expect(page.getByRole("region", { name: "Sign-in" })).toContainText(
    "in Studio's login window"
  )

  await api.json("DELETE", `${base}/${created.id}`)
  await api.dismissApprovals()
})
