import {
  createElement,
  useEffect,
  useRef,
  useState,
  type ReactNode,
  type RefObject,
} from "react"
import { PowerIcon, WarningIcon } from "@phosphor-icons/react"
import { BrowserRail, type RailTab } from "@/components/browser-rail"
import { tabMeta } from "@/components/computer/tab-meta"
import { BrowserWindow, type BrowserReplay } from "@/components/browser-window"
import { ChangesView, FilesView } from "@/components/computer/changes"
import { ComputerMenu } from "@/components/computer/computer-menu"
import { ComputerDetails } from "@/components/computer/details"
import { useScreenTabs } from "@/components/computer/use-screen-tabs"
import { ScreenTab as DisplayTab } from "@/components/computer/screen-tab"
import { Terminals } from "@/components/computer/terminals"
import { PreviewPanel, PreviewsOff } from "@/components/chat/preview-panel"
import { ArtifactsPanel } from "@/components/artifacts/panel"
import { MergeBanner } from "@/components/merge-fork"
import {
  lostVM,
  RepairButton,
  useSandboxLifecycle,
  wakeAction,
} from "@/components/sandbox-lifecycle"
import { MoveDisksButton } from "@/components/move-disks"
import { DeleteSandboxButton } from "@/components/sandbox-options-menu"
import {
  RebaseFailedAlert,
  SandboxProgress,
} from "@/components/sandbox-progress"
import { phase, phaseDot } from "@/components/status-badge"
import { StatusDot } from "@/components/status-dot"
import { Button } from "@/components/ui/button"
import { InTopBar } from "@/components/top-bar-slot"
import { Spinner } from "@/components/ui/spinner"
import { WaitingChip } from "@/components/waiting-chip"
import { McpRestartChip } from "@/components/mcp/restart-chip"
import { useIsMobile } from "@/hooks/use-mobile"
import { $api, type Sandbox, type Teammate } from "@/lib/api/client"
import type { Chat, ChatTurn, ChatItem } from "@/lib/chats"
import type { ScreenSearch, ScreenTab } from "@/lib/computer"
import type { OpenPicture } from "@/lib/terminal-pictures"
import { useTerminalTheme } from "@/lib/theme"
import { findText, useFindView } from "@/lib/find"
import { cn, formatAge } from "@/lib/utils"
import { ErrorBoundary } from "@/components/error-boundary"
import { NeedsStudio, OfflineOff, useOpenedOffline } from "@/components/offline"
import { FeatureTip } from "@/components/feature-tip"
import { Strips } from "@/components/strips"
import { useOnboarding } from "@/lib/onboarding"

/**
 * What a screen change asks of the page: another tab, session, review, place in Files, size or
 * computer. With push it is a step of its own in the browser's history, as a move in Files is.
 */
export type ScreenChange = Partial<ScreenSearch> & {
  computer?: string
  push?: boolean
}

/**
 * A computer drawn as one screen (docs/design/teammate-computer.md): a bezel with the tabs
 * Terminal, Browser (a teammate's own), Preview and Changes, power and ⋯; under it the display.
 * The breadcrumb row names the computer and switches it, and on a teammate's page its layout
 * switch folds the screen or gives it the page. A computer that is off shows a dark glass with
 * Start; its teammate's browser, which runs in a VM of its own, stays a tab beside it. Folded,
 * the screen is a strip of tab icons, each of which opens the screen beside the conversation.
 */
export function ComputerScreen({
  env,
  sandbox: sb,
  owner,
  search,
  onChange,
  solo,
  docked,
  lead,
  thread,
  chatComputer,
  terminalTop,
  flat,
}: {
  env: string
  sandbox: Sandbox
  owner?: Teammate
  search: ScreenSearch
  onChange: (change: ScreenChange) => void
  /** The screen fills the page: a plain computer, with nothing beside it to fold for. */
  solo?: boolean
  /** A bar under the page has the tabs (a thread on a phone), so the bezel names the open one. */
  docked?: boolean
  /** Shown first on the bezel, such as the sidebar's toggle on a phone. */
  lead?: ReactNode
  /** The open thread, whose changes Changes shows. */
  thread?: {
    chat: Chat
    turns: ChatTurn[]
    items: ChatItem[]
    turnId?: string
    /** A file of the turn's changes to open and scroll to. */
    file?: { path: string; at: number }
    onTurn: (id: string) => void
  }
  /**
   * The computer the open thread works on, when the user pinned this one beside it instead: the
   * screen says so, and its Show goes back to following the thread.
   */
  chatComputer?: Sandbox
  /** Shown above the terminals while the Terminal tab is open, such as the sign-in strip. */
  terminalTop?: ReactNode
  /**
   * The computer is the page, without a frame around it: its tabs are in the top bar, or on a
   * phone in a bar the page has, and the terminals' own tabs are the one row over the display.
   */
  flat?: {
    /** Ends the top bar's controls. */
    controls?: ReactNode
    newSession: { start: () => void; disabled: boolean }
    onPicture: (picture: OpenPicture) => void
  }
}) {
  const p = phase(sb)
  const previewTabRef = useRef<HTMLButtonElement>(null)
  const section = useRef<HTMLElement>(null)
  const { on, shown, tab, counts, dots, reviews, git, previewSetting } =
    useScreenTabs(env, sb, owner, search.tab)
  const previews = previewSetting.enabled
  useFindView(section, findText(`Find in ${tabMeta[tab].label}`))
  // On a phone a docked tab has the whole window: no bezel around it, and its menu up in the
  // header, whose count has what waits here.
  const phone = useIsMobile()
  const bare = !!flat || (docked && phone)
  // Offline, only the artifacts' list has a copy here. What was open already stays.
  const needsStudio = useOpenedOffline() && tab !== "artifacts"
  // A browser replay and its activity stay while the tab is switched away and back.
  const [replay, setReplay] = useState<BrowserReplay | null>(null)
  const [rail, setRail] = useState<RailTab>()
  // Changes stays mounted once opened, like the terminals, so a review keeps its place while
  // another tab shows.
  const [changesFor, setChangesFor] = useState<string>()
  if (on && tab === "changes" && changesFor !== sb.id) setChangesFor(sb.id)
  const keepChanges = on && changesFor === sb.id

  if (search.fold && !solo) {
    return (
      <section
        aria-label={`${sb.name}, folded`}
        className="flex w-14 shrink-0 flex-col items-center gap-1 border-l bg-sidebar py-2"
      >
        <FoldedStart env={env} sandbox={sb} />
        {shown.map((t) => {
          const M = tabMeta[t]
          return (
            <Button
              key={t}
              variant="ghost"
              size="icon-sm"
              aria-label={M.label}
              title={M.label}
              className="relative text-muted-foreground"
              onClick={() => onChange({ tab: t, fold: false })}
            >
              <M.icon />
              {dots[t] && (
                <span className="absolute top-1 right-1 size-1.5 rounded-full bg-(--st-waiting)" />
              )}
            </Button>
          )
        })}
        <span className="mt-auto" title={`${sb.name}: ${phaseDot(p).label}`}>
          <StatusDot {...phaseDot(p)} compact />
        </span>
      </section>
    )
  }

  return (
    <section
      ref={section}
      aria-label={`${sb.name}'s screen`}
      className={cn(
        "flex min-h-0 min-w-0 flex-col",
        bare
          ? "flex-1"
          : solo
            ? "flex-1 p-3 md:p-4"
            : "flex-[1.25] px-2 py-2.5 lg:pr-3 lg:pl-0.5"
      )}
    >
      <div
        className={cn(
          "@container flex min-h-0 flex-1 flex-col",
          !bare &&
            "rounded-3xl border bg-sidebar px-1.5 pb-1.5 dark:bg-[#0b0f11]"
        )}
      >
        {flat && !phone && shown.length > 0 && (
          <InTopBar slot="tabs">
            <ScreenTabs
              name={sb.name}
              shown={shown}
              tab={tab}
              counts={counts}
              dots={dots}
              previewRef={previewTabRef}
              onTab={(t) => onChange({ tab: t })}
              inBar
            />
            {on && previews && (
              <PreviewTip
                env={env}
                sandbox={sb}
                anchor={previewTabRef}
                open={tab === "preview"}
                onOpen={() => onChange({ tab: "preview" })}
              />
            )}
          </InTopBar>
        )}
        {bare && (
          <>
            <h2 className="sr-only">{tabMeta[tab].label}</h2>
            <InTopBar>
              <OfflineOff>
                <ComputerMenu
                  env={env}
                  sandbox={sb}
                  owner={owner}
                  large
                  onDetails={() => onChange({ tab: "details" })}
                />
              </OfflineOff>
              {flat?.controls}
            </InTopBar>
            <div className="flex shrink-0 px-2 py-1 empty:hidden">
              <McpRestartChip env={env} sandbox={sb} />
            </div>
          </>
        )}
        {!bare && (
          <div className="flex h-11 shrink-0 items-center gap-2 pl-0.5">
            {/* The breadcrumb row names the computer and switches it (its chip on a teammate's
              page), so the bezel holds only what the screen does. */}
            {lead}
            <WaitingChip env={env} sandbox={sb} />
            <McpRestartChip env={env} sandbox={sb} />
            {docked ? (
              <h2 className="mr-auto flex min-w-0 items-center gap-1.5 px-2 text-xs font-medium">
                {createElement(tabMeta[tab].icon, {
                  className: "size-3.5 shrink-0 text-muted-foreground",
                })}
                <span className="truncate">{tabMeta[tab].label}</span>
              </h2>
            ) : shown.length ? (
              <ScreenTabs
                name={sb.name}
                shown={shown}
                tab={tab}
                counts={counts}
                dots={dots}
                previewRef={previewTabRef}
                onTab={(t) => onChange({ tab: t })}
              />
            ) : (
              <span className="mr-auto" />
            )}
            {on && previews && (
              <PreviewTip
                env={env}
                sandbox={sb}
                anchor={previewTabRef}
                open={tab === "preview"}
                onOpen={() => onChange({ tab: "preview" })}
              />
            )}
            <div className="flex items-center gap-px">
              <OfflineOff>
                <Power env={env} sandbox={sb} />
                <ComputerMenu
                  env={env}
                  sandbox={sb}
                  owner={owner}
                  onDetails={() => onChange({ tab: "details" })}
                />
              </OfflineOff>
            </div>
          </div>
        )}
        <Strips>
          {chatComputer && (
            <div
              role="status"
              className="mb-1.5 flex shrink-0 items-center gap-2 rounded-lg border border-(--st-waiting)/40 bg-(--st-waiting)/10 px-3 py-1 text-xs"
            >
              <WarningIcon className="size-3.5 shrink-0 text-(--st-waiting-fg)" />
              <span className="min-w-0 flex-1">
                The open chat works on{" "}
                <b className="font-mono font-semibold">{chatComputer.name}</b>.
                This screen shows{" "}
                <b className="font-mono font-semibold">{sb.name}</b>.
              </span>
              <Button
                variant="outline"
                size="xs"
                className="shrink-0"
                onClick={() => onChange({ computer: chatComputer.id })}
              >
                Show <span className="font-mono">{chatComputer.name}</span>
              </Button>
            </div>
          )}
          <MergeBanner env={env} sandbox={sb} />
          <RebaseFailedAlert env={env} sandbox={sb} />
        </Strips>
        <Display
          bare={bare}
          off={
            !on &&
            !needsStudio &&
            tab !== "browser" &&
            tab !== "details" &&
            tab !== "artifacts"
          }
          terminal={on && tab === "terminal"}
        >
          {needsStudio ? (
            <NeedsStudio title="The computer needs Studio" />
          ) : tab === "details" ? (
            <ErrorBoundary label="the details" resetKey={sb.id}>
              <ComputerDetails
                env={env}
                sandbox={sb}
                owner={owner}
                onPreview={(port) => onChange({ tab: "preview", port })}
              />
            </ErrorBoundary>
          ) : tab === "artifacts" && owner ? (
            <ErrorBoundary label="the artifacts" resetKey={search.artifact}>
              <ArtifactsPanel
                env={env}
                teammate={owner}
                chatId={thread?.chat.id}
                search={search}
                full={!!search.full}
                onChange={({ full, push, ...rest }) =>
                  onChange(
                    full !== undefined
                      ? { full, ...rest }
                      : { ...rest, tab: "artifacts", push }
                  )
                }
              />
            </ErrorBoundary>
          ) : sb.status === "creating" || sb.status === "failed" ? (
            <SandboxProgress
              sandbox={sb}
              action={
                sb.status === "failed" ? (
                  <DeleteSandboxButton env={env} sandbox={sb} />
                ) : undefined
              }
            />
          ) : !on && tab !== "browser" ? (
            <Off env={env} sandbox={sb} />
          ) : (
            <>
              {tab === "terminal" && on && terminalTop}
              {/* Terminals stay mounted while another tab shows. */}
              {on && (
                <ErrorBoundary
                  label="the terminals"
                  className={tab === "terminal" ? undefined : "hidden"}
                >
                  <Terminals
                    key={sb.id}
                    env={env}
                    sandbox={sb}
                    term={search.term}
                    visible={tab === "terminal"}
                    suspended={false}
                    roomy={!!flat}
                    newSession={flat?.newSession}
                    onPicture={flat?.onPicture}
                    onTerm={(term) => onChange({ tab: "terminal", term })}
                  />
                </ErrorBoundary>
              )}
              {tab === "browser" && owner && (
                <ErrorBoundary label="the browser" resetKey={owner.id}>
                  <BrowserTab
                    key={owner.id}
                    env={env}
                    owner={owner}
                    computer={sb.id}
                    rail={rail}
                    onRail={setRail}
                    replay={replay}
                    onReplay={setReplay}
                    openChat={thread?.chat.id}
                  />
                </ErrorBoundary>
              )}
              {tab === "screen" && (
                <ErrorBoundary label="the screen" resetKey={sb.id}>
                  {previews ? (
                    <DisplayTab key={sb.id} env={env} sandboxId={sb.id} />
                  ) : (
                    previewSetting.loaded && (
                      <PreviewsOff env={env} sandboxId={sb.id} />
                    )
                  )}
                </ErrorBoundary>
              )}
              {tab === "preview" && (
                <ErrorBoundary label="the preview" resetKey={search.port}>
                  <div className="flex min-h-0 flex-1 flex-col p-3">
                    {previews ? (
                      <PreviewPanel
                        env={env}
                        sandboxId={sb.id}
                        reloadKey={
                          thread?.turns.filter((t) => t.endedAt).length
                        }
                        port={search.port}
                        onPort={(port) => onChange({ port })}
                      />
                    ) : (
                      previewSetting.loaded && (
                        <PreviewsOff
                          env={env}
                          sandboxId={sb.id}
                          port={search.port}
                        />
                      )
                    )}
                  </div>
                </ErrorBoundary>
              )}
              {tab === "files" && (
                <ErrorBoundary label="the files" resetKey={search.file}>
                  <FilesView
                    env={env}
                    sandbox={sb}
                    files={search.files}
                    file={search.file}
                    onFiles={(dir, file) =>
                      onChange({ files: dir || undefined, file, push: true })
                    }
                    git={git}
                    thread={thread}
                  />
                </ErrorBoundary>
              )}
              {keepChanges && (
                <ErrorBoundary
                  label="the changes"
                  className={tab === "changes" ? undefined : "hidden"}
                >
                  <ChangesView
                    key={sb.id}
                    hidden={tab !== "changes"}
                    env={env}
                    sandbox={sb}
                    reviews={reviews}
                    review={search.review}
                    change={search.change}
                    onPick={({ review, change }) =>
                      onChange({ review, change, push: true })
                    }
                    git={git}
                    onOpenFile={(file) =>
                      onChange({
                        tab: "files",
                        file,
                        files: undefined,
                        push: true,
                      })
                    }
                    thread={thread}
                  />
                </ErrorBoundary>
              )}
            </>
          )}
        </Display>
      </div>
    </section>
  )
}

/** The screen's tabs: a group on the bezel, or with inBar, tabs along the top bar. */
function ScreenTabs({
  name,
  shown,
  tab,
  counts,
  dots,
  previewRef,
  onTab,
  inBar,
}: {
  name: string
  shown: ScreenTab[]
  tab: ScreenTab
  counts: Partial<Record<ScreenTab, number>>
  dots: Partial<Record<ScreenTab, boolean>>
  previewRef: RefObject<HTMLButtonElement | null>
  onTab: (tab: ScreenTab) => void
  inBar?: boolean
}) {
  return (
    <div
      role="tablist"
      aria-label={`${name}'s screen`}
      // Left-aligned, so switching tabs never moves them; a row too narrow for the icons
      // scrolls.
      className={cn(
        "flex min-w-0 [scrollbar-width:none] items-center overflow-x-auto",
        inBar
          ? "h-full border-l pl-1.5"
          : "mr-auto gap-0.5 rounded-xl bg-foreground/5 p-[3px]"
      )}
    >
      {shown.map((t) => {
        const M = tabMeta[t]
        const active = t === tab
        const count = counts[t] ?? 0
        // In the bar the terminals' own tabs are right below, and count themselves.
        const counted =
          count > (t === "terminal" ? 1 : 0) && !(inBar && t === "terminal")
        return (
          <button
            key={t}
            ref={t === "preview" ? previewRef : undefined}
            type="button"
            role="tab"
            aria-selected={active}
            // The tab keeps its name where a narrow screen shows only its icon.
            aria-label={
              counted
                ? `${M.label}, ${count} ${t === "terminal" ? "sessions" : "changed"}`
                : M.label
            }
            onClick={() => onTab(t)}
            title={M.label}
            className={cn(
              "flex shrink-0 items-center gap-1.5 text-xs whitespace-nowrap text-muted-foreground transition-colors hover:text-foreground",
              inBar
                ? "h-full px-2.5 font-control outline-none focus-visible:ring-2 focus-visible:ring-ring/50 focus-visible:ring-inset"
                : "h-[26px] rounded-md px-2.5 @max-[40rem]:px-2",
              active &&
                (inBar
                  ? "text-foreground shadow-[inset_0_-2px_0_var(--primary)]"
                  : "bg-background font-medium text-foreground shadow-[0_1px_2px_rgb(0_0_0/8%),0_0_0_1px_color-mix(in_oklab,var(--border)_70%,transparent)] dark:bg-accent")
            )}
          >
            <M.icon className="size-3.5" />
            {/* A narrow screen drops every name at once, never one at a time. */}
            <span
              className={
                inBar
                  ? shown.length > 5
                    ? "@max-[43rem]/tabs:hidden"
                    : "@max-[32rem]/tabs:hidden"
                  : "@max-[40rem]:hidden"
              }
            >
              {M.label}
            </span>
            {counted && (
              <span className="rounded-sm border px-1 font-mono text-meta leading-3.5 font-normal text-muted-foreground">
                {count}
              </span>
            )}
            {dots[t] && (
              <span
                aria-label="needs you"
                className="size-1.5 rounded-full bg-(--st-waiting)"
              />
            )}
          </button>
        )
      })}
    </div>
  )
}

/** How wide the Browser tab must be for its activity to sit beside the page, in rem. */
const railBeside = 46

/**
 * The teammate's browser, and its activity and sites beside it, or over it on a narrow screen,
 * where picking a step to replay closes them so the page shows.
 */
function BrowserTab({
  env,
  owner,
  computer,
  rail,
  onRail,
  replay,
  onReplay,
  openChat,
}: {
  env: string
  owner: Teammate
  computer: string
  rail?: RailTab
  onRail: (rail?: RailTab) => void
  replay: BrowserReplay | null
  onReplay: (replay: BrowserReplay | null) => void
  openChat?: string
}) {
  const box = useRef<HTMLDivElement>(null)
  const pick = (r: BrowserReplay | null) => {
    onReplay(r)
    const rem = parseFloat(getComputedStyle(document.documentElement).fontSize)
    if (r && (box.current?.clientWidth ?? 0) < railBeside * rem) onRail()
  }
  return (
    <div ref={box} className="@container/browser relative flex min-h-0 flex-1">
      <BrowserWindow
        env={env}
        teammate={owner.id}
        computer={computer}
        activity={!!rail}
        onActivity={() => onRail(rail ? undefined : "activity")}
        onSites={() => onRail("sites")}
        replay={replay}
        onReplay={onReplay}
        openChat={openChat}
      />
      {rail && (
        <BrowserRail
          env={env}
          teammate={owner.id}
          name={owner.name}
          tab={rail}
          onTab={onRail}
          onClose={() => onRail()}
          replay={replay}
          onReplay={pick}
          className="@max-[46rem]/browser:absolute @max-[46rem]/browser:inset-y-0 @max-[46rem]/browser:right-0 @max-[46rem]/browser:z-30 @max-[46rem]/browser:max-w-[85%] @max-[46rem]/browser:shadow-lg"
        />
      )}
    </div>
  )
}

function Display({
  off,
  terminal,
  bare,
  children,
}: {
  off: boolean
  terminal: boolean
  /** Without the frame: it fills a phone. */
  bare?: boolean
  children: ReactNode
}) {
  // The terminal follows the page's theme unless it is kept dark; the display goes with it.
  const dark = useTerminalTheme() === "dark"
  return (
    <div
      className={cn(
        "relative flex min-h-0 flex-1 flex-col overflow-hidden",
        !bare && "rounded-xl border",
        off
          ? "border-(--glass-edge) bg-(image:--glass)"
          : terminal
            ? dark
              ? "bg-(--wb-term-bg)"
              : "bg-[#fbfcfc]"
            : "bg-card"
      )}
    >
      {children}
    </div>
  )
}

/** The bezel's power button: Stop while the computer runs, Start or Resume while it is down. */
function Power({ env, sandbox: sb }: { env: string; sandbox: Sandbox }) {
  const { path, start, stop, resume, phase: p } = useSandboxLifecycle(env, sb)
  if (sb.status === "creating" || sb.status === "failed") return null
  const up = p === "ready" || p === "booting"
  const mutation = up ? stop : p === "suspended" ? resume : start
  const label = up
    ? `Stop ${sb.name}; its disk is kept`
    : p === "suspended"
      ? `Resume ${sb.name}`
      : `Start ${sb.name}`
  return (
    <Button
      variant="ghost"
      size="icon-sm"
      aria-label={label}
      title={label}
      disabled={mutation.isPending || sb.status === "absent"}
      className={cn(
        "text-muted-foreground hover:text-foreground",
        !up && "text-(--st-running) hover:text-(--st-running)"
      )}
      onClick={() => mutation.mutate(path)}
    >
      {mutation.isPending ? <Spinner /> : <PowerIcon />}
    </Button>
  )
}

/**
 * The folded screen's power button, at the top of its strip while the computer is off: it starts the
 * computer and leaves the screen folded. One that can't start by itself (a lost VM, disks in
 * the old layout) gets none; unfolding shows why.
 */
function FoldedStart({ env, sandbox: sb }: { env: string; sandbox: Sandbox }) {
  const { path, start, resume, phase: p } = useSandboxLifecycle(env, sb)
  const action = wakeAction(sb)
  const mutation = action === "resume" ? resume : start
  if (p === "booting")
    return (
      <span
        role="status"
        aria-label={`${sb.name} is starting`}
        title={`${sb.name} is starting`}
        className="grid size-6 place-items-center text-(--st-running)"
      >
        <Spinner />
      </span>
    )
  if (!action || sb.oldDiskLayout || sb.status === "absent") return null
  const label = `${action === "resume" ? "Resume" : "Start"} ${sb.name}`
  return (
    <Button
      variant="outline"
      size="icon-sm"
      aria-label={label}
      title={label}
      disabled={mutation.isPending}
      className="border-(--st-running) bg-(--st-running)/10 text-(--st-running) hover:bg-(--st-running)/20 hover:text-(--st-running)"
      onClick={() => mutation.mutate(path)}
    >
      {mutation.isPending ? <Spinner /> : <PowerIcon />}
    </Button>
  )
}

/** A computer that is off: blank glass, what is kept, and the button that brings it back. */
function Off({ env, sandbox: sb }: { env: string; sandbox: Sandbox }) {
  const { path, start, resume, phase: p } = useSandboxLifecycle(env, sb)
  const checkpoints = $api.useQuery(
    "get",
    "/api/environments/{env}/sandboxes/{id}/checkpoints",
    { params: { path: { env, id: sb.id } } }
  )
  const latest = [...(checkpoints.data ?? [])]
    .filter((c) => c.state === "ready")
    .sort((a, b) => b.createdAt.localeCompare(a.createdAt))
    .at(0)
  const lost = sb.status === "absent"
  const crashed = p === "failed" || (p === "stopped" && !!sb.stopReason)
  const memory = p === "stopped" && sb.stopReason === "memory"
  // microsandbox won't start it until its disks move to the new layout.
  const moveFirst = !lost && !!sb.oldDiskLayout && p !== "booting"
  const mutation = p === "suspended" ? resume : start
  return (
    <div className="m-auto grid max-w-80 justify-items-center gap-2.5 p-5 text-center">
      <span className="grid size-11 place-items-center rounded-full border border-(--glass-ring) text-(--glass-dim)">
        {p === "booting" ? (
          <Spinner />
        ) : lost || crashed ? (
          <WarningIcon className="size-5" />
        ) : (
          <PowerIcon className="size-5" />
        )}
      </span>
      <b className="text-sm font-semibold text-(--glass-fg)">
        <span className="font-mono">{sb.name}</span>{" "}
        {p === "booting"
          ? "is starting…"
          : p === "suspended"
            ? "is suspended"
            : lost
              ? "can't start"
              : memory
                ? "was ended"
                : crashed
                  ? "stopped unexpectedly"
                  : "is off"}
      </b>
      <p className="text-xs text-(--glass-dim)">
        {lost
          ? lostVM(sb)
          : moveFirst
            ? "microsandbox keeps its disks in the layout from before Studio's update, and starts it only once they are moved. Moving them keeps the originals."
            : p === "booting"
              ? "Its terminals open once it is up."
              : p === "suspended"
                ? "Resume it to continue where it left off."
                : memory
                  ? "The machine Studio runs on ran out of memory and ended it. What ran in it is gone; its workspace, home directory and Docker images are kept. Close other programs, stop computers you don't need, or give this one less memory, or it can happen again."
                  : "Its workspace, home directory and Docker images are kept."}
        {latest && !lost && p !== "booting" && (
          <>
            {" "}
            Last checkpoint{" "}
            <span className="font-mono text-(--glass-fg)">
              {latest.name}
            </span>, {formatAge(latest.createdAt)}.
          </>
        )}
      </p>
      {moveFirst && <MoveDisksButton env={env} sandbox={sb} className="mt-1" />}
      {!lost && !moveFirst && p !== "booting" && (
        <Button
          className="mt-1"
          disabled={mutation.isPending}
          onClick={() => mutation.mutate(path)}
        >
          {mutation.isPending ? <Spinner /> : <PowerIcon />}
          {p === "suspended" ? "Resume" : "Start"}
        </Button>
      )}
      {lost && <RepairButton env={env} sandbox={sb} className="mt-1" />}
    </div>
  )
}

/**
 * The previews' first-time tip, at the Preview tab once the sandbox listens on a port
 * (docs/frontend.md#onboarding). Opening the tab counts as meeting previews, tip or not.
 */
function PreviewTip({
  env,
  sandbox,
  anchor,
  open,
  onOpen,
}: {
  env: string
  sandbox: Sandbox
  anchor: RefObject<HTMLButtonElement | null>
  open: boolean
  onOpen: () => void
}) {
  const { onboarding, see } = useOnboarding(env)
  const unseen =
    !!onboarding && !onboarding.features.find((f) => f.key === "preview")?.seen
  // The ports are only asked for while the tip may still show.
  const ports = $api.useQuery(
    "get",
    "/api/environments/{env}/sandboxes/{id}/ports",
    { params: { path: { env, id: sandbox.id } } },
    { enabled: unseen && !onboarding.tipsOff && !open, refetchInterval: 5000 }
  )
  const port = ports.data?.at(0)?.port
  useEffect(() => {
    if (open && unseen) see("preview")
  }, [open, unseen, see])
  return (
    <FeatureTip
      env={env}
      feature="preview"
      anchor={anchor}
      active={!open && port !== undefined}
      when="first open port"
      title={`${sandbox.name} serves an app on port ${port}`}
      side="bottom"
      align="center"
      action={{ label: "Open the preview", onClick: onOpen }}
    >
      The Preview tab shows it here, with its own address bar. It runs on the
      computer, not on your machine.
    </FeatureTip>
  )
}
