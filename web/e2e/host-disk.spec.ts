import { expect, sandboxName, shoot, test } from "./fixtures"

const GiB = 2 ** 30

// The e2e Studio's host disk has the free space a test sets (PUT /api/e2e/host-disk), and
// plenty otherwise. Under 15 GB Home and Computers warn; under 5 GB Studio makes no new
// computers, and running ones keep going.
test("Home warns when the host's disk fills, and Studio refuses new computers when it is nearly full", async ({
  page,
  api,
  env,
}) => {
  const running = sandboxName("disk-running")
  await api.createSandbox(running)
  try {
    await api.json("PUT", "/api/e2e/host-disk", { free: 12 * GiB })
    await page.goto(`/e/${env}`)
    const notice = page.getByRole("region", { name: "Host disk" })
    await expect(notice).toContainText("Only 12 GB free on this machine's disk")
    await expect(notice).toContainText(
      "Keep 15 GB free: under 5.0 GB Studio makes no new computers."
    )
    await shoot(page, "host-disk-low", async () => {
      await expect(notice).toBeVisible()
    })

    await api.json("PUT", "/api/e2e/host-disk", { free: 3 * GiB })
    await page.reload()
    await expect(notice).toContainText(
      "Only 3.0 GB free on this machine's disk"
    )
    await expect(notice).toContainText(
      "Studio makes no new computers until 5.0 GB are free; running ones keep going"
    )
    await shoot(page, "host-disk-full", async () => {
      await expect(notice).toBeVisible()
    })

    // A new computer is refused, saying how much is free and what to remove.
    const name = sandboxName("disk-refused")
    const res = await api.request.post(`/api/environments/${env}/sandboxes`, {
      data: { name },
    })
    expect(res.status()).toBe(507)
    expect(await res.text()).toContain("only 3.0 GB is free on the disk")

    await page
      .locator("[data-sidebar=sidebar]")
      .getByRole("button", { name: "New computer" })
      .click()
    await page.getByRole("menuitem", { name: /^New computer/ }).click()
    const create = page.getByRole("dialog", { name: "New computer" })
    await create.getByLabel("Name", { exact: true }).fill(name)
    await create.getByRole("button", { name: "Create" }).click()
    const toast = page
      .getByRole("listitem")
      .filter({ hasText: "Could not create the computer" })
    await expect(toast).toContainText("running computers keep going")
    // A hovered toast stays.
    await toast.hover()
    await shoot(page, "host-disk-refused", async () => {
      await toast.hover()
      await expect(toast).toBeVisible()
    })
    await page.keyboard.press("Escape")

    // The Computers page says so too, and the running computer is still there.
    await page.goto(`/e/${env}/computers`)
    await expect(page.getByRole("region", { name: "Host disk" })).toBeVisible()
    await expect(page.getByText(running).first()).toBeVisible()
  } finally {
    await api.json("PUT", "/api/e2e/host-disk", { free: null })
  }
  await page.goto(`/e/${env}`)
  await expect(page.getByRole("region", { name: "Host disk" })).toBeHidden()
})

// Past 90% of the host's memory (PUT /api/e2e/host-memory) a computer starts anyway, with a
// warning that names the numbers.
test("Creating a computer that overcommits the host's memory warns, and creates it", async ({
  page,
  api,
  env,
}) => {
  const name = sandboxName("memory-tight")
  try {
    await api.json("PUT", "/api/e2e/host-memory", { total: 4 * GiB })
    await page.goto(`/e/${env}`)
    await page
      .locator("[data-sidebar=sidebar]")
      .getByRole("button", { name: "New computer" })
      .click()
    await page.getByRole("menuitem", { name: /^New computer/ }).click()
    const create = page.getByRole("dialog", { name: "New computer" })
    await create.getByLabel("Name", { exact: true }).fill(name)
    await create.getByRole("button", { name: "Create" }).click()
    const toast = page
      .getByRole("listitem")
      .filter({ hasText: "This computer may run out of memory" })
    await expect(toast).toContainText(
      `already running, ${name} brings the memory the computers are given to`
    )
    await expect(toast).toContainText("more than 90% of this machine's 4.0 GB")
    await expect(
      page.getByRole("region", { name: `${name}'s screen` })
    ).toBeVisible()
    await toast.hover()
    await shoot(page, "memory-warning", async () => {
      await toast.hover()
      await expect(toast).toBeVisible()
    })
  } finally {
    await api.json("PUT", "/api/e2e/host-memory", { total: null })
  }
})

// The e2e Studio has an old base image, one a computer uses and one of another program
// (internal/e2e/images.go); only the first goes.
test("Settings removes the base images nothing needs", async ({
  page,
  env,
}) => {
  await page.goto(`/e/${env}/settings/general`)
  const main = page.getByRole("main")
  await expect(main).toContainText("3 images, 2.5 GB")
  await shoot(page, "settings-storage", async () => {
    await expect(main).toContainText("3 images, 2.5 GB")
  })
  await main.getByRole("button", { name: "Remove old images" }).click()
  await expect(page.getByText("Freed 1.2 GB")).toBeVisible()
  await expect(main).toContainText("2 images, 1.4 GB")
  await main.getByRole("button", { name: "Remove old images" }).click()
  await expect(page.getByText("No old images to remove")).toBeVisible()
})
