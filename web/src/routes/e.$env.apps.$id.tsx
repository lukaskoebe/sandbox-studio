import { createFileRoute } from "@tanstack/react-router"
import { AppPage } from "@/components/apps/app-page"

/** One app, in Studio's frame (docs/design/apps.md). */
export const Route = createFileRoute("/e/$env/apps/$id")({ component: OneApp })

function OneApp() {
  const { env, id } = Route.useParams()
  return <AppPage key={id} env={env} id={id} />
}
