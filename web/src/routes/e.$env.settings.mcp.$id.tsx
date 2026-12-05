import { createFileRoute } from "@tanstack/react-router"
import { McpServerSettings } from "@/components/settings/mcp-server"

export const Route = createFileRoute("/e/$env/settings/mcp/$id")({
  component: Server,
})

function Server() {
  const { env, id } = Route.useParams()
  return <McpServerSettings key={id} env={env} id={id} />
}
