import { createContext, useContext, type ReactNode } from "react"
import { CompassIcon } from "@phosphor-icons/react"
import { Link } from "@tanstack/react-router"
import { settingsPaths } from "@/components/settings/link"
import { $api } from "@/lib/api/client"
import { cn } from "@/lib/utils"
import {
  parseStudioLink,
  studioPlaceLabel,
  type StudioPlace,
} from "@/lib/studio-links"

/**
 * The environment whose places an agent's `studio:` links open. Only an agent's own message
 * provides it: tool output, watch results, memory and Lead's text show such links as their
 * plain text.
 */
export const StudioLinks = createContext<string | null>(null)

/**
 * A `studio:` link in Markdown: a chip labelled from the place it opens, or the link's text
 * where links into Studio aren't shown or the address isn't one Studio knows.
 */
export function StudioLink({
  href,
  children,
}: {
  href: string
  children: ReactNode
}) {
  const env = useContext(StudioLinks)
  const place = parseStudioLink(href)
  if (!env || !place) return <>{children}</>
  return <StudioChip env={env} place={place} />
}

const chip =
  "inline-flex max-w-full items-center gap-1 rounded-md border bg-muted/40 px-1 align-baseline no-underline"

// A teammate's or computer's name as an agent writes it in a link: lower case, spaces as dashes.
const linkName = (s: string) => s.trim().toLowerCase().replace(/\s+/g, "-")

function StudioChip({ env, place }: { env: string; place: StudioPlace }) {
  const path = { params: { path: { env } } }
  const sandboxes = $api.useQuery(
    "get",
    "/api/environments/{env}/sandboxes",
    path,
    { enabled: place.kind === "computer" }
  )
  const teammates = $api.useQuery(
    "get",
    "/api/environments/{env}/teammates",
    path,
    { enabled: place.kind === "teammate" }
  )
  const servers = $api.useQuery("get", "/api/environments/{env}/mcp", path, {
    enabled: place.kind === "mcp" && !!place.slug,
  })

  const inner = (label: string) => (
    <>
      <CompassIcon className="size-3 shrink-0 text-muted-foreground" />
      <span className="min-w-0 truncate">{label}</span>
    </>
  )
  const linkClass = cn(chip, "hover:bg-muted hover:underline")
  const missing = (label: string, what: string) => (
    <span
      className={cn(chip, "text-muted-foreground")}
      title={`No ${what} by that name in this environment`}
      data-testid="studio-link"
    >
      {inner(label)}
    </span>
  )
  const label = studioPlaceLabel(place)

  switch (place.kind) {
    case "network":
      if (place.view === "requests")
        return (
          <Link
            to="/e/$env/network/requests"
            params={{ env }}
            className={linkClass}
            data-testid="studio-link"
          >
            {inner(label)}
          </Link>
        )
      if (place.view === "activity")
        return (
          <Link
            to="/e/$env/network/activity"
            params={{ env }}
            className={linkClass}
            data-testid="studio-link"
          >
            {inner(label)}
          </Link>
        )
      return (
        <Link
          to="/e/$env/network"
          params={{ env }}
          search={place.host ? { q: place.host } : {}}
          className={linkClass}
          data-testid="studio-link"
        >
          {inner(label)}
        </Link>
      )
    case "mcp": {
      if (!place.slug)
        return (
          <Link
            to="/e/$env/settings/mcp"
            params={{ env }}
            className={linkClass}
            data-testid="studio-link"
          >
            {inner(label)}
          </Link>
        )
      const server = servers.data?.find((s) => s.slug === place.slug)
      if (!server)
        return servers.isPending ? (
          <span className={chip}>{inner(label)}</span>
        ) : (
          missing(label, "MCP server")
        )
      return (
        <Link
          to="/e/$env/settings/mcp/$id"
          params={{ env, id: server.id }}
          className={linkClass}
          data-testid="studio-link"
        >
          {inner(studioPlaceLabel(place, server.title))}
        </Link>
      )
    }
    case "computer": {
      const sb = sandboxes.data?.find(
        (s) => s.id === place.name || linkName(s.name) === linkName(place.name)
      )
      if (!sb)
        return sandboxes.isPending ? (
          <span className={chip}>{inner(label)}</span>
        ) : (
          missing(label, "computer")
        )
      return (
        <Link
          to="/e/$env/sandboxes/$id"
          params={{ env, id: sb.id }}
          search={place.tab ? { tab: place.tab } : {}}
          className={linkClass}
          data-testid="studio-link"
        >
          {inner(studioPlaceLabel(place, sb.name))}
        </Link>
      )
    }
    case "teammate": {
      const tm = teammates.data?.find(
        (t) => t.id === place.name || linkName(t.name) === linkName(place.name)
      )
      if (!tm)
        return teammates.isPending ? (
          <span className={chip}>{inner(label)}</span>
        ) : (
          missing(label, "teammate")
        )
      return (
        <Link
          to="/e/$env/teammates/$id"
          params={{ env, id: tm.id }}
          search={place.view ? { profile: place.view } : {}}
          className={linkClass}
          data-testid="studio-link"
        >
          {inner(studioPlaceLabel(place, tm.name))}
        </Link>
      )
    }
    case "secrets":
    case "memory":
    case "activity":
      return (
        <Link
          to={settingsPaths[place.kind]}
          params={{ env }}
          className={linkClass}
          data-testid="studio-link"
        >
          {inner(label)}
        </Link>
      )
    case "settings":
      return (
        <Link
          to={settingsPaths[place.section]}
          params={{ env }}
          className={linkClass}
          data-testid="studio-link"
        >
          {inner(label)}
        </Link>
      )
    case "review":
      return (
        <Link
          to="/e/$env/git/reviews/$id"
          params={{ env, id: place.id }}
          className={linkClass}
          data-testid="studio-link"
        >
          {inner(label)}
        </Link>
      )
  }
}
