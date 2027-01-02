import { test as base, expect, type Locator, type Page } from "@playwright/test"

// One pass through Studio on a real VM: create a computer, run a container in it, approve a
// host it asks for, call a local MCP server Studio runs in a broker VM next to a companion
// program, and open a preview of a server it runs, then close it. A second, short one runs an
// MCP server from its container image, and a third builds a template and starts from it. See
// playwright.config.ts.

const test = base.extend({
  // The session global-setup.ts logged in with. Playwright wants an object pattern for
  // fixtures; this one takes none.
  // eslint-disable-next-line no-empty-pattern
  storageState: async ({}, use) =>
    use(JSON.parse(process.env.STUDIO_LIVE_STATE ?? "{}")),
})

/**
 * The visible terminal, a real shell. xterm.js renders rows as DOM text (WebGL is off).
 * Each command clears the screen first, so its output is the only text on it.
 */
/**
 * Picks a port in the preview's port list. The list closes if the preview re-renders while it
 * opens, as a user would see it close and open it again.
 */
async function pickPort(page: Page, port: Locator, value: number) {
  await expect(async () => {
    if ((await port.getAttribute("aria-expanded")) !== "true")
      await port.click()
    await page
      .getByRole("option", { name: `Port ${value}`, exact: true })
      .click({ timeout: 5_000 })
    await expect(port).toContainText(`:${value}`, { timeout: 5_000 })
  }).toPass({ timeout: 60_000 })
}

function terminal(page: Page) {
  const root = page.locator(".xterm").filter({ visible: true })
  const rows = root.locator(".xterm-rows")
  return {
    rows,
    async run(command: string) {
      // Focus rather than a click: tmux takes two clicks within 300 ms as a double-click,
      // which enters copy mode, and a fast command's result comes back sooner than that.
      await root.locator(".xterm-helper-textarea").focus()
      await page.keyboard.type(`clear; ${command}`)
      await page.keyboard.press("Enter")
    },
    /**
     * Waits for a line "<key>=<value>" a command printed and returns the value. The command
     * prints it as "<key>=$..." so that its own echo never matches. The rows are read as
     * inner text, one line each: their text content runs a line into the next row's prompt.
     */
    async result(key: string, timeout: number) {
      const pattern = new RegExp(`${key}=([\\w-]+)`)
      await expect(rows).toContainText(pattern, { timeout, useInnerText: true })
      return pattern.exec(await rows.innerText())![1]
    },
  }
}

test("a real sandbox runs a container, asks for a host and previews a server", async ({
  page,
}) => {
  const envs = (await (await page.request.get("/api/environments")).json()) as {
    id: string
  }[]
  const env = envs[0].id
  const level = (name: string) =>
    page.request.put(`/api/environments/${env}/security-level`, {
      data: { level: name },
    })

  // Previews are off by default: the scenario turns them on, and back as they were at the end.
  const previews = (await (
    await page.request.get("/api/system/previews")
  ).json()) as { enabled: boolean }
  await page.request.put("/api/system/previews", { data: { enabled: true } })

  // A local MCP server, the reference one from npm. Studio installs it in a broker VM of its
  // own while the computer boots, and every computer gets it (docs/mcp.md#local-servers).
  const mcpSlug = `live-${Math.random().toString(36).slice(2, 8)}`
  const created = await page.request.post(`/api/environments/${env}/mcp`, {
    data: {
      json: JSON.stringify({
        mcpServers: {
          everything: {
            command: "npx",
            args: ["-y", "@modelcontextprotocol/server-everything@2.4.1"],
          },
        },
      }),
      slug: mcpSlug,
      // A companion program from the same package, its HTTP transport, which the server's
      // program waits for (docs/mcp.md#companion-programs).
      companions: [
        {
          name: "http",
          program: "mcp-server-everything",
          args: ["streamableHttp"],
          env: { PORT: "3901" },
          secrets: {},
          readyPort: 3901,
          readyTimeout: 120,
          mode: "server",
        },
      ],
    },
  })
  expect(created.status(), await created.text()).toBe(201)
  const mcpId = ((await created.json()) as { id: string }).id

  // Create the computer the way a user does, from the sidebar.
  const name = `live-${Math.random().toString(36).slice(2, 8)}`
  await page.goto(`/e/${env}`)
  await page
    .locator("[data-sidebar=sidebar]")
    .getByRole("button", { name: "New computer" })
    .click()
  await page.getByRole("menuitem", { name: /^New computer/ }).click()
  const create = page.getByRole("dialog", { name: "New computer" })
  await create.getByLabel("Name", { exact: true }).fill(name)
  await create.getByRole("button", { name: "Create" }).click()
  // A computer without a teammate opens on its screen, at /e/<env>/sandboxes/<id>.
  const screen = page.getByRole("region", { name: `${name}'s screen` })
  await expect(screen).toBeVisible({ timeout: 10 * 60_000 })
  await expect(page).toHaveURL(/\/sandboxes\/[a-z0-9]+$/)
  const id = page.url().match(/\/sandboxes\/([a-z0-9]+)$/)![1]

  try {
    const term = terminal(page)
    // The first boot can take a while before the shell prompts.
    await expect(term.rows).toContainText("$", { timeout: 10 * 60_000 })

    // Docker in the VM, when the base image has it. Docker Hub's hosts are on the curated
    // list, but the CDN its layers come from may not be: Open lets the pull through
    // without a card per host.
    await term.run(
      `d=no; command -v docker >/dev/null && d=yes; echo "docker=$d"`
    )
    if ((await term.result("docker", 60_000)) === "yes") {
      expect((await level("open")).ok()).toBe(true)
      // Docker's output stays on screen, so a failed test's trace shows where it stopped.
      await term.run(
        `for i in $(seq 120); do docker info >/dev/null 2>&1 && break; sleep 1; done; ` +
          `r=failed; docker run --rm hello-world 2>&1 | tee /tmp/hello; ` +
          `grep -q 'Hello from Docker!' /tmp/hello && r=ok; echo "hello=$r"`
      )
      expect(await term.result("hello", 10 * 60_000)).toBe("ok")
    } else {
      test.info().annotations.push({
        type: "skipped",
        description: "docker run hello-world: the base image has no docker",
      })
    }

    // Locked asks for every host, so the npm registry, on the curated list, is held. On the
    // computer's own screen a held connection shows as a count, not as a floating card.
    expect((await level("locked")).ok()).toBe(true)
    await term.run(
      `c=$(curl -sS -o /dev/null --max-time 600 -w '%{http_code}' https://registry.npmjs.org/); echo "npm=$c"`
    )
    const waiting = page.getByRole("button", {
      name: /^\d+ requests? needs? you$/,
    })
    await expect(waiting).toBeVisible({ timeout: 2 * 60_000 })
    await waiting.click()
    const popover = page.getByTestId("waiting-popover")
    await expect(popover).toContainText("registry.npmjs.org")
    // Allow's default lifetime is always: a lasting rule, as the old "Always allow all" made.
    await popover.getByRole("button", { name: /^Allow( all)?$/ }).click()
    await expect(waiting).toBeHidden()
    expect(await term.result("npm", 2 * 60_000)).toBe("200")

    // The MCP server installed in its broker VM, and the computer has it: OpenCode's system
    // config names Studio's address for it, and a call goes through Studio to a process of the
    // server in the broker. echo is read-only, so it starts allowed.
    await expect
      .poll(
        async () => {
          const s = (await (
            await page.request.get(`/api/environments/${env}/mcp/${mcpId}`)
          ).json()) as { status: string; installing: boolean }
          return s.installing ? "installing" : s.status
        },
        { timeout: 10 * 60_000 }
      )
      .toBe("ready")
    const mcpURL = `https://mcp.studio.internal/${mcpSlug}`
    await term.run(
      `r=no; for i in $(seq 60); do grep -q '${mcpURL}' /etc/opencode/opencode.json 2>/dev/null && { r=yes; break; }; sleep 2; done; echo "mcpconfig=$r"`
    )
    expect(await term.result("mcpconfig", 3 * 60_000)).toBe("yes")
    await term.run(
      `r=failed; curl -sS --max-time 120 ${mcpURL} -H 'content-type: application/json' -H 'accept: application/json, text/event-stream' ` +
        `-d '{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"echo","arguments":{"message":"from-live"}}}' | tee /tmp/mcp; ` +
        `grep -q 'Echo: from-live' /tmp/mcp && r=ok; echo "mcpcall=$r"`
    )
    expect(await term.result("mcpcall", 3 * 60_000)).toBe("ok")

    // With Scripting on, the same tool is a command: studio mcp asks Studio for the tool's
    // schema, makes --message from it, and prints the server's answer; --args gives the
    // arguments as JSON instead (docs/agent-cli.md#mcp-servers).
    const scripting = await page.request.patch(
      `/api/environments/${env}/mcp/${mcpId}`,
      { data: { scripting: true } }
    )
    expect(scripting.ok(), await scripting.text()).toBe(true)
    await term.run(
      `r=failed; studio mcp ${mcpSlug} echo --message from-cli 2>&1 | tee /tmp/mcpcli; ` +
        `studio mcp ${mcpSlug} echo --args '{"message":"from-args"}' 2>&1 | tee -a /tmp/mcpcli; ` +
        `grep -q 'Echo: from-cli' /tmp/mcpcli && grep -q 'Echo: from-args' /tmp/mcpcli && r=ok; echo "mcpcli=$r"`
    )
    expect(await term.result("mcpcli", 2 * 60_000)).toBe("ok")

    // A job runs apart from the terminal's shell in the guest agent: its output reaches Studio,
    // which records it, and stop ends it (docs/agent-cli.md#jobs).
    await term.run(
      `r=failed; studio job start --name livejob -- 'echo job-out; sleep 300' && sleep 2 && ` +
        `studio job logs livejob | grep -q job-out && studio job list | grep -q livejob && r=ok; echo "jobstart=$r"`
    )
    expect(await term.result("jobstart", 2 * 60_000)).toBe("ok")
    const runningJobs = async () => {
      const res = await page.request.get(
        `/api/environments/${env}/jobs?sandboxId=${id}&running=true`
      )
      expect(res.ok(), await res.text()).toBe(true)
      return ((await res.json()) as { name: string }[]).map((j) => j.name)
    }
    expect(await runningJobs()).toContain("livejob")
    await term.run(
      `r=failed; studio job stop livejob && r=ok; echo "jobstop=$r"`
    )
    expect(await term.result("jobstop", 60_000)).toBe("ok")
    await expect.poll(runningJobs, { timeout: 30_000 }).not.toContain("livejob")

    // The companion runs beside the server's program, on a terminal of its own that shows
    // the program's screen. The page opens in a tab of its own, so the computer's stays.
    const companions = await page.context().newPage()
    await companions.goto(`/e/${env}/settings/mcp/${mcpId}?tab=runtime`)
    const http = companions
      .getByRole("region", { name: "Companion programs" })
      .getByRole("listitem", { name: "http" })
    await expect(http).toContainText("Running", { timeout: 60_000 })
    await http.getByRole("button", { name: "Open terminal" }).click()
    await expect(
      companions.getByRole("dialog").locator(".xterm-rows")
    ).toContainText("MCP Streamable HTTP Server listening on 127.0.0.1:3901", {
      timeout: 60_000,
    })
    await companions.close()
    await page.bringToFront()

    // A Vite server, installed from the registry the rule now allows, and beside it a server
    // on another port that only redirects to the Vite one through localhost.
    await term.run(
      `mkdir -p ~/live-preview && cd ~/live-preview && ` +
        `printf '%s\\n' "require('http').createServer((q, s) => { s.writeHead(302, { Location: 'http://localhost:5173/' }); s.end() }).listen(5174, '0.0.0.0')" > redirect.cjs && ` +
        `(node redirect.cjs > /dev/null 2>&1 &) && ` +
        `echo '<h1>Live preview works</h1>' > index.html && ` +
        `echo 'export default { server: { allowedHosts: true } }' > vite.config.mjs && ` +
        `npx --yes vite@6.3.5 --host 0.0.0.0 --port 5173 --strictPort`
    )
    await expect(term.rows).toContainText("ready in", { timeout: 5 * 60_000 })

    // The screen's Preview tab lists the listening ports; Open in new tab opens one.
    await page
      .getByRole("tablist", { name: `${name}'s screen` })
      .getByRole("tab", { name: "Preview" })
      .click()
    const port = screen.getByRole("combobox", { name: "Port" })
    await expect(port).toBeVisible({ timeout: 60_000 })
    await pickPort(page, port, 5173)
    const [preview] = await Promise.all([
      page.context().waitForEvent("page"),
      screen.getByRole("button", { name: "Open in new tab" }).click(),
    ])
    await expect(
      preview.getByRole("heading", { name: "Live preview works" })
    ).toBeVisible({ timeout: 60_000 })

    // The app on 5174 redirects to localhost:5173: the preview follows it to port 5173's
    // preview, logged in there too.
    // The panel's frame follows the redirect as well, so its port may be 5173 again before a
    // look at it: the frame's request to 5174's preview shows that it was picked.
    await page.bringToFront()
    await expect(async () => {
      const asked = page.waitForRequest(
        (r) => new URL(r.url()).hostname.startsWith("5174-"),
        { timeout: 10_000 }
      )
      asked.catch(() => {})
      if ((await port.getAttribute("aria-expanded")) !== "true")
        await port.click()
      await page
        .getByRole("option", { name: "Port 5174", exact: true })
        .click({ timeout: 5_000 })
      await asked
    }).toPass({ timeout: 60_000 })
    const [redirected] = await Promise.all([
      page.context().waitForEvent("page"),
      screen.getByRole("button", { name: "Open in new tab" }).click(),
    ])
    await expect(
      redirected.getByRole("heading", { name: "Live preview works" })
    ).toBeVisible({ timeout: 60_000 })
    expect(new URL(redirected.url()).hostname).toMatch(/^5173-/)
    await redirected.close()

    // Close preview stops the server, which runs as the agent user, and its port goes.
    await page.bringToFront()
    await pickPort(page, port, 5173)
    await screen.getByRole("button", { name: "Close preview" }).click()
    await expect(page.getByText("Closed the preview of port 5173")).toBeVisible(
      {
        timeout: 30_000,
      }
    )
    await expect
      .poll(
        async () =>
          ((await (
            await page.request.get(
              `/api/environments/${env}/sandboxes/${id}/ports`
            )
          ).json()) ?? []) as { port: number }[],
        { timeout: 30_000 }
      )
      .not.toContainEqual(expect.objectContaining({ port: 5173 }))

    // Details lists the harnesses' versions and what mise has, which the guest agent asks
    // mise for as the agent user. Claude Code isn't in the image: it installs on the first
    // start of a Claude Code teammate's computer, and this one has no teammate.
    await page
      .getByRole("tablist", { name: `${name}'s screen` })
      .getByRole("tab", { name: "Details" })
      .click()
    const tools = screen.getByRole("region", { name: "Tools", exact: true })
    const harnesses = tools.getByRole("list", { name: "Harnesses" })
    await expect(harnesses).toContainText(/Codex\d+\.\d+\.\d+/, {
      timeout: 60_000,
    })
    await expect(harnesses).toContainText(/OpenCode\d+\.\d+\.\d+/)
    await expect(harnesses).not.toContainText("Claude Code")
    await expect(tools).not.toContainText("didn't")

    // The guest agent measures each disk, the root disk included.
    const disks = screen.getByRole("region", { name: "Disks" })
    for (const disk of ["Workspace", "Docker", "Root"]) {
      await expect(disks.getByRole("meter", { name: disk })).toHaveAttribute(
        "aria-valuetext",
        /used, .* free/,
        { timeout: 60_000 }
      )
    }
  } finally {
    // Back to the default level and the previews setting, and the VM gone.
    await level("guarded")
    await page.request.put("/api/system/previews", {
      data: { enabled: previews.enabled },
    })
    await page.request.delete(`/api/environments/${env}/sandboxes/${id}`)
    await page.request.delete(`/api/environments/${env}/mcp/${mcpId}`)
  }
})

// The reference MCP server once more, from its container image, named by digest (the index of
// both architectures). It covers what no fake does: the pull through the broker's gateway, the
// digest and Docker's ID of the image, and a call answered from a container that runs with no
// registry allowed (docs/mcp.md#container-images).
test("a local MCP server runs from its container image", async ({ page }) => {
  const envs = (await (await page.request.get("/api/environments")).json()) as {
    id: string
  }[]
  const mcp = `/api/environments/${envs[0].id}/mcp`
  const digest =
    "sha256:330885a0c4b2eed6f0cd3aae0f0b37152ccdf2852e2f6af6d616a5d5c1e9817d"
  const created = await page.request.post(mcp, {
    data: {
      json: JSON.stringify({
        mcpServers: {
          everything: {
            command: "docker",
            args: ["run", "-i", "--rm", `mcp/everything@${digest}`],
          },
        },
      }),
      slug: `live-${Math.random().toString(36).slice(2, 8)}`,
    },
  })
  expect(created.status(), await created.text()).toBe(201)
  const { id } = (await created.json()) as { id: string }
  try {
    await page.goto(`/e/${envs[0].id}/settings/mcp/${id}?tab=runtime`)
    const server = async () =>
      (await (await page.request.get(`${mcp}/${id}`)).json()) as {
        status: string
        statusNote?: string
        installing: boolean
      }
    await expect
      .poll(async () => (await server()).installing, { timeout: 10 * 60_000 })
      .toBe(false)
    const s = await server()
    const log = await (await page.request.get(`${mcp}/${id}/log`)).text()
    expect(s.status, `${s.statusNote}\n${log}`).toBe("ready")
    const tried = await page.request.post(`${mcp}/${id}/tools/echo/try`, {
      data: { arguments: { message: "from-image" } },
      timeout: 5 * 60_000,
    })
    expect(await tried.text()).toContain("Echo: from-image")
  } finally {
    await page.request.delete(`${mcp}/${id}`)
  }
})

// A template build from its spec to a computer that starts from it. The export of the builder's
// root layer reads what microsandbox gives its guests, which no fake does (docs/template-builds.md).
test("a template builds, and a computer made from it has what setup did", async ({
  page,
}) => {
  const envs = (await (await page.request.get("/api/environments")).json()) as {
    id: string
  }[]
  const env = `/api/environments/${envs[0].id}`
  const mark = Math.random().toString(36).slice(2, 8)
  const submitted = await page.request.post(`${env}/builds`, {
    data: {
      source: [
        "resources:",
        "  cpus: 2",
        "  memory: 2GiB",
        "setup: |",
        `  echo ${mark} > ~/from-setup`,
        `  echo ${mark} | sudo tee /opt/from-setup`,
        "",
      ].join("\n"),
    },
  })
  expect(submitted.status(), await submitted.text()).toBe(202)
  const { id: build } = (await submitted.json()) as { id: string }
  const job = async () =>
    (await (await page.request.get(`${env}/builds/${build}`)).json()) as {
      status: string
      templateId?: string
    }
  await expect
    .poll(async () => (await job()).status, {
      timeout: 10 * 60_000,
      intervals: [2_000],
    })
    .toMatch(/^(ready|failed|cancelled)$/)
  const { status, templateId } = await job()
  const log = await (
    await page.request.get(`${env}/builds/${build}/log`)
  ).text()
  expect(status, log).toBe("ready")

  const created = await page.request.post(
    `${env}/templates/${templateId}/sandboxes`,
    { data: { name: `template-${mark}` }, timeout: 5 * 60_000 }
  )
  expect(created.status(), await created.text()).toBe(201)
  const { id } = (await created.json()) as { id: string }
  try {
    await page.goto(`/e/${envs[0].id}/sandboxes/${id}`)
    const term = terminal(page)
    await expect(term.rows).toContainText("$", { timeout: 10 * 60_000 })
    await term.run("echo files=$(cat ~/from-setup)-$(cat /opt/from-setup)")
    expect(await term.result("files", 60_000)).toBe(`${mark}-${mark}`)
  } finally {
    await page.request.delete(`${env}/sandboxes/${id}`)
  }
})
