import { createFileRoute } from "@tanstack/react-router"
import { AnswersSettings } from "@/components/settings/answers"

export const Route = createFileRoute("/e/$env/settings/answers")({
  component: Section,
})

function Section() {
  const { env } = Route.useParams()
  return <AnswersSettings env={env} />
}
