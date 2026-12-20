import { type ReactNode, useState } from "react"
import { useRouterState } from "@tanstack/react-router"
import { CloudSlashIcon } from "@phosphor-icons/react"
import { EmptyState } from "@/components/empty-state"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import { ask } from "@/lib/offline/connection"
import { offlineShort, useConnection, useOffline } from "@/lib/offline/state"
import { dated } from "@/lib/time"

/**
 * What a paired device shows while Studio doesn't answer (docs/design/remote-access.md, "Offline
 * on a device"): since when, that nothing can be changed, and which pages it has.
 */

/** Says under the top bar that the page is offline, and as of when it shows things. */
export function OfflineBanner() {
  const { offline, asOf } = useConnection()
  const [asking, setAsking] = useState(false)
  if (!offline) return null
  return (
    <div
      role="status"
      aria-label="Offline"
      className="flex shrink-0 items-center gap-2 border-b border-(--st-waiting)/40 bg-(--st-waiting)/10 px-3 py-1 text-xs"
    >
      <CloudSlashIcon
        aria-hidden
        className="size-4 shrink-0 text-(--st-waiting-fg)"
      />
      <span className="min-w-0 flex-1">
        <b className="font-medium">
          Offline: as of {dated(asOf ?? Date.now())}
        </b>
        <span className="text-muted-foreground max-sm:hidden">
          {" "}
          · You can read and write drafts. Anything else waits for Studio.
        </span>
      </span>
      <Button
        size="xs"
        variant="outline"
        disabled={asking}
        onClick={() => {
          setAsking(true)
          void ask().finally(() => setAsking(false))
        }}
      >
        {asking && <Spinner />}
        Try again
      </Button>
    </div>
  )
}

/** Turns off the controls in it while the page is offline, as their tooltip says. */
export function OfflineOff({
  children,
  off = true,
}: {
  children: ReactNode
  /** Whether being offline turns these off. */
  off?: boolean
}) {
  const disabled = useOffline() && off
  return (
    <fieldset
      role="presentation"
      disabled={disabled}
      title={disabled ? offlineShort : undefined}
      className="contents"
    >
      {children}
    </fieldset>
  )
}

/**
 * The pages made of what a device keeps, by their route, and whether being offline turns off all
 * their controls rather than the ones they say themselves (OfflineOff). The rest needs Studio.
 */
const keptPages = new Map<string, boolean>([
  ["/e/$env/", false],
  ["/e/$env/chats/", false],
  ["/e/$env/chats/$chat", true],
  ["/e/$env/computers", true],
  ["/e/$env/more", false],
  ["/e/$env/teammates/", true],
  ["/e/$env/teammates/$id", false],
])

/**
 * An environment's page. Offline, one this device keeps nothing of says so in its place. A page
 * that was open already stays as it is, with what may be half written in it, and its controls
 * turned off.
 */
export function OfflinePage({ children }: { children: ReactNode }) {
  const offline = useOffline()
  const { path, route, settings } = useRouterState({
    select: (s) => {
      const at = s.matches.at(-1)
      return {
        path: s.location.pathname,
        route: at?.routeId,
        settings: !!(at?.search as { profile?: string } | undefined)?.profile,
      }
    },
    structuralSharing: true,
  })
  const kept = !!route && keptPages.has(route) && !settings
  const off = !kept || keptPages.get(route)
  const [open, setOpen] = useState(path)
  if (!offline && open !== path) setOpen(path)
  if (offline && !kept && (settings || open !== path)) return <NeedsStudio />
  return <OfflineOff off={off}>{children}</OfflineOff>
}

/** Whether a part of a page that needs Studio opened without it, so it has nothing to show. */
export function useOpenedOffline(): boolean {
  const offline = useOffline()
  const [online, setOnline] = useState(!offline)
  if (!offline && !online) setOnline(true)
  return offline && !online
}

/** Stands in for what can't show offline. */
export function NeedsStudio({
  title = "This page needs Studio",
}: {
  title?: string
}) {
  return (
    <div className="grid min-h-0 flex-1 place-content-center p-4">
      <EmptyState icon={CloudSlashIcon} title={title}>
        Studio is offline, and this device keeps no copy of it. It shows once
        Studio is back.
      </EmptyState>
    </div>
  )
}
