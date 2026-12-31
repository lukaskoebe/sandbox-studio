import type { Page } from "@playwright/test"
import { addTeammate, expect, shoot as pictures, test } from "./fixtures"

// Memory in the Studio repository (docs/memory.md, "Memory in the repository"): the move
// checks recall in the database and in the files, shows both, and switches only then; the
// memory reader reads the index of the files, and a page's file is edited in the Files view
// as a commit by the user. The way back flips the switch.

const shots = process.env.STUDIO_E2E_SHOTS

async function shoot(page: Page, name: string, scroll?: () => Promise<void>) {
  if (!shots) return
  for (const scheme of ["light", "dark"] as const)
    for (const width of [1280, 390]) {
      await page.emulateMedia({ colorScheme: scheme })
      await page.setViewportSize({ width, height: 900 })
      await scroll?.()
      await page.screenshot({ path: `${shots}/${name}-${width}-${scheme}.png` })
    }
  await page.emulateMedia({ colorScheme: "light" })
  await page.setViewportSize({ width: 1280, height: 800 })
}

test("a teammate's memory moves into its repository once the check holds, and back", async ({
  page,
  api,
  env,
}) => {
  const suffix = Math.random().toString(36).slice(2, 8)
  const tm = await addTeammate(api, env, `Mover ${suffix}`, {
    gitName: "Mover",
    gitEmail: "mover@sandbox.test",
  })
  const scope = `teammate:${tm}`
  for (const [kind, text] of [
    ["preference", "Answers stay short and plain"],
    ["procedure", "Deploys run with make ship tonight"],
    ["fact", "The staging port is eighty eighty"],
    ["fact", "Backups finish before sunrise every night"],
    ["decision", "Invoices leave on the first Monday"],
    ["fact", "Visitors sign in at the reception desk"],
    ["procedure", "Plants get water every Thursday morning"],
    ["fact", "Parking spots belong to the night shift"],
    ["preference", "Reports open with a short summary"],
    ["fact", "The printer stands on the second floor"],
    ["decision", "Releases go out after the Friday review"],
    ["fact", "Lunch happens at noon in the kitchen"],
  ])
    await api.json("POST", `/api/environments/${env}/memory/facts`, {
      scope,
      kind,
      text,
    })
  await api.json("POST", `/api/environments/${env}/memory/pages`, {
    scope,
    slug: "project/webshop",
    title: "The webshop",
    kind: "project",
    compiled: "The storefront, in the shop repository.",
  })

  await page.goto(`/e/${env}/teammates/${tm}?profile=settings&open=memory`)
  const where = page.getByRole("region", { name: "Where its memory lives" })
  await expect(where).toContainText("With a Studio repository (below)")
  await api.json("PUT", `/api/environments/${env}/teammates/${tm}/repository`, {
    on: true,
  })
  await expect(where).toContainText("Studio checks first", { timeout: 15000 })

  await where.getByRole("button", { name: "Check the move" }).click()
  const check = where.getByLabel("The check")
  // The check exports, indexes a scratch copy and runs the eval on both: under the full suite's
  // load that takes longer than the default wait.
  await expect(check).toContainText("Recall holds", { timeout: 30000 })
  await expect(check.getByRole("row", { name: /the database/ })).toContainText(
    "%"
  )
  await expect(check.getByRole("row", { name: /the files/ })).toContainText("%")
  await expect(check).toContainText("13 queries made from its own")
  await expect(check).toContainText("The move writes 1 page and 12 facts")
  await shoot(page, "memory-move-check", () => where.scrollIntoViewIfNeeded())

  await where
    .getByRole("button", { name: "Move memory into the repository" })
    .click()
  await expect(where).toContainText("In its Studio repository")
  await expect(
    page.getByRole("button", {
      name: "Studio repository On, at ~/studio, with its memory",
    })
  ).toBeVisible()
  await shoot(page, "memory-moved", () => where.scrollIntoViewIfNeeded())
  const storage = await api.json<{ storage: string }>(
    "GET",
    `/api/environments/${env}/teammates/${tm}/memory/storage`
  )
  expect(storage?.storage).toBe("repository")

  // The way back.
  await where
    .getByRole("button", { name: "Move back to the database…" })
    .click()
  await page.getByRole("button", { name: "Move it back" }).click()
  await expect(where).toContainText("In Studio's database")
  await expect(where.getByLabel("The check")).toContainText("Recall holds", {
    timeout: 30000,
  })
})

test("memory Studio left in the database says why", async ({
  page,
  api,
  env,
}) => {
  const tm = await addTeammate(
    api,
    env,
    `Stayer ${Math.random().toString(36).slice(2, 8)}`
  )
  await api.json("PUT", `/api/environments/${env}/teammates/${tm}/repository`, {
    on: true,
  })
  // The test build doesn't move by itself: the answer is what a move that stayed leaves.
  await page.route(`**/teammates/${tm}/memory/storage`, (route) =>
    route.fulfill({
      json: {
        storage: "database",
        studioRepo: true,
        stayed: "search finds less in the files than in the database",
      },
    })
  )
  await page.goto(`/e/${env}/teammates/${tm}?profile=settings&open=memory`)
  const where = page.getByRole("region", { name: "Where its memory lives" })
  await expect(where).toContainText(
    "left this one here: search finds less in the files than in the database."
  )
  const dir = test.info().outputDir
  await pictures(
    page,
    "memory-stayed",
    () => where.scrollIntoViewIfNeeded(),
    dir
  )
  await page.goto(`/e/${env}/teammates/${tm}?profile=settings&open=repository`)
  const keep = page.getByText("Keep a Studio repository")
  await expect(keep).toBeVisible()
  await pictures(page, "repository", () => keep.scrollIntoViewIfNeeded(), dir)
  await page.goto(`/e/${env}/settings/environment`)
  const row = page.getByRole("group", { name: "Settings in a repository" })
  await expect(row).toBeVisible()
  await pictures(page, "environment", () => row.scrollIntoViewIfNeeded(), dir)
})

test("the memory reader reads a repository teammate's files, and its page's file is edited as a commit by you", async ({
  page,
  api,
  env,
}) => {
  const suffix = Math.random().toString(36).slice(2, 8)
  const tm = await addTeammate(api, env, `Reader ${suffix}`, {
    gitName: "Reader",
    gitEmail: "reader@sandbox.test",
  })
  const scope = `teammate:${tm}`
  await api.json("POST", `/api/environments/${env}/memory/facts`, {
    scope,
    kind: "procedure",
    text: "Deploy the webshop with make ship",
    entityIds: ["project/webshop"],
  })
  await api.json("POST", `/api/environments/${env}/memory/pages`, {
    scope,
    slug: "project/webshop",
    title: "The webshop",
    kind: "project",
    compiled: "The storefront, in the shop repository.",
  })
  await api.json("PUT", `/api/environments/${env}/teammates/${tm}/repository`, {
    on: true,
  })
  await api.json(
    "PUT",
    `/api/environments/${env}/teammates/${tm}/memory/storage`,
    {
      storage: "repository",
    }
  )

  await page.goto(`/e/${env}/teammates/${tm}?profile=memory`)
  await expect(
    page.getByText(/memory lives in its Studio repository, in memory\//)
  ).toBeVisible()
  const index = page.getByRole("navigation", { name: "Memory index" })
  await index.getByRole("button", { name: /^The webshop/ }).click()
  await expect(page.getByRole("heading", { name: "The webshop" })).toBeVisible()
  await expect(
    page.getByText("In the Studio repository: memory/project/webshop.md")
  ).toBeVisible()
  await shoot(page, "memory-reader-repository")

  await page.getByRole("button", { name: "Open the file", exact: true }).click()
  const file = page.getByRole("region", { name: "memory/project/webshop.md" })
  await expect(file.getByRole("heading", { name: "The webshop" })).toBeVisible()
  await expect(file).toContainText(
    "Deploy the webshop with make ship (procedure, user)"
  )
  await shoot(page, "memory-file-view")

  await file.getByRole("button", { name: "Edit" }).click()
  const text = file.getByLabel("The text of memory/project/webshop.md")
  await text.fill(
    (await text.inputValue()) +
      "- Releases go out on Tuesdays <!-- kind=decision -->\n"
  )
  await shoot(page, "memory-file-edit")
  await file.getByRole("button", { name: "Commit" }).click()
  await expect(file).toContainText("Releases go out on Tuesdays (decision)")
  await file.getByRole("button", { name: "History" }).click()
  await expect(file.getByText("Edit memory/project/webshop.md")).toBeVisible()
  await expect(file.getByText("You", { exact: true }).first()).toBeVisible()

  // A broken edit: the checks say what to fix.
  await file.getByRole("button", { name: "History" }).click()
  await file.getByRole("button", { name: "Edit" }).click()
  await text.fill("No front matter at all\n")
  await file.getByRole("button", { name: "Commit" }).click()
  await expect(file.getByRole("alert")).toContainText("error[front-matter]")
  await file.getByRole("button", { name: "Cancel" }).click()

  // The new fact is in memory, as the user's word.
  const facts = await api.json<{ text: string; tier: string }[]>(
    "GET",
    `/api/environments/${env}/memory/facts?scope=${encodeURIComponent(scope)}&status=active`
  )
  expect(
    facts?.find((f) => f.text === "Releases go out on Tuesdays")?.tier
  ).toBe("user")
})
