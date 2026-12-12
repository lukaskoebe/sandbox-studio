import { addTeammate, expect, test } from "./fixtures"

const remote = "https://git.studio.internal/studio/teammate.git"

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
  const tm = await addTeammate(api, env, `Repo ${suffix}`)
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
  expect(landed.error).toBeUndefined()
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
