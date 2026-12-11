import { createFileRoute, useNavigate } from "@tanstack/react-router"
import type { ServerTab } from "@/components/mcp/problems"
import { McpServerSettings, serverTab } from "@/components/settings/mcp-server"

export const Route = createFileRoute("/e/$env/settings/mcp/$id")({
  // The page's tab: tools (the default), access, runtime or calls.
  validateSearch: (s: Record<string, unknown>): { tab?: ServerTab } => ({
    tab: serverTab(s.tab),
  }),
  component: Server,
})

function Server() {
  const { env, id } = Route.useParams()
  const { tab } = Route.useSearch()
  const navigate = useNavigate({ from: Route.fullPath })
  return (
    <McpServerSettings
      key={id}
      env={env}
      id={id}
      tab={tab}
      onTab={(next) =>
        void navigate({ search: next === "tools" ? {} : { tab: next } })
      }
    />
  )
}
