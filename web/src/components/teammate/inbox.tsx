import {
  useId,
  type ComponentProps,
  type KeyboardEvent,
  type ReactNode,
} from "react"
import { toast } from "sonner"
import { ClockIcon, StopIcon, type Icon } from "@phosphor-icons/react"
import { OfflineOff } from "@/components/offline"
import { ChatContextMenu } from "@/components/chat/chat-actions"
import { toolKind } from "@/components/chat/tool-call-card"
import { ThreadDot } from "@/components/thread-status"
import { Button } from "@/components/ui/button"
import {
  errorMessage,
  fetchClient,
  type Approval,
  type Sandbox,
  type Teammate,
} from "@/lib/api/client"
import type { components } from "@/lib/api/schema.gen"
import { approvalKind } from "@/lib/approval-kinds"
import { hasNews, useChatsSeen } from "@/lib/chat-seen"
import { chatTitle, type Chat, type ChatItem, type useChat } from "@/lib/chats"
import type { ScreenTab } from "@/lib/computer"
import {
  chatApprovals,
  chatStatus,
  deskGroup,
  deskGroupLabels,
  deskGroups,
  type AgentTerminal,
  type DeskGroup,
  type ThreadStatus,
} from "@/lib/threads"
import { conversationName } from "@/lib/terminals"
import { clock } from "@/lib/time"
import { cn } from "@/lib/utils"

export type Turn = components["schemas"]["TeammateTurn"]

/**
 * A mark on a thread's row beside its last line, such as a job that runs in it or a reminder
 * (docs/design/agent-work-and-review.md, sections 2 and 5). Nothing sets one yet.
 */
export type RowBadge = {
  key: string
  /** As short as a row allows: "dev +2", "15:00". */
  label: string
  /** The badge in words, for its tooltip and screen readers. */
  title: string
  icon?: Icon
  /** A dot in the running colour before the label, for work that runs now. */
  running?: boolean
}

/** How long ago, as short as a row's corner wants it: now, 12m, 5h, Mon, Oct 3. */
export function ago(iso: string, now = Date.now()) {
  const minutes = Math.floor((now - Date.parse(iso)) / 60000)
  if (minutes < 1) return "now"
  if (minutes < 60) return `${minutes}m`
  if (minutes < 24 * 60) return `${Math.floor(minutes / 60)}h`
  const d = new Date(iso)
  if (minutes < 7 * 24 * 60)
    return d.toLocaleDateString(undefined, { weekday: "short" })
  return d.toLocaleDateString(undefined, { month: "short", day: "numeric" })
}

const askVerbs: Record<string, string> = {
  execute: "run",
  edit: "edit",
  delete: "delete",
  move: "move",
  fetch: "fetch",
  read: "read",
  search: "search",
}

/** What a thread waits for, in words: "Asks to run make test", or "Git push: fix → team/app". */
export function askWords(a: Approval) {
  const p = a.chatPermission
  if (!p) {
    const k = approvalKind(a)
    return `${k.title}: ${k.summary(a)}`
  }
  const verb = askVerbs[p.toolKind ?? ""]
  const t = p.title.trim()
  if (verb && t.toLowerCase().startsWith(`${verb} `))
    return `Asks to ${verb}${t.slice(verb.length)}`
  return verb ? `Asks to ${verb} ${t}` : `Asks before going on: ${t}`
}

/** A paragraph that isn't prose: a rule, a table, a list, a heading or a picture alone. */
const notProse =
  /^(?:[-*_]{3,}|\|[\s\S]*|(?:\s*(?:[-*+]|\d+[.)])\s.*(?:\n|$))+|#+\s.*|!\[[^\]]*\]\([^)]*\))$/

/**
 * Markdown down to one plain paragraph on one line, its `code` kept in mono: the last in prose,
 * which says where a thread stands, or with first the first. Without prose, the first of any.
 */
function Preview({ text, first = false }: { text: string; first?: boolean }) {
  const paras = text
    .replace(/```[\s\S]*?(```|$)/g, " ")
    .split(/\n\s*\n/)
    .map((p) => p.trim())
    .filter(Boolean)
  const prose = paras.filter((p) => !notProse.test(p))
  const para = (first ? prose.at(0) : prose.at(-1)) ?? paras.at(0) ?? ""
  const plain = para
    .replace(/^#+\s*/gm, "")
    .replace(/^\s*[-*+]\s+/gm, "")
    .replace(/!?\[([^\]]*)\]\([^)]*\)/g, "$1")
    .replace(/(\*\*|__)(.+?)\1/g, "$2")
    .replace(/\s+/g, " ")
  return (
    <>
      {plain.split("`").map((part, i) =>
        i % 2 === 1 ? (
          <code key={i} className="font-mono text-[0.95em]">
            {part}
          </code>
        ) : (
          part
        )
      )}
    </>
  )
}

const markers: Partial<Record<string, string>> = {
  stopped: "Stopped",
  interrupted: "Interrupted",
  error: "Something went wrong",
  limit: "Hit a limit",
}

/**
 * The teammate's threads as one list (docs/design/agent-work-and-review.md, section 8), grouped
 * by what needs you: **Needs you**, the threads an ask of theirs holds up; **Working**, the ones
 * that run, with its agents in terminals; **Earlier**, the rest. A row each, newest first: its
 * state, title, the computer it runs on when there are several, one line of where it stands and
 * how long ago it changed. A thread new since this browser last looked is in bold with a mark.
 * Right-click opens a thread's menu, and the arrow keys move between the rows. The home with the
 * page to itself opens the running thread it follows into its last lines.
 */
export function ThreadInbox({
  env,
  teammate,
  chats,
  hidden = 0,
  terminals,
  computers,
  waiting,
  turns,
  live,
  lines = false,
  badges,
  more,
  onThread,
  onOpenComputer,
}: {
  env: string
  teammate: Teammate
  /** The threads to list. */
  chats: Chat[]
  /** How many more finished threads there are, which Earlier counts and `more` reaches. */
  hidden?: number
  terminals: AgentTerminal[]
  computers: Sandbox[]
  /** What waits for you on the teammate; a thread's own asks among them hold it up. */
  waiting: Approval[]
  /** Each thread's requests of the last two weeks, oldest first, from the timeline. */
  turns: Map<string, Turn[]>
  /** The running thread the page follows, as it streams. */
  live?: ReturnType<typeof useChat>
  /** Open the followed thread's row into its last lines, where the list has the width. */
  lines?: boolean
  /** A thread's marks beside its last line (sections 2 and 5). */
  badges?: (chat: Chat) => RowBadge[]
  /** The list's foot: the way to the threads left out. */
  more?: ReactNode
  onThread: (chat: Chat) => void
  onOpenComputer: (c: Sandbox, tab?: ScreenTab, term?: string) => void
}) {
  const seen = useChatsSeen()
  const id = useId()
  const where = (sandbox: string) =>
    computers.length > 1
      ? computers.find((c) => c.id === sandbox)?.name
      : undefined
  type Entry = { group: DeskGroup; at: string; node: ReactNode }
  const entries: Entry[] = chats.map((chat) => {
    const asks = chatApprovals(chat, waiting)
    const status = chatStatus(chat, asks.length)
    const followed =
      live?.chat?.id === chat.id && chat.state === "running" ? live : undefined
    // Opened only while it works: an ask of its own is Needs you's card to show.
    const open =
      lines && status === "working" && followed && followed.items.length > 0
    return {
      group: deskGroup(status),
      at: chat.updatedAt,
      node: (
        <li key={chat.id} className="grid">
          <ChatContextMenu
            env={env}
            chat={chat}
            onTerminal={(term) => {
              const sb = computers.find((x) => x.id === chat.sandboxId)
              if (sb) onOpenComputer(sb, "terminal", term)
            }}
          >
            <InboxRow
              status={status}
              title={chatTitle(chat)}
              kind={
                chat.heartbeat
                  ? chat.quiet
                    ? "Quiet check-in"
                    : "Check-in"
                  : chat.taskId
                    ? chat.quiet
                      ? "Quiet run"
                      : "Scheduled"
                    : undefined
              }
              line={
                <RowLine
                  chat={chat}
                  asks={asks}
                  turns={turns.get(chat.id) ?? []}
                  live={followed}
                />
              }
              where={where(chat.sandboxId)}
              at={chat.updatedAt}
              news={hasNews(chat, seen)}
              badges={badges?.(chat)}
              open={!!open}
              onClick={() => onThread(chat)}
            />
          </ChatContextMenu>
          {open && (
            <LiveLines
              env={env}
              teammate={teammate}
              chat={chat}
              items={followed.items}
              onOpen={() => onThread(chat)}
            />
          )}
        </li>
      ),
    }
  })
  for (const t of terminals) {
    const c = computers.find((x) => x.id === t.sandboxId)
    if (!c) continue
    const at = new Date((t.activity ?? t.created) * 1000).toISOString()
    entries.push({
      group: "working",
      at,
      node: (
        <li key={`${t.sandboxId}-${t.name}`} className="grid">
          <InboxRow
            status="terminal"
            title={conversationName(t) ?? `${teammate.name} in a terminal`}
            line={
              <span className={cn(t.state === "working" && "shimmer")}>
                {t.state === "working"
                  ? `Working in ${t.program || "a terminal"}`
                  : `In ${t.program || "a terminal"}, idle`}
              </span>
            }
            where={where(c.id)}
            at={at}
            onClick={() => onOpenComputer(c, "terminal", t.name)}
          />
        </li>
      ),
    })
  }

  // Up and Down move between the rows, as in a list.
  const arrows = (e: KeyboardEvent<HTMLDivElement>) => {
    if (e.key !== "ArrowDown" && e.key !== "ArrowUp") return
    const row = (e.target as HTMLElement).closest("[data-inbox-row]")
    if (!row) return
    const rows = [
      ...e.currentTarget.querySelectorAll<HTMLElement>("[data-inbox-row]"),
    ]
    const i =
      rows.indexOf(row as HTMLElement) + (e.key === "ArrowDown" ? 1 : -1)
    if (i < 0 || i >= rows.length) return
    e.preventDefault()
    rows[i].focus()
  }

  return (
    <div
      onKeyDown={arrows}
      className="@container/inbox min-w-0 overflow-hidden rounded-(--radius) border bg-card"
    >
      {deskGroups.map((g) => {
        const rows = entries
          .filter((e) => e.group === g)
          .sort((a, b) => b.at.localeCompare(a.at))
        const count = rows.length + (g === "earlier" ? hidden : 0)
        if (count === 0) return null
        return (
          <div
            key={g}
            role="group"
            aria-labelledby={`${id}-${g}`}
            className="border-t first:border-t-0"
          >
            <h3
              id={`${id}-${g}`}
              className="px-3 pt-2.5 pb-1.5 section-label text-muted-foreground"
            >
              {deskGroupLabels[g]} · {count}
            </h3>
            <ul className="grid divide-y border-t">
              {rows.map((r) => r.node)}
            </ul>
          </div>
        )
      })}
      {more && <div className="border-t px-1.5 py-1">{more}</div>}
    </div>
  )
}

/**
 * One thread on a row: on a narrow list its title and time over its line, on a wide one all
 * on one line. The rest of its props go to its button, such as a context menu's trigger.
 */
function InboxRow({
  status,
  title,
  kind,
  line,
  where,
  at,
  news = false,
  badges = [],
  open = false,
  onClick,
  ...props
}: {
  status: ThreadStatus
  title: string
  /** A check-in or a scheduled run, which the clock after the title marks. */
  kind?: string
  line: ReactNode
  where?: string
  at: string
  news?: boolean
  badges?: RowBadge[]
  /** Its last lines show under it. */
  open?: boolean
  onClick: () => void
} & Omit<ComponentProps<"button">, "title" | "onClick">) {
  return (
    <button
      type="button"
      data-inbox-row
      {...props}
      onClick={onClick}
      className={cn(
        "grid w-full min-w-0 grid-cols-[0.75rem_minmax(0,1fr)_auto_0.375rem] items-center gap-x-2.5 gap-y-0.5 px-3 py-2 text-left outline-none hover:bg-muted/50 focus-visible:bg-muted/50 focus-visible:ring-2 focus-visible:ring-ring/50 focus-visible:ring-inset",
        "@xl/inbox:min-h-9 @xl/inbox:grid-cols-[0.75rem_fit-content(46%)_minmax(0,1fr)_auto_auto_0.375rem] @xl/inbox:py-1.5",
        open && "@xl/inbox:bg-muted/60"
      )}
    >
      <span className="col-start-1 row-start-1 flex justify-center">
        <ThreadDot status={status} />
      </span>
      <span className="col-start-2 row-start-1 flex min-w-0 items-center gap-1.5 text-title">
        <span className={cn("truncate", news && "font-semibold")}>{title}</span>
        {kind && (
          <span title={kind} className="shrink-0 text-muted-foreground">
            <ClockIcon aria-hidden className="size-3.5" />
            <span className="sr-only">, {kind.toLowerCase()}</span>
          </span>
        )}
      </span>
      <span className="col-span-2 col-start-2 row-start-2 min-w-0 truncate text-xs text-muted-foreground empty:hidden @xl/inbox:col-span-1 @xl/inbox:col-start-3 @xl/inbox:row-start-1">
        {line}
      </span>
      {(badges.length > 0 || where) && (
        <span
          className={cn(
            "col-span-2 col-start-2 row-start-3 flex min-w-0 items-center gap-1.5 @xl/inbox:col-span-1 @xl/inbox:col-start-4 @xl/inbox:row-start-1",
            badges.length === 0 && "@max-xl/inbox:hidden"
          )}
        >
          {badges.map((b) => (
            <span
              key={b.key}
              title={b.title}
              className="inline-flex h-4.5 shrink-0 items-center gap-1 rounded-sm border px-1.5 font-mono text-meta whitespace-nowrap"
            >
              {b.running && (
                <span className="size-1.5 rounded-full bg-(--st-running)" />
              )}
              {b.icon && (
                <b.icon aria-hidden className="size-3 text-muted-foreground" />
              )}
              <span aria-hidden>{b.label}</span>
              <span className="sr-only">{b.title}</span>
            </span>
          ))}
          {where && (
            <span className="max-w-32 truncate font-mono text-caption text-muted-foreground @max-xl/inbox:hidden">
              {where}
            </span>
          )}
        </span>
      )}
      <span
        className={cn(
          "col-start-3 row-start-1 min-w-7 text-right font-mono text-caption text-muted-foreground @xl/inbox:col-start-5",
          news && "text-foreground"
        )}
      >
        {ago(at)}
      </span>
      <span className="col-start-4 row-start-1 flex justify-end @xl/inbox:col-start-6">
        {news && (
          <span
            title="New since you last looked"
            className="size-1.5 rounded-full bg-primary"
          />
        )}
      </span>
    </button>
  )
}

/**
 * A thread's line on its row: what it asks you, else what it does now, else how it ended and
 * the last thing said in it.
 */
function RowLine({
  chat,
  asks,
  turns,
  live,
}: {
  chat: Chat
  asks: Approval[]
  turns: Turn[]
  live?: ReturnType<typeof useChat>
}) {
  if (asks.length > 0)
    return (
      <span className="font-medium text-(--st-waiting-fg)">
        {askWords(asks[0])}
        {asks.length > 1 && ` · ${asks.length - 1} more`}
      </span>
    )
  const last = turns.at(-1)
  const answer =
    (live
      ? [...live.items]
          .reverse()
          .find((i) => i.kind === "agent" && i.text?.text)?.text?.text
      : undefined) ?? last?.answer
  // Before an answer, the request: from its start rather than its end.
  const asked = !answer ? last?.prompt : undefined
  if (chat.state === "running") {
    // The tool at work: the followed thread's from its stream, another's from the timeline.
    const tool = live
      ? [...live.items].reverse().find((i) => i.kind === "tool")?.tool?.title
      : [...(last?.tools ?? [])]
          .reverse()
          .find((t) => t.status === "in_progress" || t.status === "pending")
          ?.title
    return <span className="shimmer">{tool ? `${tool}…` : "Working…"}</span>
  }
  const ended = last?.marker
    ? (last.markerText ?? markers[last.marker] ?? last.marker)
    : chat.state === "terminal"
      ? "In the terminal"
      : chat.state === "orphaned"
        ? "Ended"
        : undefined
  return (
    <>
      {ended && (
        <span className={cn(last?.marker && "text-destructive")}>{ended}</span>
      )}
      {ended && (answer || asked) && " · "}
      {answer ? (
        <Preview text={answer} />
      ) : (
        asked && <Preview text={asked} first />
      )}
    </>
  )
}

/** How many of the followed thread's last messages and steps open under its row. */
const liveLines = 4

/**
 * The running thread the home follows, opened under its row: its last messages and steps, each
 * with its time, and Open thread and Stop.
 */
function LiveLines({
  env,
  teammate,
  chat,
  items,
  onOpen,
}: {
  env: string
  teammate: Teammate
  chat: Chat
  items: ChatItem[]
  onOpen: () => void
}) {
  const shown = items
    .filter(
      (i) =>
        (i.kind === "user" && i.user?.text) ||
        (i.kind === "agent" && i.text?.text) ||
        (i.kind === "tool" && i.tool)
    )
    .slice(-liveLines)
  const stop = () =>
    void fetchClient
      .POST("/api/environments/{env}/chats/{chat}/cancel", {
        params: { path: { env, chat: chat.id } },
      })
      .then((res) => {
        if (res.error) toast.error(errorMessage(res.error))
      })
  return (
    <div
      role="group"
      aria-label={`${chatTitle(chat)}, its last lines`}
      className="grid gap-0.5 border-t border-dashed bg-muted/30 py-2 pr-3 pl-[2.125rem] text-xs @max-xl/inbox:hidden"
    >
      {shown.map((i) => (
        <LiveLine key={i.id} item={i} name={teammate.name} />
      ))}
      <span className="flex gap-1.5 pt-1.5 pl-[7.75rem]">
        <Button size="xs" variant="outline" onClick={onOpen}>
          Open thread
        </Button>
        <OfflineOff>
          <Button size="xs" variant="outline" onClick={stop}>
            <StopIcon weight="fill" />
            Stop
          </Button>
        </OfflineOff>
      </span>
    </div>
  )
}

function LiveLine({ item: i, name }: { item: ChatItem; name: string }) {
  const tool = i.tool
  const K = tool && toolKind(tool.kind).icon
  const running = tool?.status === "in_progress" || tool?.status === "pending"
  return (
    <div className="grid grid-cols-[3.75rem_3rem_minmax(0,1fr)] items-baseline gap-x-2 leading-relaxed">
      <span className="font-mono text-meta text-muted-foreground">
        {clock(i.updatedAt)}
      </span>
      <span className="truncate font-mono text-caption text-muted-foreground">
        {K ? (
          <K aria-hidden className="inline size-3.5 align-[-0.15em]" />
        ) : i.kind === "user" && !i.user?.next ? (
          "You"
        ) : (
          name
        )}
      </span>
      <span
        className={cn(
          "min-w-0",
          tool ? "truncate" : "line-clamp-2",
          tool && (running ? "shimmer" : "text-muted-foreground")
        )}
      >
        {tool ? (
          tool.title
        ) : (
          <Preview
            text={(i.kind === "user" ? i.user?.text : i.text?.text) ?? ""}
            first={i.kind === "user"}
          />
        )}
      </span>
    </div>
  )
}
