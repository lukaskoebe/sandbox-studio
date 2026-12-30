import {
  approvals,
  expect,
  sandboxName,
  shoot,
  test,
  type Api,
} from "./fixtures"
import type { Page } from "@playwright/test"

// What agents may do on the forges (docs/git-review.md#what-agents-may-do): the rules in
// Settings → Git forges, "Always allow" on a card, pushes of tags, and merging a pull request.

type Merged = { repo: string; body: { merged?: string; head?: string } }

async function forgeWithRepo(api: Api, env: string) {
  const suffix = Math.random().toString(36).slice(2, 8)
  const name = `rules-${suffix}`
  const host = `forge-${suffix}.example.com`
  await api.createUpstream(`${host}/team/app`)
  await api.json("POST", `/api/environments/${env}/forges`, {
    name,
    kind: "https",
    baseUrl: `https://${host}`,
    token: "e2e-forge-token",
  })
  return {
    name,
    repo: `${host}/team/app`,
    url: `https://git.studio.internal/${name}/team/app.git`,
  }
}

async function forgejo(api: Api, env: string) {
  const suffix = Math.random().toString(36).slice(2, 8)
  const name = `merge-${suffix}`
  const host = `forgejo-${suffix}.example.com`
  await api.json("POST", `/api/environments/${env}/forges`, {
    name,
    kind: "forgejo",
    baseUrl: `https://${host}`,
    token: "e2e-forge-token",
  })
  return { name, repo: `${host}/acme/web` }
}

/** Puts the environment's rules back, which every test here shares. */
async function resetRules(api: Api, env: string) {
  const rules = (await api.json<{
    defaults: Record<string, string>
    repositories: { forgeId: string; repository: string }[]
  }>("GET", `/api/environments/${env}/git-rules`))!
  for (const [action, rule] of Object.entries(rules.defaults))
    if (rule !== "ask")
      await api.json("PUT", `/api/environments/${env}/git-rules`, {
        action,
        rule: "default",
      })
  for (const r of rules.repositories)
    await api.json(
      "DELETE",
      `/api/environments/${env}/git-rules?forgeId=${r.forgeId}&repository=${encodeURIComponent(r.repository)}`
    )
}

const branchOf = async (api: Api, repo: string, name: string) =>
  (await api.upstream(repo)).find((b) => b.name === name)

async function openReview(page: Page, env: string, text: string) {
  await page.goto(`/e/${env}`)
  const card = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: text })
  await card.getByRole("button", { name: "Review", exact: true }).click()
  return page.getByTestId("git-review")
}

test.beforeEach(async ({ api, env }) => {
  await api.dismissApprovals()
  await resetRules(api, env)
})
test.afterEach(({ api, env }) => resetRules(api, env))

test("a rule in the settings lets pushes through, and one that changes CI files still asks", async ({
  page,
  api,
  env,
}, info) => {
  const forge = await forgeWithRepo(api, env)
  const id = await api.createSandbox(sandboxName("rules"))
  await api.guestReady(id)

  await page.goto(`/e/${env}/settings/forges`)
  const section = page.getByRole("region", { name: "What agents may do" })
  const row = section.getByRole("group", {
    name: "Push to a work branch",
    exact: true,
  })
  await expect(
    row.first().getByRole("button", { name: "Ask", exact: true })
  ).toHaveAttribute("aria-pressed", "true")
  await row.first().getByRole("button", { name: "Allow", exact: true }).click()
  await expect(
    row.first().getByRole("button", { name: "Allow", exact: true })
  ).toHaveAttribute("aria-pressed", "true")
  // Rewriting a branch can't be allowed for good.
  const rewrite = section.getByRole("group", { name: "Rewrite a branch" })
  await expect(
    rewrite.first().getByRole("button", { name: "Allow" })
  ).toHaveCount(0)

  const pushed = await api.push(id, {
    url: forge.url,
    from: "main",
    branch: "greeting",
    file: "hello.txt",
    content: "hello\n",
    message: "Add a greeting",
  })
  expect(pushed.error, pushed.output).toBeUndefined()
  expect(pushed.output).toContain("rules allow it without asking")
  expect((await branchOf(api, forge.repo, "greeting"))?.sha).toBe(pushed.commit)

  const ci = await api.push(id, {
    url: forge.url,
    from: "main",
    branch: "pipeline",
    file: ".github/workflows/ci.yml",
    content: "on: push\n",
    message: "Run the tests",
  })
  expect(ci.error, ci.output).toBeUndefined()
  expect(ci.output).toContain("it changes CI files")
  expect(await branchOf(api, forge.repo, "pipeline")).toBeUndefined()

  // What went through is in Activity, and the rule among the standing answers.
  await page.goto(`/e/${env}/activity?kind=git`)
  await expect(
    page.getByRole("row").filter({ hasText: "greeting" })
  ).toContainText("pushed")
  await page.goto(`/e/${env}/settings/answers`)
  await expect(
    page.getByRole("row").filter({ hasText: "push to work branches" })
  ).toContainText("Allow")

  const pane = await openReview(page, env, "pipeline")
  await expect(pane).toContainText("Changes what CI runs")
  await expect(pane).toContainText("so it asks")
  await shoot(
    page,
    "push-ci",
    () => expect(pane).toContainText("so it asks"),
    info.outputDir
  )
})

test("a repository gets rules of its own, which go before the others", async ({
  page,
  api,
  env,
}, info) => {
  const forge = await forgeWithRepo(api, env)
  const id = await api.createSandbox(sandboxName("own-rules"))
  await api.guestReady(id)
  await page.goto(`/e/${env}/settings/forges`)
  const section = page.getByRole("region", { name: "What agents may do" })
  await section.getByRole("button", { name: "Add repository" }).click()
  const pick = page.getByRole("dialog", { name: "Rules for one repository" })
  await pick.getByRole("combobox", { name: "Forge" }).click()
  await page.getByRole("option", { name: forge.name }).click()
  await pick.getByRole("combobox", { name: "Repository" }).fill("team/app.git")
  await pick.getByRole("button", { name: "Choose its rules" }).click()
  const dialog = page.getByRole("dialog", { name: "Rules of team/app" })
  const push = dialog.getByRole("combobox", {
    name: "Push to a work branch",
    exact: true,
  })
  await expect(push).toContainText("As everywhere: Ask")
  await push.click()
  await page.getByRole("option", { name: "Deny" }).click()
  await expect(push).toContainText("Deny")
  await shoot(
    page,
    "repository-rules",
    () => expect(dialog).toBeVisible(),
    info.outputDir
  )
  await dialog.getByRole("button", { name: "Done" }).click()
  const own = section.locator('[data-repository="team/app"]')
  await expect(own).toContainText("Push to a work branch: Deny")
  await shoot(
    page,
    "rules",
    () => section.scrollIntoViewIfNeeded(),
    info.outputDir
  )

  const refused = await api.push(id, {
    url: forge.url,
    from: "main",
    branch: "greeting",
    file: "hello.txt",
    content: "hello\n",
    message: "Add a greeting",
  })
  expect(refused.error).toContain("rules don't let agents")

  await own.getByRole("button", { name: /^Remove/ }).click()
  await expect(own).toHaveCount(0)
})

test("Always allow on a push makes the repository's rule", async ({
  page,
  api,
  env,
}, info) => {
  const forge = await forgeWithRepo(api, env)
  const id = await api.createSandbox(sandboxName("always"))
  await api.guestReady(id)
  const push = (content: string) =>
    api.push(id, {
      url: forge.url,
      from: "main",
      branch: `topic-${content}`,
      file: "hello.txt",
      content,
      message: `Say ${content}`,
    })
  expect((await push("one")).error).toBeUndefined()
  const pane = await openReview(page, env, "topic-one")
  await pane.getByRole("button", { name: "More decisions" }).click()
  const always = page.getByRole("menuitem", {
    name: /Always allow for this repository/,
  })
  await expect(always).toContainText("pushes to work branches on team/app")
  await shoot(
    page,
    "always",
    async () => {
      // The menu closes as the page's size changes.
      if (!(await always.isVisible()))
        await pane.getByRole("button", { name: "More decisions" }).click()
      await expect(always).toBeVisible()
    },
    info.outputDir
  )
  if (!(await always.isVisible()))
    await pane.getByRole("button", { name: "More decisions" }).click()
  await always.click()
  await expect.poll(() => branchOf(api, forge.repo, "topic-one")).toBeDefined()
  expect((await push("two")).output).toContain("rules allow it without asking")

  await page.goto(`/e/${env}/settings/answers`)
  const row = page.getByRole("row").filter({ hasText: "team/app" })
  await expect(row).toContainText("From an approval")
  await row.getByRole("button", { name: /^Revoke/ }).click()
  await expect(row).toHaveCount(0)
  expect((await push("three")).output).toContain("queued for review")
})

test("a new tag is reviewed with its message and pushed once approved", async ({
  page,
  api,
  env,
}, info) => {
  const forge = await forgeWithRepo(api, env)
  const id = await api.createSandbox(sandboxName("tag"))
  await api.guestReady(id)
  const pushed = await api.push(id, {
    url: forge.url,
    tag: "v1.0.0",
    message: "First release\n\n- Coupons at the checkout\n- Faster search",
  })
  expect(pushed.error, pushed.output).toBeUndefined()
  expect(pushed.output).toContain("tag v1.0.0 queued for review")

  const pane = await openReview(page, env, "tag v1.0.0")
  await expect(pane).toContainText("Coupons at the checkout")
  await expect(pane).toContainText("Tagged by Iris")
  await expect(pane).toContainText("the first tag")
  await shoot(
    page,
    "tag",
    () => expect(pane).toContainText("Tagged by Iris"),
    info.outputDir
  )
  await pane.getByRole("button", { name: "Push the tag" }).click()
  await expect(pane.getByRole("status")).toContainText("This was approved.")

  // It's on the forge now, and doesn't move.
  const again = await api.push(id, {
    url: forge.url,
    tag: "v1.0.0",
    file: "more.txt",
    content: "more\n",
    message: "First release, again",
  })
  expect(again.error).toBeDefined()
})

test("a merge waits for the user, and asks again when the pull request moved", async ({
  page,
  api,
  env,
}, info) => {
  const forge = await forgejo(api, env)
  const id = await api.createSandbox(sandboxName("merge"))
  await api.guestReady(id)
  const asked = await api.agentCall<{ status: string }>(
    id,
    "git_pull_request_merge",
    { forge: forge.name, repository: "acme/web", number: 1 }
  )
  expect(asked.status).toBe("awaiting approval")

  const pane = await openReview(page, env, "Merge acme/web#1 into main")
  await expect(pane).toContainText("1 check passed")
  await expect(pane).toContainText("feature/coupons → main")
  await expect(pane).toContainText("validateCoupon")
  await expect(pane).toContainText("Merges as e2e-user")
  await shoot(
    page,
    "merge",
    () => expect(pane).toContainText("1 check passed"),
    info.outputDir
  )

  // Someone pushes to it before the user merges: nothing merges, and the card shows it as it is.
  await api.json("PUT", "/api/e2e/pull", { repo: forge.repo, head: "d00d1e" })
  await pane.getByRole("combobox", { name: "How to merge" }).click()
  await page.getByRole("option", { name: /^Squash/ }).click()
  await pane.getByRole("button", { name: "Merge", exact: true }).click()
  await expect(page.getByText("the pull request changed since")).toBeVisible()
  await expect(pane).toContainText("d00d1e")
  const merged = async () =>
    (await api.json<Merged[]>("GET", "/api/e2e/reviews"))!.filter(
      (r) => r.repo === forge.repo && r.body.merged
    )
  expect(await merged()).toEqual([])

  await pane.getByRole("button", { name: "Merge", exact: true }).click()
  await expect(page.getByText("Merged acme/web#1")).toBeVisible()
  // Decided, it leaves the Changes tab; Activity keeps what became of it.
  await page.goto(`/e/${env}/activity?kind=git`)
  await expect(
    page.getByRole("row").filter({ hasText: "Merge acme/web#1" }).first()
  ).toContainText("Merged (squash)")
  expect(await merged()).toEqual([
    { repo: forge.repo, body: { merged: "squash", head: "d00d1e" } },
  ])
})

test("an allowed merge asks while a check fails, and goes through once they passed", async ({
  page,
  api,
  env,
}, info) => {
  const forge = await forgejo(api, env)
  const id = await api.createSandbox(sandboxName("merge-rule"))
  await api.guestReady(id)
  await api.json("PUT", `/api/environments/${env}/git-rules`, {
    action: "merge",
    rule: "allow",
  })
  await api.json("PUT", "/api/e2e/pull", {
    repo: forge.repo,
    checks: "failure",
  })
  const ask = () =>
    api.agentCall<{ status: string; asks?: string }>(
      id,
      "git_pull_request_merge",
      { forge: forge.name, repository: "acme/web", number: 1 }
    )
  const held = await ask()
  expect(held.status).toBe("awaiting approval")
  expect(held.asks).toContain("a check failed")
  const pane = await openReview(page, env, "Merge acme/web#1 into main")
  await expect(pane).toContainText("1 of 1 check failed")
  await expect(pane).toContainText("a check failed, so it asks")
  await shoot(
    page,
    "merge-failed-check",
    () => expect(pane).toContainText("1 of 1 check failed"),
    info.outputDir
  )
  await api.json("PUT", "/api/e2e/pull", {
    repo: forge.repo,
    checks: "success",
  })
  expect((await ask()).status).toBe("merged")
})
