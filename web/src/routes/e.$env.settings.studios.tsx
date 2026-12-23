import { createFileRoute } from "@tanstack/react-router"
import { StudiosSettings } from "@/components/settings/studios"

export const Route = createFileRoute("/e/$env/settings/studios")({
  component: StudiosSettings,
})
