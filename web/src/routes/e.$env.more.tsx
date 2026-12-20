import { useState, type ReactNode } from "react"
import { Link, createFileRoute } from "@tanstack/react-router"
import { GearIcon, MagnifyingGlassIcon, PlusIcon } from "@phosphor-icons/react"
import { EnvironmentIcon } from "@/components/environment-icon"
import { LeadGlyph } from "@/components/lead/glyph"
import { environmentPages, settingsPaths } from "@/components/settings/link"
import { StudioMenu } from "@/components/studio-menu"
import { UpdateItem } from "@/components/studio-update"
import { TeammateAvatar } from "@/components/teammate-avatar"
import { TeammateDialog } from "@/components/teammate-dialog"
import { teammateApprovals } from "@/components/teammate/home"
import { ScrollArea } from "@/components/ui/scroll-area"
import { SidebarMenu } from "@/components/ui/sidebar"
import { WaitingCount } from "@/components/waiting-count"
import { usePendingApprovals } from "@/hooks/use-pending-approvals"
import { useActivity } from "@/hooks/use-teammate-presence"
import { $api } from "@/lib/api/client"
import { isNetworkApproval } from "@/lib/approval-kinds"
import { openPalette } from "@/lib/palette"
import { cn } from "@/lib/utils"

export const Route = createFileRoute("/e/$env/more")({ component: MorePage })

/** A teammate as a face, or Add beside them: wide enough for a finger and a short name. */
const face =
  "flex w-19 shrink-0 flex-col items-center gap-1.5 rounded-lg py-1.5 text-center outline-none focus-visible:ring-2 focus-visible:ring-ring/50 active:bg-muted"

/** One of the environment's pages: a tile with its icon over its name. */
const tile =
  "relative flex min-h-21 flex-col items-center justify-center gap-2 rounded-lg border bg-card px-1 text-xs font-medium outline-none focus-visible:ring-2 focus-visible:ring-ring/50 active:bg-muted [&>svg]:size-6"

/**
 * What a phone's bar has no place for (docs/frontend.md#on-a-phone): search, the teammates, the
 * environment's pages, Settings, and Studio itself. The header above it switches the
 * environment. It takes the sidebar's place there.
 */
function MorePage() {
  const { env } = Route.useParams()
  const [adding, setAdding] = useState(false)
  const path = { params: { path: { env } } }
  const teammates = $api.useQuery(
    "get",
    "/api/environments/{env}/teammates",
    path
  )
  const providers = $api.useQuery(
    "get",
    "/api/environments/{env}/providers",
    path
  )
  const sandboxes = $api.useQuery(
    "get",
    "/api/environments/{env}/sandboxes",
    path
  )
  const lead = $api.useQuery("get", "/api/environments/{env}/lead", path)
  const health = $api.useQuery("get", "/api/health")
  const activity = useActivity(env)
  const pending = (usePendingApprovals().data ?? []).filter(
    (a) => a.environmentId === env
  )
  const waitingFor = (id: string) =>
    teammateApprovals(
      pending,
      env,
      id,
      new Set(
        (sandboxes.data ?? [])
          .filter((sb) => sb.teammateId === id)
          .map((sb) => sb.id)
      )
    ).length

  return (
    <ScrollArea className="min-h-0 flex-1" viewportClassName="pb-6">
      <div className="mx-auto grid w-full max-w-3xl grid-cols-1 gap-6 pt-4">
        <h1 className="sr-only">More</h1>
        <button
          type="button"
          onClick={openPalette}
          className="mx-4 flex h-12 items-center gap-3 rounded-lg border bg-card px-3.5 text-left text-sm text-muted-foreground outline-none focus-visible:ring-2 focus-visible:ring-ring/50"
        >
          <MagnifyingGlassIcon className="size-5" />
          Search or do something
        </button>
        <section aria-label="Teammates" className="grid min-w-0 gap-2">
          <div className="flex items-center justify-between px-4">
            <Label>Teammates</Label>
            <Link
              to="/e/$env/teammates"
              params={{ env }}
              className="-my-2 py-2 text-xs font-medium underline-offset-4 hover:underline"
            >
              All teammates
            </Link>
          </div>
          <div className="flex gap-1 overflow-x-auto px-3 pb-1">
            <Link to="/e/$env/lead" params={{ env }} className={face}>
              <span className="grid size-13 place-items-center">
                <LeadGlyph className="size-12" />
              </span>
              <Name
                name={lead.data?.settings.name ?? "Lead"}
                says={lead.data?.writing ? "writing" : undefined}
              />
            </Link>
            {teammates.data?.map((t) => {
              const waiting = waitingFor(t.id)
              const { presence } = activity(t.id)
              return (
                <Link
                  key={t.id}
                  to="/e/$env/teammates/$id"
                  params={{ env, id: t.id }}
                  className={face}
                >
                  <span className="relative">
                    <TeammateAvatar
                      name={t.name}
                      avatar={t.avatar}
                      className="size-13 text-base"
                    />
                    <WaitingCount
                      count={waiting}
                      className="absolute -top-0.5 -right-1.5 h-5 min-w-5 bg-(--st-waiting) text-caption text-black ring-2 ring-background"
                    />
                  </span>
                  <Name
                    name={t.name}
                    says={waiting > 0 ? "needs you" : presence}
                    working={presence === "working"}
                  />
                </Link>
              )
            })}
            <button
              type="button"
              aria-label="Add a teammate"
              className={face}
              onClick={() => setAdding(true)}
            >
              <span className="grid size-13 place-items-center rounded-full border border-dashed border-muted-foreground/60 text-muted-foreground">
                <PlusIcon className="size-5" />
              </span>
              <Name name="Add" />
            </button>
          </div>
        </section>
        <section aria-label="Environment" className="grid gap-2 px-4">
          <Label>Environment</Label>
          <div className="grid grid-cols-3 gap-2.5">
            {environmentPages.map((page) => (
              <Link
                key={page.id}
                to={settingsPaths[page.id]}
                params={{ env }}
                className={tile}
              >
                <EnvironmentIcon page={page.id} />
                {page.label}
                {page.id === "network" && (
                  <WaitingCount
                    count={pending.filter(isNetworkApproval).length}
                    className="absolute top-2 right-2 h-5 min-w-5 bg-(--st-waiting) text-caption text-black"
                  />
                )}
              </Link>
            ))}
            <Link to="/e/$env/settings" params={{ env }} className={tile}>
              <GearIcon />
              Settings
            </Link>
          </div>
        </section>
        <section aria-label="This Studio" className="grid gap-2 px-4">
          <Label>This Studio</Label>
          <div className="flex min-h-12 flex-wrap items-center gap-1 rounded-lg border bg-card px-2 py-1 [&_button]:min-h-10">
            <SidebarMenu className="empty:hidden">
              <UpdateItem />
            </SidebarMenu>
            <StudioMenu version={health.data?.version} />
          </div>
        </section>
      </div>
      <TeammateDialog
        env={env}
        providers={providers.data ?? []}
        open={adding}
        onOpenChange={setAdding}
      />
    </ScrollArea>
  )
}

function Label({ children }: { children: ReactNode }) {
  return <h2 className="section-label text-muted-foreground">{children}</h2>
}

/** The name under a face, and one word for what its teammate does. */
function Name({
  name,
  says,
  working,
}: {
  name: string
  says?: string
  working?: boolean
}) {
  return (
    <span className="grid w-full min-w-0 px-0.5 text-xs font-medium">
      <span className="truncate">{name}</span>
      {says && (
        <span
          className={cn(
            "truncate text-caption font-normal text-muted-foreground",
            working && "text-(--st-running)",
            says === "needs you" && "text-(--st-waiting-fg)"
          )}
        >
          {says}
        </span>
      )}
    </span>
  )
}
