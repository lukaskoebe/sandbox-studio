import type { ReactNode } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { Link } from "@tanstack/react-router"
import { toast } from "sonner"
import { EyeIcon } from "@phosphor-icons/react"
import { useDecideApproval } from "@/components/approval-decision"
import { refreshMcp } from "@/components/mcp/tools"
import { SectionHeader } from "@/components/section-header"
import { StatusDot, type Status } from "@/components/status-dot"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import { $api, errorMessage, type Approval } from "@/lib/api/client"
import type { McpWatch } from "@/lib/mcp"
import { clock, when } from "@/lib/time"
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
  if (seconds % 3600 === 0) return `every ${seconds / 3600} h`
  if (seconds % 60 === 0) return `every ${seconds / 60} min`
  return `every ${seconds} s`
}

function live(w: McpWatch) {
  return w.state === "pending" || w.state === "active"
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
 * Watches as a list: what each calls, how often and until when, its note or why it ended, and
 * Stop for a live one. `show` says whether a row names its computer (on a server's page) or its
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
      {watches.map((w) => {
        const dot = stateDots[w.state]
        const note = live(w) ? w.note : w.reason || w.note
        return (
          <li
            key={w.id}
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
              </span>
              <span className="text-muted-foreground">
                {show === "computer" && <>{w.computer} · </>}
                {every(w.everySeconds)} ·{" "}
                {live(w)
                  ? `until ${clock(w.endsAt)}`
                  : w.endedAt
                    ? `ended ${when(w.endedAt)}`
                    : "ended"}{" "}
                · {w.calls === 1 ? "1 call" : `${w.calls} calls`}
                {w.until ? (
                  <>
                    {" "}
                    · until <span className="font-mono">{w.until}</span>
                  </>
                ) : w.select ? (
                  <>
                    {" "}
                    · on <span className="font-mono">{w.select}</span>
                  </>
                ) : null}
              </span>
              {note && <span className="break-words">{note}</span>}
            </span>
            {live(w) && <StopButton env={env} watch={w} />}
          </li>
        )
      })}
    </ul>
  )
}

/**
 * A server's watches, on its page: what its agents have Studio call on the host, every so often,
 * until an answer changes (docs/design/mcp-scripting.md#watches).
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

/** A computer's watches, for its Details tab: nothing when it has none. */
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
  return children(
    <WatchList env={env} watches={list} show="server" />,
    list.filter(live).length
  )
}

type WatchPayload = NonNullable<Approval["mcpWatch"]>

/** What a watch calls: the server's tool, with its arguments. */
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

function duration(seconds: number) {
  if (seconds % 3600 === 0) return `${seconds / 3600} h`
  if (seconds % 60 === 0) return `${seconds / 60} min`
  return `${seconds} s`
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
  const json = JSON.stringify(p.arguments ?? {})
  const args = json === "{}" ? "" : json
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
        {every(p.everySeconds)} for {duration(p.forSeconds)}
      </dd>
      <dt className="text-muted-foreground">Fires</dt>
      <dd>
        {p.until ? (
          <>
            once <span className="font-mono break-all">{p.until}</span> holds
          </>
        ) : p.select ? (
          <>
            when <span className="font-mono break-all">{p.select}</span> changes
          </>
        ) : (
          "when the answer changes"
        )}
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

/**
 * Answers an mcp.watch card: an agent wants Studio to watch a read tool at Review. One answer
 * covers the whole watch: allowed, its calls run without cards of their own until it fires or
 * ends.
 */
export function McpWatchDecision({ approval }: { approval: Approval }) {
  const p = approval.mcpWatch
  if (!p) return null
  const env = approval.environmentId
  return (
    <div className="grid min-w-0 gap-2 text-xs">
      <p className="text-muted-foreground">
        <span className="text-foreground">{who(p)}</span> wants Studio to watch{" "}
        <WatchTarget env={env} p={p} />. The tool is at Review: allowed, the
        watch's calls run without asking you each time, until it fires or its
        time runs out.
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
  started: "started watching",
  fired: "'s watch fired:",
  stopped: "'s watch stopped:",
  expired: "'s watch ran out of time:",
  failed: "'s watch failed:",
}

/** What became of a watch, in Activity; a fired or failed one no chat heard of, on Home. */
export function McpWatchedRecord({ approval }: { approval: Approval }) {
  const p = approval.mcpWatch
  if (!p?.event) return null
  const env = approval.environmentId
  return (
    <div className="grid min-w-0 gap-2 text-xs">
      <p className="text-muted-foreground">
        <span className="text-foreground">{who(p)}</span>
        {eventWords[p.event]} <WatchTarget env={env} p={p} />
        {p.reason && <>: {p.reason}</>}
        {p.delivered === "chat" && ". Studio wrote it into the agent's chat."}
        {p.delivered === "wait" && ". The command that waited for it got it."}
        {p.delivered === "home" &&
          (p.chatId
            ? ". Studio couldn't write into the agent's chat."
            : ". No chat started it, so it shows here.")}
      </p>
      {p.note && <p className="break-words">Note: {p.note}</p>}
      {p.result && (
        <pre className="max-h-48 overflow-auto rounded-(--radius) border bg-muted/40 px-2 py-1.5 font-mono text-caption whitespace-pre-wrap">
          {p.result}
        </pre>
      )}
      {approval.status === "pending" && (
        <div className="flex justify-end">
          <McpWatchActions approval={approval} />
        </div>
      )}
    </div>
  )
}
