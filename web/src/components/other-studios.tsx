import { useEffect, useRef } from "react"
import { Link, useNavigate } from "@tanstack/react-router"
import { CaretRightIcon, DesktopTowerIcon } from "@phosphor-icons/react"
import { StatusDot } from "@/components/status-dot"
import { $api } from "@/lib/api/client"
import { useConnected } from "@/lib/connected"
import { appNotifies, notifyApp } from "@/lib/desktop"
import { shouldNotifyStudio, showNotification } from "@/lib/notifications"
import { useOnDevice } from "@/lib/remote"
import {
  needYou,
  studioCounts,
  studioDot,
  studioHome,
  type Studio,
} from "@/lib/studios"
import { cn } from "@/lib/utils"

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
 * Home's line for each Studio on another computer (docs/design/connected-studios.md): what waits
 * and who works there. It opens that Studio's Home, where the requests are answered.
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
          </li>
        ))}
      </ul>
    </section>
  )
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
        const body = `Something new waits in ${e.name}. Open ${s.name} to answer it.`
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
                search: { next: `/e/${e.id}` },
              }),
          })
        } catch {
          // Some browsers only show notifications from a service worker; Home shows the count.
        }
      }
  }, [studios, navigate])
}
