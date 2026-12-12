import { addTeammate, expect, test } from "./fixtures"

const remote = "https://git.studio.internal/studio/teammate.git"
const iris = { gitName: "Iris", gitEmail: "iris@sandbox.test" }

// The Studio repository (docs/design/studio-repository.md), phase 0: turned on in the
// teammate's settings, Studio clones it at ~/studio in its running computer with a pre-push
// hook, refuses a push its checks find problems in with remote: lines, takes one without, and
// `studio lint` answers with the same lines.
test("the teammate's Studio repository is cloned, and its pushes are checked", async ({
  page,
  api,
  env,
}) => {
  const suffix = Math.random().toString(36).slice(2, 8)
  // The fake guest commits as Iris, which the author check takes from this teammate alone.
  const tm = await addTeammate(api, env, `Repo ${suffix}`, iris)
  const sb = await api.createSandbox(`repo-${suffix}`, tm)
  await api.guestReady(sb)

  await page.goto(`/e/${env}/teammates/${tm}?profile=settings&open=repository`)
  const box = page.getByRole("checkbox", { name: /Keep a Studio repository/ })
  await expect(box).not.toBeChecked()
  const shots = process.env.STUDIO_E2E_SHOTS
  await box.click()
  await expect(box).toBeChecked()
  await expect(
    page.getByRole("button", { name: "Studio repository On, at ~/studio" })
  ).toBeVisible()
  if (shots)
    for (const scheme of ["light", "dark"] as const)
      for (const width of [1280, 390]) {
        await page.emulateMedia({ colorScheme: scheme })
        await page.setViewportSize({ width, height: 900 })
        await box.scrollIntoViewIfNeeded()
        await page.screenshot({
          path: `${shots}/studio-repository-${width}-${scheme}.png`,
        })
      }
  await page.emulateMedia({ colorScheme: "light" })
  await page.setViewportSize({ width: 1280, height: 800 })

  await expect
    .poll(async () => {
      const g = await api.guest(sb)
      return (
        g.clones.includes("studio") &&
        g.homeFiles.includes("studio/.git/hooks/pre-push")
      )
    })
    .toBe(true)

  const refused = await api.push(sb, {
    url: remote,
    file: "memory/README.md",
    content: "my own words\n",
    message: "Notes",
  })
  expect(refused.error).toContain("refused by Studio's checks")
  expect(refused.output).toContain("push to main refused, 1 problem")
  expect(refused.output).toContain(
    "memory/README.md: error[generated]: Studio writes this file"
  )

  const broken = await api.push(sb, {
    url: remote,
    file: "memory/deploys.md",
    content: "# Deploys\n\nSee [the runbook](runbook.md).\n",
    message: "Deploys",
  })
  expect(broken.output).toContain(
    "memory/deploys.md:3: error[link]: runbook.md does not exist"
  )

  const landed = await api.push(sb, {
    url: remote,
    file: "memory/deploys.md",
    content: "# Deploys\n\nSee [the README](README.md).\n",
    message: "Deploys",
  })
  expect(landed.error, landed.output).toBeUndefined()
  expect(landed.output).toContain("main updated; 1 file checked")

  const lint = await api.agentCall<{ lines: string[]; errors: number }>(
    sb,
    "studio_lint",
    {
      branch: "main",
      files: [{ path: "soul.md", content: "Be brief.\n", size: 10 }],
    }
  )
  expect(lint.errors).toBe(1)
  expect(lint.lines.join("\n")).toContain("soul.md: error[gated]")
})

// Phase 1: the repository's files in the teammate's profile, at main and at a wip/<chat>
// branch, a report rendered with its relative links and pictures working, and the history
// with who made each commit. The fake guest runs no agent hooks, so the wip branch here is
// pushed as the stop hook would push it (internal/agentcall/studiohook.go, tested with real
// git there).
test("the Studio repository's files, a report and a wip branch show in the profile", async ({
  page,
  api,
  env,
}) => {
  const suffix = Math.random().toString(36).slice(2, 8)
  const tm = await addTeammate(api, env, `Files ${suffix}`, iris)
  const sb = await api.createSandbox(`files-${suffix}`, tm)
  await api.guestReady(sb)
  await api.json("PUT", `/api/environments/${env}/teammates/${tm}/repository`, {
    on: true,
  })
  const report = [
    "# Disk use, December",
    "",
    "The build cache grew by **2 GB** this week; see [the notes](notes.md) and [the runbook](../../memory/README.md).",
    "",
    "| Volume | Used |",
    "| --- | --- |",
    "| home | 61% |",
    "| cache | 88% |",
    "",
    // A link Studio marked stale when its file went (-o mark-stale).
    'An older link: [last week\'s report](../2026-12-05/report.md "stale since 1a2b3c4: file removed").',
    "",
  ].join("\n")
  const landed = await api.push(sb, {
    url: remote,
    file: "one-time/2026-12-12/report.md",
    content: report,
    message: "Disk use report\n\nChat: c-report",
    earlier: [
      {
        file: "one-time/2026-12-12/notes.md",
        content: "# Notes\n\nBack to [the report](report.md).\n",
        message: "Notes for the report",
      },
    ],
  })
  expect(landed.error, landed.output).toBeUndefined()
  // The rescue a turn's end makes: wip/<chat>, never main.
  const wip = await api.push(sb, {
    url: remote,
    from: "main",
    branch: "wip/c-draft",
    file: "projects/cleanup/plan.md",
    content: "# Cleanup plan\n\nNot done yet.\n",
    message: "Work in progress at the end of a turn\n\nChat: c-draft",
  })
  expect(wip.error, wip.output).toBeUndefined()

  await page.goto(`/e/${env}/teammates/${tm}?profile=settings&open=repository`)
  await page.getByRole("button", { name: "Open the files" }).click()
  const sheet = page.getByRole("dialog", { name: /Studio repository/ })
  await expect(sheet).toBeVisible()
  const tree = sheet.getByRole("tree", { name: "Studio repository" })
  await expect(
    tree.getByRole("treeitem", { name: /README\.md/ }).first()
  ).toBeVisible()
  // The repository's history, newest first, with who made each commit.
  const history = sheet.getByRole("region", { name: "History" })
  await expect(history.getByText("Disk use report")).toBeVisible()
  await expect(
    history.getByText("Studio", { exact: true }).first()
  ).toBeVisible()

  await tree.getByRole("treeitem", { name: /one-time/ }).click()
  await tree.getByRole("treeitem", { name: /2026-12-12/ }).click()
  await tree.getByRole("treeitem", { name: /report\.md/ }).click()
  await expect(page).toHaveURL(/open=one-time%2F2026-12-12%2Freport\.md/)
  const article = sheet.getByRole("article", { name: "report.md" })
  await expect(article.getByText("Disk use, December")).toBeVisible()
  await expect(article.getByRole("cell", { name: "88%" })).toBeVisible()
  // A link to a file that isn't there is struck through, not a link, its stale mark its title.
  const stale = article.getByText("last week's report")
  await expect(stale).toHaveCSS("text-decoration-line", "line-through")
  await expect(stale).toHaveAttribute(
    "title",
    "stale since 1a2b3c4: file removed"
  )

  const shots = process.env.STUDIO_E2E_SHOTS
  const shoot = async (name: string) => {
    if (!shots) return
    for (const scheme of ["light", "dark"] as const)
      for (const width of [1280, 390]) {
        await page.emulateMedia({ colorScheme: scheme })
        await page.setViewportSize({ width, height: 900 })
        await page.screenshot({
          path: `${shots}/studio-repository-${name}-${width}-${scheme}.png`,
        })
      }
    await page.emulateMedia({ colorScheme: "light" })
    await page.setViewportSize({ width: 1280, height: 800 })
  }
  await shoot("report")

  // Relative links open the files they name, there and back.
  await article.getByRole("button", { name: "the notes" }).click()
  await expect(page).toHaveURL(/open=one-time%2F2026-12-12%2Fnotes\.md/)
  await sheet
    .getByRole("article", { name: "notes.md" })
    .getByRole("button", { name: "the report" })
    .click()
  await expect(sheet.getByRole("article", { name: "report.md" })).toBeVisible()
  await sheet
    .getByRole("article", { name: "report.md" })
    .getByRole("button", { name: "the runbook" })
    .click()
  await expect(sheet.getByRole("article", { name: "README.md" })).toBeVisible()

  // The source, and the history of one file.
  await sheet.getByRole("button", { name: "Source" }).click()
  await expect(sheet.getByText("# Memory").first()).toBeVisible()
  await sheet.getByRole("button", { name: "History" }).click()
  await expect(
    sheet.getByRole("region", { name: "History of memory/README.md" })
  ).toBeVisible()
  await shoot("history")

  // The wip branch: its own files, the chat it came from.
  await page.goto(`/e/${env}/teammates/${tm}?profile=repository`)
  await sheet.getByRole("combobox", { name: "Branch" }).click()
  await page.getByRole("option", { name: /wip\/c-draft/ }).click()
  await expect(sheet.getByText(/Saved at the end of a turn from/)).toBeVisible()
  await expect(
    sheet.getByText("1 commit past main", { exact: false })
  ).toBeVisible()
  await tree.getByRole("treeitem", { name: /projects/ }).click()
  await tree.getByRole("treeitem", { name: /cleanup/ }).click()
  await expect(tree.getByRole("treeitem", { name: /plan\.md/ })).toBeVisible()
  await expect(
    sheet
      .getByRole("region", { name: "History" })
      .getByRole("button", { name: "From a chat" })
      .first()
  ).toBeVisible()
  await shoot("wip")
})
