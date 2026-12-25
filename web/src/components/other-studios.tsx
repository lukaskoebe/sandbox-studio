import { useEffect, useRef, useState } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { Link, useNavigate } from "@tanstack/react-router"
import { toast } from "sonner"
import { CaretRightIcon, DesktopTowerIcon } from "@phosphor-icons/react"
import { StatusDot } from "@/components/status-dot"
import { TeammateAvatar } from "@/components/teammate-avatar"
import { Button } from "@/components/ui/button"
import {
  SidebarGroup,
  SidebarGroupContent,
  SidebarGroupLabel,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
} from "@/components/ui/sidebar"
import { WaitingCount } from "@/components/waiting-count"
import { $api, errorMessage } from "@/lib/api/client"
import { useConnected } from "@/lib/connected"
import { appNotifies, notifyApp } from "@/lib/desktop"
import { shouldNotifyStudio, showNotification } from "@/lib/notifications"
import { useOnDevice } from "@/lib/remote"
import {
  needYou,
  studioCounts,
  studioDot,
  studioHome,
  studioPlace,
  studioRequests,
  studioTeammates,
  type Studio,
  type StudioRequest,
} from "@/lib/studios"
import { cn, formatAge } from "@/lib/utils"

/** The Studios on other computers, which only the one on this computer knows. */
export function useOtherStudios() {
  const device = useOnDevice()
  const there = useConnected()
  return $api.useQuery(
    "get",
    "/api/studios",
    {},
    { enabled: !device && !there }
  )
}

/**
 * Home's part for each Studio on another computer (docs/design/connected-studios.md): what waits
 * and who works there, and the requests themselves. The line opens that Studio's Home, and a
 * request the page there that answers it; one whose sentence says it all is answered from here.
 */
export function OnOtherComputers() {
  const studios = useOtherStudios().data ?? []
  if (studios.length === 0) return null
  return (
    <section
      aria-label="On other computers"
      className="grid min-w-0 content-start gap-2.5"
    >
      <h2 className="section-label text-muted-foreground">
        On other computers
      </h2>
      <ul className="divide-y overflow-hidden rounded-(--radius) border bg-card">
        {studios.map((s) => (
          <li key={s.id}>
            <StudioLine s={s} />
            <StudioRequests s={s} />
          </li>
        ))}
      </ul>
    </section>
  )
}

/** How many of a Studio's requests Home lists; its line has the count of all. */
const shownRequests = 3

function StudioRequests({ s }: { s: Studio }) {
  // Answered from here, and still in what that Studio last said.
  const [answered, setAnswered] = useState<ReadonlySet<string>>(new Set())
  const listed = studioRequests(s)
  const all = listed.filter((r) => !answered.has(r.id))
  if (all.length === 0) return null
  // The list has the newest only; the count has them all.
  const waiting = studioCounts(s)?.waiting ?? 0
  const more =
    Math.max(waiting - (listed.length - all.length), all.length) - shownRequests
  return (
    <ul
      aria-label={`What needs you on ${s.name}`}
      className="divide-y border-t bg-muted/30"
    >
      {all.slice(0, shownRequests).map((r) => (
        <StudioRequestLine
          key={r.id}
          s={s}
          r={r}
          onAnswered={() => setAnswered((prev) => new Set([...prev, r.id]))}
        />
      ))}
      {more > 0 && (
        <li>
          <Link
            to="/studios/$id"
            params={{ id: s.id }}
            search={{ next: studioHome(s) }}
            className="block py-2 pr-3 pl-9.5 text-xs text-muted-foreground outline-none hover:text-foreground focus-visible:bg-accent"
          >
            {more} more on {s.name}
          </Link>
        </li>
      )}
    </ul>
  )
}

function StudioRequestLine({
  s,
  r,
  onAnswered,
}: {
  s: Studio
  r: StudioRequest & { env: string; envName: string }
  onAnswered: () => void
}) {
  const queryClient = useQueryClient()
  const answer = $api.useMutation(
    "post",
    "/api/studios/{id}/environments/{env}/approvals/{approval}/answer",
    {
      onSuccess: onAnswered,
      onError: (e) => toast.error(errorMessage(e)),
      onSettled: () =>
        void queryClient.invalidateQueries({
          queryKey: ["get", "/api/studios"],
        }),
    }
  )
  const decide = (action: "allow" | "deny") =>
    answer.mutate({
      params: { path: { id: s.id, env: r.env, approval: r.id } },
      body: { action },
    })
  return (
    <li className="grid min-w-0 grid-cols-[minmax(0,1fr)_auto] items-center gap-x-3 gap-y-1.5 py-2 pr-3 pl-9.5 text-xs max-sm:grid-cols-1">
      <Link
        to="/studios/$id"
        params={{ id: s.id }}
        search={{ next: r.path }}
        title={`Open it on ${s.name}`}
        className="min-w-0 rounded-sm outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring"
      >
        {/* What can be allowed here shows whole: the end of an address says whose it is. */}
        <span
          className={cn("[overflow-wrap:anywhere]", !r.once && "line-clamp-2")}
        >
          {r.text}
        </span>
      </Link>
      <span className="flex shrink-0 items-center gap-1.5 max-sm:justify-self-end">
        <span className="mr-1 text-caption text-muted-foreground tabular-nums">
          {formatAge(r.at)}
        </span>
        {r.once ? (
          <>
            <Button
              size="sm"
              variant="outline"
              disabled={answer.isPending}
              onClick={() => decide("deny")}
            >
              Deny
            </Button>
            <Button
              size="sm"
              disabled={answer.isPending}
              title="For this one connection. Open it for a lasting answer"
              onClick={() => decide("allow")}
            >
              Allow once
            </Button>
          </>
        ) : (
          <Button
            size="sm"
            variant="outline"
            nativeButton={false}
            render={
              <Link
                to="/studios/$id"
                params={{ id: s.id }}
                search={{ next: r.path }}
              />
            }
          >
            Open
          </Button>
        )}
      </span>
    </li>
  )
}

/** How many teammates of another Studio the sidebar lists. */
const shownTeammates = 6

/**
 * The sidebar's group for each Studio on another computer: its teammates, those who need you or
 * work first, with what they do. A row opens the teammate's page there, in this window.
 */
export function StudioSidebarGroups({ label }: { label: string }) {
  const studios = useOtherStudios().data ?? []
  return studios.map((s) => {
    const teammates = studioTeammates(s)
    const more = teammates.length - shownTeammates
    const open = (next?: string) => (
      <Link to="/studios/$id" params={{ id: s.id }} search={{ next }} />
    )
    return (
      <SidebarGroup
        key={s.id}
        role="group"
        aria-label={`On ${s.name}`}
        className="py-1"
      >
        <SidebarGroupLabel className={label}>
          <span className="truncate">On {s.name}</span>
        </SidebarGroupLabel>
        <SidebarGroupContent>
          <SidebarMenu>
            {teammates.slice(0, shownTeammates).map((t) => (
              <SidebarMenuItem key={`${t.env}/${t.id}`}>
                <SidebarMenuButton
                  tooltip={`${t.name}, ${studioPlace(s, t.envName)}`}
                  title={studioPlace(s, t.envName)}
                  className="group-data-[collapsible=icon]:p-1.5!"
                  render={open(`/e/${t.env}/teammates/${t.id}`)}
                >
                  <TeammateAvatar
                    name={t.name}
                    avatar={t.avatar}
                    className="size-5 text-[0.5625rem]"
                  />
                  <span className="min-w-0 flex-1 truncate">{t.name}</span>
                  {t.waiting ? (
                    <WaitingCount count={t.waiting} />
                  ) : (
                    !!t.working && (
                      <span className="flex items-center gap-1.5 text-caption text-muted-foreground">
                        <span className="size-1.5 animate-pulse rounded-full bg-(--st-running)" />
                        working
                      </span>
                    )
                  )}
                </SidebarMenuButton>
              </SidebarMenuItem>
            ))}
            <SidebarMenuItem>
              <SidebarMenuButton
                size="sm"
                tooltip={`Open ${s.name}`}
                className="text-muted-foreground"
                render={open(studioHome(s))}
              >
                <DesktopTowerIcon />
                <span className="min-w-0 flex-1 truncate">
                  {s.state === "connected"
                    ? more > 0
                      ? `${more} more on ${s.name}`
                      : `Open ${s.name}`
                    : studioDot(s.state).label}
                </span>
              </SidebarMenuButton>
            </SidebarMenuItem>
          </SidebarMenu>
        </SidebarGroupContent>
      </SidebarGroup>
    )
  })
}

function StudioLine({ s }: { s: Studio }) {
  const counts = studioCounts(s)
  return (
    <Link
      to="/studios/$id"
      params={{ id: s.id }}
      search={{ next: studioHome(s) }}
      className="flex min-w-0 items-center gap-2.5 px-3 py-2.5 text-xs outline-none hover:bg-accent focus-visible:bg-accent"
    >
      <DesktopTowerIcon
        className="size-4 shrink-0 text-muted-foreground"
        aria-hidden
      />
      <span className="max-w-1/2 min-w-0 shrink-0 truncate font-medium">
        {s.name}
      </span>
      {counts ? (
        <span className="min-w-0 flex-1 truncate text-muted-foreground">
          <span
            className={cn(counts.waiting > 0 && "font-medium text-foreground")}
          >
            {counts.waiting > 0 ? needYou(counts.waiting) : "Nothing needs you"}
            {counts.waiting > 0 &&
              counts.several &&
              ` in ${counts.waits.map((e) => e.name).join(", ")}`}
          </span>
          {" · "}
          {counts.working > 0 ? `${counts.working} working` : "nobody working"}
        </span>
      ) : (
        <span className="min-w-0 flex-1 text-muted-foreground">
          <StatusDot {...studioDot(s.state)} />
        </span>
      )}
      <CaretRightIcon
        className="size-3.5 shrink-0 text-muted-foreground"
        aria-hidden
      />
    </Link>
  )
}

/**
 * Tells you while you look elsewhere that something new waits on another computer's Studio, for
 * those turned on in Settings → Other Studios. What waits when it is first heard of isn't news,
 * nor is it again after the connection was gone.
 */
export function useStudioNotify() {
  const navigate = useNavigate()
  const studios = useOtherStudios().data
  const seen = useRef(new Map<string, { waiting: number; newest: number }>())
  useEffect(() => {
    for (const s of studios ?? [])
      for (const e of s.summary?.environments ?? []) {
        const key = `${s.id}/${e.id}`
        const before = seen.current.get(key)
        const newest = e.newest ? Date.parse(e.newest) : 0
        seen.current.set(key, {
          waiting: e.waiting,
          newest: Math.max(newest, before?.newest ?? 0),
        })
        if (!before || e.waiting === 0) continue
        // One answered as another came leaves the count as it was.
        if (e.waiting <= before.waiting && newest <= before.newest) continue
        if (!shouldNotifyStudio(s.id)) continue
        const title = `${s.name}: ${needYou(e.waiting)}`
        // An older Studio says only how many wait.
        const request = e.requests?.reduce((a, b) =>
          Date.parse(b.at) > Date.parse(a.at) ? b : a
        )
        const body =
          request?.text ??
          `Something new waits in ${e.name}. Open ${s.name} to answer it.`
        const id = `studio-${key}`
        try {
          if (appNotifies) {
            notifyApp({ id, title, body })
            continue
          }
          showNotification(title, {
            body,
            tag: `${id}/${newest}/${e.waiting}`,
            onClick: () =>
              void navigate({
                to: "/studios/$id",
                params: { id: s.id },
                search: { next: request?.path ?? `/e/${e.id}` },
              }),
          })
        } catch {
          // Some browsers only show notifications from a service worker; Home shows the count.
        }
      }
  }, [studios, navigate])
}
