import { Fragment, useState } from "react"
import { Link } from "@tanstack/react-router"
import { ArrowsLeftRightIcon, CaretRightIcon } from "@phosphor-icons/react"
import { CountPill } from "@/components/count-pill"
import { Ident } from "@/components/ident"
import { WaitingRequests, approvalHost } from "@/components/waiting-requests"
import { StatusDot, type Status } from "@/components/status-dot"
import {
  Empty,
  EmptyDescription,
  EmptyHeader,
  EmptyTitle,
} from "@/components/ui/empty"
import {
  RecordedRequests,
  RecordingControl,
  useRecording,
} from "@/components/recorded-requests"
import { ScrollArea } from "@/components/ui/scroll-area"
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from "@/components/ui/sheet"
import { Spinner } from "@/components/ui/spinner"
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs"
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip"
import { usePendingApprovals } from "@/hooks/use-pending-approvals"
import {
  $api,
  errorMessage,
  type Connection,
  type Sandbox,
} from "@/lib/api/client"
import { waitingConnections } from "@/lib/connection-holds"
import { cn, formatBytes, hostPort } from "@/lib/utils"

/** A sandbox's Connections, as a sheet over the page. */
export function ConnectionsSheet({
  env,
  sandbox,
  open,
  onOpenChange,
}: {
  env: string
  sandbox: Sandbox
  open: boolean
  onOpenChange: (open: boolean) => void
}) {
  return (
    <Sheet open={open} onOpenChange={onOpenChange}>
      <SheetContent className="data-[side=right]:w-full data-[side=right]:sm:max-w-lg">
        <SheetHeader>
          <SheetTitle>Connections</SheetTitle>
          <SheetDescription className="sr-only">
            Where {sandbox.name} connects
          </SheetDescription>
        </SheetHeader>
        <ScrollArea className="min-h-0 flex-1">
          <ConnectionsPanel env={env} sandbox={sandbox} />
        </ScrollArea>
      </SheetContent>
    </Sheet>
  )
}

/**
 * The body of a sandbox's Connections panel: what waits for an answer, where it connects, newest
 * first and grouped by registrable domain, and the requests a recording of its intercepted
 * traffic kept.
 */
export function ConnectionsPanel({
  env,
  sandbox,
}: {
  env: string
  sandbox: Sandbox
}) {
  const recording = useRecording(env, sandbox.id)
  const state = recording.data
  const [tab, setTab] = useState<"connections" | "requests">("connections")
  const recorded = !!state && (state.recording || state.count > 0)
  const pending = usePendingApprovals()
  const waiting = waitingConnections(pending.data, sandbox.id)
  const log = (
    <ConnectionLog
      env={env}
      id={sandbox.id}
      waiting={waiting.map(approvalHost)}
    />
  )
  return (
    <>
      <p className="px-4 pt-3 pb-2 text-xs text-muted-foreground">
        Where {sandbox.name} connects, newest first, a domain reached more than
        once as one row. The rules are on the{" "}
        <Link
          to="/e/$env/network"
          params={{ env }}
          className="underline underline-offset-4 hover:text-foreground"
        >
          Network
        </Link>{" "}
        page.
      </p>
      <WaitingRequests approvals={waiting} sandbox={sandbox} />
      <RecordingControl
        env={env}
        id={sandbox.id}
        name={sandbox.name}
        state={state}
      />
      {recorded ? (
        <Tabs
          value={tab}
          onValueChange={(v: "connections" | "requests") => setTab(v)}
          className="min-h-0 flex-1"
        >
          <TabsList className="mx-4">
            <TabsTrigger value="connections">Connections</TabsTrigger>
            <TabsTrigger value="requests">
              Requests
              <CountPill count={state.count} />
            </TabsTrigger>
          </TabsList>
          <TabsContent value="connections" className="flex min-h-0 flex-col">
            {log}
          </TabsContent>
          <TabsContent value="requests">
            <RecordedRequests
              env={env}
              id={sandbox.id}
              name={sandbox.name}
              recording={state.recording}
            />
          </TabsContent>
        </Tabs>
      ) : (
        log
      )}
    </>
  )
}

/** A verdict as one of the four statuses: held for you is waiting, allowed is running. One that gave up has stopped waiting. */
const verdictStatus: Record<string, Status> = {
  open: "stopped",
  allowed: "running",
  denied: "failed",
  failed: "failed",
  undecided: "stopped",
  pending: "waiting",
}

/** A connection's dot and its verdict as its word. A failed one explains itself in a tooltip. */
function VerdictDot({ conn }: { conn: Connection }) {
  const dot = (
    <StatusDot
      status={verdictStatus[conn.verdict] ?? "stopped"}
      label={conn.verdict}
      className="shrink-0"
    />
  )
  if (conn.verdict !== "failed" || !conn.error) return dot
  return (
    <Tooltip>
      <TooltipTrigger render={<span className="inline-flex shrink-0" />}>
        {dot}
      </TooltipTrigger>
      <TooltipContent>{conn.error}</TooltipContent>
    </Tooltip>
  )
}

/** Mounted only while the panel is open, so the log refreshes only then. */
function ConnectionLog({
  env,
  id,
  waiting,
}: {
  env: string
  id: string
  /** The hosts answered above the log, whose held connections aren't repeated in it. */
  waiting: string[]
}) {
  const conns = $api.useQuery(
    "get",
    "/api/environments/{env}/sandboxes/{id}/connections",
    { params: { path: { env, id } } },
    { refetchInterval: 2000 }
  )
  // The domains opened, by name, so they stay open as the log refreshes.
  const [open, setOpen] = useState<Set<string>>(() => new Set())

  if (conns.isPending) return <Spinner className="m-auto" />
  if (conns.isError) {
    return (
      <p className="px-4 text-xs text-destructive">
        {errorMessage(conns.error)}
      </p>
    )
  }
  const list = (conns.data ?? []).filter(
    (c) =>
      c.verdict !== "pending" || !waiting.includes(hostPort(c.host, c.port))
  )
  if (list.length === 0) {
    if (waiting.length > 0) return null
    return (
      <Empty className="mx-4 mb-4">
        <EmptyHeader>
          <EmptyTitle>No connections yet</EmptyTitle>
          <EmptyDescription>
            Connections from this computer show up here as it makes them.
          </EmptyDescription>
        </EmptyHeader>
      </Empty>
    )
  }

  // A held connection without a card above stays in sight on top, not inside its domain's
  // group; the rest group by registrable domain, the domain last reached first.
  const held = list.filter((c) => c.verdict === "pending")
  const groups = groupBySite(list.filter((c) => c.verdict !== "pending"))
  return (
    <ScrollArea className="min-h-0 flex-1" viewportClassName="px-4 pb-4">
      {waiting.length > 0 && (
        <h3 className="section-label text-muted-foreground">Earlier</h3>
      )}
      <ul>
        {held.map((c) => (
          <ConnectionRow key={c.id} conn={c} />
        ))}
        {groups.map((g) =>
          g.conns.length === 1 ? (
            <ConnectionRow key={g.site} conn={g.conns[0]} />
          ) : (
            <SiteGroup
              key={g.site}
              site={g.site}
              conns={g.conns}
              open={open.has(g.site)}
              onOpenChange={(o) =>
                setOpen((prev) => {
                  const next = new Set(prev)
                  if (o) next.add(g.site)
                  else next.delete(g.site)
                  return next
                })
              }
            />
          )
        )}
      </ul>
    </ScrollArea>
  )
}

/** The connections by registrable domain, in the order of each domain's newest. */
function groupBySite(conns: Connection[]) {
  const bySite = new Map<string, Connection[]>()
  for (const c of conns) {
    const site = c.site || c.host
    bySite.set(site, [...(bySite.get(site) ?? []), c])
  }
  return [...bySite].map(([site, list]) => ({ site, conns: list }))
}

/**
 * host:port in monospace that wraps after a dot of the host, or a colon of an IPv6 address, so
 * the port stays with the host's last label on a narrow screen: "codeload.github.com:" never
 * ends a line with the port on the next. A label too long for a line still breaks within.
 */
function HostPort({ host, port }: { host: string; port: number }) {
  const text = hostPort(host, port)
  const tail = port ? `:${port}` : ""
  const head = text.slice(0, text.length - tail.length)
  const labels = head.match(/[^.:]*[.:]|[^.:]+$/g) ?? [head]
  labels[labels.length - 1] += tail
  return (
    <span className="min-w-0 flex-1 font-mono [overflow-wrap:anywhere]">
      {labels.map((l, i) => (
        <Fragment key={i}>
          {i > 0 && <wbr />}
          {l}
        </Fragment>
      ))}
    </span>
  )
}

/** One connection: its verdict, host and time, and where its name came from and its bytes. */
function ConnectionRow({
  conn: c,
  nested = false,
}: {
  conn: Connection
  nested?: boolean
}) {
  return (
    <li
      className={cn(
        "grid gap-1 py-2 text-xs",
        // Every top row has the inset a domain's row needs for its hover, so the dots align.
        nested ? "border-t pr-1 first:border-t-0" : "border-b px-1"
      )}
    >
      <div className="flex min-w-0 items-center gap-2">
        <VerdictDot conn={c} />
        <HostPort host={c.host} port={c.port} />
        <time
          dateTime={c.started}
          className="shrink-0 font-mono text-caption text-muted-foreground tabular-nums"
        >
          {new Date(c.started).toLocaleTimeString()}
        </time>
      </div>
      <div className="flex min-w-0 items-center gap-2 pl-4 text-caption text-muted-foreground">
        <span className="min-w-0 truncate">{c.source}</span>
        {c.intercepted && <InterceptedMarker conn={c} />}
        <span className="ml-auto shrink-0 font-mono whitespace-nowrap tabular-nums">
          ↑ {formatBytes(c.sent)} ↓ {formatBytes(c.received)}
        </span>
      </div>
      {/* Why it was refused, such as a name that resolves to a private address, which the
          sandbox only saw as a name that doesn't exist. */}
      {c.verdict === "denied" && c.error && (
        <p
          data-testid="connection-reason"
          className="pl-4 text-caption/relaxed [overflow-wrap:anywhere] text-muted-foreground"
        >
          {sentence(c.error)}
        </p>
      )}
    </li>
  )
}

/** A reason as Studio words it, lower case, as a sentence of its own. */
function sentence(text: string) {
  const s = text.charAt(0).toUpperCase() + text.slice(1)
  return /[.!?]$/.test(s) ? s : `${s}.`
}

/**
 * A domain reached more than once, as one row: its latest verdict, how many connections and
 * when the last was, the hosts reached and the bytes. It opens to the connections, indented.
 */
function SiteGroup({
  site,
  conns,
  open,
  onOpenChange,
}: {
  site: string
  conns: Connection[]
  open: boolean
  onOpenChange: (open: boolean) => void
}) {
  const latest = conns[0]
  const hosts = [...new Set(conns.map((c) => hostPort(c.host, c.port)))]
  const verdicts = new Map<string, number>()
  for (const c of conns)
    verdicts.set(c.verdict, (verdicts.get(c.verdict) ?? 0) + 1)
  // Every verdict is named once the domain had more than one kind, so a denial among the
  // allowed ones isn't missed.
  const tally =
    verdicts.size > 1
      ? [...verdicts].map(([v, n]) => `${n} ${v}`).join(", ")
      : undefined
  const sent = conns.reduce((n, c) => n + c.sent, 0)
  const received = conns.reduce((n, c) => n + c.received, 0)
  const panel = `connections-${site}`
  return (
    <li className="border-b text-xs">
      <button
        type="button"
        aria-expanded={open}
        aria-controls={panel}
        aria-label={`${site}, ${conns.length} connections, latest ${latest.verdict}`}
        onClick={() => onOpenChange(!open)}
        className="grid w-full min-w-0 gap-1 rounded-sm px-1 py-2 text-left outline-none hover:bg-muted/60 focus-visible:ring-2 focus-visible:ring-ring/40"
      >
        <span className="flex min-w-0 items-center gap-2">
          <VerdictDot conn={latest} />
          <Ident className="min-w-0 flex-1">{site}</Ident>
          <CountPill count={conns.length} />
          <time
            dateTime={latest.started}
            className="shrink-0 font-mono text-caption text-muted-foreground tabular-nums"
          >
            {new Date(latest.started).toLocaleTimeString()}
          </time>
          <CaretRightIcon
            aria-hidden
            className={cn(
              "size-3 shrink-0 text-muted-foreground transition-transform",
              open && "rotate-90"
            )}
          />
        </span>
        <span className="flex min-w-0 items-center gap-2 pl-4 text-caption text-muted-foreground">
          <span className="min-w-0 truncate">
            {tally ? `${tally} · ` : ""}
            {hosts.join(", ")}
          </span>
          <span className="ml-auto shrink-0 font-mono whitespace-nowrap tabular-nums">
            ↑ {formatBytes(sent)} ↓ {formatBytes(received)}
          </span>
        </span>
        {/* Opened, each connection says its own. */}
        {!open && latest.verdict === "denied" && latest.error && (
          <span
            data-testid="connection-reason"
            className="pl-4 text-caption/relaxed [overflow-wrap:anywhere] text-muted-foreground"
          >
            {sentence(latest.error)}
          </span>
        )}
      </button>
      {open && (
        <ul
          id={panel}
          aria-label={`Connections to ${site}`}
          className="mb-2 ml-1 border-l pl-3"
        >
          {conns.map((c) => (
            <ConnectionRow key={c.id} conn={c} nested />
          ))}
        </ul>
      )}
    </li>
  )
}

/**
 * Marks a connection Studio handled itself. A request Studio refused explains
 * itself in the tooltip, unless the verdict badge or the row's reason already shows it.
 */
function InterceptedMarker({ conn }: { conn: Connection }) {
  const reason =
    conn.verdict === "failed" || conn.verdict === "denied"
      ? undefined
      : conn.error
  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <span
            className={cn(
              "inline-flex",
              reason
                ? "text-amber-600 dark:text-amber-400"
                : "text-muted-foreground"
            )}
          />
        }
      >
        <ArrowsLeftRightIcon className="size-3.5" />
      </TooltipTrigger>
      <TooltipContent>
        <span className="grid gap-1">
          <span>
            Studio handled the HTTP requests (a proxy or Caddy rule, or a host
            with secrets)
          </span>
          {reason && <span>{reason}</span>}
        </span>
      </TooltipContent>
    </Tooltip>
  )
}
