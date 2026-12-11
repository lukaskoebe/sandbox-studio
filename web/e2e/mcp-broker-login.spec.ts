import { approvals, expect, sandboxName, test, type Api } from "./fixtures"

// A local MCP server whose own program signs in (docs/mcp.md#signing-in-to-a-local-server). The
// broker's fake guest (internal/e2e/broker_login.go) runs a scripted server whose account tool,
// before a sign-in, registers a client with a loopback redirect at the fake authorization
// server, listens on that port in the broker, and runs open-url with the authorize page, as
// xdg-open would. Studio raises a card. The user signs in in their own browser, which ends on
// localhost:<port> and doesn't load there; they paste that address, and Studio replays it in the
// broker, where the program redeems the code. The browser can't reach the fake provider, so the
// test answers its page, as a user who signs in would.

type MCPCall = {
  id: number
  done: boolean
  tools?: string[]
  result?: { content: { type: string; text: string }[]; isError?: boolean }
  error?: string
}

type Approval = {
  id: string
  kind: string
  mcpLogin?: {
    mcpId: string
    broker?: { attempt: string; host: string; port: number; url: string }
  }
}

const entry = JSON.stringify({
  mcpServers: {
    tracker: { command: "npx", args: ["-y", "@e2e/tracker-login@1.0.0"] },
  },
})

/** The pending sign-in cards a local server's program raised. */
async function brokerCards(api: Api, env: string) {
  const all =
    (await api.json<Approval[]>(
      "GET",
      `/api/environments/${env}/approvals?status=pending`
    )) ?? []
  return all.filter((a) => a.kind === "mcp.login" && a.mcpLogin?.broker)
}

test("a local MCP server's program asks for a sign-in: the card, the user's own browser, the pasted address", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  // The provider answers at once with a code, and sends the browser to the program's port.
  await page.context().route("https://auth.example.test/**", async (route) => {
    const answer = await api.json<{ location: string }>(
      "POST",
      "/api/e2e/oauth/authorize",
      { url: route.request().url() }
    )
    await route.fulfill({
      status: 302,
      headers: { location: answer!.location },
    })
  })

  const base = `/api/environments/${env}/mcp`
  const slug = sandboxName("signin")
  const title = "Login tracker"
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
  await expect
    .poll(async () => (await call("")).tools?.sort())
    .toEqual(["account", "lookup", "search"])

  // The program wants a sign-in: it opened the provider's page, and Studio raised a card.
  const first = await call("account")
  expect(first.result?.content[1].text).toBe(
    "not signed in: Studio asked the user to sign in"
  )
  await expect.poll(async () => (await brokerCards(api, env)).length).toBe(1)
  const payload = (await brokerCards(api, env))[0].mcpLogin!.broker!
  expect(payload).toMatchObject({ host: "auth.example.test" })
  expect(payload.port).toBeGreaterThan(43000)

  // Studio replays only the port and path the program asked the provider to send back to.
  const replay = `${base}/${created.id}/login/${payload.attempt}/replay`
  for (const url of [
    `http://localhost:${payload.port + 1}/callback?code=x`,
    `http://example.com:${payload.port}/callback?code=x`,
    `http://localhost:${payload.port}/other?code=x`,
  ]) {
    const res = await api.request.post(replay, { data: { url } })
    expect(res.status(), url).toBe(422)
  }

  await page.goto(`/e/${env}`)
  const card = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: `${title} wants you to sign in at auth.example.test` })
  await expect(card).toBeVisible()
  await card.getByRole("button", { name: "Sign in", exact: true }).click()
  await expect(card).toContainText("Studio holds no token")

  // Open in my own browser: the tab signs in and ends on localhost, where nothing listens on
  // the user's computer, so the page doesn't load. The address is in its address bar.
  const tab = page.waitForEvent("popup")
  const back = page
    .context()
    .waitForEvent("request", (r) =>
      r.url().startsWith(`http://localhost:${payload.port}/callback?`)
    )
  await card.getByRole("button", { name: "Open in my own browser" }).click()
  const own = await tab
  const ended = (await back).url()
  expect(ended).toContain("code=")
  await own.close()

  // A wrong state: the program refuses it, the card says how it went and stays.
  const field = card.getByLabel("Paste the address your browser ended on")
  await field.fill(ended.replace(/state=[^&]+/, "state=wrong"))
  await card.getByRole("button", { name: "Hand it over" }).click()
  await expect(card.getByRole("status")).toContainText(
    `${title} answered HTTP 400`
  )
  await expect(card.getByRole("status")).toContainText("Wrong sign-in")

  // The address it ended on: the program redeems the code, and the card closes.
  await field.fill(ended)
  await card.getByRole("button", { name: "Hand it over" }).click()
  await expect(card).toHaveCount(0)
  const signedIn = await call("account")
  expect(signedIn.result?.content[1].text).toMatch(
    /^signed in with token access-/
  )

  // Its page knows when and how, and that the program keeps the sign-in.
  await page.goto(`/e/${env}/settings/mcp/${created.id}?tab=access`)
  const region = page.getByRole("region", { name: "Sign-in" })
  await expect(region).toContainText("with the address you pasted")
  await expect(region).toContainText("auth.example.test")
  await expect(region).toContainText("A reinstall keeps it")

  // Studio doesn't know its token files: Forget the sign-in resets the program's home.
  await region.getByRole("button", { name: "Forget the sign-in" }).click()
  const confirm = page.getByRole("alertdialog")
  await expect(confirm).toContainText("resets the program's home")
  await confirm.getByRole("button", { name: "Forget the sign-in" }).click()
  await expect(region).toContainText("No sign-in through Studio yet")
  const forgotten = await call("account")
  expect(forgotten.result?.content[1].text).toBe(
    "not signed in: Studio asked the user to sign in"
  )
  await expect.poll(async () => (await brokerCards(api, env)).length).toBe(1)

  await api.json("DELETE", `${base}/${created.id}`)
  await api.dismissApprovals()
})

test("a local MCP server's program that prints a device code: the card shows it", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const base = `/api/environments/${env}/mcp`
  const slug = sandboxName("device")
  const title = "Device tracker"
  const created = (await api.json<{ id: string }>("POST", base, {
    json: JSON.stringify({
      mcpServers: {
        tracker: {
          command: "npx",
          args: ["-y", "@e2e/tracker-login-device@1.0.0"],
        },
      },
    }),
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

  // The program printed a code to stderr as it opened the page: the card has both.
  await page.goto(`/e/${env}`)
  const card = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: `${title} wants you to sign in at auth.example.test` })
  await card.getByRole("button", { name: "Sign in", exact: true }).click()
  await expect(card).toContainText("Open auth.example.test and enter")
  await expect(card).toContainText("WDJB-MJHT")
  await expect(
    card.getByRole("button", { name: "Open auth.example.test" })
  ).toBeVisible()
  await expect(
    card.getByLabel("Paste the address your browser ended on")
  ).toBeVisible()

  await api.json("DELETE", `${base}/${created.id}`)
  await api.dismissApprovals()
})
