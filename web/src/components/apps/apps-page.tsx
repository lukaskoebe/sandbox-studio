import { Link } from "@tanstack/react-router"
import { AppWindowIcon, WarningIcon } from "@phosphor-icons/react"
import { AppIcon, AppStatus } from "@/components/apps/parts"
import { ColumnPage } from "@/components/column-page"
import { EmptyState } from "@/components/empty-state"
import { TeammateAvatar } from "@/components/teammate-avatar"
import { Spinner } from "@/components/ui/spinner"
import { $api, errorMessage } from "@/lib/api/client"
import { useApps, type App } from "@/lib/apps"
import { cn } from "@/lib/utils"

/** The apps teammates keep for the user, each a tile that opens it (docs/design/apps.md). */
export function AppsPage({ env }: { env: string }) {
  const apps = useApps(env)
  return (
    <ColumnPage
      title="Apps"
      intro="Small tools your teammates write and keep up to date for you. Each change of what an app is asks you first; its code and its page are its teammate's."
    >
      {apps.isPending ? (
        <Spinner className="mx-auto block" />
      ) : apps.isError ? (
        <p role="alert" className="text-xs text-destructive">
          Can't list the apps: {errorMessage(apps.error)}
        </p>
      ) : apps.data.length === 0 ? (
        <EmptyState icon={AppWindowIcon} title="No apps yet">
          Ask a teammate to build one, for example “make an app that shows this
          week's prices”. It proposes the app, and you add it here.
        </EmptyState>
      ) : (
        <ul
          aria-label="Apps"
          className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3"
        >
          {apps.data.map((a) => (
            <li key={a.id} className="min-w-0">
              <AppTile env={env} app={a} />
            </li>
          ))}
        </ul>
      )}
    </ColumnPage>
  )
}

/** An app as a tile: its icon, title, whose it is and how it stands. All of it opens the app. */
function AppTile({ env, app: a }: { env: string; app: App }) {
  const teammates = $api.useQuery("get", "/api/environments/{env}/teammates", {
    params: { path: { env } },
  })
  const t = teammates.data?.find((x) => x.id === a.teammateId)
  return (
    <Link
      to="/e/$env/apps/$id"
      params={{ env, id: a.id }}
      data-testid="app-tile"
      data-app={a.name}
      className="grid h-full min-w-0 content-start gap-2.5 rounded-(--radius) border bg-card p-3 shadow-xs outline-none hover:bg-muted focus-visible:ring-2 focus-visible:ring-ring"
    >
      <span className="flex min-w-0 items-center gap-2.5">
        <AppIcon icon={a.icon} />
        <span className="min-w-0 flex-1 truncate text-sm font-medium">
          {a.title}
        </span>
      </span>
      <span className="flex min-w-0 items-center gap-1.5 text-xs text-muted-foreground">
        {t && (
          <TeammateAvatar
            name={t.name}
            avatar={t.avatar}
            className="size-4 shrink-0"
          />
        )}
        <span className="min-w-0 truncate">by {a.teammateName}</span>
        <span className="ml-auto shrink-0">
          <AppStatus app={a} />
        </span>
      </span>
      {a.state === "failed" && a.reason && (
        <span className="line-clamp-2 text-xs text-muted-foreground">
          {a.reason}
        </span>
      )}
    </Link>
  )
}

/** "Its apps" on a teammate's home: each opens the app. Nothing while it keeps none. */
export function TeammateApps({
  env,
  teammateId,
  name,
  className,
}: {
  env: string
  teammateId: string
  name: string
  className?: string
}) {
  const apps = useApps(env, teammateId)
  if (!apps.data?.length) return null
  return (
    <section
      aria-label={`${name}'s apps`}
      className={cn("grid min-w-0 gap-2", className)}
    >
      <h2 className="px-1 section-label text-muted-foreground">Its apps</h2>
      <ul className="grid min-w-0 gap-1 @max-4xl:grid-cols-2 @max-md:grid-cols-1">
        {apps.data.map((a) => (
          <li key={a.id} className="min-w-0">
            <Link
              to="/e/$env/apps/$id"
              params={{ env, id: a.id }}
              data-app={a.name}
              className="flex min-w-0 items-center gap-2 rounded-(--radius) border bg-card px-2 py-1.5 outline-none hover:bg-muted focus-visible:ring-2 focus-visible:ring-ring"
            >
              <AppIcon
                icon={a.icon}
                className="size-6 border-0 [&>svg]:size-3.5"
              />
              <span className="min-w-0 flex-1 truncate text-xs font-medium">
                {a.title}
              </span>
              {a.state === "failed" ? (
                <span title={a.reason} className="shrink-0">
                  <WarningIcon
                    className="size-3.5 text-(--st-failed)"
                    aria-hidden
                  />
                  <span className="sr-only">Failed</span>
                </span>
              ) : (
                a.state !== "ready" && (
                  <span className="shrink-0 text-caption text-muted-foreground">
                    <AppStatus app={a} />
                  </span>
                )
              )}
            </Link>
          </li>
        ))}
      </ul>
    </section>
  )
}
