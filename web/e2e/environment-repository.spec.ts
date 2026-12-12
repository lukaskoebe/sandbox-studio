import {
  addTeammate,
  approvals,
  expect,
  openRow,
  sandboxName,
  shoot,
  test,
} from "./fixtures"

const remote = "https://git.studio.internal/studio/teammate.git"

type Tool = { name: string; policy: string }

// The environment's settings in a repository of their own (docs/design/studio-repository.md,
// phase 5): moved there from Settings → Environment, a file edited in its Files view is the
// user's commit, shown as a plan first and applied, and a teammate's proposal against its copy
// of an MCP server's file is applied to the environment's file and copied back.
test("an environment's settings in a repository: the move, an edit with its plan, and a teammate's proposal", async ({
  page,
  api,
}) => {
  const suffix = sandboxName("")
  const env = (await api.json<{ id: string }>("POST", "/api/environments", {
    name: `Repo ${suffix}`,
  }))!.id
  const slug = sandboxName("tracker")
  const server = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/mcp`,
    {
      json: JSON.stringify({
        mcpServers: {
          tracker: {
            type: "http",
            url: "https://mcp.example.test/mcp",
            headers: { "X-Api-Key": "${TRACKER_KEY}" },
          },
        },
      }),
      slug,
      title: "Issue tracker",
      values: { TRACKER_KEY: "e2e-mcp-key" },
    }
  ))!
  const policy = async () =>
    (await api.json<Tool[]>(
      "GET",
      `/api/environments/${env}/mcp/${server.id}/tools`
    ))!.find((t) => t.name === "create_issue")?.policy
  expect(await policy()).toBe("review")
  const who = `Iris ${suffix}`
  const tm = await addTeammate(api, env, who, {
    gitName: "Iris",
    gitEmail: "iris@sandbox.test",
  })
  await api.json("PUT", `/api/environments/${env}/teammates/${tm}/repository`, {
    on: true,
  })
  const sbID = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/sandboxes`,
    { name: sandboxName("iris"), teammateId: tm }
  ))!.id
  await api.guestReady(sbID)

  // The move, from Settings → Environment.
  await page.goto(`/e/${env}/settings/environment`)
  const row = page.getByRole("group", { name: "Settings in a repository" })
  await row.getByRole("button", { name: "Move into a repository" }).click()
  await expect(row.getByRole("button", { name: "Move back…" })).toBeVisible()
  const storage = async () =>
    (await api.json<{ storage: string }>(
      "GET",
      `/api/environments/${env}/settings/repository`
    ))!.storage
  expect(await storage()).toBe("repository")
  const files = row.getByRole("region", { name: "Environment files" })
  await expect(
    files.getByRole("button", { name: `mcp/${slug}.yaml` })
  ).toBeVisible()
  await shoot(page, "env-repo-moved", () => row.scrollIntoViewIfNeeded())

  // The clone command asks Studio's credential helper: no password in it, and a new one on
  // demand.
  await row.getByRole("button", { name: "Clone on this computer…" }).click()
  const clone = row.getByRole("textbox", { name: "Clone command" })
  await expect(clone).toHaveValue(/git-credential/)
  const first = await clone.inputValue()
  expect(first).not.toMatch(/studio:[^@\s]+@/)
  await row.getByRole("button", { name: "New password" }).click()
  await expect(page.getByText("The clone has a new password")).toBeVisible()
  await shoot(page, "env-repo-clone", () => clone.scrollIntoViewIfNeeded())

  // An edit of network/settings.yaml: its plan, then the commit, which Studio applies.
  await files.getByRole("button", { name: "network/settings.yaml" }).click()
  const editor = files.getByRole("textbox", { name: "network/settings.yaml" })
  await expect(editor).toHaveValue(/unknown: ask/)
  const text = await editor.inputValue()
  await editor.fill(text.replace(/^unknown: ask$/m, "unknown: deny"))
  await files.getByRole("button", { name: "Show the plan" }).click()
  const plan = files.getByRole("status", { name: "Plan" })
  await expect(plan).toContainText("deny")
  await shoot(page, "env-repo-plan", () => files.scrollIntoViewIfNeeded())
  await files.getByRole("button", { name: "Commit and apply" }).click()
  await expect
    .poll(
      async () =>
        (await api.json<{ id: string; unknown: string }[]>(
          "GET",
          "/api/environments"
        ))!.find((e) => e.id === env)?.unknown
    )
    .toBe("deny")
  const history = row.getByRole("region", { name: "Environment history" })
  await expect(history).toContainText("Edit network/settings.yaml")
  await expect(history).toContainText("you")

  // The teammate's copy of the server's file, and its proposal against it.
  const copyPath = `tools/mcp/${slug}.yaml`
  await expect
    .poll(async () =>
      (
        await api.request.get(
          `/api/environments/${env}/teammates/${tm}/repository/file?path=${copyPath}`
        )
      ).status()
    )
    .toBe(200)
  const copied = (await api.json<{ text: string }>(
    "GET",
    `/api/environments/${env}/teammates/${tm}/repository/file?path=${copyPath}`
  ))!.text
  expect(copied).toContain("Studio copies the title and tools")
  // Of the server's file, its title and tools alone: no setup, field or computer.
  expect(copied).not.toMatch(/^(server|fields|computers):/m)
  const proposed = copied.replace(
    /(create_issue:\n\s+policy: )review/,
    "$1allow"
  )
  expect(proposed).not.toBe(copied)
  const pushed = await api.push(sbID, {
    url: remote,
    branch: "propose/allow-issues",
    from: "main",
    file: copyPath,
    content: proposed,
    message: "Allow creating issues\n\nThe user files one after every review.",
  })
  expect(pushed.error, pushed.output).toBeUndefined()
  expect(pushed.output).toContain("proposal waiting for the user")

  await page.goto(`/e/${env}`)
  const card = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: `${who} proposes: Allow creating issues` })
  await expect(card.getByRole("button", { name: "Review" })).toBeVisible()
  await openRow(card)
  await expect(card.getByTestId("proposal-file")).toContainText(copyPath)
  await shoot(page, "env-repo-proposal", () => card.scrollIntoViewIfNeeded())
  await card.getByRole("button", { name: "Merge" }).click()
  await expect(card).toHaveCount(0)
  await expect.poll(policy).toBe("allow")
  const envFile = (await api.json<{ text: string }>(
    "GET",
    `/api/environments/${env}/settings/repository/file?path=mcp/${slug}.yaml`
  ))!.text
  expect(envFile).toMatch(/create_issue:\n\s+policy: allow/)
  // Copied back into the teammate's main.
  await expect
    .poll(
      async () =>
        (await api.json<{ text: string }>(
          "GET",
          `/api/environments/${env}/teammates/${tm}/repository/file?path=${copyPath}`
        ))!.text
    )
    .toMatch(/create_issue:\n\s+policy: allow/)

  // The way back.
  await page.goto(`/e/${env}/settings/environment`)
  await row.getByRole("button", { name: "Move back…" }).click()
  await page.getByRole("button", { name: "Move them back" }).click()
  await expect(
    row.getByRole("button", { name: "Move into a repository" })
  ).toBeVisible()
  expect(await storage()).toBe("database")
})
