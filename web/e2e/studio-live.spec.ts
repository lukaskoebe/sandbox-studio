import { readFile } from "node:fs/promises"
import {
  addTeammate,
  expect,
  openApprovals,
  sandboxName,
  shoot,
  test,
} from "./fixtures"

// Phase 4 of the Studio repository (docs/design/studio-repository.md): what of a teammate's
// waits for the user is in live/approvals/<kind>/open.md of its computer's checkout, the user's
// lasting answer to a network request is their commit to network/rules.yaml, and the activity
// log of the month downloads from Activity.
test("a teammate's requests show in live/approvals, a lasting answer is a commit, and Activity downloads the month", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const suffix = sandboxName("")
  const tm = await addTeammate(api, env, `Live ${suffix}`, {
    gitName: "Iris",
    gitEmail: "iris@sandbox.test",
    approvalScope: "teammate",
  })
  const sb = await api.createSandbox(sandboxName("live"), tm)
  await api.guestReady(sb)
  const teammate = `/api/environments/${env}/teammates/${tm}`
  await api.json("PUT", `${teammate}/repository`, { on: true })
  await api.json("PUT", `${teammate}/settings/storage`, {
    storage: "repository",
  })

  // The clone gets live/approvals at once, with nothing waiting.
  const open = async () =>
    (await api.guest(sb)).live?.["studio/live/approvals/network/open.md"] ?? ""
  await expect.poll(open).toContain("Nothing waits.")

  // A request shows a moment after it waits, with the file that settles it for good.
  const host = `api-${Math.random().toString(36).slice(2, 8)}.example.org`
  await api.connect(sb, host)
  await expect.poll(open).toContain(`\`${host}:80\``)
  const listed = await open()
  expect(listed).toContain("[network/rules.yaml](../../../network/rules.yaml)")
  expect(listed).toContain(`studio suggest rule-add ${host} --ports 80`)
  expect(listed).toMatch(/- Held( until)?:/)

  // Allow on the card, for the teammate as its settings preselect: the rule is the user's commit.
  // (Home lists approvals in place; another page has them in the top bar.)
  await page.goto(`/e/${env}/secrets`)
  const card = (await openApprovals(page))
    .getByTestId("approval-card")
    .filter({ hasText: host })
  await card.getByRole("button", { name: "Allow", exact: true }).click()
  await expect(card).toBeHidden()
  await expect.poll(open).toContain("Nothing waits.")
  const rules = await api.json<{ text: string }>(
    "GET",
    `${teammate}/repository/file?path=network/rules.yaml`
  )
  expect(rules!.text).toContain(`host: ${host}`)
  const log = await api.json<{
    commits: { hash: string; subject: string; body?: string; by: string }[]
  }>("GET", `${teammate}/repository/log?path=network/rules.yaml`)
  const answer = log!.commits[0]
  expect(answer.subject).toBe(`Allow ${host}:80`)
  expect(answer.by).toBe("you")
  expect(answer.body).toMatch(/Approval: \S+/)

  // Activity downloads the teammate's month: the answer's row, with its commit.
  await page.goto(`/e/${env}/activity`)
  await page.getByRole("button", { name: "Download CSV" }).click()
  const now = new Date()
  const month = `${now.getFullYear()}-${String(now.getMonth() + 1).padStart(2, "0")}`
  const item = page.locator(
    `a[href*="/teammates/${tm}/activity?month=${month}"]`
  )
  await expect(item).toBeVisible()
  await shoot(page, "activity-download", async () => {
    if (!(await item.isVisible()))
      await page.getByRole("button", { name: "Download CSV" }).click()
    await expect(item).toBeVisible()
  })
  if (!(await item.isVisible()))
    await page.getByRole("button", { name: "Download CSV" }).click()
  const [download] = await Promise.all([
    page.waitForEvent("download"),
    item.click(),
  ])
  const csv = await readFile(await download.path(), "utf8")
  const lines = csv.trim().split("\n")
  expect(lines[0]).toBe(
    "time,kind,subject,computer,decision,lifetime,scope,by,note,approval,commit"
  )
  const row = lines.find((l) => l.includes(`${host}:80`))
  expect(row).toBeDefined()
  expect(row).toContain(",approved,always,teammate,user,")
  expect(row).toContain(answer.hash)
})
