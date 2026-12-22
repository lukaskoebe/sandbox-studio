import {
  addTeammate,
  approvals,
  approvalsButton,
  expect,
  freshHost,
  openApprovals,
  openRow,
  sandboxName,
  test,
} from "./fixtures"

test("a held connection asks; Allow adds a rule and clears the card in every tab", async ({
  page,
  context,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const id = await api.createSandbox(sandboxName("net"))
  const host = `api-${Math.random().toString(36).slice(2, 8)}.example.org`

  // Home lists approvals in place, so the top bar's list has them on other pages.
  await page.goto(`/e/${env}/secrets`)
  const other = await context.newPage()
  await other.goto(`/e/${env}/memory`)
  await api.connect(id, host)

  const card = (await openApprovals(page))
    .getByTestId("approval-card")
    .filter({ hasText: host })
  const otherCard = (await openApprovals(other))
    .getByTestId("approval-card")
    .filter({ hasText: host })
  await expect(card).toBeVisible()
  await expect(otherCard).toBeVisible()

  await card.getByRole("button", { name: "Allow", exact: true }).click()
  await expect(card).toBeHidden()
  await expect(otherCard).toBeHidden()

  // The held connection went through once allowed.
  await expect
    .poll(async () =>
      (await api.guest(id)).connections.find((c) => c.host === host)
    )
    .toMatchObject({ done: true, status: 200, body: `hello from ${host}\n` })

  await page.goto(`/e/${env}/network`)
  await expect(
    page.getByRole("cell", { name: host, exact: true })
  ).toBeVisible()
})

// The race a page opening as a request is held can lose: its first read of the approvals
// answers from before the approval, the approval's event goes out before the page's socket
// opens, and that read is still under way when the socket opens and has everything read again.
test("a page opened as a connection is held shows its approval at once", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const id = await api.createSandbox(sandboxName("race"))
  await api.guestReady(id)
  const host = freshHost("race")

  let answered!: () => void
  const firstRead = new Promise<void>((resolve) => (answered = resolve))
  let land!: () => void
  const landed = new Promise<void>((resolve) => (land = resolve))
  let held = false
  await page.route("**/api/approvals?status=pending", async (route) => {
    if (held) return route.continue()
    held = true
    const response = await route.fetch()
    answered()
    await landed
    await route.fulfill({ response })
  })
  let open!: () => void
  const opened = new Promise<void>((resolve) => (open = resolve))
  // The tab's socket carries the change notices (lib/live.ts); it opens once Studio's does.
  await page.routeWebSocket("**/api/live", async (ws) => {
    await opened
    ws.connectToServer()
  })

  await page.goto(`/e/${env}/secrets`)
  await firstRead
  await api.connect(id, host)
  await expect
    .poll(async () =>
      JSON.stringify(await api.json("GET", "/api/approvals?status=pending"))
    )
    .toContain(host)
  // The socket opens and the page reads again what it has read, its environments among them.
  const reread = page.waitForRequest((r) =>
    r.url().endsWith("/api/environments")
  )
  open()
  await reread
  land()

  // Sooner than the approvals' own refresh every 15 seconds.
  await expect(approvalsButton(page)).toBeVisible({ timeout: 5000 })
  await expect(
    (await openApprovals(page))
      .getByTestId("approval-card")
      .filter({ hasText: host })
  ).toBeVisible()
  await api.dismissApprovals()
})

// The same race with the socket open: the change's notice comes while the page's first read, which
// answered from before the change, is still under way.
test("a change made while a page reads for the first time shows once the page is there", async ({
  page,
  api,
  env,
}) => {
  const host = freshHost("meanwhile")
  let told!: () => void
  const notice = new Promise<void>((resolve) => (told = resolve))
  await page.routeWebSocket("**/api/live", (ws) => {
    const studio = ws.connectToServer()
    studio.onMessage((message) => {
      ws.send(message)
      if (String(message).includes('"topic":"rules"')) told()
    })
  })
  let environments = 0
  page.on("request", (r) => {
    if (r.url().endsWith("/api/environments")) environments++
  })
  let answered!: () => void
  const firstRead = new Promise<void>((resolve) => (answered = resolve))
  let land!: () => void
  const landed = new Promise<void>((resolve) => (land = resolve))
  let reads = 0
  await page.route(`**/api/environments/${env}/rules`, async (route) => {
    if (reads++ > 0) return route.continue()
    const response = await route.fetch()
    answered()
    await landed
    await route.fulfill({ response })
  })

  // The socket has opened, and had the environments read again, before the page reads the rules.
  await page.goto(`/e/${env}/secrets`)
  await expect.poll(() => environments).toBeGreaterThan(1)
  expect(reads).toBe(0)
  await page.getByRole("link", { name: "Network", exact: true }).click()
  await firstRead
  await api.json("POST", `/api/environments/${env}/rules`, {
    host,
    action: "deny",
  })
  await notice
  land()
  await expect(
    page.getByRole("cell", { name: host, exact: true })
  ).toBeVisible()
})

test("requests that arrive together from one sandbox are one card; Allow all makes a rule per host", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const id = await api.createSandbox(sandboxName("group"))
  const hosts = [freshHost("cdn"), freshHost("img"), freshHost("api")]

  await page.goto(`/e/${env}`)
  for (const host of hosts) await api.connect(id, host)

  const group = approvals(page).getByTestId("approval-group")
  await expect(group).toContainText("Network access · 3")
  for (const host of hosts) await expect(group).toContainText(host)
  await expect(approvals(page).getByTestId("approval-card")).toHaveCount(0)
  // The row's Allow all says who its rules cover.
  const allowAll = group.getByRole("button", { name: "Allow all", exact: true })
  await expect(allowAll).toHaveAttribute(
    "title",
    /Each host gets a lasting rule for every computer in \S/
  )

  await allowAll.click()
  await expect(group).toBeHidden()

  // Each host got a rule of its own, made by an approval.
  await page.goto(`/e/${env}/network?origin=approval`)
  for (const host of hosts) {
    await expect(
      page.getByRole("cell", { name: host, exact: true })
    ).toBeVisible()
  }
})

test("Ignore all refuses a card's requests this time and leaves no rule", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const id = await api.createSandbox(sandboxName("ignore"))
  const hosts = [freshHost("scan-a"), freshHost("scan-b"), freshHost("scan-c")]

  await page.goto(`/e/${env}`)
  for (const host of hosts) await api.connect(id, host)

  const group = approvals(page).getByTestId("approval-group")
  await expect(group).toContainText("Network access · 3")
  await group.getByRole("button", { name: "Ignore all", exact: true }).click()
  await expect(group).toBeHidden()

  // No rule was made: the hosts ask again at their next attempt.
  await page.goto(`/e/${env}/network`)
  for (const host of hosts) {
    await expect(
      page.getByRole("cell", { name: host, exact: true })
    ).toHaveCount(0)
  }
  await api.connect(id, hosts[0])
  await page.goto(`/e/${env}`)
  await expect(approvals(page)).toContainText(hosts[0])
})

test("Allow all that loses a request on the way says so, and answers the rest", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const id = await api.createSandbox(sandboxName("lost"))
  const hosts = [freshHost("lost"), freshHost("kept")]

  await page.goto(`/e/${env}`)
  for (const host of hosts) await api.connect(id, host)
  const group = approvals(page).getByTestId("approval-group")
  await expect(group).toContainText("Network access · 2")
  await openRow(group)

  // The first answer doesn't get through, as while Studio restarts.
  let lost = false
  await page.route("**/approvals/*/decide", (route) => {
    if (lost) return route.continue()
    lost = true
    return route.abort("connectionreset")
  })
  await group
    .getByRole("button", { name: "Always allow all", exact: true })
    .click()
  await expect(page.getByText("Could not allow every host")).toBeVisible()
  // One host is left to answer, still open as its group was, and it answers again.
  const card = approvals(page).getByTestId("approval-card")
  await expect(card).toHaveCount(1)
  await expect(
    card.getByRole("button", { name: "Always allow", exact: true })
  ).toBeEnabled()
  await page.unroute("**/approvals/*/decide")
  await api.dismissApprovals()
})

test("Each turns a group into a row per host", async ({ page, api, env }) => {
  await api.dismissApprovals()
  const id = await api.createSandbox(sandboxName("review"))
  const hosts = [freshHost("one"), freshHost("two")]

  await page.goto(`/e/${env}`)
  for (const host of hosts) await api.connect(id, host)
  const group = approvals(page).getByTestId("approval-group")
  await expect(group).toContainText("Network access · 2")

  await group.getByRole("button", { name: "Each", exact: true }).click()
  await expect(group).toBeHidden()
  for (const host of hosts) {
    await expect(
      approvals(page).getByTestId("approval-card").filter({ hasText: host })
    ).toBeVisible()
  }

  await api.dismissApprovals()
})

test("an approval can allow a host for one hour, and the Rules tab counts the rule down", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const id = await api.createSandbox(sandboxName("hour"))
  const host = freshHost("hour")

  await page.goto(`/e/${env}`)
  await api.connect(id, host)
  const card = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: host })
  await expect(card).toBeVisible()
  // The arrow beside the row's Allow picks the hour, and answers at once.
  await card.getByRole("button", { name: "Other ways to allow" }).click()
  const before = Date.now()
  await page.getByRole("menuitem", { name: "For 1 hour" }).click()
  await expect(card).toBeHidden()

  await page.goto(`/e/${env}/network`)
  await expect(page.getByRole("row").filter({ hasText: host })).toContainText(
    /expires in \d+ min/
  )
  // The card names the hour and Studio counts it: the rule ends an hour after the answer.
  const rules = await api.json<{ host: string; expiresAt?: string }[]>(
    "GET",
    `/api/environments/${env}/rules`
  )
  const ends = Date.parse(rules?.find((r) => r.host === host)?.expiresAt ?? "")
  expect(ends).toBeGreaterThan(before + 59 * 60_000)
  expect(ends).toBeLessThan(Date.now() + 61 * 60_000)

  // The same answer in the API's words, as a script or the command line gives it; a time the
  // kind doesn't take is refused and leaves the request waiting.
  const other = freshHost("halfhour")
  await api.connect(id, other)
  type Pending = { id: string; subject: string; lifetimes?: string[] }
  let pending: Pending | undefined
  await expect
    .poll(async () => {
      const list = await api.json<Pending[]>(
        "GET",
        `/api/environments/${env}/approvals?status=pending`
      )
      pending = list?.find((a) => a.subject.includes(other))
      return pending
    })
    .toBeTruthy()
  expect(pending!.lifetimes).toEqual(["once", "time", "always"])
  const decide = `/api/environments/${env}/approvals/${pending!.id}/decide`
  const refused = await page.request.post(decide, {
    data: { action: "allow", lifetime: "session" },
  })
  expect(refused.status()).toBe(422)
  const allowed = await page.request.post(decide, {
    data: { action: "allow", lifetime: "30m", options: { ports: [] } },
  })
  expect(allowed.status()).toBe(200)
  const after = await api.json<
    { host: string; ports: number[]; expiresAt?: string }[]
  >("GET", `/api/environments/${env}/rules`)
  const half = after?.find((r) => r.host === other)
  expect(half?.ports).toEqual([])
  expect(Date.parse(half?.expiresAt ?? "")).toBeLessThan(
    Date.now() + 31 * 60_000
  )
})

test("allow once and deny once answer the held connection without a rule; Activity says once", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const id = await api.createSandbox(sandboxName("once"))
  const allowed = freshHost("once-allow")
  const denied = freshHost("once-deny")

  await page.goto(`/e/${env}`)
  await api.connect(id, allowed)
  let card = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: allowed })
  await card.getByRole("button", { name: "Other ways to allow" }).click()
  await page.getByRole("menuitem", { name: "Once, with no rule" }).click()
  await expect(card).toBeHidden()
  await expect
    .poll(async () =>
      (await api.guest(id)).connections.find((c) => c.host === allowed)
    )
    .toMatchObject({ done: true, status: 200, body: `hello from ${allowed}\n` })

  await api.connect(id, denied)
  card = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: denied })
  await openRow(card)
  await card.getByRole("button", { name: "Options", exact: true }).click()
  await card.getByRole("button", { name: "Once", exact: true }).click()
  await card.getByRole("button", { name: "Deny once", exact: true }).click()
  await expect(card).toBeHidden()
  await expect
    .poll(async () =>
      (await api.guest(id)).connections.find((c) => c.host === denied)
    )
    .toMatchObject({ done: true, status: 403 })

  // Neither answer made a rule, and Activity names both.
  await page.goto(`/e/${env}/network?q=once-`)
  // A Studio of its own may have no rules at all yet.
  await expect(
    page.getByText(/^No rules (match these filters\.|yet\.)/)
  ).toBeVisible()
  await page.goto(`/e/${env}/activity?kind=network`)
  await expect(
    page.getByRole("row").filter({ hasText: allowed })
  ).toContainText("Approved once")
  await expect(page.getByRole("row").filter({ hasText: denied })).toContainText(
    "Denied once"
  )
})

// A browser navigation to a new site asks with the site. Allowing it for the session lets it
// through without a rule; a plain Allow makes a rule and approves the site for the session too,
// so the page's requests to other hosts pass without asking.
test("an allowed navigation approves its site, and the page's requests pass", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const teammate = await addTeammate(api, env, `browser-${freshLabel()}`)
  const id = await api.createSandbox(sandboxName("nav"), teammate)
  const label = freshLabel()
  const request = (host: string, site?: string) =>
    api.json<{ outcome: string }>("POST", "/api/e2e/requests", {
      sandboxId: id,
      host,
      port: 443,
      method: "GET",
      path: site ? "/" : "/app.js",
      navigation: !!site,
      site,
    })

  await page.goto(`/e/${env}`)
  const sessionHost = `www.${label}.example.org`
  let decided = request(sessionHost, `${label}.example.org`)
  let card = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: sessionHost })
  await openRow(card)
  await card.getByRole("button", { name: "Options", exact: true }).click()
  await card.getByRole("button", { name: "This session", exact: true }).click()
  await expect(card).toContainText(
    `Allows the site ${label}.example.org in this browser until it stops.`
  )
  await card
    .getByRole("button", { name: "Allow for session", exact: true })
    .click()
  await expect(card).toBeHidden()
  await expect(decided).resolves.toEqual({ outcome: "allowed" })

  const ruleHost = `docs.${label}.example.com`
  decided = request(ruleHost, `${label}.example.com`)
  card = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: ruleHost })
  await openRow(card)
  await card.getByRole("button", { name: ruleHost, exact: true }).click()
  await card.getByRole("button", { name: "Always allow", exact: true }).click()
  await expect(card).toBeHidden()
  await expect(decided).resolves.toEqual({ outcome: "allowed" })
  // The page is on an approved site: its requests to other hosts don't ask.
  await expect(request(`cdn.${label}.example.net`)).resolves.toEqual({
    outcome: "allowed",
  })

  await page.goto(`/e/${env}/network?q=${label}`)
  await expect(
    page.getByRole("cell", { name: sessionHost, exact: true })
  ).toBeHidden()
  await expect(
    page.getByRole("row").filter({ hasText: ruleHost })
  ).toBeVisible()
})

// A browser's request can be allowed for the browser session, without a rule, or by a rule for
// the teammate's browser: the sandbox's own connections to the host still ask.
test("a browser request can be allowed for the session, or by a rule for the teammate's browser", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const name = `browser-${freshLabel()}`
  const teammate = await addTeammate(api, env, name)
  const id = await api.createSandbox(sandboxName("where"), teammate)
  const label = freshLabel()
  const session = `cdn.${label}.example.net`
  const browserOnly = `api.${label}.example.org`
  const request = (host: string) =>
    api.json<{ outcome: string }>("POST", "/api/e2e/requests", {
      sandboxId: id,
      host,
      port: 443,
      method: "GET",
      path: "/lib.js",
    })

  await page.goto(`/e/${env}`)
  let decided = request(session)
  let card = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: session })
  await openRow(card)
  await card.getByRole("button", { name: "Options", exact: true }).click()
  await card.getByRole("button", { name: session, exact: true }).click()
  await card.getByRole("button", { name: "This session", exact: true }).click()
  await card
    .getByRole("button", { name: "Allow for session", exact: true })
    .click()
  await expect(card).toBeHidden()
  await expect(decided).resolves.toEqual({ outcome: "allowed" })
  // The next request of the browser passes without asking.
  await expect(request(session)).resolves.toEqual({ outcome: "allowed" })

  decided = request(browserOnly)
  card = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: browserOnly })
  await openRow(card)
  await card.getByRole("button", { name: "Options", exact: true }).click()
  // The teammate's approval scope, the environment, preselects all browsers.
  await expect(
    card.getByRole("button", { name: "All browsers", exact: true })
  ).toHaveAttribute("aria-pressed", "true")
  await card
    .getByRole("button", { name: `${name}'s browser`, exact: true })
    .click()
  await card.getByRole("button", { name: browserOnly, exact: true }).click()
  await card.getByRole("button", { name: "Always allow", exact: true }).click()
  await expect(card).toBeHidden()
  await expect(decided).resolves.toEqual({ outcome: "allowed" })

  // The sandbox's own connection to the host still asks.
  await api.connect(id, browserOnly)
  await expect(
    approvals(page)
      .getByTestId("approval-card")
      .filter({ hasText: browserOnly })
  ).toBeVisible()
  await api.dismissApprovals()

  await page.goto(`/e/${env}/network?q=${label}`)
  await expect(
    page.getByRole("row").filter({ hasText: browserOnly })
  ).toContainText("browser only")
  await expect(
    page.getByRole("row").filter({ hasText: browserOnly })
  ).toContainText(name)
  await expect(
    page.getByRole("cell", { name: session, exact: true })
  ).toBeHidden()
})

function freshLabel() {
  return Math.random().toString(36).slice(2, 8)
}

test("an approval shows once: on the teammate's home, not also in the top bar's list", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const teammate = await addTeammate(api, env, `Once ${sandboxName("t")}`)
  const id = await api.createSandbox(sandboxName("once"), teammate)
  const host = `once-${Math.random().toString(36).slice(2, 8)}.example.org`

  await page.goto(`/e/${env}/teammates/${teammate}`)
  await api.connect(id, host)
  const cards = page.getByTestId("approval-card").filter({ hasText: host })
  await expect(cards).toHaveCount(1)
  // Up there it is only counted.
  await expect(approvalsButton(page)).toHaveCount(0)
  // Elsewhere the list has it.
  await page.goto(`/e/${env}/secrets`)
  await openApprovals(page)
  await expect(cards).toHaveCount(1)
  await api.dismissApprovals()
})

test("a rule made from an approval keeps the note written on it, or one that says where it came from", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const name = sandboxName("note")
  const id = await api.createSandbox(name)
  const noted = freshHost("noted")
  const plain = freshHost("plain")

  await page.goto(`/e/${env}`)
  await api.connect(id, noted)
  const card = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: noted })
  await openRow(card)
  await card.getByRole("button", { name: "Options", exact: true }).click()
  await card
    .getByRole("textbox", { name: "Why? (saved on the rule)" })
    .fill("pip installs for the docs build")
  await card.getByRole("button", { name: "Always allow", exact: true }).click()
  await expect(card).toBeHidden()

  await api.connect(id, plain)
  const plainCard = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: plain })
  await plainCard.getByRole("button", { name: "Allow", exact: true }).click()
  await expect(plainCard).toBeHidden()

  await page.goto(`/e/${env}/network`)
  await expect(page.getByRole("row").filter({ hasText: noted })).toContainText(
    "pip installs for the docs build"
  )
  await expect(page.getByRole("row").filter({ hasText: plain })).toContainText(
    `Allowed for ${name} on`
  )

  await page.goto(`/e/${env}/activity`)
  await expect(page.getByRole("row").filter({ hasText: noted })).toContainText(
    "pip installs for the docs build"
  )
})

// git over SSH to a forge's host asks for port 22; the card points to the HTTPS URL and
// Studio's git remote instead.
test("a connection to a forge's SSH port offers a forge", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const id = await api.createSandbox(sandboxName("ssh"))
  await page.goto(`/e/${env}`)
  await api.connect(id, "codeberg.org", 22)
  const card = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: "codeberg.org" })
  await openRow(card)
  await expect(card.getByText(/This is git over SSH/)).toBeVisible()
  await card.getByRole("button", { name: "Add forge for codeberg.org" }).click()
  await expect(page).toHaveURL(/\/settings\/forges\?add=/)
  // The forge's address alone is detected, with no repository.
  await expect(
    page
      .getByRole("dialog", { name: "Add forge" })
      .getByRole("region", { name: "What Studio found" })
  ).toContainText("codeberg.org runs Forgejo")
  await api.dismissApprovals()
})

// The curated list allows a host's reads. A sandbox's write asks, shows what it is, and its rule
// covers writes like it, not every write to the host.
test("a sandbox's write to a read-only curated host has a card of its own", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const id = await api.createSandbox(sandboxName("write"))
  const owner = freshLabel()
  const request = (method: string, path: string) =>
    api.json<{ outcome: string }>("POST", "/api/e2e/requests", {
      sandboxId: id,
      host: "github.com",
      port: 443,
      method,
      path,
      curated: true,
    })

  // Home's cards say why a write asks; the top bar's rows have only the request.
  await page.goto(`/e/${env}`)
  await expect(request("GET", `/${owner}/a.git/info/refs`)).resolves.toEqual({
    outcome: "allowed",
  })

  const push = `/${owner}/a.git/git-receive-pack`
  const decided = request("POST", push)
  const card = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: push })
  await openRow(card)
  await expect(card).toContainText("The curated list allows only reads")
  // Another write doesn't join the card: it has its own.
  const other = request("PUT", `/${owner}/other`)
  const otherCard = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: `/${owner}/other` })
  await openRow(otherCard)
  await expect(otherCard).toContainText("The curated list allows only reads")
  await expect(card).not.toContainText(`/${owner}/other`)

  await otherCard
    .getByRole("button", { name: "Always deny", exact: true })
    .click()
  await expect(other).resolves.toEqual({ outcome: "denied" })

  await card.getByRole("button", { name: "Always allow", exact: true }).click()
  await expect(card).toBeHidden()
  await expect(decided).resolves.toEqual({ outcome: "allowed" })

  // The rule covers POSTs under the path it suggested, and not the host's other writes.
  await expect(request("POST", `/${owner}/a.git/more`)).resolves.toEqual({
    outcome: "allowed",
  })
  const third = request("POST", `/someone-else-${owner}/b.git/git-receive-pack`)
  const thirdCard = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: `/someone-else-${owner}/` })
  await openRow(thirdCard)
  await thirdCard
    .getByRole("button", { name: "Always deny", exact: true })
    .click()
  await expect(third).resolves.toEqual({ outcome: "denied" })
})

// A write whose headers name another method could be any method upstream, so an allow of its
// own method doesn't cover it: its card starts at the host, which Studio takes.
test("a write whose headers name another method starts as an allow of the host", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const id = await api.createSandbox(sandboxName("override"))
  const path = `/${freshLabel()}/image/manifests/latest`
  await page.goto(`/e/${env}`)
  const decided = api.json<{ outcome: string }>("POST", "/api/e2e/requests", {
    sandboxId: id,
    host: "quay.io",
    port: 443,
    method: "GET",
    path,
    curated: true,
    override: true,
  })
  const card = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: path })
  await openRow(card)
  await expect(card).toContainText("The curated list allows only reads")
  const level = card.getByRole("group", { name: "Host pattern" })
  await expect(level.getByRole("button", { pressed: true })).toHaveText(
    "quay.io"
  )
  await card.getByRole("button", { name: "Always allow", exact: true }).click()
  await expect(card).toBeHidden()
  await expect(decided).resolves.toEqual({ outcome: "allowed" })

  type Rule = { id: string; host: string; method?: string }
  const rules = (await api.json<Rule[]>(
    "GET",
    `/api/environments/${env}/rules`
  ))!.filter((r) => r.host === "quay.io")
  expect(rules.map((r) => r.method ?? "")).toEqual([""])
  for (const r of rules)
    await api.json("DELETE", `/api/environments/${env}/rules/${r.id}`)
})

// A page's CORS preflight asks as the request it announces, and Once lets that request follow.
test("a CORS preflight asks as its request, and Once lets the request follow", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const id = await api.createSandbox(sandboxName("cors"))
  const host = `api.${freshLabel()}.example.com`
  const request = (method: string, preflight?: string) =>
    api.json<{ outcome: string }>("POST", "/api/e2e/requests", {
      sandboxId: id,
      host,
      port: 443,
      method,
      path: "/v1/orders",
      preflight,
    })

  await page.goto(`/e/${env}`)
  const asked = request("OPTIONS", "POST")
  const card = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: host })
  await openRow(card)
  await expect(card).toContainText("POST /v1/orders")
  await expect(card).toContainText(
    "(a CORS preflight). Once lets both through."
  )
  await card.getByRole("button", { name: "Options", exact: true }).click()
  await card.getByRole("button", { name: "Once", exact: true }).click()
  await card.getByRole("button", { name: "Allow once", exact: true }).click()
  await expect(card).toBeHidden()
  await expect(asked).resolves.toEqual({ outcome: "allowed" })
  await expect(request("POST")).resolves.toEqual({ outcome: "allowed" })
})

test("a CORS preflight's request rule names the request's method and covers what follows", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const id = await api.createSandbox(sandboxName("cors-rule"))
  const host = `api.${freshLabel()}.example.com`
  const request = (method: string, path: string, preflight?: string) =>
    api.json<{ outcome: string }>("POST", "/api/e2e/requests", {
      sandboxId: id,
      host,
      port: 443,
      method,
      path,
      preflight,
    })

  await page.goto(`/e/${env}`)
  const asked = request("OPTIONS", "/v1/orders", "POST")
  const card = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: host })
  await openRow(card)
  // An OPTIONS rule would let the preflight through and leave the POST to ask again.
  const rule = card.getByRole("button", { name: "POST /v1/*", exact: true })
  await expect(rule).toHaveAttribute("title", "Only POST /v1/* requests")
  await rule.click()
  await card.getByRole("button", { name: "Always allow", exact: true }).click()
  await expect(card).toBeHidden()
  await expect(asked).resolves.toEqual({ outcome: "allowed" })
  await expect(request("POST", "/v1/payments")).resolves.toEqual({
    outcome: "allowed",
  })
})
