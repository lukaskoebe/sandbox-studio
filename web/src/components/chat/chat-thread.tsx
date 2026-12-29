import {
  Fragment,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
  type Ref,
} from "react"
import { useQueryClient } from "@tanstack/react-query"
import { Link } from "@tanstack/react-router"
import { toast } from "sonner"
import {
  ArrowUpIcon,
  ChatCircleDotsIcon,
  TerminalWindowIcon,
} from "@phosphor-icons/react"
import {
  ChatItemView,
  SendingMessage,
  turnUsage,
} from "@/components/chat/chat-items"
import { BackgroundWork } from "@/components/chat/background-work"
import { Composer, type Prompt } from "@/components/chat/composer"
import { OpenWorkspaceFile, PreviewSandbox } from "@/components/chat/markdown"
import {
  ModelPicker,
  runsOn,
  type ModelChoice,
} from "@/components/chat/model-picker"
import type { Effort } from "@/lib/effort"
import {
  ContextMeter,
  latestContext,
  type ContextUse,
} from "@/components/chat/context-meter"
import { PlanCard } from "@/components/chat/plan-card"
import { ScrollButtons } from "@/components/chat/scroll-buttons"
import { StepRun } from "@/components/chat/step-run"
import { RunStart } from "@/components/chat/run-start"
import { foldSteps, type Entry } from "@/components/chat/step-runs"
import { ToolCallCard, toolPicture } from "@/components/chat/tool-call-card"
import { OfflineOff } from "@/components/offline"
import { QueuedPrompts } from "@/components/chat/queued-prompts"
import { TurnFooter } from "@/components/chat/turn-footer"
import { ArtifactCards } from "@/components/artifacts/card"
import { artifactsPath, useArtifacts } from "@/components/artifacts/panel"
import { ChatReminder } from "@/components/reminders"
import {
  SandboxStateBanner,
  useWakeOnType,
} from "@/components/sandbox-lifecycle"
import { Button } from "@/components/ui/button"
import {
  Empty,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from "@/components/ui/empty"
import {
  MessageScroller,
  MessageScrollerContent,
  MessageScrollerItem,
  useMessageScroller,
  MessageScrollerProvider,
  MessageScrollerViewport,
} from "@/components/ui/message-scroller"
import { Spinner } from "@/components/ui/spinner"
import {
  $api,
  errorMessage,
  fetchClient,
  type Harness,
  type Teammate,
} from "@/lib/api/client"
import {
  changeCount,
  type Chat,
  type ChatItem,
  type ChatTurn,
  type QueuedPrompt,
  type useChat,
  isOwnMessage,
} from "@/lib/chats"
import { holdPlace, releasePlace } from "@/lib/hold-place"
import { useChatStepsSetting } from "@/lib/chat-steps-setting"
import { newThreadWith } from "@/lib/new-thread"
import { usePreviewSetting } from "@/lib/preview-setting"
import {
  firstMessageDone,
  lostFirstMessage,
  takeFirstMessage,
} from "@/lib/first-message"
import type { Artifact } from "@/lib/artifacts"
import { useOffline } from "@/lib/offline/state"
import { harnessLabels } from "@/lib/teammates"
import { plural } from "@/lib/approval-kinds"
import { findText, useFindView } from "@/lib/find"
import { cn } from "@/lib/utils"

/**
 * A request's name in lists and dialogs: the start of its message, from its header or, for a
 * turn the stream brought, its items. A turn the agent started on its own has no message.
 */
export function requestLabel(items: ChatItem[], t: ChatTurn) {
  const turnItems = items.filter((i) => i.turnId === t.id)
  const text = (
    t.prompt ?? turnItems.find((i) => i.kind === "user")?.user?.text
  )?.trim()
  if (!text) {
    if (t.origin === "terminal") return "In the terminal"
    return turnItems.length > 0 && !turnItems.some((i) => i.kind === "user")
      ? "On its own"
      : "A message"
  }
  return text.length > 60 ? `${text.slice(0, 60)}…` : text
}

/**
 * A chat's messages and composer, from the log of useChat: a thread on the teammate's page, or
 * the chat page of one the list doesn't know.
 */
export function ChatThread({
  env,
  chat,
  log,
  onShowChanges,
  onOpenFile,
  onOpenArtifact,
}: {
  env: string
  chat: Chat
  log: ReturnType<typeof useChat>
  /** Shows a request's changes, at one of its files when given. */
  onShowChanges: (turnId: string, file?: string) => void
  /** Opens a file a message mentions beside the chat; without, mentions link to the sandbox. */
  onOpenFile?: (path: string) => void
  /** Opens an artifact of the chat at a version beside it. */
  onOpenArtifact?: (path: string, version: string) => void
}) {
  const teammates = $api.useQuery("get", "/api/environments/{env}/teammates", {
    params: { path: { env } },
  })
  const teammate = teammates.data?.find((t) => t.id === chat.teammateId)
  const teammateName = teammate?.name ?? "Teammate"
  // The artifacts the chat's turns pushed, read again as each turn ends: its push or the
  // rescue of its work to wip/ is in the Studio repository by then, or a moment after.
  const artifacts = useArtifacts(
    env,
    chat.teammateId,
    chat.id,
    !!teammate?.studioRepo
  )
  const ended = log.turns.filter((t) => t.endedAt).length
  const queryClient = useQueryClient()
  const enabled = !!teammate?.studioRepo
  useEffect(() => {
    if (!enabled) return
    // The Artifacts tab's list of all of them too, which may be open beside the chat.
    const again = () =>
      void queryClient.invalidateQueries({ queryKey: ["get", artifactsPath] })
    again()
    const t = setTimeout(again, 3000)
    return () => clearTimeout(t)
  }, [ended, enabled, queryClient])
  return (
    <ChatLog
      env={env}
      chat={chat}
      items={log.items}
      turns={log.turns}
      queued={log.queued}
      teammateName={teammateName}
      label={(t) => requestLabel(log.items, t)}
      onShowChanges={onShowChanges}
      onOpenFile={onOpenFile}
      artifacts={artifacts.data?.artifacts}
      onOpenArtifact={onOpenArtifact}
      earlier={log.earlier}
      loadingEarlier={log.loadingEarlier}
      onLoadEarlier={log.loadEarlier}
    />
  )
}

function ChatLog({
  env,
  chat,
  items,
  turns,
  queued,
  teammateName,
  label,
  onShowChanges,
  onOpenFile,
  artifacts,
  onOpenArtifact,
  earlier,
  loadingEarlier,
  onLoadEarlier,
}: {
  env: string
  chat: Chat
  items: ChatItem[]
  turns: ChatTurn[]
  queued: QueuedPrompt[]
  teammateName: string
  label: (t: ChatTurn) => string
  onShowChanges: (turnId: string, file?: string) => void
  onOpenFile?: (path: string) => void
  /** The chat's artifacts: each turn that made a version of one shows its card. */
  artifacts?: Artifact[]
  onOpenArtifact?: (path: string, version: string) => void
  /** The turns whose items aren't loaded yet. */
  earlier: ChatTurn[]
  loadingEarlier: boolean
  onLoadEarlier: () => Promise<void>
}) {
  const turnById = useMemo(() => new Map(turns.map((t) => [t.id, t])), [turns])
  // The turns that ran on another agent or model than the one before them.
  const switchedTo = new Map<string, { model?: string; harness?: string }>()
  turns.forEach((t, i) => {
    const before = turns.at(i - 1)
    if (i === 0 || !before) return
    if (before.harness && t.harness && t.harness !== before.harness)
      switchedTo.set(t.id, { model: t.model, harness: t.harness })
    else if (before.model && t.model && t.model !== before.model)
      switchedTo.set(t.id, { model: t.model })
  })
  // Offline, a turn that ran may be over by now: nothing shows as still going on.
  const offline = useOffline()
  const running = chat.state === "running" && !offline
  // The turn still underway, if any: its last item is the one still being written,
  // and its latest plan stays pinned above the composer.
  const open = running
    ? [...turns].reverse().find((t) => !t.endedAt)
    : undefined
  const openItems = open ? items.filter((i) => i.turnId === open.id) : []
  const liveId = openItems.at(-1)?.id
  // Between a message and the agent's next step (its first, its next tool call), nothing else
  // shows the turn goes on: the steps before the message have folded as done.
  const last = openItems.at(-1)
  const between = last?.kind === "user" || last?.kind === "agent"
  const pinned = [...openItems].reverse().find((i) => i.kind === "plan")

  // The steps between the agent's messages fold into a row each, unless every step is to
  // show. A row the user opened or closed stays so; otherwise it is open while it works.
  const { every } = useChatStepsSetting()
  const entries = useMemo<Entry[]>(
    () =>
      every
        ? items.map((item) => ({ kind: "item", item }))
        : foldSteps(items, turnById, open?.id),
    [every, items, turnById, open?.id]
  )
  const [opened, setOpened] = useState<Record<string, boolean>>({})
  // Ctrl+F looks in the turns that are loaded, and offers to load the rest.
  const thread = useRef<HTMLDivElement>(null)
  useFindView(thread, {
    ...findText("Find in chat"),
    more: () =>
      earlier.length > 0 && !offline
        ? {
            label: `${plural(earlier.length, "earlier turn")} not loaded`,
            load: onLoadEarlier,
          }
        : undefined,
  })
  // A task's thread: each run starts with its divider, and a quiet run folds to it.
  const runs = useMemo(() => runTurns(items), [items])
  const [openRuns, setOpenRuns] = useState<Record<string, boolean>>({})
  const foldedRun = (turnId: string) => {
    const run = runs.byTurn.get(turnId)
    return !!run && runs.quiet.has(run) && !openRuns[run]
  }

  // The message being sent shows until the log has it as a message or a queued prompt.
  const users = items.filter((i) => i.kind === "user").length
  const [sending, setSending] = useState<Sending>()
  if (sending && (users > sending.users || queued.length > sending.queued))
    setSending(undefined)
  const onSending = (p: Prompt | undefined) =>
    setSending(
      p && {
        prompt: p,
        users,
        queued: queued.length,
        key: Date.now(),
      }
    )
  // A message the server took but the stream didn't bring stops showing after a while; the
  // log has it once the stream is back.
  useEffect(() => {
    if (!sending?.sent) return
    const t = setTimeout(() => setSending(undefined), 15_000)
    return () => clearTimeout(t)
  }, [sending?.sent])

  const { enabled: previewsOn } = usePreviewSetting()
  const previews = useMemo(
    () => ({ env, sandboxId: chat.sandboxId, enabled: previewsOn }),
    [env, chat.sandboxId, previewsOn]
  )

  return (
    <PreviewSandbox.Provider value={previews}>
      <OpenWorkspaceFile.Provider value={onOpenFile ?? null}>
        <MessageScrollerProvider defaultScrollPosition="end" autoScroll>
          <div ref={thread} className="flex min-h-0 min-w-0 flex-1 flex-col">
            <MessageScroller className="min-h-0 flex-1">
              <MessageScrollerViewport
                aria-label="Messages"
                preserveScrollOnPrepend
              >
                {/* Outside the content: the scroller takes every child of it for a message, and
                  keeps the reading place only when its first one moves down. */}
                {earlier.length > 0 && !offline && (
                  <div className="mx-auto w-full max-w-3xl px-4 pt-4">
                    <LoadEarlier
                      turns={earlier}
                      loading={loadingEarlier}
                      onLoad={onLoadEarlier}
                    />
                  </div>
                )}
                <MessageScrollerContent className="mx-auto w-full max-w-3xl gap-4 p-4">
                  {items.length === 0 && earlier.length === 0 && !sending && (
                    <MessageScrollerItem className="m-auto">
                      <Empty>
                        <EmptyHeader>
                          <EmptyMedia variant="icon">
                            <ChatCircleDotsIcon />
                          </EmptyMedia>
                          <EmptyTitle>Nothing here yet</EmptyTitle>
                          <EmptyDescription>
                            Say what {teammateName} should do.
                          </EmptyDescription>
                        </EmptyHeader>
                      </Empty>
                    </MessageScrollerItem>
                  )}
                  {entries.map((entry, i) => {
                    const first =
                      entry.kind === "run" ? entry.items[0] : entry.item
                    const turnOf = (e?: Entry) =>
                      e && (e.kind === "run" ? e.turnId : e.item.turnId)
                    const turn = turnById.get(first.turnId)
                    const lastOfTurn =
                      turnOf(entries.at(i + 1)) !== first.turnId
                    const made =
                      !foldedRun(first.turnId) &&
                      lastOfTurn &&
                      turn?.endedAt &&
                      artifacts?.some((a) =>
                        a.versions.some((v) => v.turn === turn.id)
                      )
                        ? turn
                        : undefined
                    const footer =
                      !foldedRun(first.turnId) &&
                      lastOfTurn &&
                      turn?.endedAt &&
                      (changeCount(turn) > 0 || turnUsage(turn))
                        ? turn
                        : undefined
                    // The note that changes were undone belongs to the undone turn but
                    // stays readable.
                    const dim =
                      turn?.undoneAt &&
                      !(
                        entry.kind === "item" &&
                        entry.item.kind === "marker" &&
                        entry.item.marker?.kind === "undo"
                      )
                    if (entry.kind === "item" && entry.item.id === pinned?.id)
                      return null
                    const run =
                      entry.kind === "item" ? entry.item.user?.run : undefined
                    const folded = foldedRun(first.turnId)
                    // A folded quiet run shows its divider alone.
                    if (folded && !(run && runs.starts.has(first.id)))
                      return null
                    const switched =
                      turnOf(entries.at(i - 1)) !== first.turnId
                        ? switchedTo.get(first.turnId)
                        : undefined
                    const key = entry.kind === "run" ? entry.key : entry.item.id
                    return (
                      <Fragment key={key}>
                        {switched && (
                          <MessageScrollerItem>
                            <ModelSwitch {...switched} />
                          </MessageScrollerItem>
                        )}
                        <MessageScrollerItem
                          messageId={key}
                          data-own={
                            (entry.kind === "item" &&
                              isOwnMessage(entry.item)) ||
                            undefined
                          }
                          className={cn(dim && "opacity-50")}
                          title={turn?.undoneAt ? "Undone" : undefined}
                        >
                          {entry.kind === "run" ? (
                            <StepRun
                              run={entry}
                              turn={turn}
                              open={opened[entry.key] ?? entry.live}
                              onOpenChange={(o) =>
                                setOpened((s) => ({ ...s, [entry.key]: o }))
                              }
                              ctx={{ env, chatId: chat.id, teammateName }}
                              onShowFile={(path) =>
                                onShowChanges(entry.turnId, path)
                              }
                            />
                          ) : run ? (
                            <RunStart
                              item={entry.item}
                              run={run}
                              folded={folded}
                              onFold={(f) =>
                                setOpenRuns((o) => ({ ...o, [run.runId]: !f }))
                              }
                            />
                          ) : entry.ended && entry.item.tool ? (
                            <ToolCallCard
                              tool={entry.item.tool}
                              defaultOpen
                              picture={toolPicture(
                                entry.item.tool,
                                env,
                                chat.id,
                                entry.item.id
                              )}
                            />
                          ) : (
                            <ChatItemView
                              item={entry.item}
                              ctx={{
                                env,
                                chatId: chat.id,
                                teammateName,
                                live: entry.item.id === liveId,
                              }}
                            />
                          )}
                        </MessageScrollerItem>
                        {footer && (
                          <MessageScrollerItem
                            className={cn(footer.undoneAt && "opacity-50")}
                          >
                            <OfflineOff>
                              <TurnFooter
                                env={env}
                                chat={chat}
                                turn={footer}
                                turns={turns}
                                label={label}
                                onShowChanges={onShowChanges}
                              />
                            </OfflineOff>
                          </MessageScrollerItem>
                        )}
                        {made && artifacts && (
                          <MessageScrollerItem
                            className={cn(made.undoneAt && "opacity-50")}
                          >
                            <ArtifactCards
                              env={env}
                              teammate={chat.teammateId}
                              turnId={made.id}
                              artifacts={artifacts}
                              onOpen={onOpenArtifact}
                            />
                          </MessageScrollerItem>
                        )}
                      </Fragment>
                    )
                  })}
                  {sending && (
                    <MessageScrollerItem key={sending.key}>
                      <SendingMessage prompt={sending.prompt} />
                    </MessageScrollerItem>
                  )}
                  {running && !sending && (!liveId || between) && (
                    <MessageScrollerItem>
                      <p
                        className="shimmer text-xs text-muted-foreground"
                        data-testid="chat-working"
                      >
                        {teammateName} is {liveId ? "working" : "starting"}…
                      </p>
                    </MessageScrollerItem>
                  )}
                  {offline && chat.state === "running" && (
                    <MessageScrollerItem>
                      <p
                        className="text-xs text-muted-foreground"
                        data-testid="chat-was-working"
                      >
                        {teammateName} was working.
                      </p>
                    </MessageScrollerItem>
                  )}
                </MessageScrollerContent>
              </MessageScrollerViewport>
              <ScrollButtons
                earlier={offline ? 0 : earlier.length}
                onLoadEarlier={onLoadEarlier}
              />
              <FollowSent sent={sending?.key} />
            </MessageScroller>
            <ComposerDock className="grid max-w-3xl gap-2">
              {pinned?.plan && (
                <PlanCard entries={pinned.plan.entries ?? []} live />
              )}
              <ChatComposer
                env={env}
                chat={chat}
                history={sentBefore(items, turns)}
                queued={queued}
                context={latestContext(
                  // Each agent the thread was on has a context of its own.
                  turns.filter((t) => !t.harness || t.harness === chat.harness)
                )}
                moved={
                  turns.length > 0 && turns.at(-1)?.harness !== chat.harness
                }
                teammateName={teammateName}
                onSending={onSending}
                onSent={() => setSending((s) => s && { ...s, sent: true })}
              />
            </ComposerDock>
          </div>
        </MessageScrollerProvider>
      </OpenWorkspaceFile.Provider>
    </PreviewSandbox.Provider>
  )
}

const day = new Intl.DateTimeFormat(undefined, {
  month: "short",
  day: "numeric",
})

/**
 * The row above a long chat's first loaded turn. It loads the turns before it when clicked, and
 * when it scrolls into view after the thread opened at its end.
 */
function LoadEarlier({
  turns,
  loading,
  onLoad,
}: {
  turns: ChatTurn[]
  loading: boolean
  onLoad: () => Promise<void>
}) {
  const ref = useRef<HTMLDivElement>(null)
  const load = () => {
    const viewport = ref.current?.closest<HTMLElement>(
      '[aria-label="Messages"]'
    )
    if (viewport) holdPlace(viewport)
    return onLoad().catch((err: unknown) => toast.error(errorMessage(err)))
  }
  const loadRef = useRef(load)
  loadRef.current = load
  useEffect(() => {
    const el = ref.current
    const viewport = el?.closest<HTMLElement>('[aria-label="Messages"]')
    if (!el || !viewport) return
    // The thread opens at its end; until the reader scrolls, the row only passes by.
    let scrolled = false
    const onScroll = () => {
      scrolled = true
    }
    viewport.addEventListener("wheel", onScroll, { passive: true })
    viewport.addEventListener("touchmove", onScroll, { passive: true })
    viewport.addEventListener("keydown", onScroll)
    const seen = new IntersectionObserver(
      (entries) => {
        if (scrolled && entries.some((e) => e.isIntersecting))
          void loadRef.current()
      },
      { root: viewport, rootMargin: "200px 0px 0px 0px" }
    )
    seen.observe(el)
    return () => {
      seen.disconnect()
      viewport.removeEventListener("wheel", onScroll)
      viewport.removeEventListener("touchmove", onScroll)
      viewport.removeEventListener("keydown", onScroll)
    }
  }, [])
  const first = turns.at(0)
  const last = turns.at(-1)
  const range =
    first && last
      ? [
          ...new Set([
            day.format(new Date(first.startedAt)),
            day.format(new Date(last.startedAt)),
          ]),
        ].join(" – ")
      : ""
  return (
    <div ref={ref} className="grid justify-items-center gap-1.5 py-1">
      <div className="flex w-full items-center gap-3">
        <span className="h-px flex-1 bg-border" />
        <Button
          variant="outline"
          size="sm"
          disabled={loading}
          onClick={() => void load()}
        >
          {loading ? <Spinner /> : <ArrowUpIcon />}
          Load earlier · {turns.length} more{" "}
          {turns.length === 1 ? "turn" : "turns"}
        </Button>
        <span className="h-px flex-1 bg-border" />
      </div>
      <p className="font-mono text-xs text-muted-foreground">
        Scrolling up to this line loads them too · {range}
      </p>
    </div>
  )
}

/**
 * Takes the thread to its end when a message is sent, even from further up, and follows the
 * reply there as it comes, as the thread does while it is at its end. A sent message isn't
 * held at the top: the view would leave it once the reply filled the screen, a jump that
 * depended on how long the reply was.
 */
function FollowSent({ sent }: { sent?: number }) {
  const { scrollToEnd } = useMessageScroller()
  useEffect(() => {
    if (sent === undefined) return
    releasePlace()
    scrollToEnd({ behavior: "auto" })
  }, [sent, scrollToEnd])
  return null
}

/**
 * The composer's place under a message list. It keeps the list's scrollbar gutter, so the two
 * line up on the right, and ends where the computer's screen does.
 */
export function ComposerDock({
  className,
  children,
  ref,
}: {
  className?: string
  children: ReactNode
  ref?: Ref<HTMLDivElement>
}) {
  return (
    <div
      ref={ref}
      className="shrink-0 scrollbar-thin scrollbar-gutter-stable overflow-hidden"
    >
      <div className={cn("mx-auto w-full px-4 pb-2.5", className)}>
        {children}
      </div>
    </div>
  )
}

/**
 * The scheduled runs of a task's thread, from the messages that started them: the run each turn
 * a run's message opened belongs to (Studio's /compact after a run belongs to that run), the
 * messages that start a run, which show its divider, and the runs judged quiet.
 */
function runTurns(items: ChatItem[]) {
  const byTurn = new Map<string, string>()
  const starts = new Set<string>()
  const quiet = new Set<string>()
  const seen = new Set<string>()
  for (const i of items) {
    if (i.kind !== "user" || seen.has(i.turnId)) continue
    seen.add(i.turnId)
    const run = i.user?.run
    if (!run) continue
    byTurn.set(i.turnId, run.runId)
    if (!run.compact) starts.add(i.id)
    if (run.quiet) quiet.add(run.runId)
  }
  return { byTurn, starts, quiet }
}

/** Where a thread went on with another model, or another agent. */
function ModelSwitch({ model, harness }: { model?: string; harness?: string }) {
  return (
    <p className="flex items-center gap-2 text-caption text-muted-foreground">
      <span className="h-px flex-1 bg-border" />
      <span>
        {harness ? (
          <>
            Now on {agentName(harness)}
            {model && " · "}
          </>
        ) : (
          "Switched to "
        )}
        {model && <span className="font-mono">{model}</span>}
      </span>
      <span className="h-px flex-1 bg-border" />
    </p>
  )
}

/** An agent as the page names it. */
const agentName = (harness: string) =>
  harness in harnessLabels ? harnessLabels[harness as Harness] : harness

/** Says, before the first message to another agent, where the conversation goes with it. */
function MovedNotice({ teammate, chat }: { teammate: Teammate; chat: Chat }) {
  const providers = $api.useQuery("get", "/api/environments/{env}/providers", {
    params: { path: { env: teammate.environmentId } },
  }).data
  const on = runsOn(teammate).find((h) => h.id === (chat.harnessId ?? ""))
  if (on?.harness !== chat.harness) return null
  const provider = providers?.find((p) => p.id === on.providerId)?.name
  return (
    <p role="status" className="text-center text-caption text-muted-foreground">
      Your next message goes to {agentName(chat.harness)}
      {provider && ` on ${provider}`}, which gets the conversation so far.
    </p>
  )
}

/** A message on its way to the chat, and how much of the log there was when it left. */
type Sending = {
  prompt: Prompt
  users: number
  queued: number
  key: number
  sent?: boolean
}

/**
 * The user's own messages in the turns the page has, oldest first, for the composer's Up: each
 * turn's messages, the ones sent into it while it ran too, or its prompt when its items aren't
 * loaded. What Studio, Lead or another teammate wrote isn't theirs to send again.
 */
function sentBefore(items: ChatItem[], turns: ChatTurn[]) {
  const out: string[] = []
  for (const t of turns) {
    if (t.origin === "terminal") continue
    const all = items.filter(
      (i) => i.turnId === t.id && i.kind === "user" && i.user
    )
    const own = all
      .filter(
        ({ user: u }) =>
          !u?.lead &&
          !u?.watch &&
          !u?.job &&
          !u?.reminder &&
          !u?.scan &&
          !u?.review &&
          !u?.run &&
          !u?.next &&
          !u?.peer
      )
      .map((i) => i.user?.text ?? "")
    for (const text of all.length > 0 ? own : [t.prompt ?? ""])
      if (text.trim()) out.push(text)
  }
  return out
}

function ChatComposer({
  env,
  chat,
  history,
  queued,
  context,
  moved,
  teammateName,
  onSending,
  onSent,
}: {
  env: string
  chat: Chat
  /** The user's earlier messages in the chat, oldest first. */
  history: string[]
  queued: QueuedPrompt[]
  /** How full the agent's context is, once it said. */
  context?: ContextUse
  /** Whether the next message goes to another agent than the last turn's. */
  moved: boolean
  teammateName: string
  /** The message being sent, or undefined when it didn't go. */
  onSending: (p: Prompt | undefined) => void
  onSent: () => void
}) {
  const [error, setError] = useState<string>()
  const [insert, setInsert] = useState<{ id: string; text: string }>()
  const path = { env, chat: chat.id }
  const sandbox = $api.useQuery(
    "get",
    "/api/environments/{env}/sandboxes/{id}",
    { params: { path: { env, id: chat.sandboxId } } },
    { refetchInterval: 5000 }
  )
  const offline = useOffline()
  // Offline nothing can steer it, and it may be over by now.
  const running = chat.state === "running" && !offline
  // Typing to a stopped computer starts it, and the message waits for it.
  const wake = useWakeOnType(env, sandbox.data)
  const teammates = $api.useQuery("get", "/api/environments/{env}/teammates", {
    params: { path: { env } },
  })
  const teammate = teammates.data?.find((t) => t.id === chat.teammateId)
  // The model picked here until the chat's own catches up.
  const [model, setModel] = useState<ModelChoice>()
  useEffect(() => setModel(undefined), [chat.harnessId, chat.model])
  const pickModel = async (m: ModelChoice) => {
    setModel(m)
    try {
      const res = await fetchClient.PUT(
        "/api/environments/{env}/chats/{chat}/model",
        { params: { path }, body: m }
      )
      if (res.error) throw res.error
    } catch (err) {
      setModel(undefined)
      toast.error(errorMessage(err))
    }
  }

  const [effort, setEffort] = useState<Effort | "">()
  useEffect(() => setEffort(undefined), [chat.effort])
  const pickEffort = async (e: Effort | "") => {
    setEffort(e)
    try {
      const res = await fetchClient.PUT(
        "/api/environments/{env}/chats/{chat}/effort",
        { params: { path }, body: { effort: e } }
      )
      if (res.error) throw res.error
    } catch (err) {
      setEffort(undefined)
      toast.error(errorMessage(err))
    }
  }

  // While a turn runs, a message goes into it where the agent takes one mid-turn, and
  // otherwise, or asked to (after), waits for it to end after the ones already waiting.
  const send = async (
    prompt: Prompt,
    { after, ready }: { after: boolean; ready?: Promise<void> }
  ) => {
    setError(undefined)
    onSending(prompt)
    try {
      await (ready ?? wake.ready())
      const res = await fetchClient.POST(
        "/api/environments/{env}/chats/{chat}/queue",
        {
          params: { path, query: after ? { after } : undefined },
          body: prompt,
        }
      )
      if (res.error) throw res.error
    } catch (err) {
      onSending(undefined)
      setError(errorMessage(err))
      return false
    }
    onSent()
    return true
  }
  // A new thread's first message, written where the thread was started, goes from here. Should
  // it fail, its words come back into the composer: at once, or, when the thread was left
  // meanwhile or the tab reloaded before it went, once the thread opens again.
  const firstSent = useRef(false)
  const mounted = useRef(true)
  useEffect(() => {
    mounted.current = true
    return () => {
      mounted.current = false
    }
  }, [])
  useEffect(() => {
    if (firstSent.current) return
    firstSent.current = true
    const first = takeFirstMessage(chat.id)
    if (!first) {
      const lost = lostFirstMessage(chat.id)
      if (lost) setInsert({ id: `first-${chat.id}`, text: lost })
      return
    }
    void send(first.prompt, { after: false, ready: first.ready }).then((ok) => {
      if (!ok && !mounted.current) return
      firstMessageDone(chat.id)
      if (!ok && first.prompt.text)
        setInsert({ id: `first-${chat.id}`, text: first.prompt.text })
    })
  })
  const stop = () =>
    void fetchClient
      .POST("/api/environments/{env}/chats/{chat}/cancel", {
        params: { path },
      })
      .then((res) => {
        if (res.error) toast.error(errorMessage(res.error))
      })

  if (chat.state === "terminal") return <InTerminal env={env} chat={chat} />
  if (chat.state === "orphaned") {
    return (
      <div className="grid justify-items-center gap-2 rounded-lg border border-dashed px-3 py-2.5 text-center text-xs text-muted-foreground">
        This chat ended: its computer was reset or removed, so the agent can't
        pick it up again.
        <Button
          size="sm"
          onClick={() => newThreadWith(chat.teammateId)}
          render={
            <Link
              to="/e/$env/teammates/$id"
              params={{ env, id: chat.teammateId }}
            />
          }
        >
          Start a new chat
        </Button>
      </div>
    )
  }

  return (
    <>
      <OfflineOff>
        <SandboxStateBanner
          env={env}
          sandbox={sandbox.data}
          waking={wake.waking}
        />
        <BackgroundWork env={env} chat={chat} computer={sandbox.data?.name} />
        <ChatReminder env={env} chatId={chat.id} teammateName={teammateName} />
        <QueuedPrompts
          env={env}
          chatId={chat.id}
          queued={queued}
          teammateName={teammateName}
          onEdit={(q) => setInsert({ id: q.id, text: q.text })}
        />
      </OfflineOff>
      {moved && !running && teammate && (
        <MovedNotice teammate={teammate} chat={chat} />
      )}
      <Composer
        onSend={send}
        onStop={stop}
        running={running}
        error={error}
        autoFocus
        insert={insert}
        mentionsIn={{ env, sandbox: chat.sandboxId, chat: chat.id }}
        draft={`chat:${chat.id}`}
        history={history}
        onInput={wake.wake}
        hint={
          (teammate || context || running) && (
            <span className="flex min-w-0 items-center gap-1">
              {teammate && (
                <ModelPicker
                  teammate={teammate}
                  value={
                    model ?? {
                      harnessId: chat.harnessId ?? "",
                      model: chat.model ?? "",
                    }
                  }
                  // The one just picked, until the chat's own catches up.
                  harness={model ? undefined : chat.harness}
                  onChange={(m) => void pickModel(m)}
                  effort={effort ?? chat.effort ?? ""}
                  onEffort={(e) => void pickEffort(e)}
                />
              )}
              {context && (
                <ContextMeter
                  context={context}
                  teammateName={teammateName}
                  running={running}
                  onCompact={() => send({ text: "/compact" }, { after: false })}
                />
              )}
              {/* While it works, the keys say what sending does. */}
              {running && (
                <span
                  className="min-w-0 truncate pl-1"
                  title="Enter steers this turn · Alt+Enter waits for the next"
                >
                  Enter steers · Alt+Enter waits
                </span>
              )}
            </span>
          )
        }
        placeholder={running ? `Steer ${teammateName}…` : "Reply…"}
      />
    </>
  )
}

/** The chat continues in a terminal session; the composer waits until it comes back. */
function InTerminal({ env, chat }: { env: string; chat: Chat }) {
  const [busy, setBusy] = useState(false)
  const back = async () => {
    setBusy(true)
    try {
      const { error } = await fetchClient.POST(
        "/api/environments/{env}/chats/{chat}/return",
        { params: { path: { env, chat: chat.id } } }
      )
      if (error) throw error
    } catch (err) {
      toast.error(errorMessage(err))
    } finally {
      setBusy(false)
    }
  }
  return (
    <div className="grid justify-items-center gap-2 rounded-lg border border-dashed px-3 py-2.5 text-center text-xs text-muted-foreground">
      This chat continues in the terminal. Bring it back here to keep chatting;
      what happened there shows up in this chat.
      <div className="flex gap-1.5">
        <Button
          size="sm"
          variant="outline"
          render={
            <Link
              to="/e/$env/teammates/$id"
              params={{ env, id: chat.teammateId }}
              search={{ thread: chat.id, tab: "terminal" }}
            />
          }
        >
          <TerminalWindowIcon />
          Go to the terminal
        </Button>
        <Button size="sm" disabled={busy} onClick={() => void back()}>
          {busy && <Spinner />}
          Back to chat
        </Button>
      </div>
    </div>
  )
}
