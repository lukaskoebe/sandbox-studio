import type { ReactNode } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { Link } from "@tanstack/react-router"
import { toast } from "sonner"
import { CaretRightIcon, EyeIcon } from "@phosphor-icons/react"
import { useDecideApproval } from "@/components/approval-decision"
import { refreshMcp } from "@/components/mcp/tools"
import { setListOpen } from "@/components/needs-you"
import { SectionHeader } from "@/components/section-header"
import { StatusDot, type Status } from "@/components/status-dot"
import { Button } from "@/components/ui/button"
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/components/ui/collapsible"
import { Spinner } from "@/components/ui/spinner"
import { $api, errorMessage, type Approval } from "@/lib/api/client"
import { useClaimedApprovals } from "@/lib/approval-claims"
import { plural } from "@/lib/approval-kinds"
import { type McpWatch } from "@/lib/mcp"
import { dated, when } from "@/lib/time"
import { cn } from "@/lib/utils"

const stateDots: Record<McpWatch["state"], { status: Status; label: string }> =
  {
    pending: { status: "waiting", label: "Waiting for you" },
    active: { status: "running", label: "Watching" },
    fired: { status: "stopped", label: "Fired" },
    expired: { status: "stopped", label: "Ran out of time" },
    stopped: { status: "stopped", label: "Stopped" },
    failed: { status: "failed", label: "Failed" },
  }

/** A watch's interval: "every 2 min", "every 30 s", "every 1 h". */
export function every(seconds: number) {
  return `every ${duration(seconds)}`
}

/** A duration in seconds: "2 h", "90 min", "45 s". */
function duration(seconds: number) {
  if (seconds % 3600 === 0) return `${seconds / 3600} h`
  if (seconds % 60 === 0) return `${seconds / 60} min`
  return `${seconds} s`
}

function live(w: McpWatch) {
  return w.state === "pending" || w.state === "active"
}

type Cause = NonNullable<McpWatch["cause"]>

/** What a watch names, for the words of why it ended. */
type Named = { tool: string; server: string; computer: string }

/** Why a watch ended without firing, as the user reads it; the agent reads its reason. */
const causeWords: Record<Cause, (w: Named) => string> = {
  "stopped-user": () => "You stopped it",
  "stopped-agent": () => "Its agent stopped it",
  "scripting-off": (w) => `You turned Scripting off for ${w.server}`,
  "server-off": (w) => `You turned ${w.server} off`,
  unassigned: (w) => `${w.server} was taken from ${w.computer}`,
  deleted: (w) => `You deleted ${w.server}`,
  "tool-off": (w) => `You turned ${w.tool} off`,
  "tool-review": (w) => `${w.tool} went to Review`,
  "tool-changed": (w) => `${w.tool}'s definition changed`,
  "tool-gone": (w) => `${w.server} no longer lists ${w.tool}`,
  "not-read": (w) => `${w.tool} no longer says it only reads`,
  refused: () => "You said not now",
  dismissed: () => "You closed its card",
  unanswered: () => "Its card waited a day without an answer",
  time: () => "Its time ran out",
  errors: () => "It failed",
}

/** The first line of a text, for a fired watch's result in a row. */
function firstLine(s: string) {
  return s.trim().split("\n")[0] ?? ""
}

/**
 * How a watch ended, for the user: the result's first line for one that fired, else why it
 * ended in their words, with the tool's error for one that failed.
 */
export function endWords(w: {
  state?: string
  event?: string
  cause?: Cause
  reason?: string
  result?: string
  named: Named
}): string | undefined {
  if (w.state === "fired" || w.event === "fired")
    return w.result ? `Fired: ${firstLine(w.result)}` : "Fired"
  if (!w.cause) return w.reason
  const words = causeWords[w.cause](w.named)
  if (w.cause === "errors" && w.reason) return `${words}: ${w.reason}`
  if (w.cause === "refused" && w.reason?.includes(": "))
    return `${words}: ${w.reason.slice(w.reason.indexOf(": ") + 2)}`
  return words
}

/**
 * A watch's condition: "fires when the answer changes", or on its jq; under a "Fires" label,
 * `bare` leaves out "fires".
 */
function Fires({
  until,
  select,
  bare = false,
}: {
  until?: string
  select?: string
  bare?: boolean
}) {
  const fires = bare ? "when" : "fires when"
  if (until)
    return (
      <>
        {fires} <code className="font-mono break-all">{until}</code>
      </>
    )
  if (select)
    return (
      <>
        {fires} <code className="font-mono break-all">{select}</code> changes
      </>
    )
  return <>{fires} the answer changes</>
}

/** A watch's arguments as one line of JSON, or nothing for none. */
function argsLine(args: unknown) {
  const json = JSON.stringify(args ?? {})
  return json === "{}" ? "" : json
}

/** The arguments, in mono, cut to one line; the whole in its tooltip. */
function Args({ args }: { args: unknown }) {
  const line = argsLine(args)
  if (!line) return null
  return (
    <span className="block truncate font-mono" title={line}>
      {line}
    </span>
  )
}

/** The environment's watches: a computer's, a server's, or all. */
export function useWatches(
  env: string,
  filter: { sandboxId?: string; mcpId?: string }
) {
  return $api.useQuery("get", "/api/environments/{env}/mcp/watches", {
    params: { path: { env }, query: { ...filter, limit: 50 } },
  })
}

function StopButton({ env, watch }: { env: string; watch: McpWatch }) {
  const queryClient = useQueryClient()
  const stop = $api.useMutation(
    "post",
    "/api/environments/{env}/mcp/watches/{id}/stop",
    {
      onSettled: () => refreshMcp(queryClient),
      onError: (err) =>
        toast.error("Could not stop the watch", {
          description: errorMessage(err),
        }),
    }
  )
  return (
    <Button
      size="xs"
      variant="outline"
      disabled={stop.isPending}
      aria-label={`Stop the watch of ${watch.tool}`}
      onClick={() => stop.mutate({ params: { path: { env, id: watch.id } } })}
    >
      {stop.isPending && <Spinner />}
      Stop
    </Button>
  )
}

/**
 * Where a waiting watch's card is: the top bar's list opens on it, or, where the page shows it
 * already or the list doesn't have it, Home.
 */
function AnswerLink({ env, approvalId }: { env: string; approvalId?: string }) {
  const claimed = useClaimedApprovals()
  const className = "underline underline-offset-4 hover:text-foreground"
  if (approvalId && !claimed.has(approvalId))
    return (
      <button
        type="button"
        className={className}
        onClick={() => setListOpen(true)}
      >
        Answer its card
      </button>
    )
  return (
    <Link to="/e/$env" params={{ env }} className={className}>
      Answer it on Home
    </Link>
  )
}

/** One watch: what it calls, how often and until when, its note and how it ended. */
function WatchRow({
  env,
  w,
  show,
}: {
  env: string
  w: McpWatch
  show: "computer" | "server"
}) {
  const dot = stateDots[w.state]
  const ended = endWords({
    state: w.state,
    cause: w.cause,
    reason: w.reason,
    result: w.result,
    named: { tool: w.tool, server: w.server, computer: w.computer },
  })
  return (
    <li
      aria-label={`Watch of ${w.tool}`}
      className={cn(
        "flex min-w-0 items-start gap-2.5 border-t border-border/60 py-2 first:border-t-0 first:pt-0 last:pb-0",
        !live(w) && "text-muted-foreground"
      )}
    >
      <span className="grid min-w-0 flex-1 gap-0.5">
        <span className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-0.5">
          <span className="truncate font-mono text-foreground">
            {show === "server" ? `${w.server} ${w.tool}` : w.tool}
          </span>
          <StatusDot status={dot.status} label={dot.label} />
          {w.state === "pending" && (
            <AnswerLink env={env} approvalId={w.approvalId} />
          )}
        </span>
        <span className="text-muted-foreground">
          {show === "computer" && <>{w.computer} · </>}
          {every(w.everySeconds)} ·{" "}
          {w.state === "pending"
            ? `for ${duration(w.forSeconds)} once allowed`
            : live(w)
              ? `ends ${dated(w.endsAt)}`
              : w.endedAt
                ? `ended ${when(w.endedAt)}`
                : "ended"}{" "}
          · {plural(w.calls, "call")} ·{" "}
          <Fires until={w.until} select={w.select} />
        </span>
        <Args args={w.arguments} />
        {w.note && <span className="break-words">{w.note}</span>}
        {!live(w) && ended && <span className="break-words">{ended}</span>}
      </span>
      {live(w) && <StopButton env={env} watch={w} />}
    </li>
  )
}

/**
 * Watches as a list. `show` says whether a row names its computer (on a server's page) or its
 * server (on a computer's).
 */
function WatchList({
  env,
  watches,
  show,
}: {
  env: string
  watches: McpWatch[]
  show: "computer" | "server"
}) {
  return (
    <ul className="grid">
      {watches.map((w) => (
        <WatchRow key={w.id} env={env} w={w} show={show} />
      ))}
    </ul>
  )
}

/**
 * A server's watches, on its page: what its agents have Studio call on the host, every so often,
 * until an answer changes (docs/design/mcp-scripting.md#watches). Live ones first, then the ones
 * that ended in the last week, newest first.
 */
export function ServerWatches({ env, mcpId }: { env: string; mcpId: string }) {
  const watches = useWatches(env, { mcpId })
  const list = watches.data ?? []
  return (
    <section aria-label="Watches" className="grid gap-2">
      <SectionHeader
        title="Watches"
        icon={EyeIcon}
        count={watches.data ? list.filter(live).length : undefined}
      />
      {watches.isPending ? (
        <Spinner className="mx-auto block" />
      ) : list.length === 0 ? (
        <p className="text-xs text-muted-foreground">
          No watches. With Scripting on, an agent can have Studio call one of
          the server's read tools every so often and wake it when the answer
          changes: <span className="font-mono">studio mcp watch</span>.
        </p>
      ) : (
        <div className="rounded-(--radius) border bg-card px-4 py-3 text-xs">
          <WatchList env={env} watches={list} show="computer" />
        </div>
      )}
    </section>
  )
}

/**
 * A computer's watches, for its Details tab: the live ones, and those that ended this week
 * folded under their count. Nothing when it has none.
 */
export function ComputerWatches({
  env,
  sandboxId,
  children,
}: {
  env: string
  sandboxId: string
  /** The card around the list. */
  children: (list: ReactNode, live: number) => ReactNode
}) {
  const watches = useWatches(env, { sandboxId })
  const list = watches.data ?? []
  if (list.length === 0) return null
  const running = list.filter(live)
  const ended = list.filter((w) => !live(w))
  return children(
    <div className="grid gap-2 text-xs">
      {running.length > 0 ? (
        <WatchList env={env} watches={running} show="server" />
      ) : (
        <p className="text-muted-foreground">No watch runs now.</p>
      )}
      {ended.length > 0 && (
        <Collapsible className="group/ended min-w-0">
          <CollapsibleTrigger className="flex items-center gap-1 text-muted-foreground outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring/30">
            <CaretRightIcon className="size-3 transition-transform group-data-[open]/ended:rotate-90" />
            {ended.length} ended this week
          </CollapsibleTrigger>
          <CollapsibleContent className="mt-2">
            <WatchList env={env} watches={ended} show="server" />
          </CollapsibleContent>
        </Collapsible>
      )}
    </div>,
    running.length
  )
}

type WatchPayload = NonNullable<Approval["mcpWatch"]>

/** What a watch calls: the server's tool, with its server. */
function WatchTarget({ env, p }: { env: string; p: WatchPayload }) {
  return (
    <>
      <span className="font-mono text-foreground">{p.tool}</span> of{" "}
      <Link
        to="/e/$env/settings/mcp/$id"
        params={{ env, id: p.mcpId }}
        className="underline-offset-4 hover:underline"
      >
        {p.title}{" "}
        <span className="font-mono text-muted-foreground">{p.mcp}</span>
      </Link>
    </>
  )
}

function who(p: { computer: string; teammate?: string }) {
  return p.teammate ? `${p.teammate} on ${p.computer}` : p.computer
}

type Action = "allow" | "deny" | "dismiss"

function useAnswer(approval: Approval) {
  const decide = useDecideApproval()
  const send = (action: Action) =>
    decide.mutate({
      params: { path: { env: approval.environmentId, id: approval.id } },
      body: { action, scope: "environment" },
    })
  const busy = (action: Action) =>
    decide.isPending && decide.variables.body.action === action
  return { send, busy, pending: decide.isPending }
}

/** The list's buttons: Not now / Allow for a watch's card, Seen for its news on Home. */
export function McpWatchActions({ approval }: { approval: Approval }) {
  const { send, busy, pending } = useAnswer(approval)
  if (approval.kind === "mcp.watched")
    return (
      <Button
        size="sm"
        variant="outline"
        disabled={pending}
        onClick={() => send("dismiss")}
      >
        {busy("dismiss") && <Spinner />}
        Seen
      </Button>
    )
  return (
    <>
      <Button
        size="sm"
        variant="outline"
        disabled={pending}
        onClick={() => send("deny")}
      >
        {busy("deny") && <Spinner />}
        Not now
      </Button>
      <Button size="sm" disabled={pending} onClick={() => send("allow")}>
        {busy("allow") && <Spinner />}
        Allow watch
      </Button>
    </>
  )
}

/** The watch's terms: arguments, interval, duration, condition and note. */
function WatchTerms({ p }: { p: WatchPayload }) {
  const args = argsLine(p.arguments)
  return (
    <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-0.5">
      {args && (
        <>
          <dt className="text-muted-foreground">Arguments</dt>
          <dd className="font-mono break-all">{args}</dd>
        </>
      )}
      <dt className="text-muted-foreground">Calls</dt>
      <dd>
        {every(p.everySeconds)} for {duration(p.forSeconds)} from when you allow
        it
      </dd>
      <dt className="text-muted-foreground">Fires</dt>
      <dd>
        <Fires until={p.until} select={p.select} bare />
      </dd>
      {p.note && (
        <>
          <dt className="text-muted-foreground">Note</dt>
          <dd className="break-words">{p.note}</dd>
        </>
      )}
    </dl>
  )
}

/** Where a watch's news goes once it fires: its chat, waking its computer, or Home. */
function newsGoes(p: WatchPayload) {
  if (!p.chatId)
    return "shows its news here on Home when it fires, as no chat started it"
  const chat = p.teammate ? `${p.teammate}'s chat` : "the agent's chat"
  return `tells ${chat} when it fires, starting ${p.computer} if it's off`
}

/**
 * Answers an mcp.watch card: an agent wants Studio to watch a read tool at Review. One answer
 * covers the whole watch: allowed, its calls run without cards of their own until it fires or
 * ends, and its time starts then.
 */
export function McpWatchDecision({ approval }: { approval: Approval }) {
  const p = approval.mcpWatch
  if (!p) return null
  const env = approval.environmentId
  return (
    <div className="grid min-w-0 gap-2 text-xs">
      <p className="text-muted-foreground">
        <span className="text-foreground">{who(p)}</span> wants Studio to watch{" "}
        <WatchTarget env={env} p={p} />, which is at Review. Allow starts it:
        Studio calls the tool {every(p.everySeconds)} for{" "}
        {duration(p.forSeconds)} from when you allow it, without asking you each
        time, and {newsGoes(p)}.
      </p>
      <WatchTerms p={p} />
      {approval.status === "pending" && (
        <div className="flex flex-wrap items-center justify-end gap-1.5">
          <McpWatchActions approval={approval} />
        </div>
      )}
    </div>
  )
}

const eventWords: Record<NonNullable<WatchPayload["event"]>, string> = {
  started: "Started",
  fired: "Fired",
  stopped: "Stopped",
  expired: "Ran out of time",
  failed: "Failed",
}

/**
 * A watch's arguments, its note and how it ended, a line each, in full on hover: its details
 * in Activity.
 */
export function WatchDetails({ approval }: { approval: Approval }) {
  const p = approval.mcpWatch
  if (!p) return null
  const ended =
    p.event !== "fired" && p.event !== "started"
      ? endWords({
          event: p.event,
          cause: p.cause,
          reason: p.reason,
          named: { tool: p.tool, server: p.mcp, computer: p.computer },
        })
      : undefined
  return (
    <div className="grid min-w-0">
      <Args args={p.arguments} />
      {p.note && (
        <span className="block truncate" title={p.note}>
          Note: {p.note}
        </span>
      )}
      {ended && (
        <span className="block truncate" title={ended}>
          {ended}
        </span>
      )}
    </div>
  )
}

/** One watch's news: what it watched, when and how it ended, its note and result. */
function NewsItem({
  env,
  p,
  first,
}: {
  env: string
  p: WatchPayload
  first: boolean
}) {
  const ended = endWords({
    event: p.event,
    cause: p.cause,
    reason: p.reason,
    named: { tool: p.tool, server: p.mcp, computer: p.computer },
  })
  return (
    <li
      className={cn(
        "grid min-w-0 gap-1",
        !first && "border-t border-border/60 pt-2"
      )}
    >
      <p className="text-muted-foreground">
        {p.event ? eventWords[p.event] : "Watch"}
        {p.endedAt && <> {dated(p.endedAt)}</>}: <WatchTarget env={env} p={p} />
        , {who(p)}
      </p>
      <Args args={p.arguments} />
      {p.note && <p className="break-words">Note: {p.note}</p>}
      {p.event !== "fired" && p.event !== "started" && ended && (
        <p className="break-words">{ended}</p>
      )}
      {p.result && (
        <pre className="max-h-48 overflow-auto rounded-(--radius) border bg-muted/40 px-2 py-1.5 font-mono text-caption whitespace-pre-wrap">
          {p.result}
        </pre>
      )}
    </li>
  )
}

/**
 * What became of a watch, in Activity; on Home, a computer's news no chat heard of, newest
 * first, in one card until you have seen it.
 */
export function McpWatchedRecord({ approval }: { approval: Approval }) {
  const p = approval.mcpWatch
  if (!p?.event) return null
  const env = approval.environmentId
  const items = [p, ...(p.earlier ?? [])]
  return (
    <div className="grid min-w-0 gap-2 text-xs">
      <ul className="grid gap-2">
        {items.map((item, i) => (
          <NewsItem
            key={`${item.watchId}-${item.event}`}
            env={env}
            p={item}
            first={i === 0}
          />
        ))}
      </ul>
      {approval.status === "pending" ? (
        <p className="text-muted-foreground">
          {p.chatId
            ? "Studio couldn't write into the agent's chat, so it shows here."
            : "No chat started it, so it shows here."}
        </p>
      ) : (
        <p className="text-muted-foreground">
          {p.delivered === "chat" && "Studio wrote it into the agent's chat."}
          {p.delivered === "wait" && "The command that waited for it got it."}
          {p.delivered === "home" &&
            approval.status !== "dismissed" &&
            "No chat heard of it, so it went to Home."}
        </p>
      )}
      {approval.status === "pending" && (
        <div className="flex justify-end">
          <McpWatchActions approval={approval} />
        </div>
      )}
    </div>
  )
}
