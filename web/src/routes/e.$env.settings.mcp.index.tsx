import { createFileRoute } from "@tanstack/react-router"
import { McpSettings } from "@/components/settings/mcp"

export const Route = createFileRoute("/e/$env/settings/mcp/")({
  component: Section,
})

function Section() {
  const { env } = Route.useParams()
  return <McpSettings env={env} />
}
