import { createFileRoute } from "@tanstack/react-router"
import { OpenStudio } from "@/components/open-studio"

// Another computer's Studio, on its way: its address sends pages here that have no login yet.
export const Route = createFileRoute("/studios/$id")({
  validateSearch: (s: Record<string, unknown>): { next?: string } => ({
    next:
      typeof s.next === "string" && /^\/(?!\/)/.test(s.next)
        ? s.next
        : undefined,
  }),
  component: OpenStudioRoute,
})

function OpenStudioRoute() {
  const { id } = Route.useParams()
  const { next } = Route.useSearch()
  return <OpenStudio key={id} id={id} next={next} />
}
