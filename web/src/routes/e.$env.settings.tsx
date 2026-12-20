import {
  Link,
  Outlet,
  createFileRoute,
  useMatchRoute,
} from "@tanstack/react-router"
import { EnvironmentLabel } from "@/components/page-header"
import { settingsGroups, settingsPaths } from "@/components/settings/link"
import { cn } from "@/lib/utils"

export const Route = createFileRoute("/e/$env/settings")({
  component: SettingsLayout,
})

/**
 * Settings as one page: a nav of sections grouped by what they apply to (all of Studio, the
 * environment on show, this browser), and the section in view. Only the Environment group
 * names the environment. A phone has the nav as a page of its own (the settings index), which
 * the section's Back leads to.
 */
function SettingsLayout() {
  const { env } = Route.useParams()
  const matchRoute = useMatchRoute()
  return (
    <div className="flex min-h-0 flex-1">
      <div className="flex w-56 shrink-0 flex-col border-r max-md:hidden">
        <header
          data-slot="page-header"
          className="flex h-14 shrink-0 items-center gap-2 px-4"
        >
          <h1 className="text-sm">Settings</h1>
        </header>
        <nav
          aria-label="Settings"
          className="flex min-h-0 flex-1 flex-col gap-1 overflow-y-auto p-2"
        >
          {settingsGroups.map(
            (g) =>
              g.sections.length > 0 && (
                <div key={g.title} className="pb-3">
                  <p className="flex items-center gap-2 px-2 pt-1 pb-1.5 section-label text-muted-foreground">
                    {g.title}
                    {g.scope === "environment" && (
                      <EnvironmentLabel env={env} />
                    )}
                  </p>
                  {g.sections.map((s) => {
                    // A section's own pages, such as an MCP server's, keep it marked.
                    const active = !!matchRoute({
                      to: settingsPaths[s.id],
                      params: { env },
                      fuzzy: true,
                    })
                    return (
                      <Link
                        key={s.id}
                        to={settingsPaths[s.id]}
                        params={{ env }}
                        aria-current={active ? "page" : undefined}
                        className={cn(
                          "flex h-7 shrink-0 items-center rounded-md px-2 font-control text-title whitespace-nowrap hover:bg-foreground/5",
                          active && "bg-foreground/8 font-medium"
                        )}
                      >
                        {s.label}
                      </Link>
                    )
                  })}
                </div>
              )
          )}
        </nav>
      </div>
      <div className="flex min-h-0 min-w-0 flex-1 flex-col">
        <Outlet />
      </div>
    </div>
  )
}
