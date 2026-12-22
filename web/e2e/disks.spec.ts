import { expect, sandboxName, test } from "./fixtures"

// The fake guest reports the disks a test sets (PUT /api/e2e/sandboxes/{id}/disks), and the
// e2e Studio asks every second instead of every minute.
test("Home and the sandbox's page say when its home or Docker disk is nearly full, until it has room again", async ({
  page,
  api,
  env,
}) => {
  const name = sandboxName("disks")
  const id = await api.createSandbox(name)
  await api.guestReady(id)
  await api.json("PUT", `/api/e2e/sandboxes/${id}/disks`, {
    disks: [
      { name: "home", free: 150 * 2 ** 20, total: 4 * 2 ** 30 },
      { name: "workspace", free: 9 * 2 ** 30, total: 10 * 2 ** 30 },
    ],
  })

  await page.goto(`/e/${env}`)
  const notice = page.getByRole("region", { name: "Disk space" })
  await expect(notice).toContainText(
    `${name}: The home disk has 150 MB of 4.0 GB free.`,
    { timeout: 15_000 }
  )
  await expect(notice).not.toContainText("workspace disk")
  await notice.getByRole("link", { name }).click()

  const strip = page.getByRole("status", { name: "Disk space" })
  await expect(strip).toContainText("The home disk has 150 MB of 4.0 GB free")
  await expect(strip).toContainText("rm -rf ~/.cache")

  // A nearly full Docker disk says how to free Docker's space instead.
  await api.json("PUT", `/api/e2e/sandboxes/${id}/disks`, {
    disks: [
      { name: "home", free: 3 * 2 ** 30, total: 4 * 2 ** 30 },
      { name: "docker", free: 300 * 2 ** 20, total: 20 * 2 ** 30 },
    ],
  })
  await expect(strip).toContainText(
    "The Docker disk has 300 MB of 20 GB free",
    { timeout: 15_000 }
  )
  await expect(strip).toContainText("docker builder prune")
  await expect(strip).not.toContainText("rm -rf ~/.cache")
  // So does Home's notice.
  await page.goto(`/e/${env}`)
  await expect(notice).toContainText("The Docker disk has 300 MB of 20 GB free")
  await expect(notice).toContainText("docker builder prune")
  await expect(notice).not.toContainText("rm -rf ~/.cache")

  await api.json("PUT", `/api/e2e/sandboxes/${id}/disks`, { disks: null })
  await expect(notice).toBeHidden({ timeout: 15_000 })
})

// The strip opens the disk resize dialog with the sandbox's sizes. The e2e runtime can't
// copy between VMs, so the resize itself answers why and the sandbox stays as it was.
test("The low-disk strip opens the disk resize dialog", async ({
  page,
  api,
  env,
}) => {
  const name = sandboxName("resize-disks")
  const id = await api.createSandbox(name)
  await api.guestReady(id)
  await api.json("PUT", `/api/e2e/sandboxes/${id}/disks`, {
    disks: [{ name: "docker", free: 300 * 2 ** 20, total: 20 * 2 ** 30 }],
  })
  await page.goto(`/e/${env}/sandboxes/${id}`)
  const strip = page.getByRole("status", { name: "Disk space" })
  await strip
    .getByRole("button", { name: "Resize disks…" })
    .click({ timeout: 15_000 })

  const dialog = page.getByRole("dialog", { name: `Disks of ${name}` })
  const docker = dialog.getByLabel(
    "Docker images, containers and volumes (GiB)"
  )
  await expect(docker).toHaveValue("20")
  await expect(dialog).toContainText("300 MB of 20 GB free now.")
  const resize = dialog.getByRole("button", { name: "Resize" })
  await expect(resize).toBeDisabled()
  await docker.fill("40")
  await resize.click()
  await expect(dialog.getByRole("alert")).toContainText(
    "Could not resize the disks: this runtime cannot copy workspaces"
  )
})

// The root disk grows in place, so its warning leads to more room without a new generation.
test("A nearly full root disk is enlarged while the computer runs", async ({
  page,
  api,
  env,
}, testInfo) => {
  const name = sandboxName("root-disk")
  const id = await api.createSandbox(name)
  await api.guestReady(id)
  await api.json("PUT", `/api/e2e/sandboxes/${id}/disks`, {
    disks: [
      { name: "home", used: 2 ** 30, free: 3 * 2 ** 30, total: 4 * 2 ** 30 },
      {
        name: "root",
        used: 4 * 2 ** 30 - 120 * 2 ** 20,
        free: 120 * 2 ** 20,
        total: 4 * 2 ** 30,
      },
    ],
  })
  await page.goto(`/e/${env}/sandboxes/${id}`)
  const strip = page.getByRole("status", { name: "Disk space" })
  await expect(strip).toContainText(
    "The root disk has 120 MB of 4.0 GB free. Installs fail when the root disk fills",
    { timeout: 15_000 }
  )
  await page.screenshot({ path: testInfo.outputPath("root-disk-strip.png") })
  await strip.getByRole("button", { name: "Resize disks…" }).click()

  const dialog = page.getByRole("dialog", { name: `Disks of ${name}` })
  const root = dialog.getByLabel("Root (/), with what apt and mise install")
  const resize = dialog.getByRole("button", { name: "Resize" })
  await expect(root).toHaveValue("4")
  await root.fill("2")
  await expect(dialog).toContainText(
    "The root disk can only grow: enter at least 4 GiB."
  )
  await expect(resize).toBeDisabled()
  await root.fill("12")
  await expect(dialog).toContainText(
    "The computer keeps running and has the room at once."
  )
  await expect(dialog).not.toContainText("Tmux sessions end")
  await page.screenshot({ path: testInfo.outputPath("root-disk-dialog.png") })
  await resize.click()

  await expect(dialog).toBeHidden()
  await expect(page.getByText("Root disk enlarged")).toBeVisible()
  await expect(strip).toBeHidden({ timeout: 15_000 })
  const sandbox = await api.json<{
    rootMiB?: number
    generation: number
    status: string
  }>("GET", `/api/environments/${env}/sandboxes/${id}`)
  expect(sandbox).toMatchObject({
    rootMiB: 12 * 1024,
    generation: 1,
    status: "running",
  })
})
