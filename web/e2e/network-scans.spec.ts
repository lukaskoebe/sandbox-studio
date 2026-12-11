import type { Api } from "./fixtures"
import { approvals, expect, openApprovals, sandboxName, test } from "./fixtures"

type Rule = {
  host: string
  ports: number[]
  portRanges?: { from: number; to: number }[]
  sandboxId?: string
}

/** A network of its own for each run, so a scan doesn't meet an earlier run's rules. */
function freshNetwork() {
  return `198.18.${1 + Math.floor(Math.random() * 254)}`
}

/** The guest's connection to host:port, once it is done. */
async function finished(api: Api, id: string, host: string, port: number) {
  type Connection = Awaited<ReturnType<Api["guest"]>>["connections"][number]
  let found: Connection | undefined
  await expect
    .poll(async () => {
      found = (await api.guest(id)).connections.find(
        (c) => c.host === host && c.port === port
      )
      return found?.done
    })
    .toBe(true)
  return found as Connection
}

test("a scan of addresses is one row: Each splits it, Allow range makes one rule, later attempts are refused at once", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const id = await api.createSandbox(sandboxName("scan"))
  const net = freshNetwork()
  await page.goto(`/e/${env}/secrets`)
  for (let i = 1; i <= 12; i++) await api.connect(id, `${net}.${i}`, 8080)

  const row = (await openApprovals(page)).getByTestId("approval-scan")
  await expect(row).toHaveCount(1)
  await expect(row).toContainText("tried 12 addresses on port 8080")
  await expect(row).toContainText(
    new RegExp(`${net}\\.1 to ${net}\\.12 · in \\d+ s · looks like a scan`)
  )
  // The requests aren't rows of their own, and Ignore all is the first choice.
  await expect(approvals(page).getByTestId("approval-group")).toHaveCount(0)
  await expect(row.getByRole("button", { name: "Allow range…" })).toBeVisible()

  // A later attempt of the scan is refused at once, says why, and counts on the row.
  await api.connect(id, `${net}.40`, 8080)
  const refused = await finished(api, id, `${net}.40`, 8080)
  expect(refused.status).toBe(403)
  expect(refused.body).toContain(
    `Studio refused this as part of a scan of ${net}.0/24 port 8080. Say what you are looking for, or suggest a rule with \`studio suggest rule-add\`.`
  )
  await expect(row).toContainText("tried 13 addresses on port 8080")

  // Each turns it into the requests, a row each.
  await row.getByRole("button", { name: "Each" }).click()
  await expect(approvals(page).getByTestId("approval-scan")).toHaveCount(0)
  const singles = approvals(page)
    .getByTestId("approval-card")
    .filter({ hasText: `${net}.` })
  await expect.poll(() => singles.count()).toBeGreaterThanOrEqual(8)

  // Back as one row on another page, Allow range… opens it, and its Allow makes one rule for
  // the network on the port.
  await page.goto(`/e/${env}/memory`)
  const again = (await openApprovals(page)).getByTestId("approval-scan")
  await again.getByRole("button", { name: "Allow range…" }).click()
  const body = again.getByTestId("scan-body")
  await expect(body).toContainText(`${net}.0/24 on port 8080`)
  await body
    .getByRole("group", { name: "Scope" })
    .locator("button")
    .first()
    .click()
  await body.getByRole("button", { name: "Allow range", exact: true }).click()
  await expect(again).toBeHidden()

  const rules =
    (await api.json<Rule[]>("GET", `/api/environments/${env}/rules`)) ?? []
  const made = rules.filter((r) => r.host.startsWith(`${net}.`))
  expect(made).toEqual([
    expect.objectContaining({
      host: `${net}.0/24`,
      ports: [8080],
      sandboxId: id,
    }),
  ])
  // The rule covers the network's other addresses, which now go through without asking.
  await api.connect(id, `${net}.99`, 8080)
  const through = await finished(api, id, `${net}.99`, 8080)
  expect(through.body ?? "").not.toContain("Studio refused")
})

test("a scan of ports is one row; Ignore all clears it", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const id = await api.createSandbox(sandboxName("ports"))
  const host = `${freshNetwork()}.12`
  await page.goto(`/e/${env}/secrets`)
  for (let port = 9000; port < 9010; port++) await api.connect(id, host, port)

  const row = (await openApprovals(page)).getByTestId("approval-scan")
  await expect(row).toContainText(`tried 10 ports of ${host}`)
  await expect(row).toContainText(/9000 to 9009 · in \d+ s · looks like a scan/)
  await row.getByRole("button", { name: "Ignore all" }).click()
  await expect(row).toBeHidden()
  const pending =
    (await api.json<{ sandboxId?: string }[]>(
      "GET",
      "/api/approvals?status=pending"
    )) ?? []
  expect(pending.filter((a) => a.sandboxId === id)).toEqual([])

  // Right after, the scan still refuses what comes, without a card.
  await api.connect(id, host, 9050)
  const refused = await finished(api, id, host, 9050)
  expect(refused.body).toContain(`a scan of ${host} ports 9000 to 9050.`)
  await expect(approvals(page).getByTestId("approval-scan")).toHaveCount(0)
})
