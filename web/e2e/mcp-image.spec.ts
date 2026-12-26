import type { Page, TestInfo } from "@playwright/test"
import { expect, sandboxName, test } from "./fixtures"

// A server published only as a container image (docs/mcp.md#container-images). Studio asks the
// image's registry what its tag means, pulls that digest into a broker VM of the server's own,
// and runs it there. The fake registry (internal/e2e/ociregistry.go) has every repository below
// acme/, whose tags PUT /api/e2e/mcp/image moves to another build.

type Server = {
  id: string
  slug: string
  image?: { digest: string; size: number; keeps?: string[] }
}

const digest = /sha256:[0-9a-f]{64}/

/** The page with `at` in view, light and dark and at a phone's width, in the run's pictures. */
async function pictures(
  page: Page,
  info: TestInfo,
  name: string,
  at: () => Promise<void>
) {
  for (const [scheme, width] of [
    ["light", 1280],
    ["dark", 1280],
    ["light", 390],
    ["dark", 390],
  ] as const) {
    await page.emulateMedia({ colorScheme: scheme })
    await page.setViewportSize({ width, height: 900 })
    await at()
    // Nothing scrolls sideways: not the page, nor an open dialog.
    expect(
      await page.evaluate(() =>
        Math.max(
          document.documentElement.scrollWidth - window.innerWidth,
          ...[
            ...document.querySelectorAll(
              "[role=dialog] [data-slot=scroll-area-viewport]"
            ),
          ].map((v) => v.scrollWidth - v.clientWidth)
        )
      )
    ).toBeLessThanOrEqual(0)
    await page.screenshot({
      path: info.outputPath(`${name}-${scheme}-${width}.png`),
    })
  }
  await page.emulateMedia({ colorScheme: "light" })
  await page.setViewportSize({ width: 1280, height: 800 })
}

/** A Claude-style entry, as a README has it. */
function docker(repository: string, ...options: string[]) {
  return JSON.stringify({
    mcpServers: {
      tracker: {
        command: "docker",
        args: [
          "run",
          "-i",
          "--rm",
          "-e",
          "ACME_TOKEN",
          ...options,
          `ghcr.io/${repository}:2.0.0`,
          "--verbose",
        ],
        env: { ACME_TOKEN: "${ACME_TOKEN}" },
      },
    },
  })
}

async function openJSON(page: Page, env: string, json: string) {
  await page.goto(`/e/${env}/settings/mcp`)
  await page.getByRole("button", { name: "Add server" }).first().click()
  const dialog = page.getByRole("dialog")
  await dialog.getByRole("tab", { name: "Custom JSON" }).click()
  await dialog.getByRole("textbox", { name: "Custom JSON" }).fill(json)
  await dialog.getByRole("button", { name: "Next" }).click()
  return dialog
}

test("a server published as a container image is set up, keeps its digest, and is updated when its tag moves", async ({
  page,
  api,
  env,
}, info) => {
  test.setTimeout(120_000)
  const slug = sandboxName("image")
  const repository = `acme/${slug}`
  const dialog = await openJSON(
    page,
    env,
    docker(repository, "-v", "cache:/cache")
  )

  // Before anything is pulled: the digest, what stays, and the command, without the key.
  const facts = dialog.getByLabel("Container image", { exact: true })
  await expect(facts).toContainText(digest)
  await expect(facts).toContainText(/24 MB to download, built Nov 1, 2026/)
  await expect(facts).toContainText("/cache, /data")
  await expect(dialog).toContainText("docker run --interactive --rm")
  await expect(dialog).toContainText("--pull=never")
  await expect(dialog).toContainText("ACME_TOKEN={ACME_TOKEN}")
  await expect(dialog).toContainText(
    "which reaches ghcr.io, pkg-containers.githubusercontent.com only while it installs"
  )
  // A container runs no companions.
  await expect(dialog.getByRole("button", { name: "Advanced" })).toHaveCount(0)
  await pictures(page, info, "form", async () => {
    await facts.scrollIntoViewIfNeeded()
  })
  await dialog.getByLabel("Name", { exact: true }).fill(slug)
  await dialog.getByLabel("ACME_TOKEN", { exact: true }).fill("image-key-1")
  await dialog.getByRole("button", { name: "Add server" }).click()

  await expect(page).toHaveURL(new RegExp(`/e/${env}/settings/mcp/[0-9a-z]+$`))
  await page.getByRole("tab", { name: "Runtime" }).click()
  const status = page.getByTestId("server-status")
  await expect(status).toContainText("Ready", { timeout: 30_000 })
  const install = page.getByRole("region", { name: "Install" })
  const servers = async () =>
    (await api.json<Server[]>("GET", `/api/environments/${env}/mcp`)) ?? []
  const first = (await servers()).find((s) => s.slug === slug)!
  expect(first.image?.digest).toMatch(digest)
  await expect(install).toContainText(`ghcr.io/${repository}:2.0.0`)
  await expect(install).toContainText(first.image!.digest)
  await expect(install).toContainText("/cache, /data")
  await expect(install).toContainText("ACME_TOKEN=****")
  await expect(page.locator("body")).not.toContainText("image-key-1")
  await expect(page.getByRole("region", { name: "VM" })).toBeVisible()
  await expect(
    page.getByRole("region", { name: "Companion programs" })
  ).toHaveCount(0)

  // No later tag, and this one still means the same image.
  const check = install.getByRole("button", { name: "Check for updates" })
  await check.click()
  await expect(install.getByRole("status")).toContainText(
    "No newer version: the server runs 2.0.0"
  )
  await pictures(page, info, "page", async () => {
    await install.scrollIntoViewIfNeeded()
  })

  // It moves: the page shows both digests, and nothing changes before Update.
  await api.json("PUT", "/api/e2e/mcp/image", { repository, build: 2 })
  await check.click()
  const newer = install.getByRole("group", { name: "Update" })
  await expect(newer).toContainText("The tag means a newer image now.")
  await expect(newer).toContainText(first.image!.digest)
  await expect(newer).toContainText(/25 MB to download, built Nov 2, 2026/)
  await pictures(page, info, "newer", async () => {
    await newer.scrollIntoViewIfNeeded()
  })
  await newer.getByRole("button", { name: "Update" }).click()
  await expect(newer).toHaveCount(0)
  await expect
    .poll(
      async () => (await servers()).find((s) => s.slug === slug)?.image?.digest,
      { timeout: 30_000 }
    )
    .not.toBe(first.image!.digest)
  await expect(status).toContainText("Ready", { timeout: 30_000 })
  await expect(install).not.toContainText(first.image!.digest)

  // The new build describes a tool otherwise, which waits for the user.
  await page.getByRole("tab", { name: /^Tools/ }).click()
  await expect(
    page
      .getByRole("region", { name: "Tools" })
      .getByRole("listitem", { name: "search" })
  ).toContainText("Changed")
  await pictures(page, info, "changed-tool", async () => {
    await page.getByRole("region", { name: "Tools" }).scrollIntoViewIfNeeded()
  })

  // A later tag is found. Its image can't be pulled: the server says why, and keeps the one it has.
  await api.json("PUT", "/api/e2e/mcp/image", {
    repository,
    build: 9,
    tag: "2.10.0",
  })
  await page.getByRole("tab", { name: "Runtime" }).click()
  await check.click()
  await expect(newer).toContainText("A newer version is available.")
  await expect(newer).toContainText("2.10.0")
  await newer.getByRole("button", { name: "Update" }).click()
  const problem = page
    .getByText(
      `The update to ghcr.io/${repository}:2.10.0 failed, and the server still runs ghcr.io/${repository}:2.0.0: docker couldn't pull the image`
    )
    .first()
  await expect(problem).toBeVisible({ timeout: 30_000 })
  await expect(page.getByText("The update failed").first()).toBeVisible()
  await pictures(page, info, "update-failed", async () => {
    await problem.scrollIntoViewIfNeeded()
  })
  await api.json("DELETE", `/api/environments/${env}/mcp/${first.id}`)
})

test("an image Studio can't run says why before it is added", async ({
  page,
  env,
}, info) => {
  for (const [repository, why] of [
    ["acme/tools-private", "is private or doesn't exist"],
    ["acme/tools-s390x", "has no build for linux/amd64"],
    ["acme/tools-huge", "is too big for a server's VM"],
  ]) {
    const dialog = await openJSON(page, env, docker(repository))
    const line = dialog.getByText(/Studio can't use/)
    await expect(line).toContainText(`image ghcr.io/${repository}:2.0.0`)
    await expect(line).toContainText(why)
    await expect(
      dialog.getByRole("button", { name: "Add server" })
    ).toBeDisabled()
    if (repository === "acme/tools-private")
      await pictures(page, info, "private", () => line.scrollIntoViewIfNeeded())
  }
  // An option that would widen the container's reach is refused as the JSON is read.
  for (const [options, why] of [
    [["--privileged"], "--privileged: it gives the container the whole VM"],
    [["--network", "host"], "--network host: the container keeps a network"],
    [
      ["-v", "/var/run/docker.sock:/var/run/docker.sock"],
      "it hands the container the VM's Docker",
    ],
  ] as const) {
    const dialog = await openJSON(page, env, docker("acme/tools", ...options))
    const alert = dialog.getByRole("alert")
    await expect(alert).toContainText(why)
    if (options[0] === "--privileged")
      await pictures(page, info, "option", () => alert.scrollIntoViewIfNeeded())
  }
})

test("a server with an npm package and an image starts with the package", async ({
  page,
  env,
}) => {
  const dialog = await openJSON(
    page,
    env,
    JSON.stringify({
      name: "test.example/both",
      version: "1.0.0",
      packages: [
        {
          registryType: "oci",
          identifier: "ghcr.io/acme/both:1.0.0",
          transport: { type: "stdio" },
        },
        {
          registryType: "npm",
          identifier: "@acme/both",
          version: "1.0.0",
          transport: { type: "stdio" },
        },
      ],
    })
  )
  const way = dialog.getByLabel("How Studio runs it")
  await expect(way).toContainText("npm @acme/both 1.0.0")
  await expect(dialog).toContainText("npm install --prefix")
  await way.click()
  await page
    .getByRole("listbox")
    .getByRole("option", { name: "image ghcr.io/acme/both:1.0.0" })
    .click()
  await expect(
    dialog.getByLabel("Container image", { exact: true })
  ).toContainText(digest)
  await expect(dialog).toContainText("docker run --interactive --rm")
})
