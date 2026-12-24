import {
  ChatCircleIcon,
  DotsThreeIcon,
  ImageIcon,
  type Icon,
} from "@phosphor-icons/react"
import { tabMeta } from "@/components/computer/tab-meta"
import { useScreenTabs } from "@/components/computer/use-screen-tabs"
import { thumbButton } from "@/components/phone-bar"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import { useKeyboardOpen } from "@/hooks/use-keyboard-open"
import type { Sandbox, Teammate } from "@/lib/api/client"
import type { ScreenTab } from "@/lib/computer"
import { cn } from "@/lib/utils"

/** The tabs with a button of their own, in order; the others are under More. */
const main: ScreenTab[] = ["changes", "browser", "terminal", "files"]
/** Where the terminal is the page, it comes first. */
const terminalFirst: ScreenTab[] = ["terminal", "browser", "files", "changes"]

/**
 * A thread's bar on a narrow screen (docs/frontend.md#on-a-phone): the chat and the computer's
 * tabs at the thumb, in place of the rail beside the chat and the bezel's tabs. It makes way
 * for the keyboard. A terminal-only teammate's page has the same bar, with the pictures of its
 * terminal in place of the chat.
 */
export function ThreadDock({
  env,
  teammate,
  computer,
  tab: asked,
  open,
  onChat,
  pictures,
  onTab,
}: {
  env: string
  teammate: Teammate
  computer: Sandbox
  tab?: ScreenTab
  /** Whether the computer covers the chat. */
  open: boolean
  onChat?: () => void
  /** The terminal's pictures: how many, and whether something else there needs the user. */
  pictures?: { count: number; dot: boolean; open: boolean; onOpen: () => void }
  onTab: (tab: ScreenTab) => void
}) {
  const { shown, tab, counts, dots } = useScreenTabs(
    env,
    computer,
    teammate,
    asked,
    false
  )
  if (useKeyboardOpen()) return null
  const own = onChat ? main : terminalFirst
  const items = own.filter((t) => shown.includes(t))
  const rest = shown.filter((t) => !own.includes(t))
  const restOpen = open && rest.includes(tab)
  const button = (on: boolean) =>
    cn(thumbButton, on && "bg-accent text-foreground")
  return (
    <nav
      aria-label={onChat ? "This thread" : "What to show"}
      className="flex shrink-0 items-stretch border-t bg-sidebar *:flex-1"
    >
      {onChat && (
        <button
          type="button"
          aria-pressed={!open}
          className={button(!open)}
          onClick={() => open && onChat()}
        >
          <ChatCircleIcon />
          Chat
        </button>
      )}
      {items.map((t) => {
        const M = tabMeta[t]
        const changed = t === "changes" ? (counts.changes ?? 0) : 0
        const on = open && tab === t
        return (
          <button
            key={t}
            type="button"
            aria-pressed={on}
            aria-label={changed ? `${M.label}, ${changed} changed` : M.label}
            className={button(on)}
            onClick={() => !on && onTab(t)}
          >
            <Marked icon={M.icon} count={changed} dot={dots[t]} />
            {M.label}
          </button>
        )
      })}
      {pictures && (
        <button
          type="button"
          aria-haspopup="dialog"
          aria-expanded={pictures.open}
          aria-label={
            pictures.count ? `Pictures, ${pictures.count}` : "Pictures"
          }
          className={button(pictures.open)}
          onClick={pictures.onOpen}
        >
          <Marked icon={ImageIcon} count={pictures.count} dot={pictures.dot} />
          Pictures
        </button>
      )}
      {rest.length > 0 && (
        <DropdownMenu>
          <DropdownMenuTrigger
            render={<button type="button" className={button(restOpen)} />}
          >
            <Marked
              icon={restOpen ? tabMeta[tab].icon : DotsThreeIcon}
              dot={rest.some((t) => dots[t])}
            />
            {restOpen ? tabMeta[tab].label : "More"}
          </DropdownMenuTrigger>
          <DropdownMenuContent side="top" align="end">
            {rest.map((t) => {
              const M = tabMeta[t]
              return (
                <DropdownMenuItem key={t} onClick={() => onTab(t)}>
                  <M.icon />
                  {M.label}
                </DropdownMenuItem>
              )
            })}
          </DropdownMenuContent>
        </DropdownMenu>
      )}
    </nav>
  )
}

/** A tab's icon with what it counts, or a dot where it needs the user. */
function Marked({
  icon: I,
  count = 0,
  dot,
}: {
  icon: Icon
  count?: number
  dot?: boolean
}) {
  return (
    <span className="relative [&>svg]:size-5">
      <I />
      {dot ? (
        <span
          aria-label="needs you"
          className="absolute -top-0.5 -right-1.5 size-2 rounded-full bg-(--st-waiting)"
        />
      ) : (
        count > 0 && (
          <span className="absolute -top-1.5 left-3.5 rounded-sm border bg-sidebar px-0.5 text-meta leading-3">
            {count > 99 ? "99+" : count}
          </span>
        )
      )}
    </span>
  )
}
