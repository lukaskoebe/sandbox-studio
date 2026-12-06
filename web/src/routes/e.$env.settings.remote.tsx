import { createFileRoute } from "@tanstack/react-router"
import { RemoteSettings } from "@/components/settings/remote"

export const Route = createFileRoute("/e/$env/settings/remote")({
  component: RemoteSettings,
})
