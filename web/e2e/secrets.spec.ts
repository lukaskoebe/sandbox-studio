import type { Response } from "@playwright/test"
import {
  openRow,
  addTeammate,
  approvals,
  expect,
  sandboxName,
  terminal,
  test,
} from "./fixtures"

test("a secret reaches the guest only as its placeholder", async ({
  page,
  api,
  env,
}) => {
  const id = await api.createSandbox(sandboxName("sec"))
  const suffix = Math.random().toString(36).slice(2, 8)
  const name = `E2E_TOKEN_${suffix.toUpperCase()}`
  const value = `e2e-secret-value-${suffix}`

  // Every API response the page reads, to check none carries the value.
  const responses: Promise<string>[] = []
  const record = (r: Response) => {
    const type = r.headers()["content-type"] ?? ""
    if (r.url().includes("/api/") && type.includes("json"))
      responses.push(r.text().catch(() => ""))
  }
  page.on("response", record)

  await page.goto(`/e/${env}/secrets`)
  await page.getByRole("button", { name: "Add secret" }).first().click()
  const dialog = page.getByRole("dialog", { name: "Add secret" })
  await dialog.getByLabel("Name", { exact: true }).fill(name)
  await dialog.getByLabel("Value", { exact: true }).fill(value)
  await dialog.getByLabel("Hosts", { exact: true }).fill("api.example.com")
  await dialog.getByLabel("Hosts", { exact: true }).press("Enter")
  await dialog.getByRole("button", { name: "Add secret" }).click()
  await expect(dialog).toBeHidden()

  const secrets = await api.json<{ name: string; placeholder: string }[]>(
    "GET",
    `/api/environments/${env}/secrets`
  )
  const placeholder = secrets!.find((s) => s.name === name)!.placeholder
  expect(placeholder).toMatch(/^studio-/)
  await expect(page.getByRole("row").filter({ hasText: name })).toContainText(
    placeholder
  )

  // The guest's config carries the placeholder, and a shell sees it.
  await expect
    .poll(async () => (await api.guest(id)).env[name])
    .toBe(placeholder)
  await page.goto(`/e/${env}/sandboxes/${id}`)
  const term = terminal(page)
  await term.run(`printenv ${name}`)
  await expect(term.line(placeholder)).toHaveCount(1)

  page.off("response", record)
  // The body of a response the page dropped halfway may never come, and the page didn't read it.
  const dropped = page.waitForTimeout(5000).then(() => "")
  const bodies = await Promise.all(
    responses.map((body) => Promise.race([body, dropped]))
  )
  expect(bodies.length).toBeGreaterThan(0)
  for (const path of [
    `/api/environments/${env}/secrets`,
    `/api/environments/${env}/sandboxes/${id}`,
    `/api/e2e/sandboxes/${id}`,
  ])
    bodies.push(await (await api.request.get(path)).text())
  for (const body of bodies) expect(body).not.toContain(value)
})

test("secrets are grouped by scope, and a teammate's settings list what its sandboxes see", async ({
  page,
  api,
  env,
}) => {
  const suffix = Math.random().toString(36).slice(2, 8)
  const teammate = `Sec${suffix}`
  const teammateId = await addTeammate(api, env, teammate)
  const sbName = sandboxName("scoped")
  const sandboxId = await api.createSandbox(sbName, teammateId)
  const shared = `E2E_SHARED_${suffix.toUpperCase()}`
  const plain = `E2E_PLAIN_${suffix.toUpperCase()}`
  const own = `E2E_SANDBOX_${suffix.toUpperCase()}`
  const add = (name: string, scope: object) =>
    api.json("POST", `/api/environments/${env}/secrets`, {
      name,
      value: "e2e-value",
      hosts: ["api.example.com"],
      ...scope,
    })
  await add(shared, {})
  await add(plain, {})
  await add(shared, { teammateIds: [teammateId] })
  await add(own, { sandboxId })

  // The Secrets page has a section per scope, named after its teammate or sandbox.
  await page.goto(`/e/${env}/secrets`)
  const section = (name: string) => page.getByRole("region", { name })
  const environment = section("Environment")
  await expect(environment.getByRole("row", { name: shared })).toBeVisible()
  await expect(environment.getByRole("row", { name: own })).toHaveCount(0)
  const teammateSection = section(`Teammate ${teammate}`)
  await expect(teammateSection.getByRole("heading")).toHaveText(
    `Teammate ${teammate}`
  )
  await expect(teammateSection.getByRole("row", { name: shared })).toBeVisible()
  await expect(
    section(`Computer ${sbName}`).getByRole("row", { name: own })
  ).toBeVisible()

  // The teammate's settings list its secrets, its sandbox's and the inherited ones.
  await page.goto(
    `/e/${env}/teammates/${teammateId}?profile=settings&open=secrets`
  )
  const secrets = page.getByRole("region", { name: "Secrets" })
  const rows = secrets.getByRole("row")
  await expect(
    rows.filter({ hasText: shared }).filter({ hasText: "Inherited" })
  ).toContainText(`replaced by ${teammate}'s`)
  await expect(
    rows.filter({ hasText: shared }).filter({ hasNotText: "Inherited" })
  ).toContainText("replaces the environment's")
  await expect(rows.filter({ hasText: plain })).toContainText("Inherited")
  await expect(rows.filter({ hasText: own })).toContainText(
    `Computer ${sbName}`
  )

  // A secret added here is the teammate's.
  const added = `E2E_MINE_${suffix.toUpperCase()}`
  await secrets.getByRole("button", { name: "Add secret" }).click()
  const dialog = page.getByRole("dialog", { name: "Add secret" })
  await expect(dialog.getByLabel("Scope")).toContainText("Teammates")
  await expect(
    dialog
      .getByRole("group", { name: "Teammates who see it" })
      .getByRole("checkbox", { name: teammate })
  ).toBeChecked()
  await dialog.getByLabel("Name", { exact: true }).fill(added)
  await dialog.getByLabel("Value", { exact: true }).fill("e2e-value")
  await dialog.getByLabel("Hosts", { exact: true }).fill("api.example.com")
  await dialog.getByRole("button", { name: "Add secret" }).click()
  await expect(dialog).toBeHidden()
  await expect(rows.filter({ hasText: added })).toContainText(teammate)
  const list = await api.json<
    { name: string; teammateIds?: string[]; sandboxId?: string }[]
  >("GET", `/api/environments/${env}/secrets`)
  const created = list!.find((s) => s.name === added)!
  expect(created.teammateIds).toEqual([teammateId])
  expect(created.sandboxId).toBeFalsy()
})

test("a secret is renamed and shared with a second teammate, then moved to the environment", async ({
  page,
  api,
  env,
}) => {
  const suffix = Math.random().toString(36).slice(2, 8)
  const [ada, bob] = [`Ada${suffix}`, `Bob${suffix}`]
  const adaId = await addTeammate(api, env, ada)
  const bobId = await addTeammate(api, env, bob)
  const name = `E2E_ONE_${suffix.toUpperCase()}`
  const renamed = `E2E_BOTH_${suffix.toUpperCase()}`
  const created = (await api.json<{ id: string; placeholder: string }>(
    "POST",
    `/api/environments/${env}/secrets`,
    {
      name,
      value: "e2e-value",
      hosts: ["api.example.com"],
      teammateIds: [adaId],
    }
  ))!
  const read = async () =>
    (await api.json<
      {
        id: string
        name: string
        teammateIds?: string[]
        placeholder: string
      }[]
    >("GET", `/api/environments/${env}/secrets`))!.find(
      (s) => s.id === created.id
    )!

  await page.goto(`/e/${env}/secrets`)
  const section = (label: string) => page.getByRole("region", { name: label })
  await section(`Teammate ${ada}`)
    .getByRole("row", { name })
    .getByRole("button", { name: "Edit secret" })
    .click()
  const dialog = page.getByRole("dialog", { name: "Edit secret" })
  await dialog.getByLabel("Name", { exact: true }).fill(renamed)
  await expect(dialog).toContainText("in programs started after you save")
  // On a phone, a long name in that line wraps instead of widening the dialog.
  const viewport = page.viewportSize()!
  await page.setViewportSize({ width: 390, height: 844 })
  await dialog
    .getByLabel("Name", { exact: true })
    .fill(`${renamed}_${"WITH_A_VERY_LONG_NAME".repeat(4)}`)
  await expect
    .poll(() => dialog.evaluate((el) => el.scrollWidth - el.clientWidth))
    .toBeLessThanOrEqual(0)
  await page.setViewportSize(viewport)
  await dialog.getByLabel("Name", { exact: true }).fill(renamed)
  await dialog
    .getByRole("group", { name: "Teammates who see it" })
    .getByRole("checkbox", { name: bob })
    .click()
  await dialog.getByRole("button", { name: "Save" }).click()
  await expect(dialog).toBeHidden()
  await expect(
    section(`Teammates ${ada} and ${bob}`).getByRole("row", { name: renamed })
  ).toBeVisible()
  await expect(section(`Teammate ${ada}`)).toHaveCount(0)
  let now = await read()
  expect(now.name).toBe(renamed)
  expect([...(now.teammateIds ?? [])].sort()).toEqual([adaId, bobId].sort())
  expect(now.placeholder).toBe(created.placeholder)

  // Bob's settings list it as shared with Ada.
  await page.goto(`/e/${env}/teammates/${bobId}?profile=settings&open=secrets`)
  await expect(
    page
      .getByRole("region", { name: "Secrets" })
      .getByRole("row")
      .filter({ hasText: renamed })
  ).toContainText(`shared with ${ada}`)

  // To the environment: no teammates left to pick.
  await page.goto(`/e/${env}/secrets`)
  await section(`Teammates ${ada} and ${bob}`)
    .getByRole("row", { name: renamed })
    .getByRole("button", { name: "Edit secret" })
    .click()
  await dialog.getByLabel("Scope").click()
  await page.getByRole("option", { name: "Environment" }).click()
  await expect(
    dialog.getByRole("group", { name: "Teammates who see it" })
  ).toHaveCount(0)
  await dialog.getByRole("button", { name: "Save" }).click()
  await expect(dialog).toBeHidden()
  await expect(
    section("Environment").getByRole("row", { name: renamed })
  ).toBeVisible()
  now = await read()
  expect(now.teammateIds ?? []).toEqual([])
})

// A host that keeps answering 401 to a secret's value raises a card; Update secret opens it.
test.describe("a phone", () => {
  test.use({ viewport: { width: 390, height: 844 } })

  test("a teammate's secrets fit the screen, their table scrolling in its own box", async ({
    page,
    api,
    env,
  }) => {
    const teammate = await addTeammate(
      api,
      env,
      `Narrow ${Math.random().toString(36).slice(2, 6)}`
    )
    await page.goto(
      `/e/${env}/teammates/${teammate}?profile=settings&open=secrets`
    )
    const secrets = page.getByRole("region", { name: "Secrets" })
    await expect(secrets).toContainText("All secrets are on the Secrets page.")
    await expect(secrets.getByRole("row").nth(1)).toBeVisible()
    await secrets.scrollIntoViewIfNeeded()
    const box = (await secrets.boundingBox())!
    expect(box.x).toBeGreaterThanOrEqual(0)
    expect(box.x + box.width).toBeLessThanOrEqual(390)
  })
})

test("a secret a host keeps refusing asks to be updated", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const name = sandboxName("rej")
  const id = await api.createSandbox(name)
  const secret = `E2E_REFUSED_${Math.random().toString(36).slice(2, 8).toUpperCase()}`
  const created = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/secrets`,
    { name: secret, value: "expired", hosts: ["registry.example.org"] }
  ))!
  try {
    await page.goto(`/e/${env}`)
    for (let i = 0; i < 3; i++)
      await api.json("POST", "/api/e2e/rejected", {
        sandboxId: id,
        host: "registry.example.org",
        names: [secret],
      })
    const card = approvals(page)
      .getByTestId("approval-card")
      .filter({ hasText: `registry.example.org keeps refusing ${secret}` })
    await openRow(card)
    await expect(card.getByText(/probably wrong or expired/)).toBeVisible()
    await card.getByRole("button", { name: "Update secret" }).click()
    await expect(page).toHaveURL(/\/e\/[^/]+\/secrets\?edit=/)
    const dialog = page.getByRole("dialog", { name: "Edit secret" })
    await expect(dialog.getByLabel("Name", { exact: true })).toHaveValue(secret)
    await expect(card).toHaveCount(0)
    await page.keyboard.press("Escape")
    await expect(page).toHaveURL(/\/e\/[^/]+\/secrets$/)
  } finally {
    await api.request.delete(`/api/environments/${env}/secrets/${created.id}`)
  }
})

test("an AWS access key gives a sandbox a profile, and its credentials are asked for", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const name = sandboxName("aws")
  const id = await api.createSandbox(name)
  const secret = `E2E_AWS_${Math.random().toString(36).slice(2, 8).toUpperCase()}`

  await page.goto(`/e/${env}/secrets`)
  await page.getByRole("button", { name: "Add secret" }).first().click()
  const dialog = page.getByRole("dialog", { name: "Add secret" })
  await dialog.getByLabel("Kind", { exact: true }).click()
  await page.getByRole("option", { name: "AWS access key" }).click()
  await expect(dialog.getByLabel("Hosts", { exact: true })).toHaveCount(0)
  await dialog.getByLabel("Name", { exact: true }).fill(secret)
  await dialog
    .getByLabel("Access key ID", { exact: true })
    .fill("AKIAE2EEXAMPLE00001")
  await dialog
    .getByLabel("Secret access key", { exact: true })
    .fill("e2e-not-a-real-secret-access-key")
  await dialog.getByRole("button", { name: "Add secret" }).click()
  await expect(dialog).toBeHidden()

  const secrets = await api.json<{ id: string; name: string; kind?: string }[]>(
    "GET",
    `/api/environments/${env}/secrets`
  )
  const created = secrets!.find((s) => s.name === secret)!
  expect(created.kind).toBe("aws")
  try {
    await expect(
      page.getByRole("row").filter({ hasText: secret })
    ).toContainText("Short-lived credentials")

    // No placeholder in the environment: a profile, which AWS_PROFILE picks.
    await expect
      .poll(async () => (await api.guest(id)).env.AWS_PROFILE)
      .toBe(secret.toLowerCase())
    const guest = await api.guest(id)
    expect(guest.env[secret]).toBeUndefined()
    expect(guest.homeFiles).toContain(".aws/config")

    // The tool's helper asks; the user denies, so Studio asks AWS nothing.
    await page.goto(`/e/${env}`)
    const call = api.json<{ id: number }>(
      "POST",
      `/api/e2e/sandboxes/${id}/calls`,
      {
        method: "credential",
        params: { secret, format: "process" },
        wait: false,
      }
    )
    const n = (await call)!.id
    const card = approvals(page)
      .getByTestId("approval-card")
      .filter({ hasText: `asks for credentials from ${secret}` })
    // The command waits on the answer, and its row says for how long, as a connection's does.
    await expect(card.getByTestId("hold-status")).toContainText(
      /Held, \d+ (s|min) left/
    )
    await openRow(card)
    await expect(
      card.getByRole("button", { name: "Always allow", exact: true })
    ).toBeVisible()
    // Opened, it still says how long: its body has no hold status of its own.
    await expect(card.getByTestId("hold-status")).toContainText(
      /Held, \d+ (s|min) left/
    )
    // For a time is a choice too, beside until it stops and always.
    await card.getByRole("button", { name: "More decisions" }).click()
    await expect(
      page.getByRole("menuitem", { name: /Allow for 1 hour/ })
    ).toBeVisible()
    await page.keyboard.press("Escape")
    await card.getByRole("button", { name: "Deny once" }).click()
    await expect(card).toHaveCount(0)
    await expect
      .poll(
        async () =>
          (
            await api.json<{ done: boolean; error?: string }>(
              "GET",
              `/api/e2e/sandboxes/${id}/calls/${n}`
            )
          )?.error ?? ""
      )
      .toContain("didn't let this sandbox have credentials")
  } finally {
    await api.request.delete(`/api/environments/${env}/secrets/${created.id}`)
  }
})
