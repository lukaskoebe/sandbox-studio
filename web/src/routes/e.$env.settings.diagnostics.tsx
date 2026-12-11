import { createFileRoute } from "@tanstack/react-router"
import { DiagnosticsSettings } from "@/components/settings/diagnostics"

export const Route = createFileRoute("/e/$env/settings/diagnostics")({
  component: DiagnosticsSettings,
})
