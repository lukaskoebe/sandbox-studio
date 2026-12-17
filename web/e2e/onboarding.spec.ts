import { addTeammate, approvals, expect, sandboxName, test } from "./fixtures"

// The login fixture puts the onboarding away for every other spec; these bring it back and put
// it away again after, since a worker's specs share one Studio.
test.afterEach(async ({ api, env }) => {
  await api.json("PUT", `/api/onboarding?env=${env}`, {
    seen: [],
    dismissed: true,
    tipsOff: true,
    notes: ["browser-password", "studio-repository"],
  })
})

test("Home's Get to know Studio card starts a first task in a new chat", async ({
  page,
  api,
  env,
}) => {
  const teammate = await addTeammate(
    api,
    env,
    `Onboard ${Math.random().toString(36).slice(2, 6)}`
  )
  await api.createSandbox(sandboxName("onboard"), teammate)
  await api.json("PUT", `/api/onboarding?env=${env}`, {
    seen: [],
    dismissed: false,
    tipsOff: true,
  })

  await page.goto(`/e/${env}`)
  const card = page.getByRole("region", { name: "Get to know Studio" })
  await expect(card).toBeVisible()
  for (const name of [
    "Network",
    "Pushes and PRs",
    "Browser",
    "Previews",
    "Secrets",
  ])
    await expect(
      card.getByRole("listitem").filter({ hasText: name })
    ).toHaveCount(1)
  // Secrets links to its page until the environment has one; other specs may have added one.
  const o = (await api.json<{ features: { key: string; happened: boolean }[] }>(
    "GET",
    `/api/onboarding?env=${env}`
  ))!
  if (!o.features.find((f) => f.key === "secret")?.happened)
    await expect(card.getByRole("link", { name: "Try it" })).toHaveAttribute(
      "href",
      `/e/${env}/secrets`
    )

  // The first starter is picked; Start opens the teammate's home with it in the composer.
  const tasks = card.getByRole("radiogroup", { name: "First task" })
  await expect(tasks.getByRole("radio").first()).toHaveAttribute(
    "aria-checked",
    "true"
  )
  await card.getByRole("button", { name: /^Start with / }).click()
  await expect(page).toHaveURL(/\/teammates\/[^/?]+\?computer=/)
  await expect(
    page.getByRole("main").getByRole("textbox", { name: "Message" })
  ).toContainText("health check endpoint")

  // Not now puts the card away.
  await page.goto(`/e/${env}`)
  await card.getByRole("button", { name: "Not now" }).click()
  await expect(card).toBeHidden()
  await expect
    .poll(
      async () =>
        (await api.json<{ dismissed: boolean }>(
          "GET",
          `/api/onboarding?env=${env}`
        ))!.dismissed
    )
    .toBe(true)
})

test("a feature's tip shows the first time it happens, once, and Settings shows them again", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const id = await api.createSandbox(sandboxName("tips"))
  await api.json("PUT", `/api/onboarding?env=${env}`, {
    seen: [],
    dismissed: false,
    tipsOff: false,
  })

  // The first held request: its card on Home carries the network tip.
  await page.goto(`/e/${env}`)
  await api.connect(
    id,
    `tip-${Math.random().toString(36).slice(2, 8)}.example.org`
  )
  await expect(
    approvals(page)
      .getByTestId(/^approval-(card|group)$/)
      .first()
  ).toBeVisible()
  // The request itself ticks Network off on the card.
  const card = page.getByRole("region", { name: "Get to know Studio" })
  const network = card.getByRole("listitem").filter({ hasText: "Network" })
  await expect(network.getByLabel("seen")).toBeVisible()
  const tip = page.getByTestId("feature-tip")
  await expect(tip).toHaveAttribute("data-feature", "network")
  await expect(tip).toContainText("1 of 5 · Network")
  await expect(tip).toContainText("A request needs you")
  await tip.getByRole("button", { name: "Got it" }).click()
  await expect(tip).toBeHidden()
  await page.reload()
  await expect(
    approvals(page)
      .getByTestId(/^approval-(card|group)$/)
      .first()
  ).toBeVisible()
  await expect(tip).toBeHidden()

  // The Secrets page explains itself at Add secret; Stop tips closes every tip.
  await page.goto(`/e/${env}/secrets`)
  await expect(tip).toHaveAttribute("data-feature", "secret")
  await tip.getByRole("button", { name: "Stop tips" }).click()
  await expect(tip).toBeHidden()
  await expect
    .poll(
      async () =>
        (await api.json<{ tipsOff: boolean }>(
          "GET",
          `/api/onboarding?env=${env}`
        ))!.tipsOff
    )
    .toBe(true)
  await page.reload()
  // The header's button; an environment without secrets has another in its empty page.
  await expect(
    page.getByRole("button", { name: "Add secret" }).first()
  ).toBeVisible()
  await expect(tip).toBeHidden()

  // Settings → General shows them again. The request is answered first: with every tip unseen
  // again, its card over the page would carry the network tip, which comes first.
  await api.dismissApprovals()
  await page.goto(`/e/${env}/settings`)
  await page.getByRole("button", { name: "Show tips again" }).click()
  await page.goto(`/e/${env}/secrets`)
  await expect(tip).toHaveAttribute("data-feature", "secret")
})

test("Home suggests a Studio repository once its teammates have worked a little", async ({
  page,
  api,
  env,
}) => {
  await api.json("PUT", `/api/onboarding?env=${env}`, {
    seen: [],
    dismissed: true,
    tipsOff: true,
    notes: ["browser-password"],
  })
  // The server suggests it after a few chats, which a worker's other specs may have had.
  await page.route("**/api/onboarding?*", async (route) => {
    const res = await route.fetch()
    const body = await res.json()
    if (!body.notes.includes("studio-repository"))
      body.suggest = "studio-repository"
    await route.fulfill({ response: res, json: body })
  })
  await addTeammate(api, env, `Repo ${Math.random().toString(36).slice(2, 6)}`)
  await api.dismissApprovals()
  await page.goto(`/e/${env}`)
  const suggestion = page.getByRole("region", { name: "Suggestion" })
  await expect(suggestion).toContainText("a Studio repository")
  await page.screenshot({ path: "test-results/suggest-repository.png" })
  await suggestion.getByRole("button", { name: "Dismiss" }).click()
  await expect(suggestion).toBeHidden()
  await page.reload()
  await expect(
    page.getByText(/need(s)? you|Nothing needs you/)
  ).not.toHaveCount(0)
  await expect(suggestion).toBeHidden()
})
