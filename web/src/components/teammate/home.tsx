import { useRef, useState, type ReactNode } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { Link } from "@tanstack/react-router"
import { toast } from "sonner"
import {
  BellSlashIcon,
  BrainIcon,
  BrowserIcon,
  CaretDownIcon,
  ChatCircleDotsIcon,
  ChatCircleIcon,
  CheckCircleIcon,
  FolderIcon,
  ListChecksIcon,
  PlusIcon,
  PowerIcon,
  SparkleIcon,
  TerminalWindowIcon,
  type Icon,
} from "@phosphor-icons/react"
import { OfflineOff } from "@/components/offline"
import { TeammateApps } from "@/components/apps/apps-page"
import { BaseMark } from "@/components/base-dialog"
import { CreateSandboxDialog } from "@/components/create-sandbox-dialog"
import { phase, phaseDot } from "@/components/status-badge"
import {
  useSandboxLifecycle,
  useWakeOnType,
  wakeAction,
} from "@/components/sandbox-lifecycle"
import { StatusDot } from "@/components/status-dot"
import { NeedsYouList, useApprovalReview } from "@/components/needs-you"
import { BrowsingCard, useBrowsing } from "@/components/browser-browsing"
import { isGitApproval } from "@/components/git-review"
import { ComposerDock } from "@/components/chat/chat-thread"
import { Composer, type Prompt } from "@/components/chat/composer"
import { handFirstMessage } from "@/lib/first-message"
import {
  ModelPicker,
  runsOn,
  type ModelChoice,
} from "@/components/chat/model-picker"
import type { Effort } from "@/lib/effort"
import {
  activityDetail,
  presenceLabels,
  useActivity,
  type Presence,
} from "@/hooks/use-teammate-presence"
import { InTopBar } from "@/components/top-bar-slot"
import { PresenceDot } from "@/components/teammate-avatar"
import { RefusedAlone } from "@/components/refused-alone"
import { OnItsOwnLine } from "@/components/teammate-on-its-own"
import { Readiness } from "@/components/teammate-readiness"
import { Button } from "@/components/ui/button"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import { Spinner } from "@/components/ui/spinner"
import {
  $api,
  errorMessage,
  providerToFix,
  fetchClient,
  type Approval,
  type Sandbox,
  type Teammate,
} from "@/lib/api/client"
import type { components } from "@/lib/api/schema.gen"
import { useClaimApprovals } from "@/lib/approval-claims"
import { isBrowserAsk } from "@/lib/approval-kinds"
import { useChat, type Chat } from "@/lib/chats"
import type { ScreenTab } from "@/lib/computer"
import { agentTerminals, chatApprovals, chatStatus } from "@/lib/threads"
import { cn } from "@/lib/utils"
import { useNewThreadFocus } from "@/lib/new-thread"
import { clock } from "@/lib/time"
import { ago, ThreadInbox, type Turn } from "@/components/teammate/inbox"

type Event = components["schemas"]["TeammateEvent"]
type Mode = "message" | "task" | "teach"

const modes: Record<
  Mode,
  { label: string; icon: Icon; send: string; says: string }
> = {
  message: {
    label: "Thread",
    icon: ChatCircleDotsIcon,
    send: "Send",
    says: "A new thread with your message",
  },
  task: {
    label: "Task",
    icon: ListChecksIcon,
    send: "Add task",
    says: "Added to its tasks; it starts right away",
  },
  teach: {
    label: "Teach",
    icon: BrainIcon,
    send: "Remember",
    says: "A fact for its memory, no thread",
  },
}

export function time(iso: string) {
  return clock(iso)
}

/** The approvals that wait on this teammate: its computers', its chats', its memory's. */
export function teammateApprovals(
  list: Approval[],
  env: string,
  teammate: string,
  sandboxIds: Set<string>
) {
  return list.filter(
    (a) =>
      a.environmentId === env &&
      (a.teammate?.id === teammate ||
        a.memoryShare?.teammateId === teammate ||
        a.browserAction?.teammateId === teammate ||
        a.browserCredential?.teammateId === teammate ||
        a.browserControl?.teammateId === teammate ||
        (a.sandboxId !== undefined && sandboxIds.has(a.sandboxId)))
  )
}

/** Threads untouched for longer than this wait behind "N older threads". */
const recentDays = 14

type HomeProps = {
  env: string
  teammate: Teammate
  /** The teammate's chats: its threads. */
  chats: Chat[]
  computers: Sandbox[]
  /** The computer on the screen, where a new thread starts. */
  computer?: Sandbox
  waiting: Approval[]
  /** The changes to settings it suggested, which wait without blocking it. */
  suggested: Approval[]
  /** Whether the screen shows the browser, whose questions then show there. */
  watching: boolean
  /** The desk: the home narrowed to a panel beside the open computer. */
  compact?: boolean
  /** Whether the computers have loaded, so "no computer yet" is true. */
  loaded: boolean
  onThread: (chat: Chat) => void
  onProfile: (view: "tasks" | "memory" | "settings") => void
  onWatch: () => void
  /** Opens a push waiting for review on the screen's Changes. */
  onReview: (a: Approval) => void
  /** Opens one of its computers on the screen, on a tab and terminal session. */
  onOpenComputer: (c: Sandbox, tab?: ScreenTab, term?: string) => void
  /** The desk's home takes the page again, the computer folded to its rail. */
  onExpand: () => void
}

/**
 * The teammate's home (docs/design/teammate-computer.md): with the page to itself, what waits
 * for you and its threads as one list beside its computers; on the desk, the same in brief, as a
 * panel beside the computer.
 */
export function TeammateHome(props: HomeProps) {
  return props.compact ? <DeskHome {...props} /> : <FullHome {...props} />
}

/** The teammate's agents working in terminals of its computers with no chat behind it. */
function useAgentTerminals(env: string, computers: Sandbox[]) {
  const terminals = $api.useQuery("get", "/api/environments/{env}/terminals", {
    params: { path: { env } },
  })
  return agentTerminals(terminals.data, new Set(computers.map((c) => c.id)))
}

/** The teammate's timeline of the last two weeks, and each thread's requests in it. */
function useTimeline(env: string, id: string, running: boolean) {
  const timeline = $api.useQuery(
    "get",
    "/api/environments/{env}/teammates/{id}/timeline",
    { params: { path: { env, id } } },
    { refetchInterval: running ? 4000 : 30000 }
  )
  const events = timeline.data ?? []
  const turns = new Map<string, Turn[]>()
  for (const e of events) {
    if (!e.turn) continue
    turns.set(e.turn.chatId, [...(turns.get(e.turn.chatId) ?? []), e.turn])
  }
  return { timeline, events, turns }
}

/**
 * What waits for you above the threads, a box of cards each, in order: Needs you, then the
 * changes the teammate suggested (section 7 of docs/design/agent-work-and-review.md), which
 * neither notify nor hold it up.
 */
export type CardGroup = {
  key: string
  label: string
  approvals: Approval[]
  /** A line beside the label, at its end. */
  note?: ReactNode
  /** Suggested changes, outlined dashed. */
  suggested?: boolean
}

/** The Suggested group of a teammate's home. */
function suggestedGroup(name: string, approvals: Approval[]): CardGroup {
  return {
    key: "suggested",
    label: "Proposed",
    approvals,
    suggested: true,
    note: (
      <>
        <BellSlashIcon className="size-3 shrink-0" aria-hidden />
        <span className="min-w-0 truncate">
          No notification; {name} doesn&apos;t wait
        </span>
      </>
    ),
  }
}

/**
 * The home with the page to itself (docs/design/teammate-computer.md, and section 8 of
 * docs/design/agent-work-and-review.md). It opens with what waits for you, as cards that decide
 * in place, and what the teammate's browser does. Below are its threads as one list grouped by
 * what needs you (ThreadInbox), its computers each one click from its terminal, browser and
 * files, and what else it did lately: beside the threads on a wide page, the computers in a line
 * above them and the rest below on a narrow one. The composer at the bottom starts a new thread.
 */
function FullHome({
  env,
  teammate,
  chats,
  computers,
  computer,
  waiting,
  suggested,
  watching,
  loaded,
  onThread,
  onProfile,
  onWatch,
  onReview,
  onOpenComputer,
}: HomeProps) {
  const id = teammate.id
  // The thread at work the home follows as it streams: the latest to change of those that
  // nothing holds up.
  const running = chats
    .filter((c) => c.state === "running")
    .sort((a, b) => b.updatedAt.localeCompare(a.updatedAt))
  const followed = running.find((c) => chatApprovals(c, waiting).length === 0)
  const { timeline, events, turns } = useTimeline(env, id, running.length > 0)
  const live = useChat(env, followed?.id)
  const browsing = useBrowsing(env, id).now
  const browserWaiting = waiting.some((a) => isBrowserAsk(a, id))
  const shownWaiting = watching
    ? waiting.filter((a) => !isBrowserAsk(a, id))
    : waiting
  const cardGroups: CardGroup[] = [
    { key: "needs", label: "Needs you", approvals: shownWaiting },
    suggestedGroup(teammate.name, suggested),
  ]
  const [older, setOlder] = useState(false)

  // Threads that run or wait always show; finished ones of the last two weeks, or with none
  // the last few, until "N older threads".
  const cutoff = Date.now() - recentDays * 86400000
  const done = (c: Chat) =>
    c.state !== "running" &&
    c.state !== "terminal" &&
    chatApprovals(c, waiting).length === 0
  const finished = chats
    .filter(done)
    .sort((a, b) => b.updatedAt.localeCompare(a.updatedAt))
  const recent = finished.filter((c) => Date.parse(c.updatedAt) >= cutoff)
  const shownDone = older
    ? finished
    : recent.length > 0
      ? recent
      : finished.slice(0, 5)
  const shown = [...chats.filter((c) => !done(c)), ...shownDone]
  const hidden = chats.length - shown.length

  const inTerminals = useAgentTerminals(env, computers)
  const empty = timeline.data && chats.length === 0 && inTerminals.length === 0
  const count = chats.length + inTerminals.length

  return (
    <div className="@container flex min-h-0 flex-1 flex-col">
      <div className="min-h-0 flex-1 overflow-y-auto">
        <div className="mx-auto grid w-full max-w-5xl gap-4 px-4 pt-4 pb-6">
          <HomeStatus
            env={env}
            teammate={teammate}
            chats={chats}
            quiet={inTerminals.length > 0 || !!browsing}
          />
          <OnItsOwnLine env={env} teammate={teammate} />
          <RefusedAlone env={env} teammate={id} />
          {cardGroups.map(
            (g) =>
              g.approvals.length > 0 && (
                <Waiting key={g.key} group={g} onReview={onReview} />
              )
          )}
          {browsing && (
            <section
              aria-label="Now"
              className="rounded-(--radius) border border-l-3 border-l-(--st-running) bg-card px-3.5 py-3 shadow-xs"
            >
              <BrowsingCard
                env={env}
                teammate={teammate.id}
                name={teammate.name}
                waiting={browserWaiting}
                watching={watching}
                onWatch={onWatch}
                className="ml-0"
              />
            </section>
          )}
          <div className="grid items-start gap-4 @4xl:grid-cols-[minmax(0,1fr)_17rem] @4xl:grid-rows-[auto_1fr] @4xl:gap-x-6">
            <div className="grid min-w-0 gap-4 @4xl:col-start-2 @4xl:row-start-1">
              <aside
                aria-label={`${teammate.name}'s computers`}
                className="min-w-0"
              >
                <ComputerCards
                  env={env}
                  teammate={teammate}
                  computers={computers}
                  loaded={loaded}
                  onOpen={onOpenComputer}
                />
              </aside>
              <TeammateApps env={env} teammateId={id} name={teammate.name} />
            </div>
            <section
              aria-label={`Threads with ${teammate.name}`}
              className="grid min-w-0 gap-2 @4xl:col-start-1 @4xl:row-span-2 @4xl:row-start-1"
            >
              {timeline.isPending && <Spinner className="mx-auto my-6" />}
              {timeline.error && (
                <p role="alert" className="text-xs text-destructive">
                  {errorMessage(timeline.error)}
                </p>
              )}
              {empty && (
                <div className="mx-auto grid max-w-xs justify-items-center gap-2 py-6 text-center">
                  <ChatCircleIcon className="size-6 text-muted-foreground" />
                  <p className="text-sm font-medium">
                    This is where you and {teammate.name} talk.
                  </p>
                  <p className="text-xs text-muted-foreground">
                    {computer
                      ? `Ask ${teammate.name} something and it starts a thread here.`
                      : `Give ${teammate.name} a computer, then ask it something: each request starts a thread here.`}
                  </p>
                </div>
              )}
              {count > 0 && (
                <>
                  <h2 className="flex items-baseline gap-2 px-1 section-label text-muted-foreground">
                    Threads · {count}
                    <span className="ml-auto font-sans text-caption tracking-normal normal-case">
                      Newest first
                    </span>
                  </h2>
                  <ThreadInbox
                    env={env}
                    teammate={teammate}
                    chats={shown}
                    hidden={hidden}
                    terminals={inTerminals}
                    computers={computers}
                    waiting={waiting}
                    turns={turns}
                    live={live}
                    lines
                    onThread={onThread}
                    onOpenComputer={onOpenComputer}
                    more={
                      hidden > 0 && (
                        <Button
                          variant="ghost"
                          size="xs"
                          className="text-muted-foreground"
                          onClick={() => setOlder(true)}
                        >
                          {hidden} older {hidden === 1 ? "thread" : "threads"}
                        </Button>
                      )
                    }
                  />
                </>
              )}
            </section>
            <Lately
              env={env}
              events={events}
              onTasks={() => onProfile("tasks")}
            />
          </div>
        </div>
      </div>
      <NewThread
        env={env}
        teammate={teammate}
        computer={computer}
        computers={computers}
        onThread={onThread}
      />
    </div>
  )
}

/**
 * What the teammate does, in the top bar after its name: working on its chats, its agent at
 * work in a terminal, idle since when, or offline, and what keeps it from working. What waits
 * for you is Needs you's to say and the threads at work, its agents in terminals among them, are
 * the list's; while the list has an agent in a terminal or the Now card its browser, the line
 * leaves those to them.
 */
function HomeStatus({
  env,
  teammate,
  chats,
  quiet,
}: {
  env: string
  teammate: Teammate
  chats: Chat[]
  quiet: boolean
}) {
  const providers = $api.useQuery("get", "/api/environments/{env}/providers", {
    params: { path: { env } },
  })
  const activity = useActivity(env)(teammate.id)
  const running = chats.filter((c) => c.state === "running").length
  const presence: Presence =
    running > 0
      ? "working"
      : activity.presence === "waiting"
        ? "idle"
        : activity.presence
  const last = chats.reduce<string | undefined>(
    (m, c) => (!m || c.updatedAt > m ? c.updatedAt : m),
    undefined
  )
  const since =
    presence === "idle" &&
    last &&
    new Date(last).toDateString() === new Date().toDateString()
      ? ` since ${time(last)}`
      : ""
  const terminal = running > 0 || quiet ? undefined : activity.terminal
  const detail = terminal && activityDetail({ presence, terminal })
  const label =
    running > 0
      ? `working on ${running} ${running === 1 ? "chat" : "chats"}`
      : `${presenceLabels[presence].toLowerCase()}${since}`
  return (
    <InTopBar slot="status">
      <span
        role="group"
        aria-label={`${teammate.name} now`}
        className="flex min-w-0 items-center gap-1.5 text-xs text-muted-foreground"
      >
        <PresenceDot
          presence={presence}
          busy={activity.terminal?.state === "busy"}
        />
        <span className="min-w-0 truncate">
          {label}
          {terminal && detail && (
            <>
              {" · "}
              <Link
                to="/e/$env/teammates/$id"
                params={{ env, id: teammate.id }}
                search={(prev) => ({
                  ...prev,
                  tab: "terminal" as const,
                  term: terminal.name,
                  computer: terminal.sandboxId,
                })}
                className="text-foreground underline-offset-2 hover:underline"
              >
                {detail}
              </Link>
            </>
          )}
        </span>
        <Readiness
          env={env}
          teammate={teammate}
          provider={providers.data?.find((p) => p.id === teammate.providerId)}
          problemsOnly
        />
      </span>
    </InTopBar>
  )
}

/**
 * The teammate's computers: on a wide page as cards with their state and one click into the
 * terminal, browser or files; on a narrow one in a line of their names, each opening its
 * screen. While it has none, the offer to give it one.
 */
function ComputerCards({
  env,
  teammate,
  computers,
  loaded,
  onOpen,
}: {
  env: string
  teammate: Teammate
  computers: Sandbox[]
  loaded: boolean
  onOpen: (c: Sandbox, tab?: ScreenTab) => void
}) {
  const [giving, setGiving] = useState(false)
  const give = (
    <CreateSandboxDialog
      env={env}
      teammate={teammate.id}
      open={giving}
      onOpenChange={setGiving}
    />
  )
  if (!loaded) return null
  if (computers.length === 0)
    return (
      <section
        aria-label={`${teammate.name}'s computer`}
        className="grid justify-items-start gap-2 rounded-(--radius) border border-dashed px-3.5 py-3"
      >
        <p className="text-sm font-medium">
          {teammate.name} has no computer yet
        </p>
        <p className="text-xs/relaxed text-muted-foreground">
          Give it one to run code, use its browser and show you previews.
        </p>
        <OfflineOff>
          <Button size="sm" variant="outline" onClick={() => setGiving(true)}>
            <PlusIcon />
            Give {teammate.name} a computer
          </Button>
        </OfflineOff>
        {give}
      </section>
    )
  const byName = new Map(computers.map((c) => [c.id, c.name]))
  const another = (className: string, label?: ReactNode) => (
    <OfflineOff>
      <button
        type="button"
        aria-label={`Give ${teammate.name} another computer`}
        onClick={() => setGiving(true)}
        className={cn(
          "flex items-center gap-1.5 justify-self-start rounded-sm text-xs text-muted-foreground outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring/40 disabled:pointer-events-none disabled:opacity-50",
          className
        )}
      >
        <PlusIcon className="size-3.5" />
        {label}
      </button>
    </OfflineOff>
  )
  return (
    <>
      <div className="hidden gap-2 @4xl:grid">
        <span className="section-label text-muted-foreground">Computers</span>
        {computers.map((c) => (
          <ComputerCard
            key={c.id}
            env={env}
            computer={c}
            forkOf={c.forkOf ? byName.get(c.forkOf) : undefined}
            onOpen={(tab) => onOpen(c, tab)}
          />
        ))}
        {another("px-1", "Another computer")}
      </div>
      <div className="flex flex-wrap items-center gap-1.5 px-1 @4xl:hidden">
        <span className="mr-1 section-label text-muted-foreground @max-xl:hidden">
          Computers
        </span>
        {computers.map((c) => (
          <button
            key={c.id}
            type="button"
            aria-label={`Open ${c.name}`}
            onClick={() => onOpen(c)}
            className="inline-flex h-7 min-w-0 items-center gap-1.5 rounded-md border bg-card px-2 font-mono text-caption outline-none hover:bg-muted focus-visible:ring-2 focus-visible:ring-ring/40"
          >
            <StatusDot {...phaseDot(phase(c))} compact />
            <span className="truncate">{c.name}</span>
          </button>
        ))}
        {another("size-7 justify-center")}
      </div>
      {give}
    </>
  )
}

/**
 * One of the teammate's computers: its state, and one click into its terminal, browser or
 * files. What runs on it is its threads' to say, on their rows. One that is off leads with
 * Start (Resume when suspended), and its Terminal and Files start it too, then open on the
 * glass while it boots. Browser steps aside until it runs, to keep the card to three buttons;
 * the screen's own tab still opens it.
 */
function ComputerCard({
  env,
  computer: c,
  forkOf,
  className,
  onOpen,
}: {
  env: string
  computer: Sandbox
  /** The name of the computer it is a fork of, when that one is the teammate's too. */
  forkOf?: string
  className?: string
  onOpen: (tab?: ScreenTab) => void
}) {
  const { path, start, resume, phase: p } = useSandboxLifecycle(env, c)
  const action = wakeAction(c)
  // One that can't start by itself (a lost VM, disks in the old layout) opens on the glass,
  // which says why and offers the way out.
  const startable = !!action && !c.oldDiskLayout && c.status !== "absent"
  const mutation = action === "resume" ? resume : start
  const starting = p === "booting" || mutation.isPending
  const wake = () => {
    if (startable && !mutation.isPending) mutation.mutate(path)
  }
  const tabs = (
    [
      ["terminal", TerminalWindowIcon, "Terminal"],
      ["browser", BrowserIcon, "Browser"],
      ["files", FolderIcon, "Files"],
    ] as const
  ).filter(([tab]) => tab !== "browser" || !(startable || starting))
  return (
    <div
      data-testid="computer-card"
      className={cn(
        "grid min-w-0 gap-2 rounded-xl border bg-card px-3 py-2.5 shadow-xs",
        className
      )}
    >
      <span className="flex min-w-0 items-center gap-2">
        <StatusDot
          {...(starting ? phaseDot("booting") : phaseDot(p))}
          compact
        />
        <button
          type="button"
          title={`${c.name}: its details`}
          className="min-w-0 truncate rounded-sm font-mono text-sm font-medium underline-offset-2 outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring"
          onClick={() => onOpen("details")}
        >
          {c.name}
        </button>
        {c.forkDefaults && <BaseMark />}
        <span className="ml-auto shrink-0 text-caption text-muted-foreground">
          {starting ? "Starting…" : phaseDot(p).label}
        </span>
      </span>
      {(starting || forkOf || startable) && (
        <span className="min-w-0 truncate text-xs text-muted-foreground">
          {starting ? (
            "Its terminals open once it is up"
          ) : forkOf && !c.stopReason ? (
            <>
              A fork of <span className="font-mono">{forkOf}</span>
            </>
          ) : c.stopReason === "memory" ? (
            "Ended: this machine ran out of memory"
          ) : c.stopReason ? (
            "Stopped unexpectedly"
          ) : (
            "Its workspace, home and Docker images are kept"
          )}
        </span>
      )}
      <span className="flex flex-wrap gap-1">
        <OfflineOff>
          {(startable || starting) && (
            <Button
              size="xs"
              aria-label={
                starting
                  ? `${c.name} is starting`
                  : `${action === "resume" ? "Resume" : "Start"} ${c.name}`
              }
              disabled={starting}
              className="border-transparent bg-(--st-running) text-(--st-running-on) hover:bg-(--st-running)/90 disabled:opacity-70"
              onClick={wake}
            >
              {starting ? <Spinner /> : <PowerIcon />}
              {starting ? "Starting" : action === "resume" ? "Resume" : "Start"}
            </Button>
          )}
          {tabs.map(([tab, I, label]) => (
            <Button
              key={tab}
              size="xs"
              variant="outline"
              aria-label={`${label} of ${c.name}`}
              onClick={() => {
                wake()
                onOpen(tab)
              }}
            >
              <I />
              {label}
            </Button>
          ))}
        </OfflineOff>
      </span>
    </div>
  )
}

/** How many threads the desk lists before "All threads". */
const deskThreads = 8

/**
 * The home on the desk, narrowed to a panel beside the open computer: what waits, the threads
 * as the home's list in brief and the computers, and the composer. Expand gives it the page
 * again; Fold leaves the computer the page.
 */
function DeskHome({
  env,
  teammate,
  chats,
  computers,
  computer,
  waiting,
  suggested,
  watching,
  onThread,
  onReview,
  onOpenComputer,
  onExpand,
}: HomeProps) {
  const shownWaiting = watching
    ? waiting.filter((a) => !isBrowserAsk(a, teammate.id))
    : waiting
  const cardGroups: CardGroup[] = [
    { key: "needs", label: "Needs you", approvals: shownWaiting },
    suggestedGroup(teammate.name, suggested),
  ]
  const inTerminals = useAgentTerminals(env, computers)
  const running = chats.some((c) => c.state === "running")
  const { turns } = useTimeline(env, teammate.id, running)
  const sorted = [...chats].sort((a, b) =>
    b.updatedAt.localeCompare(a.updatedAt)
  )
  const status = (c: Chat) => chatStatus(c, chatApprovals(c, waiting).length)
  const live = sorted.filter(
    (c) => status(c) !== "done" && status(c) !== "ended"
  )
  const listed = [
    ...live,
    ...sorted
      .filter((c) => !live.includes(c))
      .slice(0, Math.max(0, deskThreads - live.length)),
  ]
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <header className="flex h-12 shrink-0 items-center gap-1 pr-1.5 pl-3">
        <h2 className="mr-1 font-heading text-sm font-semibold">
          {teammate.name}'s desk
        </h2>
      </header>
      <div className="grid min-h-0 flex-1 content-start gap-4 overflow-y-auto px-3 pb-3">
        <OnItsOwnLine env={env} teammate={teammate} />
        <RefusedAlone env={env} teammate={teammate.id} />
        {cardGroups.map(
          (g) =>
            g.approvals.length > 0 && (
              <Waiting key={g.key} group={g} onReview={onReview} />
            )
        )}
        <section aria-label="Threads" className="grid gap-2">
          <span className="px-1 section-label text-muted-foreground">
            Threads
          </span>
          {chats.length === 0 && inTerminals.length === 0 ? (
            <p className="px-1 text-xs text-muted-foreground">
              No threads yet. Ask {teammate.name} something below.
            </p>
          ) : (
            <ThreadInbox
              env={env}
              teammate={teammate}
              chats={listed}
              hidden={chats.length - listed.length}
              terminals={inTerminals}
              computers={computers}
              waiting={waiting}
              turns={turns}
              onThread={onThread}
              onOpenComputer={onOpenComputer}
              more={
                chats.length > listed.length && (
                  <Button
                    variant="ghost"
                    size="xs"
                    className="text-muted-foreground"
                    onClick={onExpand}
                  >
                    All {chats.length} threads
                  </Button>
                )
              }
            />
          )}
        </section>
        <section aria-label="Computers" className="grid gap-px">
          <span className="mb-1 px-1 section-label text-muted-foreground">
            Computers
          </span>
          {computers.map((c) => {
            const shown = c.id === computer?.id
            return (
              <button
                key={c.id}
                type="button"
                aria-current={shown || undefined}
                onClick={() => onOpenComputer(c)}
                className={cn(
                  "flex min-w-0 items-center gap-2 rounded-md px-2 py-1.5 text-left font-mono text-xs outline-none hover:bg-muted focus-visible:ring-2 focus-visible:ring-ring/40",
                  shown && "bg-muted font-semibold"
                )}
              >
                <StatusDot {...phaseDot(phase(c))} compact />
                <span className="min-w-0 flex-1 truncate">{c.name}</span>
                {c.forkDefaults && <BaseMark />}
                {shown && (
                  <span className="font-sans text-caption font-normal text-muted-foreground">
                    shown
                  </span>
                )}
              </button>
            )
          })}
        </section>
      </div>
      <NewThread
        env={env}
        teammate={teammate}
        computer={computer}
        computers={computers}
        onThread={onThread}
      />
    </div>
  )
}

/** How many of its other doings Lately shows before "N more". */
const latelyShown = 5

/**
 * What the teammate did besides its threads, newest first, a row each: facts it learned, with
 * Forget, tasks added and done, and its work in terminals.
 */
function Lately({
  env,
  events,
  onTasks,
}: {
  env: string
  events: Event[]
  onTasks: () => void
}) {
  const [all, setAll] = useState(false)
  const list = events
    .filter((e) => !e.turn)
    .sort((a, b) => b.at.localeCompare(a.at))
  if (list.length === 0) return null
  const shown = all ? list : list.slice(0, latelyShown)
  return (
    <section
      aria-label="Lately"
      className="grid min-w-0 gap-1 @4xl:col-start-2 @4xl:row-start-2"
    >
      <h2 className="px-1 section-label text-muted-foreground">
        Lately · {list.length}
      </h2>
      <div className="grid">
        {shown.map((e) => (
          <SmallEvent
            key={`${e.kind}-${e.fact?.id ?? e.task?.id ?? e.session?.id}-${e.task?.event ?? ""}`}
            env={env}
            event={e}
            onTasks={onTasks}
          />
        ))}
      </div>
      {list.length > shown.length && (
        <Button
          variant="ghost"
          size="xs"
          className="justify-self-start text-muted-foreground"
          onClick={() => setAll(true)}
        >
          {list.length - shown.length} more
        </Button>
      )}
    </section>
  )
}

/** What happened besides the threads: a fact learned, a task added or done, terminal work. */
function SmallEvent({
  env,
  event: e,
  onTasks,
}: {
  env: string
  event: Event
  onTasks: () => void
}) {
  if (e.fact) return <Learned env={env} at={e.at} fact={e.fact} />
  if (e.task) {
    const done = e.task.event === "done"
    const words = done
      ? "Finished a task: "
      : e.task.createdBy === "teammate"
        ? "Added a task for itself: "
        : "Task added: "
    return (
      <Row
        icon={done ? CheckCircleIcon : ListChecksIcon}
        at={e.at}
        title={`${words}${e.task.title}`}
      >
        <button
          type="button"
          onClick={onTasks}
          className="text-left hover:text-foreground"
        >
          {words}
          <span className="font-medium text-foreground">{e.task.title}</span>
        </button>
      </Row>
    )
  }
  if (e.session)
    return (
      <Row icon={TerminalWindowIcon} at={e.at} title={e.session.summary}>
        {e.session.summary}
      </Row>
    )
  return null
}

/** One row of Lately: its icon, its words cut to two lines (the whole in its title), when. */
function Row({
  icon: I,
  at,
  title,
  className,
  iconClassName,
  children,
  action,
}: {
  icon: Icon
  at: string
  title: string
  className?: string
  iconClassName?: string
  children: ReactNode
  action?: ReactNode
}) {
  return (
    <div
      title={title}
      className={cn(
        "group/row flex min-w-0 items-start gap-2 rounded-sm px-1 py-1 text-xs text-muted-foreground hover:bg-muted/40",
        className
      )}
    >
      <I className={cn("mt-px size-3.5 shrink-0", iconClassName)} />
      <span className="line-clamp-2 min-w-0 flex-1">{children}</span>
      {action}
      <span className="shrink-0 font-mono text-meta leading-4">{ago(at)}</span>
    </div>
  )
}

/** A fact the teammate learned, from you or from its own work; forget it in place. */
function Learned({
  env,
  at,
  fact,
}: {
  env: string
  at: string
  fact: NonNullable<Event["fact"]>
}) {
  const queryClient = useQueryClient()
  const [busy, setBusy] = useState(false)
  const forgotten = fact.status === "retracted"
  const forget = async () => {
    setBusy(true)
    const { error } = await fetchClient.POST(
      "/api/environments/{env}/memory/facts/{id}/retract",
      { params: { path: { env, id: fact.id } } }
    )
    setBusy(false)
    if (error) {
      toast.error(errorMessage(error))
      return
    }
    for (const path of [
      "/api/environments/{env}/teammates/{id}/timeline",
      "/api/environments/{env}/memory/facts",
    ])
      void queryClient.invalidateQueries({ queryKey: ["get", path] })
  }
  const words = `${
    forgotten
      ? "Forgot that "
      : fact.tier === "user"
        ? "Learned from you that "
        : "Learned that "
  }${fact.text.charAt(0).toLowerCase() + fact.text.slice(1)}`
  return (
    <Row
      icon={SparkleIcon}
      at={at}
      title={words}
      iconClassName="text-(--acc-memory)"
      className={cn(forgotten && "opacity-60")}
      action={
        !forgotten && (
          <OfflineOff>
            <Button
              size="xs"
              variant="ghost"
              className="-my-0.5 h-5 shrink-0 px-1.5 text-caption text-muted-foreground opacity-0 group-hover/row:opacity-100 focus-visible:opacity-100 any-pointer-coarse:opacity-100"
              disabled={busy}
              onClick={() => void forget()}
            >
              Forget
            </Button>
          </OfflineOff>
        )
      }
    >
      <span className={cn(forgotten && "line-through")}>{words}</span>
    </Row>
  )
}

/**
 * What waits for you on this teammate in one of its groups, as the Needs you rows of every page
 * (components/needs-you.tsx): a push opens on the screen's Changes, a memory conflict in a sheet,
 * and anything else answers in its row or opens there with all its choices. A row from a thread
 * names it.
 */
export function Waiting({
  group,
  onReview,
}: {
  group: CardGroup
  onReview: (a: Approval) => void
}) {
  const { approvals } = group
  useClaimApprovals(approvals.map((a) => a.id))
  const { sheet, review } = useApprovalReview()
  return (
    <section aria-label={group.label} className="grid gap-2">
      <div className="flex min-w-0 items-center gap-2 px-1">
        <h2 className="shrink-0 section-label text-muted-foreground">
          {group.label} · {approvals.length}
        </h2>
        {group.note && (
          // Its text truncates itself: a flex box's own ellipsis never shows.
          <span
            data-testid="group-note"
            className="ml-auto inline-flex min-w-0 items-center gap-1 text-caption text-muted-foreground"
          >
            {group.note}
          </span>
        )}
      </div>
      <NeedsYouList
        approvals={approvals}
        tips
        suggested={group.suggested}
        onReview={(a) => (isGitApproval(a) ? onReview(a) : review(a))}
      />
      {sheet}
    </section>
  )
}

/**
 * The home's composer: a message starts a new thread on the computer on the screen; a task is
 * added to the list and a thread starts on it; teaching writes a fact to memory, with no thread.
 * The three show side by side, the send button names what happens, and after teaching the
 * composer goes back to Thread, so the next message isn't a fact by mistake.
 */
function NewThread({
  env,
  teammate,
  computer: shown,
  computers,
  onThread,
}: {
  env: string
  teammate: Teammate
  /** The computer on the screen, where a new thread starts unless the user picks another. */
  computer?: Sandbox
  computers: Sandbox[]
  onThread: (chat: Chat) => void
}) {
  const box = useRef<HTMLDivElement>(null)
  useNewThreadFocus(teammate.id, box)
  const queryClient = useQueryClient()
  const [picked, setPicked] = useState<string>()
  const computer = computers.find((c) => c.id === picked) ?? shown
  // Typing a message or a task to a stopped computer starts it, and the thread waits for it.
  const wake = useWakeOnType(env, computer)
  const [mode, setMode] = useState<Mode>("message")
  const [problem, setProblem] = useState<string>()
  // The provider the problem asks to sign in to, or add a key to.
  const [fix, setFix] = useState<string>()
  // What a new thread starts on: "" for the teammate's default.
  const [model, setModel] = useState<ModelChoice>({ harnessId: "", model: "" })
  const [effort, setEffort] = useState<Effort | "">("")

  const refresh = () => {
    for (const path of [
      "/api/environments/{env}/teammates/{id}/timeline",
      "/api/environments/{env}/chats",
      "/api/environments/{env}/teammates/{id}/tasks",
      "/api/environments/{env}/memory/facts",
    ])
      void queryClient.invalidateQueries({ queryKey: ["get", path] })
  }

  // The thread opens at once and sends the message itself, so that it shows there while the
  // computer and the agent start.
  const start = async (body: Prompt) => {
    if (!computer)
      throw new Error(
        `${teammate.name} has no computer yet: give it one on the right.`
      )
    // The settings may have changed since it was picked.
    const on = runsOn(teammate).find((h) => h.id === model.harnessId)
    const { data, error } = await fetchClient.POST(
      "/api/environments/{env}/sandboxes/{id}/chats",
      {
        params: { path: { env, id: computer.id } },
        body: {
          harnessId: on?.id || undefined,
          model: on?.models.includes(model.model) ? model.model : undefined,
          effort: effort || undefined,
        },
      }
    )
    if (error) throw error
    handFirstMessage(data.id, { prompt: body, ready: wake.ready() })
    return data
  }

  const send = async (p: Prompt) => {
    setProblem(undefined)
    setFix(undefined)
    const text = p.text?.trim() ?? ""
    try {
      if (mode === "teach") {
        // A fact is text: the files would be lost on the way.
        if (p.attachments?.length) {
          setProblem(
            `${teammate.name}'s memory keeps text only. Remove the files, or send them in a thread or a task.`
          )
          return false
        }
        const { error } = await fetchClient.POST(
          "/api/environments/{env}/memory/facts",
          {
            params: { path: { env } },
            body: { scope: `teammate:${teammate.id}`, kind: "fact", text },
          }
        )
        if (error) throw error
        toast.success(`${teammate.name} will remember that`)
        refresh()
        setMode("message")
        return true
      }
      if (mode === "task") {
        const [first, ...rest] = text.split("\n")
        const title = first.slice(0, 200)
        const details = rest.join("\n").trim()
        const { error } = await fetchClient.POST(
          "/api/environments/{env}/teammates/{id}/tasks",
          {
            params: { path: { env, id: teammate.id } },
            body: { title, details: details || undefined },
          }
        )
        if (error) throw error
        // The thread's first message brings the files and mentions along.
        const chat = await start({
          text: `I added a task to your list: "${title}".${details ? `\n\n${details}` : ""}\n\nPlease work on it now: mark it in progress, and done when you finish.`,
          attachments: p.attachments,
          mentions: p.mentions,
        })
        refresh()
        onThread(chat)
        return true
      }
      const chat = await start(p)
      refresh()
      onThread(chat)
      return true
    } catch (err) {
      setProblem(errorMessage(err))
      setFix(providerToFix(err))
      return false
    }
  }

  const placeholder = {
    message: `Message ${teammate.name}…`,
    task: `Hand ${teammate.name} a task: the first line is its title`,
    teach: `A fact for ${teammate.name}'s memory, e.g. "the tests run with make test"`,
  }[mode]
  const where =
    mode === "teach"
      ? "No thread starts"
      : computer
        ? mode === "task"
          ? "Added to the tasks, then a new thread on"
          : "Starts a new thread on"
        : `${teammate.name} needs a computer first`
  // The computer is off and typing starts it: the line says so before it happens.
  const off =
    mode !== "teach" &&
    !!computer &&
    (wake.waking ||
      (!!wakeAction(computer) &&
        !computer.oldDiskLayout &&
        computer.status !== "absent"))
  const pick = mode !== "teach" && computer && (
    <DropdownMenu modal={false}>
      <DropdownMenuTrigger
        aria-label={`Computer: ${computer.name}`}
        disabled={computers.length < 2}
        className="inline-flex h-6 min-w-0 shrink items-center gap-1 rounded-md px-1 font-mono text-foreground enabled:hover:bg-muted data-popup-open:bg-muted"
      >
        <span className="truncate">{computer.name}</span>
        {computers.length > 1 && (
          <CaretDownIcon className="size-2.5 shrink-0 text-muted-foreground" />
        )}
      </DropdownMenuTrigger>
      <DropdownMenuContent side="top" align="start" className="w-56">
        {computers.map((c) => (
          <DropdownMenuItem key={c.id} onClick={() => setPicked(c.id)}>
            <StatusDot {...phaseDot(phase(c))} compact />
            <span className="min-w-0 flex-1 truncate font-mono">{c.name}</span>
            {c.id === shown?.id && (
              <span className="text-caption text-muted-foreground">shown</span>
            )}
          </DropdownMenuItem>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  )

  return (
    <ComposerDock ref={box} className="@container/composer max-w-5xl">
      <Composer
        onSend={send}
        error={problem}
        errorAction={
          fix && (
            <Link
              to="/e/$env/settings/providers"
              params={{ env }}
              search={{ signIn: fix }}
              className="font-medium underline underline-offset-2"
            >
              Fix it in AI providers
            </Link>
          )
        }
        placeholder={placeholder}
        draft={`teammate:${teammate.id}`}
        sendLabel={modes[mode].send}
        onInput={mode === "teach" ? undefined : wake.wake}
        attachments={mode !== "teach"}
        mentionsIn={
          mode === "message" && computer
            ? { env, sandbox: computer.id }
            : undefined
        }
        className={cn(
          "rounded-xl",
          mode === "teach" && "border-(--acc-memory)/60",
          mode === "task" && "border-(--acc-chat)/60"
        )}
        hint={
          <span className="flex min-w-0 items-center gap-1.5">
            <span
              role="group"
              aria-label="Mode"
              className="inline-flex h-6 shrink-0 items-center rounded-md border p-px"
            >
              {(Object.keys(modes) as Mode[]).map((m) => {
                const I = modes[m].icon
                return (
                  <button
                    key={m}
                    type="button"
                    aria-pressed={mode === m}
                    aria-label={modes[m].label}
                    title={modes[m].says}
                    onClick={() => setMode(m)}
                    className={cn(
                      "inline-flex h-full items-center gap-1 rounded-[calc(var(--radius-md)-2px)] px-1.5 hover:text-foreground",
                      mode === m && "bg-muted font-medium text-foreground",
                      mode === m && m === "teach" && "text-(--acc-memory)"
                    )}
                  >
                    <I className="size-3.5" />
                    <span className="@max-[30rem]/composer:hidden">
                      {modes[m].label}
                    </span>
                  </button>
                )
              })}
            </span>
            {mode !== "teach" && (
              <ModelPicker
                teammate={teammate}
                value={model}
                onChange={setModel}
                effort={effort}
                onEffort={setEffort}
              />
            )}
            {/* A narrow composer, as on the desk, says just "on" before the computer. */}
            <span
              className={cn("truncate", pick && "@max-[30rem]/composer:hidden")}
            >
              {where}
            </span>
            {pick && (
              <span className="hidden shrink-0 @max-[30rem]/composer:inline">
                on
              </span>
            )}
            {pick}
            {off && (
              <span className="shrink-0 truncate text-muted-foreground @max-[30rem]/composer:hidden">
                {wake.waking ? "· starting" : "· off, it starts as you type"}
              </span>
            )}
          </span>
        }
      />
    </ComposerDock>
  )
}
