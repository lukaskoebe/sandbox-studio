import type { Approval } from "@/lib/api/client"
import type { components } from "@/lib/api/schema.gen"
import { diffSequences } from "@/lib/myers"

/** An MCP server Studio owns, and what its pages show of it (docs/mcp.md). */
export type McpServer = components["schemas"]["MCPServerView"]
export type McpTool = components["schemas"]["MCPTool"]
export type McpPolicy = McpTool["policy"]
export type McpCall = components["schemas"]["MCPCall"]
export type McpField = components["schemas"]["SetupField"]
export type McpParsed = components["schemas"]["MCPParsed"]
/** A package of a server, which Studio installs and runs in a VM of its own. */
export type McpPackage = components["schemas"]["MCPPackage"]
/** A container image a server runs, as its registry describes it. */
export type McpImage = components["schemas"]["MCPImageInfo"]
/** The version a package server runs, and the one it can move to. */
export type McpVersionCheck = components["schemas"]["VersionCheck"]
/** What Studio installs and runs for a package server. */
export type McpCommand = components["schemas"]["Command"]
export type McpCompanion = components["schemas"]["MCPCompanion"]
export type McpCompanionStatus = components["schemas"]["CompanionStatus"]
export type CallPayload = NonNullable<Approval["mcpCall"]>
/** One of Studio's templates: a remote server that takes a key you make at the service. */
export type McpTemplate = components["schemas"]["MCPTemplate"]
/** A server of the MCP Registry, at its latest version. */
export type McpRegistryServer = components["schemas"]["MCPRegistryServer"]
/** What a link or a package name points at, with the Custom JSON Studio drafted of it. */
export type McpLinkLookup = components["schemas"]["LinkLookup"]
export type McpLinkDraft = components["schemas"]["LinkDraft"]
/** An npm package with the keyword mcp, for a server the registry doesn't list. */
export type McpPackageHit = components["schemas"]["PackageHit"]
/** An agent asking for an MCP server its computer doesn't have (mcp.connect). */
export type ConnectPayload = NonNullable<Approval["mcpConnect"]>
export type ConnectMatch = NonNullable<ConnectPayload["matches"]>[number]
/** A setup an agent proposes (studio mcp propose): what the Add form opens with. */
export type SetupProposal = NonNullable<ConnectPayload["proposal"]>
/** A server's rate limits, per computer (docs/design/mcp-scripting.md). */
export type McpLimits = components["schemas"]["Limits"]
/** A read tool Studio calls every so often for an agent, until its answer changes. */
export type McpWatch = components["schemas"]["ScriptWatch"]

/** A number as Studio's messages write it: 1,000. */
export function thousands(n: number) {
  return n.toLocaleString("en-US")
}

/** What a setup starts from: custom JSON, a template or a registry entry. */
export type McpSource =
  | { json: string }
  | { template: string }
  | { registry: { name: string; version?: string } }

export const statusLabels: Record<McpServer["status"], string> = {
  ready: "Ready",
  failed: "Failed",
  "needs-login": "Needs sign-in",
  installing: "Installing",
  off: "Off",
}

/** The status dot of each server status (components/status-dot.tsx). */
export const statusDots = {
  ready: "running",
  failed: "failed",
  "needs-login": "waiting",
  installing: "waiting",
  off: "stopped",
} as const satisfies Record<McpServer["status"], string>

/** How Studio reaches each server: a package runs in a broker VM (docs/mcp.md#local-servers). */
export const transportLabels: Record<McpServer["transport"], string> = {
  "streamable-http": "Streamable HTTP",
  sse: "SSE",
  stdio: "A package, run in a VM of its own",
}

/** How Studio runs a local server's package or container image. */
export function runsLabel(m: Pick<McpServer, "transport" | "image">) {
  return m.image
    ? "A container image, run in a VM of its own"
    : transportLabels[m.transport]
}

/** A package as people name it: npm @acme/mcp 1.0.0, or image ghcr.io/acme/mcp:1.0.0. */
export function packageLabel(p: {
  registry: string
  package: string
  version: string
}) {
  if (p.registry !== "oci") return `${p.registry} ${p.package} ${p.version}`
  return `image ${p.package}${p.version && `:${p.version}`}`
}

export const policyLabels: Record<McpPolicy, string> = {
  allow: "Allow",
  review: "Review",
  off: "Off",
}

/** What each policy does, for the switch's titles. */
export const policyHints: Record<McpPolicy, string> = {
  allow: "Agents call it without asking",
  review: "Each call waits for you on Home",
  off: "Agents don't see it",
}

export const callStatusLabels: Record<McpCall["status"], string> = {
  ok: "Done",
  error: "Failed",
  denied: "Denied",
  off: "Tool off",
  queued: "Queued",
  limited: "Limited",
}

export const decidedByLabels: Record<McpCall["decidedBy"], string> = {
  policy: "by its policy",
  user: "by you",
  rule: "by a rule",
  limit: "by Studio's limit",
  watch: "by a watch",
  you: "your own call",
  notify: "Studio's notification",
}

type Definition = {
  description?: unknown
  title?: unknown
  annotations?: {
    title?: unknown
    readOnlyHint?: unknown
    destructiveHint?: unknown
  }
}

function definition(def: unknown): Definition {
  return def && typeof def === "object" ? def : {}
}

/** A tool's description, as the server wrote it. */
export function toolDescription(def: unknown): string {
  const d = definition(def).description
  return typeof d === "string" ? d : ""
}

/** Whether the server marks a tool read-only: a hint the server gives, not a promise. */
export function toolReadOnly(def: unknown): boolean {
  return definition(def).annotations?.readOnlyHint === true
}

/** Whether the server marks a tool destructive: it may delete or overwrite data. */
export function toolDestructive(def: unknown): boolean {
  return definition(def).annotations?.destructiveHint === true
}

/** A definition as text: JSON with its keys in order, two spaces deep. */
export function definitionText(def: unknown): string {
  return JSON.stringify(def ?? null, null, 2)
}

/** How many unchanged lines a hunk of a definition's diff keeps around a change. */
const context = 3

/**
 * A tool's definition before and after, as a git-style diff that UnifiedDiff shows: one file,
 * <tool>.json, in hunks with a few lines around each change.
 */
export function definitionDiff(name: string, before: unknown, after: unknown) {
  const a = definitionText(before).split("\n")
  const b = definitionText(after).split("\n")
  const edits = diffSequences(a, b, 2000)
  // Each edit's line in the old and the new text, to number the hunks.
  let oldLine = 1
  let newLine = 1
  const lines = edits.map((e) => {
    const at = { ...e, oldLine, newLine }
    if (e.op !== "+") oldLine++
    if (e.op !== "-") newLine++
    return at
  })
  const changed = lines.flatMap((l, i) => (l.op === " " ? [] : [i]))
  if (changed.length === 0) return ""
  const hunks: string[] = []
  let i = 0
  while (i < changed.length) {
    const start = Math.max(0, changed[i] - context)
    let end = Math.min(lines.length - 1, changed[i] + context)
    // Changes close together share a hunk.
    while (i + 1 < changed.length && changed[i + 1] - context <= end + 1) {
      i++
      end = Math.min(lines.length - 1, changed[i] + context)
    }
    i++
    const part = lines.slice(start, end + 1)
    const olds = part.filter((l) => l.op !== "+").length
    const news = part.filter((l) => l.op !== "-").length
    const first = part[0]
    hunks.push(
      `@@ -${olds ? first.oldLine : first.oldLine - 1},${olds} +${news ? first.newLine : first.newLine - 1},${news} @@`,
      ...part.map((l) => `${l.op}${l.text}`)
    )
  }
  const file = `${name}.json`
  return [
    `diff --git a/${file} b/${file}`,
    `--- a/${file}`,
    `+++ b/${file}`,
    ...hunks,
  ].join("\n")
}

/**
 * The text of a tool's result (an MCP CallToolResult), its text parts joined, for a line that
 * says how a call went.
 */
export function resultText(result: unknown): string | undefined {
  if (!result || typeof result !== "object") return undefined
  const content = (result as { content?: unknown }).content
  if (!Array.isArray(content)) return undefined
  const texts = content.flatMap((c: unknown) =>
    c &&
    typeof c === "object" &&
    (c as { type?: unknown }).type === "text" &&
    typeof (c as { text?: unknown }).text === "string"
      ? [(c as { text: string }).text]
      : []
  )
  if (texts.length > 0) return texts.join("\n")
  return content.length > 0 ? `${content.length} parts, none text` : undefined
}

/** Whether a tool's result says the tool failed (isError). */
export function resultFailed(result: unknown): boolean {
  return (
    !!result &&
    typeof result === "object" &&
    (result as { isError?: unknown }).isError === true
  )
}

/** A text cut to one line of at most n characters, for a toast or a list. */
export function oneLine(text: string, n = 160) {
  const line = text.replace(/\s+/g, " ").trim()
  return line.length > n ? `${line.slice(0, n - 1)}…` : line
}

/** What became of a decided call, in a line: its result, why it failed, or the user's note. */
export function callOutcome(p: CallPayload | undefined): string | undefined {
  if (!p) return undefined
  if (p.note)
    return `Note: ${p.note}${p.keptNote ? " (kept as a note for the tool)" : ""}`
  if (p.error) return p.error
  const text = resultText(p.result)
  return text ? oneLine(text, 300) : undefined
}
