import { execFileSync } from "node:child_process"
import { mkdtempSync } from "node:fs"
import { tmpdir } from "node:os"
import { join } from "node:path"
import { addTeammate, expect, sandboxName, shoot, test } from "./fixtures"

// A copy of the Studio repositories elsewhere (docs/design/studio-repository.md): Settings →
// Environment sends it to a repository of a forge, here a bare one in a folder, and says what
// was copied to which branch. The folder is a real git repository, so git reads the result.
test("a copy of the Studio repositories goes to a repository of the user's", async ({
  page,
  api,
}) => {
  const suffix = sandboxName("")
  const folder = mkdtempSync(join(tmpdir(), "studio-copy-"))
  const bare = join(folder, "backup.git")
  const git = (...args: string[]) =>
    execFileSync("git", ["-C", bare, ...args], { encoding: "utf8" }).trim()
  execFileSync("git", ["init", "-q", "--bare", "-b", "main", bare])

  const env = (await api.json<{ id: string }>("POST", "/api/environments", {
    name: `Copy ${suffix}`,
  }))!.id
  const tm = await addTeammate(api, env, "Iris", {
    gitName: "Iris",
    gitEmail: "iris@sandbox.test",
  })
  await api.json("PUT", `/api/environments/${env}/teammates/${tm}/repository`, {
    on: true,
  })
  await api.json("POST", `/api/environments/${env}/secrets`, {
    name: "API_TOKEN",
    value: "not-a-real-one",
    hosts: ["api.example.com"],
  })
  await api.json("PUT", `/api/environments/${env}/settings/storage`, {
    storage: "repository",
  })
  await api.json("POST", `/api/environments/${env}/forges`, {
    name: "here",
    kind: "local",
    baseUrl: folder,
  })

  await page.goto(`/e/${env}/settings/environment`)
  await page.getByRole("button", { name: "Set up…" }).click()
  const dialog = page.getByRole("dialog", {
    name: "Keep a copy of the Studio repositories",
  })
  await expect(dialog).toContainText("the environment, Iris")
  await dialog.getByLabel("Repository").fill("missing")
  await dialog.getByRole("button", { name: "Start copying" }).click()
  await expect(dialog.getByRole("alert")).toContainText("no repository missing")
  await dialog.getByLabel("Repository").fill("backup")
  const dir = test.info().outputDir
  await shoot(
    page,
    "repository-copy-dialog",
    () => expect(dialog).toBeVisible(),
    dir
  )
  await dialog.getByRole("button", { name: "Start copying" }).click()
  await expect(dialog).toBeHidden()

  const copied = page.getByRole("list", { name: "Copied repositories" })
  await expect(copied).toContainText("teammate/iris")
  await page.getByRole("button", { name: "Copy now" }).click()
  await expect(copied.getByRole("listitem")).toHaveCount(3)
  await expect(copied).not.toContainText("not copied yet")
  await expect(copied).toContainText("environment")
  await shoot(
    page,
    "repository-copy",
    () => copied.scrollIntoViewIfNeeded(),
    dir
  )
  expect(git("branch", "--format=%(refname:short)").split("\n").sort()).toEqual(
    ["environment", "setup", "teammate/iris"]
  )
  expect(git("show", "teammate/iris:README.md")).toContain(
    "Iris's Studio repository"
  )
  // What git says about it: every object arrived.
  git("fsck", "--full", "--strict")

  // Another Studio sets the environment up from it; here the same one does.
  const other = (await api.json<{ id: string }>("POST", "/api/environments", {
    name: `Other ${suffix}`,
  }))!.id
  await api.json("POST", `/api/environments/${other}/forges`, {
    name: "here",
    kind: "local",
    baseUrl: folder,
  })
  await page.goto(`/e/${other}/settings/environment`)
  await page.getByRole("button", { name: "Choose a copy…" }).click()
  const setUp = page.getByRole("dialog", { name: "Set up from a copy" })
  await setUp.getByLabel("Repository").fill("missing")
  await setUp.getByRole("button", { name: "Look at it" }).click()
  await expect(setUp.getByRole("alert")).toContainText("no repository missing")
  await setUp.getByLabel("Repository").fill("backup")
  await setUp.getByRole("button", { name: "Look at it" }).click()
  await expect(setUp).toContainText(`Copy ${suffix}`)
  await expect(setUp.getByRole("list", { name: "In the copy" })).toContainText(
    "Iris: tasks and work, no memory"
  )
  await shoot(
    page,
    "repository-set-up-look",
    () => expect(setUp).toBeVisible(),
    dir
  )
  await setUp.getByRole("button", { name: "Set up", exact: true }).click()
  const ready = page.getByRole("dialog", { name: `Copy ${suffix} 2 is ready` })
  await expect(ready).toContainText("API_TOKEN")
  await expect(ready).not.toContainText("PROVIDER_")
  await shoot(
    page,
    "repository-set-up-done",
    () => expect(ready).toBeVisible(),
    dir
  )
  await ready.getByRole("button", { name: /^Open / }).click()
  await expect(page).not.toHaveURL(new RegExp(other))
  const made = page.url().match(/\/e\/([^/?]+)/)![1]
  const team = (await api.json<{ name: string; studioRepo: boolean }[]>(
    "GET",
    `/api/environments/${made}/teammates`
  ))!
  expect(team.map((x) => [x.name, x.studioRepo])).toEqual([["Iris", true]])

  await page.goto(`/e/${env}/settings/environment`)
  // The forge stays while the copy goes there.
  const forges = (await api.json<{ id: string }[]>(
    "GET",
    `/api/environments/${env}/forges`
  ))!
  const refused = await api.request.delete(
    `/api/environments/${env}/forges/${forges[0].id}`
  )
  expect(refused.status()).toBe(409)

  await page.getByRole("button", { name: "Stop copying" }).click()
  await expect(page.getByRole("button", { name: "Set up…" })).toBeVisible()
  expect(git("rev-parse", "--verify", "teammate/iris")).toMatch(
    /^[0-9a-f]{40}$/
  )
})
