import { expect, sandboxName, shoot, test } from "./fixtures"

type Source = { name: string; spec: string; setup?: string; status: string }

const spec = `# Web app
resources:
  cpus: 2
  memory: 4GiB
tools:
  node: "22"
apt:
  - postgresql-client
`

// A saved template and the model prices in the environment's repository
// (docs/design/studio-repository.md, phase 5): kept under a name on Settings → Templates,
// moved as templates/<name>/template.yaml and pricing.yaml, and a template's edit in the Files
// view shown as its plan (more CPUs let more through, it needs a build) and committed, which
// marks it as needing a build and builds nothing; its setup.sh created and deleted there too.
test("a saved template and the model prices as files: the plan of a template's edit", async ({
  page,
  api,
}) => {
  const env = (await api.json<{ id: string }>("POST", "/api/environments", {
    name: `Templates ${sandboxName("")}`,
  }))!.id
  await api.json("PUT", `/api/environments/${env}/template-sources/web`, {
    spec,
  })
  await api.json("PUT", `/api/environments/${env}/model-prices`, {
    prices: [{ model: "claude-haiku-4-5", input: 0.8, output: 4 }],
  })
  const source = async () =>
    (await api.json<Source[]>(
      "GET",
      `/api/environments/${env}/template-sources`
    ))!.find((s) => s.name === "web")

  // Settings → Templates keeps it under its name, needing a build.
  await page.goto(`/e/${env}/settings/templates`)
  const saved = page.getByRole("region", { name: "Saved templates" })
  const web = saved.getByRole("listitem", { name: "web" })
  await expect(web).toContainText("Needs a build")
  await expect(web).toContainText("node-22")
  await shoot(page, "template-sources", () => saved.scrollIntoViewIfNeeded())
  await web.getByRole("button", { name: "Edit web" }).click()
  const dialog = page.getByRole("dialog", { name: "Template web" })
  await expect(dialog.locator(".cm-content")).toContainText("postgresql-client")
  await shoot(page, "template-source-edit", async () => {})
  await dialog.getByRole("button", { name: "Close" }).first().click()
  await expect(dialog).toHaveCount(0)
  // A new spec is kept under the name typed for it.
  await page.getByRole("button", { name: "Build a template" }).click()
  const fresh = page.getByRole("dialog", { name: "New template build" })
  // A saved template's name isn't taken over by a new one.
  await fresh.getByRole("textbox", { name: "Keep it as" }).fill("web")
  await expect(fresh).toContainText("There is a saved template named web")
  await expect(
    fresh.getByRole("button", { name: "Save", exact: true })
  ).toBeDisabled()
  await shoot(page, "build-dialog-name-taken", async () => {})
  await fresh.getByRole("textbox", { name: "Keep it as" }).fill("api")
  await expect(
    fresh.getByRole("button", { name: "Save and build" })
  ).toBeVisible()
  await shoot(page, "build-dialog-keep-as", async () => {})
  await fresh.getByRole("button", { name: "Save", exact: true }).click()
  await expect(fresh).toHaveCount(0)
  await expect(saved.getByRole("listitem", { name: "api" })).toContainText(
    "Needs a build"
  )

  // The prices on Settings → AI providers.
  await page.goto(`/e/${env}/settings/providers`)
  const prices = page.getByRole("region", { name: "Model prices" })
  await expect(prices.getByRole("textbox", { name: "Model" })).toHaveValue(
    "claude-haiku-4-5"
  )
  // No provider of the environment calls it, which the row says.
  await expect(prices).toContainText(
    "Matches no model of a provider, so it changes nothing."
  )
  await shoot(page, "model-prices", () => prices.scrollIntoViewIfNeeded())

  // The move: the template and the prices become files.
  await page.goto(`/e/${env}/settings/environment`)
  const row = page.getByRole("group", { name: "Settings in a repository" })
  await row.getByRole("button", { name: "Move into a repository" }).click()
  const files = row.getByRole("region", { name: "Environment files" })
  await expect(
    files.getByRole("button", { name: "pricing.yaml" })
  ).toBeVisible()

  // An edit of the template's spec: its plan, then the commit.
  await files
    .getByRole("button", { name: "templates/web/template.yaml" })
    .click()
  const editor = files.getByRole("textbox", {
    name: "templates/web/template.yaml",
  })
  await expect(editor).toHaveValue(/cpus: 2/)
  await editor.fill((await editor.inputValue()).replace("cpus: 2", "cpus: 4"))
  await files.getByRole("button", { name: "Show the plan" }).click()
  const plan = files.getByRole("status", { name: "Plan" })
  await expect(plan).toContainText("web: cpus: 2 → 4")
  await expect(plan).toContainText("lets more through")
  await expect(plan).toContainText("needs a build")
  await shoot(page, "env-repo-template-plan", () =>
    files.scrollIntoViewIfNeeded()
  )
  await files.getByRole("button", { name: "Commit and apply" }).click()
  await expect.poll(async () => (await source())?.spec).toContain("cpus: 4")
  expect((await source())?.status).toBe("needs-build")
  const builds = await api.json<unknown[]>(
    "GET",
    `/api/environments/${env}/builds`
  )
  expect(builds).toHaveLength(0)
  const history = row.getByRole("region", { name: "Environment history" })
  await expect(history).toContainText("Edit templates/web/template.yaml")

  // A new file: the template's setup.sh, which the repository lacks, with its plan first.
  await files.getByRole("button", { name: "New file" }).click()
  const fileForm = files.getByRole("form", { name: "New file" })
  // The move wrote the others, so only the script is missing.
  await expect(fileForm).toContainText("Not there yet:")
  await shoot(
    page,
    "env-repo-new-file",
    () => files.scrollIntoViewIfNeeded(),
    test.info().outputDir
  )
  await fileForm.getByRole("button", { name: "templates/web/setup.sh" }).click()
  const setup = files.getByRole("textbox", { name: "templates/web/setup.sh" })
  await setup.fill("set -euo pipefail\nnpm --version\n")
  await files.getByRole("button", { name: "Show the plan" }).click()
  await expect(plan).toContainText("setup.sh")
  await shoot(
    page,
    "env-repo-new-file-plan",
    () => files.scrollIntoViewIfNeeded(),
    test.info().outputDir
  )
  await files.getByRole("button", { name: "Commit and apply" }).click()
  await expect(history).toContainText("Add templates/web/setup.sh")
  await expect
    .poll(async () => (await source())?.setup)
    .toContain("npm --version")

  // Deleting it shows its plan first too.
  await expect(
    files.getByRole("button", { name: "templates/web/setup.sh" })
  ).toHaveAttribute("aria-pressed", "true")
  await files.getByRole("button", { name: "Delete…" }).click()
  await expect(plan).toContainText("Deleting templates/web/setup.sh")
  await shoot(
    page,
    "env-repo-delete-plan",
    () => files.scrollIntoViewIfNeeded(),
    test.info().outputDir
  )
  await files.getByRole("button", { name: "Delete and apply" }).click()
  await expect(history).toContainText("Delete templates/web/setup.sh")
  await expect(
    files.getByRole("button", { name: "templates/web/setup.sh" })
  ).toHaveCount(0)
  await expect.poll(async () => (await source())?.setup ?? "").toBe("")

  // A page's change is a commit by you: the prices, saved on Settings → AI providers.
  await page.goto(`/e/${env}/settings/providers`)
  await prices
    .getByRole("textbox", { name: "Input price of claude-haiku-4-5" })
    .fill("0.5")
  await prices.getByRole("button", { name: "Save prices" }).click()
  await expect(page.getByText("Model prices saved")).toBeVisible()
  const pricing = (await api.json<{ text: string }>(
    "GET",
    `/api/environments/${env}/settings/repository/file?path=pricing.yaml`
  ))!.text
  expect(pricing).toContain("input-per-million: 0.5")

  // The way back.
  await page.goto(`/e/${env}/settings/environment`)
  await expect(history).toContainText("Edit pricing.yaml")
  await row.getByRole("button", { name: "Move back…" }).click()
  await page.getByRole("button", { name: "Move them back" }).click()
  await expect(
    row.getByRole("button", { name: "Move into a repository" })
  ).toBeVisible()
})
