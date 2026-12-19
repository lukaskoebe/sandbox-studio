import { createFileRoute } from "@tanstack/react-router"
import { AppsPage } from "@/components/apps/apps-page"

/** The apps the environment's teammates keep for the user (docs/design/apps.md). */
export const Route = createFileRoute("/e/$env/apps/")({ component: Apps })

function Apps() {
  const { env } = Route.useParams()
  return <AppsPage env={env} />
}
