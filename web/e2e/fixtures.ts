import {
  test as base,
  expect,
  request,
  type APIRequestContext,
  type Locator,
  type Page,
} from "@playwright/test"
import { logInTo, startStudio, studioPort, type Studio } from "./studio"

/** What the fake guest of a sandbox recorded (internal/e2e, GET /api/e2e/sandboxes/{id}). */
export type GuestState = {
  connected: boolean
  configs: number
  env: Record<string, string>
  ca: boolean
  /** The home files Studio wrote, by path. */
  homeFiles: string[]
  /** What Studio last wrote of each file under ~/studio/live/, by path. */
  live: Record<string, string> | null
  /** Its terminal sessions, as tmux would list them. */
  sessions: { name: string; title?: string }[]
  ports: number[]
  connections: {
    host: string
    port: number
    done: boolean
    status?: number
    body?: string
    error?: string
  }[]
  /** The scripted ACP agents the guest served, one per chat agent started. */
  acp: {
    chat: string
    harness: string
    prompts: unknown[]
    outcomes: { outcome: { outcome: string; optionId?: string } }[]
    /** The answers to its questions, in order. */
    answers: { action: string; content?: unknown }[]
    steers: unknown[]
    /** The models the chat's agent was switched to, in order. */
    models: string[]
    /** The thinking levels the chat's agent was set to, in order. */
    efforts: string[]
  }[]
  /** The folders repositories were cloned to (POST …/sandboxes/{id}/clone). */
  clones: string[]
  /** The paths of the system files its last config carried, such as the harnesses' MCP locks. */
  systemFiles: string[]
}

/** A branch of a fake upstream repository (internal/e2e, /api/e2e/upstream). */
export type UpstreamBranch = { name: string; sha: string; subject: string }

/** What the fake guest's push did (POST /api/e2e/sandboxes/{id}/push). */
export type Pushed = { commit?: string; output: string; error?: string }

/** One of the agent's calls from the fake guest (POST /api/e2e/sandboxes/{id}/calls). */
export type GuestCall = {
  id: number
  done: boolean
  result?: unknown
  error?: string
}

/** Studio's API and the fake runtime's control API, logged in. */
export class Api {
  constructor(
    readonly request: APIRequestContext,
    readonly env: string
  ) {}

  async json<T>(
    method: string,
    path: string,
    data?: unknown
  ): Promise<T | undefined> {
    const res = await this.request.fetch(path, { method, data })
    expect(res.ok(), `${method} ${path}: ${await res.text()}`).toBe(true)
    const text = await res.text()
    return text ? (JSON.parse(text) as T) : undefined
  }

  async createSandbox(name: string, teammateId?: string) {
    const sb = await this.json<{ id: string }>(
      "POST",
      `/api/environments/${this.env}/sandboxes`,
      teammateId ? { name, teammateId } : { name }
    )
    return sb!.id
  }

  guest(id: string) {
    return this.json<GuestState>("GET", `/api/e2e/sandboxes/${id}`).then(
      (s) => s!
    )
  }

  /**
   * Sets what runs in a terminal session of the fake guest, which it creates if needed:
   * tmux's name of the program, its command line, and how many seconds ago it printed.
   */
  async setTerminal(
    id: string,
    name: string,
    work: {
      command: string
      foreground?: string[]
      path?: string
      harness?: string
      /** The title the program set for its terminal. */
      paneTitle?: string
      idle?: number
    }
  ) {
    await this.guestReady(id)
    return this.json("PUT", `/api/e2e/sandboxes/${id}/terminals/${name}`, {
      idle: 0,
      ...work,
    })
  }

  /**
   * Makes the fake guest request http://host:port/ through the gateway. A create answers before
   * the VM boots, and a guest learns its gateway at boot, so this waits for the guest first.
   */
  async connect(id: string, host: string, port = 80) {
    await this.guestReady(id)
    return this.json("POST", `/api/e2e/sandboxes/${id}/connect`, { host, port })
  }

  /** Waits until the fake guest of a sandbox is connected and has its config. */
  async guestReady(id: string) {
    await expect
      .poll(async () => {
        // A sandbox just created may not have its fake guest yet: 404 until it does.
        const res = await this.request.get(`/api/e2e/sandboxes/${id}`)
        if (res.status() === 404) return false
        expect(res.ok(), await res.text()).toBe(true)
        const s = (await res.json()) as GuestState
        return s.connected && s.ca
      })
      .toBe(true)
  }

  /**
   * (Re)creates the fake forge's bare repository <host>/<path> with one commit on main.
   * Every forge URL of the e2e build reaches it.
   */
  async createUpstream(repo: string) {
    const res = await this.json<{ branches: UpstreamBranch[] }>(
      "PUT",
      `/api/e2e/upstream/${repo}`
    )
    return res!.branches
  }

  async upstream(repo: string) {
    const res = await this.json<{ branches: UpstreamBranch[] }>(
      "GET",
      `/api/e2e/upstream/${repo}`
    )
    return res!.branches
  }

  /**
   * Makes the fake guest clone url through the gateway, commit file and push the branch, as
   * git in the sandbox would.
   */
  async push(
    id: string,
    push: {
      url: string
      branch?: string
      /** Starts branch from this one. */
      from?: string
      /** Replaces the branch's last commit, which makes the push a forced one. */
      amend?: boolean
      file?: string
      content?: string
      message?: string
      /** Pushes a new tag at the branch's tip instead, with message as its message. */
      tag?: string
      /** Commits made before that one, in order, for a push of several. */
      earlier?: { file: string; content: string; message: string }[]
      /** The chat whose agent pushes, as its git tells Studio. */
      chat?: string
    }
  ) {
    return (await this.json<Pushed>(
      "POST",
      `/api/e2e/sandboxes/${id}/push`,
      push
    ))!
  }

  /**
   * Makes one of the agent's calls (studio-agent's MCP tools and the studio command) from the fake
   * guest of sandbox sb, in chat if one is given, and returns its result; an error fails the test.
   */
  async agentCall<T>(
    sb: string,
    method: string,
    params: Record<string, unknown>,
    chat = ""
  ) {
    const res = (await this.json<{ result?: T; error?: string }>(
      "POST",
      `/api/e2e/sandboxes/${sb}/calls`,
      { method, params, wait: true, chat }
    ))!
    expect(res.error, method).toBeUndefined()
    return res.result!
  }

  /**
   * The agent's calls from the fake guest of sandbox sb, one at a time: start makes one and
   * returns its number without waiting, outcome waits for it to end and returns its result (an
   * error fails the test), and call does both.
   */
  caller(sb: string) {
    const start = async (method: string, params: object) =>
      (await this.json<GuestCall>("POST", `/api/e2e/sandboxes/${sb}/calls`, {
        method,
        params,
      }))!.id
    const outcome = async <T>(n: number) => {
      let c: GuestCall | undefined
      await expect
        .poll(
          async () => {
            c = await this.json<GuestCall>(
              "GET",
              `/api/e2e/sandboxes/${sb}/calls/${n}`
            )
            return c!.done
          },
          { timeout: 40_000 }
        )
        .toBe(true)
      expect(c!.error).toBeUndefined()
      return c!.result as T
    }
    const call = async <T>(method: string, params: object) =>
      outcome<T>(await start(method, params))
    return { start, outcome, call }
  }

  /** The environment's pending approvals. */
  async pending<T extends { kind: string }>() {
    return (
      (await this.json<T[]>(
        "GET",
        `/api/environments/${this.env}/approvals?status=pending`
      )) ?? []
    )
  }

  /** Waits for the pending card of an agent's call of an MCP tool, and returns it. */
  async pendingMCPCall<
    T extends { id: string; kind: string; mcpCall?: { tool: string } },
  >(tool: string) {
    let card: T | undefined
    await expect
      .poll(async () => {
        card = (await this.pending<T>()).find(
          (a) => a.kind === "mcp.call" && a.mcpCall?.tool === tool
        )
        return card !== undefined
      })
      .toBe(true)
    return card!
  }

  /** Waits until an MCP server's package is no longer installing, and returns the server. */
  async mcpInstalled<T extends { installing: boolean; status: string }>(
    id: string
  ) {
    let server: T | undefined
    await expect
      .poll(
        async () => {
          server = await this.json<T>(
            "GET",
            `/api/environments/${this.env}/mcp/${id}`
          )
          return server!.installing ? "installing" : server!.status
        },
        { timeout: 30_000 }
      )
      .not.toBe("installing")
    return server!
  }

  /** Starts a teammate's browser (base is its …/teammates/{id}/browser) and waits for its VM. */
  async startBrowser(base: string) {
    await this.json("POST", `${base}/start`)
    await expect
      .poll(async () => (await this.json<{ vm: string }>("GET", base))!.vm)
      .toBe("running")
  }

  /** Dismisses every pending approval, so tests don't see each other's. */
  async dismissApprovals() {
    const pending =
      (await this.json<{ id: string; environmentId: string }[]>(
        "GET",
        "/api/approvals?status=pending"
      )) ?? []
    for (const a of pending)
      await this.request.post(
        `/api/environments/${a.environmentId}/approvals/${a.id}/decide`,
        { data: { action: "dismiss", scope: "environment" } }
      )
  }
}

type StorageState = Awaited<ReturnType<APIRequestContext["storageState"]>>

/**
 * A worker's logged-in session. The onboarding's card, tips and notes are put away;
 * onboarding.spec.ts and browser-passwords.spec.ts bring them back.
 */
async function logIn(studio: Studio): Promise<StorageState> {
  const ctx = await request.newContext({ baseURL: studio.url })
  await logInTo(studio, ctx, ["browser-password", "studio-repository"])
  const state = await ctx.storageState()
  await ctx.dispose()
  return state
}

export const test = base.extend<
  { api: Api; env: string; pollScale: number },
  { studio: Studio; session: StorageState }
>({
  // One Studio per worker, on its own port and data directory.
  studio: [
    // Playwright wants an object pattern for fixtures; this one takes none.
    // eslint-disable-next-line no-empty-pattern
    async ({}, use, workerInfo) => {
      const studio = await startStudio(studioPort(workerInfo.parallelIndex * 2))
      await use(studio)
      await studio.stop()
    },
    { scope: "worker" },
  ],
  session: [
    async ({ studio }, use) => use(await logIn(studio)),
    { scope: "worker" },
  ],
  baseURL: async ({ studio }, use) => use(studio.url),
  // The app polls a tenth as long (src/lib/query-client.ts), so tests don't sit out its
  // refreshes. A spec that waits for the network to go quiet takes the real pace with
  // test.use({ pollScale: 1 }), as does every test with STUDIO_E2E_POLL_SCALE=1.
  pollScale: [
    Number(process.env.STUDIO_E2E_POLL_SCALE) || 0.1,
    { option: true },
  ],
  context: async ({ context, pollScale }, use) => {
    await context.addInitScript((s) => {
      window.__studioPollScale = s
    }, pollScale)
    await use(context)
  },
  storageState: async ({ session }, use) => use(session),
  api: async ({ studio, session }, use) => {
    const ctx = await request.newContext({
      baseURL: studio.url,
      storageState: session,
    })
    const envs = await (await ctx.get("/api/environments")).json()
    await use(new Api(ctx, envs[0].id))
    await ctx.dispose()
  },
  env: async ({ api }, use) => use(api.env),
})

export { expect }

/** A teammate on a fake Anthropic key, added through the API if the environment has none yet. */
export async function addTeammate(
  api: Api,
  env: string,
  name: string,
  more: Record<string, unknown> = {}
) {
  const providers = await api.json<
    { id: string; kind: string; harnesses: string[] | null }[]
  >("GET", `/api/environments/${env}/providers`)
  const provider =
    // Not another spec's terminal-only one: Studio can't start chats for its teammates.
    providers?.find((p) => p.kind !== "claude_terminal") ??
    (await api.json<{ id: string; harnesses: string[] | null }>(
      "POST",
      `/api/environments/${env}/providers`,
      { name: "Anthropic", kind: "anthropic_api", apiKey: "sk-ant-e2e-fake" }
    ))!
  const teammate = await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/teammates`,
    {
      name,
      harness: provider.harnesses?.at(0) ?? "claude",
      providerId: provider.id,
      model: "claude-sonnet-5-5",
      ...more,
    }
  )
  return teammate!.id
}

/**
 * Adds the fake upstream (internal/e2e/mcp.go) as an MCP server for every computer, and returns
 * its ID: the tracker at /mcp, or the chat server at /chat.
 */
export async function addTracker(
  api: Api,
  env: string,
  slug: string,
  title: string,
  path: "mcp" | "chat" = "mcp"
) {
  const server = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/mcp`,
    {
      json: JSON.stringify({
        mcpServers: {
          tracker: {
            type: "http",
            url: `https://mcp.example.test/${path}`,
            headers: { "X-Api-Key": "${TRACKER_KEY}" },
          },
        },
      }),
      slug,
      title,
      values: { TRACKER_KEY: "e2e-mcp-key" },
    }
  ))!
  return server.id
}

/**
 * A teammate with a computer whose fake guest is up and answers in a line (quiet), and a chat
 * on it with one turn done, open in the page.
 */
export async function teammateWithChat(
  page: Page,
  api: Api,
  env: string,
  name = `Atlas ${sandboxName("")}`
) {
  const teammate = await addTeammate(api, env, name)
  const computer = sandboxName("web")
  const sb = await api.createSandbox(computer, teammate)
  await api.guestReady(sb)
  await api.json("PUT", `/api/e2e/sandboxes/${sb}/quiet`, { on: true })
  const chat = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/sandboxes/${sb}/chats`
  ))!
  await page.goto(`/e/${env}/chats/${chat.id}`)
  const main = page.getByRole("main")
  await main
    .getByRole("textbox", { name: "Message" })
    .fill("Why is the build slow?")
  await main.getByRole("button", { name: "Send" }).click()
  await expect(main).toContainText("Nothing new since the last run.")
  return { name, teammate, sb, computer, chat: chat.id, main }
}

/** A teammate's menu in the crumb row, which switches teammate and opens its threads and settings. */
export async function teammateMenu(page: Page, name: string, item: string) {
  await page
    .getByRole("navigation", { name: "Where you are" })
    .getByRole("button", { name: `Switch teammate: ${name}` })
    .click()
  // On a phone the header's title opens a sheet with the same options.
  await page
    .getByRole("menuitem", { name: item, exact: true })
    .or(
      page.getByRole("dialog").getByRole("button", { name: item, exact: true })
    )
    .click()
}

/** Opens a computer's page and returns its screen, once its tabs show: creation runs in the background. */
export async function computerScreen(
  page: Page,
  env: string,
  id: string,
  name: string
) {
  await page.goto(`/e/${env}/sandboxes/${id}`)
  const screen = page.getByRole("region", { name: `${name}'s screen` })
  await expect(
    screen.getByRole("tablist", { name: `${name}'s screen` })
  ).toBeVisible()
  return screen
}

/**
 * A teammate with a computer whose fake guest is up, and a running browser, on its Browser
 * tab, in env, which may be another than the api's. add adds the teammate; by default it runs
 * on the environment's first provider. call
 * makes one of the agent's calls from the computer, and waits for its end unless wait is false.
 */
export async function browsing(
  page: Page,
  api: Api,
  env: string,
  {
    name = `Ada ${Math.random().toString(36).slice(2, 8)}`,
    add = (teammate: string) => addTeammate(api, env, teammate),
  }: { name?: string; add?: (name: string) => Promise<string> } = {}
) {
  const tm = await add(name)
  const computer = sandboxName("web")
  const sb = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/sandboxes`,
    { name: computer, teammateId: tm }
  ))!.id
  await api.guestReady(sb)
  const base = `/api/environments/${env}/teammates/${tm}/browser`
  await api.startBrowser(base)
  const call = (method: string, params: object, wait = true) =>
    api.json<GuestCall>("POST", `/api/e2e/sandboxes/${sb}/calls`, {
      method,
      params,
      wait,
    })
  await page.goto(`/e/${env}/teammates/${tm}?tab=browser`)
  return { name, tm, sb, computer, base, call }
}

/**
 * Drives the browser (base is its …/teammates/{id}/browser) to a page of the fake one, its
 * sign-in page by default, and waits until the navigation answered and the new page's frame
 * shows: until then the live view takes no input, and a click on it is dropped.
 */
export async function signInPage(
  page: Page,
  api: Api,
  base: string,
  url = "https://example.com/login"
) {
  const address = page.getByLabel("Browser address")
  await address.fill(url)
  await address.press("Enter")
  await expect(page.getByTitle(/^You're driving/)).toBeVisible()
  await expect
    .poll(async () => (await api.json<{ url?: string }>("GET", base))!.url)
    .toBe(url)
  await expect(page.getByRole("button", { name: "Reload" })).toBeEnabled()
  await page.waitForTimeout(300) // the frame of the new page
}

/**
 * Clicks the live view at (x, y), in the fake page's 640x400 CSS pixels. Through the canvas's
 * frame, which also takes a right-click (and covers the canvas while a note holds the view), so
 * a card floating over the spot, such as another test's approval in the stack, waits and names
 * itself instead of taking the click.
 */
export async function clickPage(
  page: Page,
  x: number,
  y: number,
  button: "left" | "right" = "left"
) {
  const canvas = page.getByLabel("Live view of the browser")
  const frame = canvas.locator("xpath=..")
  const box = (await canvas.boundingBox())!
  const around = (await frame.boundingBox())!
  await frame.click({
    button,
    position: {
      x: box.x - around.x + (x / 640) * box.width,
      y: box.y - around.y + (y / 400) * box.height,
    },
  })
}

/** A unique sandbox name for a test. */
export function sandboxName(prefix: string) {
  return `${prefix}-${Math.random().toString(36).slice(2, 8)}`
}

/** A host no rule covers yet, unique to this run, so tests don't see each other's rules. */
export function freshHost(label: string) {
  return `${label}-${Math.random().toString(36).slice(2, 8)}.example.org`
}

/**
 * The approvals: Home's section of them, or on other pages the top bar's list, which
 * openApprovals opens.
 */
export function approvals(page: Page) {
  return page.getByRole("region", { name: "Approvals" })
}

/** A layout of the teammate page's switch in the top bar: "Chat only", "Both", "Computer only". */
export function layoutButton(page: Page, name: string) {
  return page
    .getByRole("navigation", { name: "Where you are" })
    .getByRole("group", { name: "Layout" })
    .getByRole("button", { name, exact: true })
}

/** The top bar's count of approvals, which opens their list. */
export function approvalsButton(page: Page) {
  return page
    .getByRole("navigation", { name: "Where you are" })
    .getByRole("button", { name: /needs? you/ })
}

/**
 * Opens a Needs you row in place, unless it is open, for the choices its folded row doesn't
 * have (components/needs-you.tsx), and returns it.
 */
export async function openRow(row: Locator) {
  const opener = row.locator("[data-slot=approval-open]")
  await expect(opener).toBeVisible()
  if ((await opener.getAttribute("aria-expanded")) !== "true")
    await opener.click()
  await expect(opener).toHaveAttribute("aria-expanded", "true")
  return row
}

/** Opens the top bar's list of approvals, unless it is open, and returns it. */
export async function openApprovals(page: Page) {
  const button = approvalsButton(page)
  await expect(button).toBeVisible()
  if ((await button.getAttribute("aria-expanded")) !== "true")
    await button.click()
  return approvals(page)
}

/**
 * Sends the Enter that ends an input method's composition to a field, as Safari sends it:
 * isComposing false, keyCode 229. Resolves whether the field let it be, as it should, rather
 * than take it for a send.
 */
export function composingEnter(field: Locator) {
  return field.evaluate((el) =>
    el.dispatchEvent(
      new KeyboardEvent("keydown", {
        key: "Enter",
        code: "Enter",
        keyCode: 229,
        bubbles: true,
        cancelable: true,
      })
    )
  )
}

/**
 * The visible terminal. The test browser has WebGL off, so xterm.js renders rows as DOM
 * text; its own class names are the only handle on them.
 */
export function terminal(page: Page) {
  // Clicks go to the xterm root: the screen above the rows takes the pointer events.
  const root = page.locator(".xterm").filter({ visible: true })
  const rows = root.locator(".xterm-rows")
  return {
    rows,
    /** Waits for the fake shell's prompt, then types a command. */
    async run(command: string) {
      await expect(rows).toContainText("$")
      await root.click()
      await page.keyboard.type(command)
      await page.keyboard.press("Enter")
    },
    /** A row that holds exactly text, such as a command's output. */
    line(text: string) {
      const escaped = text.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")
      return rows
        .locator("> div")
        .filter({ hasText: new RegExp(`^\\s*${escaped}\\s*$`) })
    },
  }
}

/**
 * Screenshots of what at() brings into view, at 1280 and 390 wide, light and dark, into
 * STUDIO_E2E_SHOTS when it is set, or into dir, such as the test's own folder, whose pictures CI
 * keeps: name-<width>-<scheme>.png.
 */
export async function shoot(
  page: Page,
  name: string,
  at: () => Promise<void>,
  dir?: string
) {
  const shots = process.env.STUDIO_E2E_SHOTS ?? dir
  if (!shots) return
  for (const scheme of ["light", "dark"] as const)
    for (const width of [1280, 390]) {
      await page.emulateMedia({ colorScheme: scheme })
      await page.setViewportSize({ width, height: 900 })
      await at()
      await page.screenshot({
        path: `${shots}/${name}-${width}-${scheme}.png`,
        animations: "disabled",
      })
    }
  await page.emulateMedia({ colorScheme: "light" })
  await page.setViewportSize({ width: 1280, height: 800 })
}
