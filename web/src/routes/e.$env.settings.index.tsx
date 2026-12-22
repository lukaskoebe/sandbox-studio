import {
  Link,
  Navigate,
  createFileRoute,
  redirect,
} from "@tanstack/react-router"
import { CaretRightIcon } from "@phosphor-icons/react"
import { EnvironmentLabel } from "@/components/page-header"
import { settingsGroups, settingsPaths } from "@/components/settings/link"
import { ScrollArea } from "@/components/ui/scroll-area"
import { isMobile, useIsMobile } from "@/hooks/use-mobile"

export const Route = createFileRoute("/e/$env/settings/")({
  beforeLoad: ({ params }) => {
    // A phone has no room for the nav beside a section: it shows the list of them.
    if (isMobile()) return
    throw redirect({
      to: "/e/$env/settings/general",
      params,
      replace: true,
    })
  },
  component: SettingsList,
})

function SettingsList() {
  const { env } = Route.useParams()
  // The window grew: the nav beside the page has the list now.
  if (!useIsMobile())
    return <Navigate to="/e/$env/settings/general" params={{ env }} replace />
  return (
    <ScrollArea className="min-h-0 flex-1" viewportClassName="pb-6">
      <h1 className="sr-only">Settings</h1>
      {settingsGroups.map((g) => (
        <section key={g.title} aria-label={g.title}>
          <h2 className="flex items-center gap-2 px-4 pt-5 pb-2 section-label text-muted-foreground">
            {g.title}
            {g.scope === "environment" && <EnvironmentLabel env={env} />}
          </h2>
          <ul className="divide-y border-y">
            {g.sections.map((s) => (
              <li key={s.id}>
                <Link
                  to={settingsPaths[s.id]}
                  params={{ env }}
                  className="flex min-h-13 items-center gap-3 px-4 text-sm font-medium outline-none focus-visible:bg-muted active:bg-muted"
                >
                  <span className="min-w-0 flex-1 truncate">{s.label}</span>
                  <CaretRightIcon className="size-4 text-muted-foreground" />
                </Link>
              </li>
            ))}
          </ul>
        </section>
      ))}
    </ScrollArea>
  )
}
