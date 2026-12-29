/**
 * The computer screen's state in the URL (docs/design/teammate-computer.md): which tab it shows,
 * which terminal session, which push review, the folder or file Files shows, and whether it is
 * folded or takes the page. The teammate's page and a plain sandbox's page read the same params.
 */
export const screenTabs = [
  "terminal",
  "browser",
  "screen",
  "preview",
  "files",
  "changes",
  "artifacts",
  "details",
] as const
export type ScreenTab = (typeof screenTabs)[number]

export type ScreenSearch = {
  tab?: ScreenTab
  term?: string
  /** The port the Preview tab shows. */
  port?: number
  review?: string
  /** What the Changes tab shows beside its rail: a change by its key, or "thread". */
  change?: string
  fold?: boolean
  /** The screen takes the page, and the conversation is a strip beside it. */
  full?: boolean
  /** The folder Files shows, relative to /workspace. */
  files?: string
  /** The file Files shows; its folder is the one Files goes back to. */
  file?: string
  /** The artifact the Artifacts tab shows, by its path in the Studio repository. */
  artifact?: string
  /** The version of it shown, a commit; the newest when none. */
  version?: string
  /** The older version it is compared with, a commit. */
  compare?: string
  /** The Artifacts tab lists all the teammate's, not only the open chat's. */
  artifacts?: "all"
}

const text = (value: unknown) =>
  typeof value === "string" && value !== "" ? value : undefined

/**
 * The screen's params from a URL. ?terminal= and ?session= are a terminal's names in older links,
 * ?chat= opened a chat tab and ?panel= a side panel; they land on the matching tab.
 */
export function screenSearch(s: Record<string, unknown>): ScreenSearch {
  const term = text(s.term) ?? text(s.terminal) ?? text(s.session)
  const review = text(s.review)
  const change = review ? undefined : text(s.change)
  const port = Number(s.port)
  const panel = text(s.panel)
  const file = text(s.file)
  const files = file ? undefined : text(s.files)
  const artifact = text(s.artifact)
  const version = artifact ? text(s.version) : undefined
  const compare = artifact ? text(s.compare) : undefined
  // The place in Files stays in the URL while another tab shows, so a tab named wins over it.
  const named = screenTabs.find((t) => t === s.tab)
  const tab =
    named ??
    (artifact
      ? "artifacts"
      : review || change
        ? "changes"
        : panel === "files" || file || files
          ? "files"
          : panel === "browser"
            ? "browser"
            : term
              ? "terminal"
              : undefined)
  return {
    ...(tab ? { tab } : {}),
    ...(term ? { term } : {}),
    ...(Number.isInteger(port) && port > 0 && port < 65536 ? { port } : {}),
    ...(review ? { review } : {}),
    ...(change ? { change } : {}),
    ...(files ? { files } : {}),
    ...(file ? { file } : {}),
    ...(artifact ? { artifact } : {}),
    ...(version ? { version } : {}),
    ...(compare ? { compare } : {}),
    ...(s.artifacts === "all" ? { artifacts: "all" as const } : {}),
    ...(s.fold === true || s.fold === "1" || s.fold === 1
      ? { fold: true }
      : {}),
    ...(s.full === true || s.full === "1" || s.full === 1
      ? { full: true }
      : {}),
  }
}

/** The teammate's settings page, or one of the sheets over it. */
export const profileViews = [
  "tasks",
  "memory",
  "repository",
  "settings",
] as const
export type ProfileView = (typeof profileViews)[number]

/**
 * The teammate page's state: the thread open in the conversation, the computer on the screen
 * when it is not the thread's, the profile, the open settings card, and the screen's own.
 */
export type TeammateSearch = ScreenSearch & {
  thread?: string
  computer?: string
  profile?: ProfileView
  open?: string
  from?: "setup"
}

export function teammateSearch(s: Record<string, unknown>): TeammateSearch {
  const thread = text(s.thread) ?? text(s.chat)
  const computer = text(s.computer)
  // The profile card is gone: its old address opens the settings, which took what it had.
  const profile =
    s.profile === "card"
      ? "settings"
      : profileViews.find((v) => v === s.profile)
  const open = text(s.open)
  return {
    ...screenSearch(s),
    ...(thread ? { thread } : {}),
    ...(computer ? { computer } : {}),
    ...(profile ? { profile } : {}),
    ...(open ? { open } : {}),
    ...(s.from === "setup" ? { from: "setup" as const } : {}),
  }
}

/**
 * The computer a teammate's screen shows: the one asked for, else the open thread's, else the one
 * last picked here, else where the work happens.
 */
export function screenComputer<TSandbox extends { id: string }>(
  owned: TSandbox[],
  chats: { sandboxId?: string | null; state: string; updatedAt: string }[],
  asked?: string,
  threadComputer?: string | null,
  remembered?: string | null
): TSandbox | undefined {
  const latest = [...chats].sort((a, b) =>
    b.updatedAt.localeCompare(a.updatedAt)
  )
  const find = (id?: string | null) =>
    id ? owned.find((s) => s.id === id) : undefined
  return (
    find(asked) ??
    find(threadComputer) ??
    find(remembered) ??
    find(latest.find((c) => c.state === "running")?.sandboxId) ??
    find(latest.at(0)?.sandboxId) ??
    owned.at(0)
  )
}

const lastComputerKey = (env: string, teammate: string) =>
  `studio.computer.${env}.${teammate}`

/**
 * The computer last picked on a teammate's page in this browser, which the page opens again
 * when the link names none; a per-viewer convenience only.
 */
export function lastComputer(env: string, teammate: string): string | null {
  try {
    return localStorage.getItem(lastComputerKey(env, teammate))
  } catch {
    return null
  }
}

export function rememberComputer(env: string, teammate: string, id: string) {
  try {
    localStorage.setItem(lastComputerKey(env, teammate), id)
  } catch {
    // Storage can be unavailable (private windows); the page then picks by the chats.
  }
}

/** The computers in order, each fork after its base and one step further in. */
export function forkTree<
  TSandbox extends { id: string; name: string; forkOf?: string },
>(all: TSandbox[]): { sandbox: TSandbox; depth: number }[] {
  const ids = new Set(all.map((sb) => sb.id))
  const byName = (a: TSandbox, b: TSandbox) => a.name.localeCompare(b.name)
  const children = new Map<string, TSandbox[]>()
  for (const sb of all)
    if (sb.forkOf && ids.has(sb.forkOf))
      children.set(sb.forkOf, [...(children.get(sb.forkOf) ?? []), sb])
  const out: { sandbox: TSandbox; depth: number }[] = []
  const walk = (sb: TSandbox, depth: number) => {
    out.push({ sandbox: sb, depth })
    for (const c of (children.get(sb.id) ?? []).sort(byName)) walk(c, depth + 1)
  }
  for (const sb of all
    .filter((s) => !s.forkOf || !ids.has(s.forkOf))
    .sort(byName))
    walk(sb, 0)
  return out
}
