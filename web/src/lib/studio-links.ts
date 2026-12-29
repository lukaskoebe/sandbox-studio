import { settingsGroups } from "@/components/settings/link"
import { screenTabs, profileViews, type ScreenTab } from "@/lib/computer"

/**
 * A place in Studio an agent's message links to with a `studio:` address, as `studio links`
 * lists them (internal/agentcall/links.go; keep the two in step). The grammar is fixed and the
 * agent's own query never reaches a route: only the parts named here are read, and the route's
 * search is built from them, so a link can't prefill a form.
 */
export type StudioPlace =
  | { kind: "network"; view?: "requests" | "activity"; host?: string }
  | { kind: "mcp"; slug?: string }
  | { kind: "secrets" }
  | { kind: "memory" }
  | { kind: "computer"; name: string; tab?: ScreenTab }
  | { kind: "teammate"; name: string; view?: (typeof profileViews)[number] }
  | { kind: "settings"; section: SettingsId }
  | { kind: "review"; id: string }
  | { kind: "activity" }

type SettingsId = (typeof settingsGroups)[number]["sections"][number]["id"]
const settingsSections: readonly { id: SettingsId; label: string }[] =
  settingsGroups.flatMap(
    (g): readonly { id: SettingsId; label: string }[] => g.sections
  )

// Names as computers, teammates, MCP servers and hosts have them: no slashes, spaces or
// anything a path or a label could be bent with.
const name = /^[\w][\w.@+-]{0,127}$/
const host =
  /^(?:\*\.)?[a-z0-9](?:[a-z0-9-]{0,62}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,62}[a-z0-9])?)*$/i

/** The place a `studio:` address names, or undefined for anything outside the grammar. */
export function parseStudioLink(href: string): StudioPlace | undefined {
  const m = /^studio:([a-z0-9/._@+-]*)(?:\?([^#]*))?$/i.exec(href.trim())
  if (!m) return undefined
  // The query group is undefined when the address has none, whatever the type says.
  const [, path, search = ""] = m as (string | undefined)[]
  const parts = (path ?? "").split("/").filter(Boolean)
  const query = new URLSearchParams(search)
  const [first, second, third] = parts
  if (parts.length > 3) return undefined
  switch (first) {
    case "network": {
      if (third) return undefined
      if (!second || second === "rule") {
        const h = query.get("host") ?? undefined
        if (h !== undefined && !host.test(h)) return undefined
        if (second === "rule" && !h) return undefined
        return { kind: "network", host: h }
      }
      if (second === "requests" || second === "activity")
        return { kind: "network", view: second }
      return undefined
    }
    case "mcp":
      if (third || (second && !name.test(second))) return undefined
      return { kind: "mcp", slug: second }
    case "secrets":
      return second ? undefined : { kind: "secrets" }
    case "memory":
      return second ? undefined : { kind: "memory" }
    case "computer": {
      if (!second || !name.test(second)) return undefined
      const tab = third ? screenTabs.find((t) => t === third) : undefined
      if (third && !tab) return undefined
      return { kind: "computer", name: second, tab }
    }
    case "teammate": {
      if (!second || !name.test(second)) return undefined
      const view = third ? profileViews.find((v) => v === third) : undefined
      if (third && !view) return undefined
      return { kind: "teammate", name: second, view }
    }
    case "settings": {
      const section = settingsSections.find((s) => s.id === second)
      return section && !third
        ? { kind: "settings", section: section.id }
        : undefined
    }
    case "review":
      return second && !third && /^[a-z0-9]{1,64}$/i.test(second)
        ? { kind: "review", id: second }
        : undefined
    case "activity":
      return second ? undefined : { kind: "activity" }
    default:
      return undefined
  }
}

const tabNames: Record<ScreenTab, string> = {
  terminal: "Terminal",
  browser: "Browser",
  screen: "Screen",
  preview: "Preview",
  files: "Files",
  changes: "Changes",
  artifacts: "Artifacts",
  details: "Details",
}
const viewNames = {
  tasks: "Tasks",
  memory: "Memory",
  repository: "Studio repository",
  settings: "Settings",
}

/**
 * The chip's label, from the place alone: the agent's link text never shows, so a link can't
 * say it goes somewhere it doesn't. A teammate's or computer's name is the one Studio knows.
 */
export function studioPlaceLabel(p: StudioPlace, shownName?: string): string {
  switch (p.kind) {
    case "network":
      if (p.view === "requests") return "Network · Requests"
      if (p.view === "activity") return "Network · Activity"
      return p.host ? `Network · ${p.host}` : "Network · Rules"
    case "mcp":
      return p.slug ? `MCP · ${shownName ?? p.slug}` : "MCP servers"
    case "secrets":
      return "Secrets"
    case "memory":
      return "Memory"
    case "computer":
      return [shownName ?? p.name, p.tab && tabNames[p.tab]]
        .filter(Boolean)
        .join(" · ")
    case "teammate":
      return [shownName ?? p.name, p.view && viewNames[p.view]]
        .filter(Boolean)
        .join(" · ")
    case "settings":
      return `Settings · ${settingsSections.find((s) => s.id === p.section)?.label ?? p.section}`
    case "review":
      return "Review"
    case "activity":
      return "Activity"
  }
}
