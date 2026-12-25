import type { ReactNode } from "react"
import { Link, useMatchRoute, useSearch } from "@tanstack/react-router"
import {
  ChatCircleIcon,
  DesktopTowerIcon,
  ListIcon,
  PlusIcon,
  TrayIcon,
} from "@phosphor-icons/react"
import { useTerminalOnly } from "@/components/terminal-only"
import { useKeyboardOpen } from "@/hooks/use-keyboard-open"
import { usePendingApprovals } from "@/hooks/use-pending-approvals"
import { $api } from "@/lib/api/client"
import { useStartNewChat } from "@/lib/new-chat"
import { offlineShort, useOffline } from "@/lib/offline/state"
import { cn } from "@/lib/utils"

/** A button of a bar for the thumb: an icon over its name, 56px high. */
export const thumbButton =
  "relative flex h-14 min-w-0 flex-col items-center justify-center gap-1 font-mono text-caption font-medium text-muted-foreground outline-none focus-visible:ring-2 focus-visible:ring-ring/50 focus-visible:ring-inset [&>svg]:size-5"
const thumbActive = "text-primary"

/**
 * The bar at the bottom of a phone (docs/frontend.md#on-a-phone): Home, the threads, a new
 * thread from anywhere, the computers, and More, the page with everything else. It makes way
 * where the page needs the height or has a bar of its own: in a thread, at a computer, and while
 * the keyboard is open. The strip under it keeps the page off a phone's home indicator.
 */
export function PhoneBar({ env }: { env: string }) {
  const matchRoute = useMatchRoute()
  const search = useSearch({ strict: false })
  const startNewChat = useStartNewChat(env)
  const typing = useKeyboardOpen()
  const offline = useOffline()
  const waiting = (usePendingApprovals().data ?? []).filter(
    (a) => a.environmentId === env
  ).length
  // A terminal-only teammate's page is its computer, whose tabs are its own bar.
  const route = useMatchRoute()({
    to: "/e/$env/teammates/$id",
    params: { env },
  })
  const teammates = $api.useQuery("get", "/api/environments/{env}/teammates", {
    params: { path: { env } },
  })
  // Without a computer there is no such bar, and this one stays.
  const { terminalOnly } = useTerminalOnly(
    env,
    (route && teammates.data?.find((t) => t.id === route.id)) || undefined
  )
  const sandboxes = $api.useQuery(
    "get",
    "/api/environments/{env}/sandboxes",
    { params: { path: { env } } },
    { enabled: terminalOnly }
  )
  const hasComputer =
    !!route && !!sandboxes.data?.some((s) => s.teammateId === route.id)
  if (typing) return null
  const atWork =
    !!search.thread ||
    (terminalOnly && hasComputer && !search.profile) ||
    (!!search.tab &&
      !search.fold &&
      !!matchRoute({ to: "/e/$env/teammates/$id", params: { env } })) ||
    !!matchRoute({ to: "/e/$env/sandboxes/$id", params: { env } })
  const at = (
    to: "/e/$env" | "/e/$env/chats" | "/e/$env/computers" | "/e/$env/more"
  ) => !!matchRoute({ to, params: { env } })
  // What isn't one of the others was opened from More.
  const onMore =
    !at("/e/$env") && !at("/e/$env/chats") && !at("/e/$env/computers")
  const page = (
    to: "/e/$env" | "/e/$env/chats" | "/e/$env/computers" | "/e/$env/more",
    label: string,
    icon: ReactNode,
    badge?: ReactNode
  ) => (
    <Link
      to={to}
      params={{ env }}
      aria-current={at(to) ? "page" : undefined}
      className={cn(
        thumbButton,
        (to === "/e/$env/more" ? onMore : at(to)) && thumbActive
      )}
    >
      {icon}
      {label}
      {badge}
    </Link>
  )
  return (
    <>
      {!atWork && (
        <nav
          aria-label="Main"
          className="grid shrink-0 grid-cols-5 items-center border-t bg-sidebar px-1 md:hidden"
        >
          {page(
            "/e/$env",
            "Home",
            <TrayIcon />,
            waiting > 0 && (
              <span className="absolute top-1 left-1/2 ml-2 grid h-4 min-w-4 place-items-center rounded-sm bg-(--st-waiting) px-1 font-mono text-meta leading-none font-semibold text-black">
                {waiting}
                <span className="sr-only"> waiting</span>
              </span>
            )
          )}
          {page("/e/$env/chats", "Threads", <ChatCircleIcon />)}
          <button
            type="button"
            aria-label="New thread"
            onClick={startNewChat}
            disabled={offline}
            title={offline ? offlineShort : undefined}
            className="grid size-11 place-items-center justify-self-center rounded-(--radius) bg-primary text-primary-foreground outline-none focus-visible:ring-2 focus-visible:ring-ring/50 disabled:opacity-50"
          >
            <PlusIcon className="size-5" weight="bold" />
          </button>
          {page("/e/$env/computers", "Computers", <DesktopTowerIcon />)}
          {page("/e/$env/more", "More", <ListIcon />)}
        </nav>
      )}
      <div
        aria-hidden
        className="h-[env(safe-area-inset-bottom)] shrink-0 bg-sidebar md:hidden"
      />
    </>
  )
}
