import { useParams } from "@tanstack/react-router"
import { $api } from "@/lib/api/client"

/**
 * A tool call of an agent's that calls an MCP server, as its chat shows it. The harnesses name
 * them each their own way (docs/mcp.md#in-a-chat):
 *
 * - Claude Code: `mcp__<server>__<tool>`, kind other; Studio's own server through the
 *   session's plugin is `mcp__plugin_studio_studio__<tool>`. The input is the arguments.
 * - Codex: `Tool: <server>/<tool>`; the input is `{server, tool, arguments}`.
 * - OpenCode: `<server>_<tool>`, kind other, the input the arguments. Only a server the
 *   environment has, or Studio's own, is taken for one: the name alone is a plain tool's too.
 * - `studio mcp <server> <tool> --flags` and `studio mcp watch …`, run as commands: kind
 *   execute, the command in the input's `command`, or in the title.
 */
export type McpCallView = {
  /** The server as the agent names it: a server's slug, or studio for Studio's own. */
  server: string
  tool: string
  /** The arguments: what the call sends, or what the command's flags say. */
  args: unknown
  /** A `studio mcp watch`: Studio calls the tool every so often for the agent. */
  watch?: boolean
  /** The command, when the call ran as one. */
  command?: string
}

/** What the harnesses call Studio's own MCP server (internal/harness/hooks.go). */
const studioServer = "studio"

type ToolLike = { title?: string; kind?: string; input?: unknown }

/** The MCP call a tool call makes, or undefined for any other tool. slugs: the environment's servers. */
export function mcpCall(
  tool: ToolLike,
  slugs: readonly string[]
): McpCallView | undefined {
  const title = tool.title ?? ""
  const input = tool.input
  const claude = /^mcp__(.+?)__(.+)$/.exec(title)
  if (claude) {
    const server = claude[1].replace(/^plugin_studio_/, "")
    return { server, tool: claude[2], args: input }
  }
  const codex = /^Tool: ([^/\s]+)\/(\S+)$/.exec(title)
  if (codex) {
    const sent = record(input)
    return {
      server: codex[1],
      tool: codex[2],
      args: sent && "arguments" in sent ? sent.arguments : input,
    }
  }
  const command = commandOf(tool)
  if (command !== undefined) return studioMcp(command)
  if (tool.kind === "execute") return undefined
  // Longest first, so a slug isn't taken for the start of a longer one.
  const servers = [...slugs, studioServer].sort((a, b) => b.length - a.length)
  for (const slug of servers) {
    const prefix = slug.replace(/[^a-zA-Z0-9_-]/g, "_") + "_"
    if (title.startsWith(prefix) && title.length > prefix.length)
      return { server: slug, tool: title.slice(prefix.length), args: input }
  }
  return undefined
}

/** Whether a tool call may be an MCP call, so its card looks up the servers' titles. */
export function mayBeMcpCall(tool: ToolLike) {
  if (!tool.title && tool.input === undefined) return false
  return (
    tool.kind === "other" ||
    !tool.kind ||
    /^(mcp__|Tool: )/.test(tool.title ?? "") ||
    commandOf(tool) !== undefined
  )
}

function record(v: unknown): Record<string, unknown> | undefined {
  return v && typeof v === "object" && !Array.isArray(v)
    ? (v as Record<string, unknown>)
    : undefined
}

/**
 * The command a call runs when it is `studio mcp`: the input's command, as a string or as
 * Codex's words (`bash -lc <script>`), or else the title, which Claude Code starts with Run.
 */
function commandOf(tool: ToolLike): string | undefined {
  const c = record(tool.input)?.command
  const words = Array.isArray(c)
    ? c.filter((w): w is string => typeof w === "string")
    : undefined
  const text =
    typeof c === "string"
      ? c
      : words
        ? words.length === 3 && /^-l?c$/.test(words[1])
          ? words[2]
          : words.join(" ")
        : (tool.title ?? "").replace(/^Run /, "")
  return /(^|[\s/;&|])studio mcp\s/.test(text) ? text : undefined
}

/** The flags `studio mcp` takes for itself before the server, with a value. */
const ownValueFlags = new Set(["args", "server"])
/** A watch's own flags with a value, before the server (docs/agent-cli.md#watches). */
const watchValueFlags = new Set(["every", "for", "select", "until", "note"])
/** The words that are `studio mcp`'s own subcommands, not servers. */
const ownWords = new Set(["watches", "request", "help"])

/** Parses a `studio mcp` call or watch out of a command line; undefined for anything else. */
export function studioMcp(command: string): McpCallView | undefined {
  const words = shellSegments(command).find(
    (w) => /(^|\/)studio$/.test(w[0] ?? "") && w[1] === "mcp"
  )
  if (!words) return undefined
  let i = 2
  let server: string | undefined
  let argsJSON: string | undefined
  let watch = false
  const flag = (word: string) => {
    const eq = word.indexOf("=")
    return eq < 0
      ? { name: word.slice(2), inline: undefined }
      : { name: word.slice(2, eq), inline: word.slice(eq + 1) }
  }
  for (; i < words.length; i++) {
    const word = words[i]
    if (word === "watch" && !watch) {
      watch = true
      continue
    }
    if (word === "-h") return undefined
    if (!word.startsWith("--")) break
    const { name, inline } = flag(word)
    if (name === "help") return undefined
    if (!ownValueFlags.has(name) && !(watch && watchValueFlags.has(name)))
      continue
    const value = inline ?? words[++i]
    if (name === "server") server = value
    if (name === "args") argsJSON = value
  }
  if (server === undefined) {
    server = words[i++]
    if (!server || ownWords.has(server) || (watch && server === "stop"))
      return undefined
  }
  const tool = words[i++]
  if (!tool || tool.startsWith("-")) return undefined
  const flags: Record<string, unknown> = {}
  for (; i < words.length; i++) {
    const word = words[i]
    if (!word.startsWith("--")) continue
    const { name, inline } = flag(word)
    if (name === "help") return undefined
    const next = i + 1 < words.length ? words[i + 1] : undefined
    const value =
      inline ?? (next !== undefined && !next.startsWith("--") ? next : true)
    if (inline === undefined && value !== true) i++
    if (name === "args" && typeof value === "string") argsJSON = value
    else flags[name.replaceAll("-", "_")] = value
  }
  let given: Record<string, unknown> = {}
  try {
    given =
      argsJSON && argsJSON !== "-" ? (record(JSON.parse(argsJSON)) ?? {}) : {}
  } catch {
    // Arguments a shell builds as it runs show as their flags alone.
  }
  return {
    server,
    tool,
    args: { ...given, ...flags },
    watch: watch || undefined,
    command,
  }
}

/**
 * A command line's simple commands as their words, as a POSIX shell splits and unquotes them;
 * a new one starts at each |, ;, &, newline or redirection. Words a shell would expand stay as
 * written.
 */
export function shellSegments(line: string): string[][] {
  const segments: string[][] = [[]]
  let word: string | undefined
  const end = () => {
    if (word !== undefined) segments[segments.length - 1].push(word)
    word = undefined
  }
  for (let i = 0; i < line.length; i++) {
    const c = line[i]
    if (c === "'") {
      const close = line.indexOf("'", i + 1)
      const stop = close < 0 ? line.length : close
      word = (word ?? "") + line.slice(i + 1, stop)
      i = stop
    } else if (c === '"') {
      word ??= ""
      for (i++; i < line.length && line[i] !== '"'; i++) {
        if (line[i] === "\\" && '"\\$`'.includes(line[i + 1] ?? "")) i++
        word += line[i] ?? ""
      }
    } else if (c === "\\") {
      if (line[i + 1] === "\n") i++
      else word = (word ?? "") + (line[++i] ?? "")
    } else if (/\s/.test(c) && c !== "\n") {
      end()
    } else if ("|;&<>\n".includes(c)) {
      end()
      if (segments[segments.length - 1].length > 0) segments.push([])
    } else {
      word = (word ?? "") + c
    }
  }
  end()
  // A command's own environment, as FOO=1 studio mcp …, comes before its name.
  return segments.map((s) => {
    const at = s.findIndex((w) => !/^[A-Za-z_][A-Za-z0-9_]*=/.test(w))
    return at < 0 ? [] : s.slice(at)
  })
}

/**
 * The MCP call a chat's tool call makes, with its server's title: the environment's server of
 * that slug, Studio for Studio's own, or else its name as the agent wrote it.
 */
export function useMcpCall(tool: ToolLike) {
  const { env } = useParams({ strict: false })
  const may = mayBeMcpCall(tool)
  const servers = $api.useQuery(
    "get",
    "/api/environments/{env}/mcp",
    { params: { path: { env: env ?? "" } } },
    { enabled: !!env && may, staleTime: 60_000 }
  )
  if (!may) return undefined
  const list = servers.data ?? []
  const call = mcpCall(
    tool,
    list.map((s) => s.slug)
  )
  if (!call) return undefined
  const title =
    list.find((s) => s.slug === call.server)?.title ||
    (call.server === studioServer ? "Studio" : call.server)
  const label = [call.watch && "Watch", title, call.tool]
    .filter(Boolean)
    .join(" · ")
  return { ...call, title, label }
}

/**
 * What an edited call's answer says first: Studio's line for a call the user changed on its
 * card before it ran (internal/mcp/edit.go editText), or `studio mcp`'s on stderr.
 */
const editedLine =
  /(?:the user edited this call before it ran|the user edited the call in Studio before it ran) \(approval ([0-9a-z]+)\)/

/** The approval of a call the user edited before it ran, from the texts of its answer. */
export function editedCallApproval(texts: readonly (string | undefined)[]) {
  for (const t of texts) {
    const m = t ? editedLine.exec(t) : null
    if (m) return m[1]
  }
  return undefined
}
