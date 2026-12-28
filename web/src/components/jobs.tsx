import { useEffect, useRef, useState, type ReactNode } from "react"
import { useQueryClient, type QueryClient } from "@tanstack/react-query"
import { Link } from "@tanstack/react-router"
import { toast } from "sonner"
import {
  CaretRightIcon,
  FileTextIcon,
  RobotIcon,
  StopIcon,
  TerminalWindowIcon,
} from "@phosphor-icons/react"
import { useDecideApproval } from "@/components/approval-decision"
import { StatusDot, type Status } from "@/components/status-dot"
import { Button } from "@/components/ui/button"
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/components/ui/collapsible"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Spinner } from "@/components/ui/spinner"
import {
  $api,
  errorMessage,
  errorStatus,
  type Approval,
} from "@/lib/api/client"
import type { components } from "@/lib/api/schema.gen"
import { dated, lasted } from "@/lib/time"
import { cn } from "@/lib/utils"

/** A job an agent started with `studio job start` (docs/agent-cli.md#jobs). */
export type Job = components["schemas"]["JobView"]
export type HarnessTask = components["schemas"]["HarnessTask"]

const jobQueries = [
  "/api/environments/{env}/chats/{chat}/background",
  "/api/environments/{env}/chats/{chat}/background/{task}/output",
  "/api/environments/{env}/jobs",
  "/api/environments/{env}/jobs/{id}/log",
] as const

/** Reads the jobs again; the jobs topic of the change stream does the same. */
export function refreshJobs(queryClient: QueryClient) {
  for (const path of jobQueries)
    void queryClient.invalidateQueries({ queryKey: ["get", path] })
}

/** A job's command as one line: a shell line as written, a program's words quoted where needed. */
export function commandLine(command: string[] | null): string {
  const words = command ?? []
  if (words.length === 1) return words[0]
  return words
    .map((w) =>
      w === "" || /[^\w@%+=:,./-]/.test(w)
        ? `'${w.replaceAll("'", `'\\''`)}'`
        : w
    )
    .join(" ")
}

const running = (j: Job) => j.state === "running"

/** It ended and starts again: with its computer, or in a moment (`studio job start --restart`). */
const waiting = (j: Job) => !!j.waits

/** When Studio starts a job again, in a few words; nothing for one it doesn't. */
export function restartPolicy(
  j: Pick<Job, "restart" | "maxRetries" | "attempt">
): string {
  if (j.restart === "never") return ""
  const policy =
    j.restart === "always" ? "restarts always" : "restarts on failure"
  return j.attempt ? `${policy}, ${j.attempt} of ${j.maxRetries}` : policy
}

function ranFor(j: Job): string {
  if (!j.endedAt) return ""
  const s = (Date.parse(j.endedAt) - Date.parse(j.startedAt)) / 1000
  if (s < 1) return "<1 s"
  return s < 60 ? `${Math.round(s)} s` : lasted(s)
}

/** A job's state as a dot and a word. */
export function JobStatus({ job: j }: { job: Job }) {
  let status: Status = "stopped"
  let label = "Ended"
  if (j.state === "running") {
    status = "running"
    label = "Running"
  } else if (j.waits === "retry") {
    status = "failed"
    label = `${j.signal ? `Ended by ${j.signal}` : `Exit ${j.exitCode}`}, starting again`
  } else if (j.waits === "computer") {
    label = "Starts with the computer"
  } else if (j.state === "exited") {
    status = j.exitCode === 0 ? "stopped" : "failed"
    label = j.signal
      ? `Ended by ${j.signal}`
      : j.exitCode === 0
        ? "Exited"
        : `Exit ${j.exitCode}`
  } else if (j.state === "stopped") {
    label =
      j.stoppedBy === "agent"
        ? "Stopped by the agent"
        : j.stoppedBy === "idle"
          ? "Stopped, as nobody used it"
          : "Stopped by you"
  } else {
    label =
      j.endReason === "computer"
        ? "Computer stopped"
        : j.endReason === "unexpected"
          ? "Computer stopped unexpectedly"
          : j.endReason === "memory"
            ? "Computer ended: out of memory"
            : "Gone"
  }
  return <StatusDot status={status} label={label} />
}

/** What became of a job, in a line: "since 10:05 · port 3000", "exited with code 1 at 10:07, after 2 min". */
export function jobWhen(j: Job): string {
  const port = j.port ? ` · port ${j.port}` : ""
  if (running(j)) return `since ${dated(j.startedAt)}${port}`
  const at = j.endedAt ? ` at ${dated(j.endedAt)}` : ""
  const after = j.endedAt ? `, after ${ranFor(j)}` : ""
  if (j.waits === "retry") return `exited${at}, starts again in a moment`
  switch (j.state) {
    case "exited":
      return j.signal
        ? `ended by ${j.signal}${at}${after}`
        : `exited with code ${j.exitCode}${at}${after}`
    case "stopped":
      return j.stoppedBy === "idle"
        ? `stopped as nobody used it${at}${after}`
        : `stopped by ${j.stoppedBy === "agent" ? "the agent" : "you"}${at}${after}`
  }
  switch (j.endReason) {
    case "computer":
      return `ended as its computer stopped${at}${after}`
    case "unexpected":
      return `ended because its computer stopped unexpectedly${at}${after}`
    case "memory":
      return `ended because this machine ran out of memory and ended its computer${at}${after}`
  }
  return `ended: the computer's agent no longer knew it${at}${after}`
}

/**
 * Stops a running job: its process group gets SIGTERM, then SIGKILL. One that waits to
 * start again no longer does.
 */
export function StopJobButton({ env, job: j }: { env: string; job: Job }) {
  const queryClient = useQueryClient()
  const stop = $api.useMutation(
    "post",
    "/api/environments/{env}/jobs/{id}/stop",
    {
      onSettled: () => refreshJobs(queryClient),
      onError: (err) =>
        toast.error(`Could not stop ${j.name}`, {
          description: errorMessage(err),
        }),
    }
  )
  return (
    <Button
      size="xs"
      variant="outline"
      disabled={stop.isPending}
      aria-label={`Stop the job ${j.name}`}
      onClick={() => stop.mutate({ params: { path: { env, id: j.id } } })}
    >
      {stop.isPending ? <Spinner /> : <StopIcon weight="fill" />}
      Stop
    </Button>
  )
}

/** Opens a job's output. */
export function JobLogButton({
  env,
  job: j,
  className,
}: {
  env: string
  job: Pick<Job, "id" | "name">
  className?: string
}) {
  const [open, setOpen] = useState(false)
  return (
    <>
      <Button
        size="xs"
        variant="ghost"
        className={className}
        aria-label={`Logs of the job ${j.name}`}
        onClick={() => setOpen(true)}
      >
        <FileTextIcon />
        Logs
      </Button>
      <JobLogDialog env={env} id={j.id} open={open} onOpenChange={setOpen} />
    </>
  )
}

/** What a job or a background task wrote, kept at the end as it grows unless scrolled up. */
function LogView({ children }: { children: string }) {
  const pre = useRef<HTMLPreElement>(null)
  const atEnd = useRef(true)
  useEffect(() => {
    const el = pre.current
    if (el && atEnd.current) el.scrollTop = el.scrollHeight
  }, [children])
  return (
    <pre
      ref={pre}
      data-testid="job-log"
      onScroll={(e) => {
        const el = e.currentTarget
        atEnd.current = el.scrollHeight - el.scrollTop - el.clientHeight < 24
      }}
      className="max-h-[60dvh] min-h-32 overflow-auto rounded-(--radius) bg-muted/50 px-2.5 py-2 font-mono text-xs/relaxed break-all whitespace-pre-wrap"
    >
      {children}
    </pre>
  )
}

/**
 * What a background task of a chat's harness runs and its output so far, read as a job's log is.
 * The task may end while it is open; what it wrote stays, and Studio finds it as long as the
 * agent runs.
 */
export function TaskOutputDialog({
  env,
  chat,
  task: t,
  who,
  onClose,
}: {
  env: string
  /** The chat's ID. */
  chat: string
  task: HarnessTask
  /** The harness's name. */
  who: string
  onClose: () => void
}) {
  const out = $api.useQuery(
    "get",
    "/api/environments/{env}/chats/{chat}/background/{task}/output",
    { params: { path: { env, chat, task: t.id } } },
    {
      retry: false,
      refetchInterval: (q) =>
        q.state.data?.running && q.state.status !== "error" ? 2000 : false,
    }
  )
  const data = out.data
  // The agent is gone, and the task with it.
  const gone = errorStatus(out.error) === 404
  const goesOn = !gone && (data?.running ?? true)
  const runs = data?.task.runs ?? t.runs
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="sm:max-w-3xl">
        <DialogHeader>
          <DialogTitle className="flex min-w-0 items-center gap-2">
            <RobotIcon className="size-4 shrink-0 text-muted-foreground" />
            <span className="min-w-0 wrap-anywhere">{t.name}</span>
            <span className="shrink-0 text-xs font-normal text-muted-foreground">
              <StatusDot
                status={goesOn ? "running" : "stopped"}
                label={goesOn ? "Running" : "Ended"}
              />
            </span>
          </DialogTitle>
          <DialogDescription className="grid gap-0.5">
            {runs && (
              <span className="max-h-32 overflow-y-auto font-mono break-all whitespace-pre-wrap text-foreground">
                {runs}
              </span>
            )}
            <span>
              {who}'s own {data?.subagent ? "subagent" : "background task"},
              since {dated(t.since)}.
              {data?.cut && " Only the end of its output is shown."}
            </span>
          </DialogDescription>
        </DialogHeader>
        {data ? (
          data.note ? (
            <p className="text-muted-foreground">{data.note}</p>
          ) : (
            <LogView>
              {data.output || (goesOn ? "No output yet." : "It wrote nothing.")}
            </LogView>
          )
        ) : out.isPending ? (
          <Spinner />
        ) : gone ? (
          <p className="text-muted-foreground">
            It ended with its agent, so its output can't be read any more.
          </p>
        ) : null}
        {out.isError && !gone && (
          <p className="text-muted-foreground" role="alert">
            Could not read the output: {errorMessage(out.error)}
          </p>
        )}
      </DialogContent>
    </Dialog>
  )
}

/**
 * A job's output, its last 64 KB, read from its computer: while it runs, again every two
 * seconds. The computer keeps the whole of it in the job's
 * log file, up to 8 MB.
 */
export function JobLogDialog({
  env,
  id,
  open,
  onOpenChange,
}: {
  env: string
  id: string
  open: boolean
  onOpenChange: (open: boolean) => void
}) {
  const log = $api.useQuery(
    "get",
    "/api/environments/{env}/jobs/{id}/log",
    { params: { path: { env, id } } },
    {
      enabled: open,
      retry: false,
      refetchInterval: (q) => (q.state.data?.running ? 2000 : false),
    }
  )
  const j = log.data?.job
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-3xl">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            <TerminalWindowIcon className="size-4 text-muted-foreground" />
            <span className="font-mono">{j?.name ?? "Job"}</span>
            {j && (
              <span className="text-xs font-normal text-muted-foreground">
                <JobStatus job={j} />
              </span>
            )}
          </DialogTitle>
          {j && (
            <DialogDescription className="grid gap-0.5">
              <span className="font-mono break-all text-foreground">
                {commandLine(j.command)}
              </span>
              <span>
                Started {dated(j.startedAt)}
                {j.chatTitle ? ` in “${j.chatTitle}”` : ""}
                {j.port ? `, on port ${j.port}` : ""}
                {running(j) ? "" : `; ${jobWhen(j)}`}. The whole log is{" "}
                <span className="font-mono">{j.log}</span> in the computer.
              </span>
            </DialogDescription>
          )}
        </DialogHeader>
        {log.isPending ? (
          <Spinner />
        ) : log.isError ? (
          <p className="text-muted-foreground" role="alert">
            {errorStatus(log.error) === 409
              ? "The computer doesn't run, so the log can't be read now. Start the computer to read it."
              : `Could not read the log: ${errorMessage(log.error)}`}
          </p>
        ) : (
          <LogView>
            {log.data.output ||
              (log.data.running ? "No output yet." : "It wrote nothing.")}
          </LogView>
        )}
        {j && (running(j) || waiting(j)) && (
          <div className="flex justify-end">
            <StopJobButton env={env} job={j} />
          </div>
        )}
      </DialogContent>
    </Dialog>
  )
}

/** A job in a list: its name, command and state, with Logs, and Stop while it runs. */
export function JobRow({
  env,
  job: j,
  chat,
}: {
  env: string
  job: Job
  /** Name the chat that started it, with a link. */
  chat?: boolean
}) {
  return (
    <li className="flex min-w-0 items-center gap-2.5" data-job={j.name}>
      <span className="grid min-w-0 flex-1 gap-px leading-snug">
        <span className="flex min-w-0 items-baseline gap-2">
          <span className="shrink-0 font-mono font-medium">{j.name}</span>
          <span
            className="min-w-0 truncate font-mono text-muted-foreground"
            title={commandLine(j.command)}
          >
            {commandLine(j.command)}
          </span>
        </span>
        <span className="flex min-w-0 flex-wrap items-center gap-x-1.5 text-meta text-muted-foreground">
          {running(j) ? (
            <span>{upper(jobWhen(j))}</span>
          ) : (
            <>
              <JobStatus job={j} />
              {j.endedAt && !waiting(j) && (
                <span>
                  · {dated(j.endedAt)}, ran {ranFor(j)}
                </span>
              )}
            </>
          )}
          {(running(j) || waiting(j)) && restartPolicy(j) && (
            <span data-testid="job-restart">· {restartPolicy(j)}</span>
          )}
          {chat && <JobChat env={env} job={j} />}
        </span>
      </span>
      <JobLogButton env={env} job={j} />
      {(running(j) || waiting(j)) && <StopJobButton env={env} job={j} />}
    </li>
  )
}

const upper = (s: string) => s.charAt(0).toUpperCase() + s.slice(1)

/** The chat that started a job, as a link; one a terminal started says so. */
function JobChat({ env, job: j }: { env: string; job: Job }) {
  if (!j.chatId || !j.teammateId) return <span>· from a terminal</span>
  return (
    <span className="min-w-0 truncate">
      · in{" "}
      <Link
        to="/e/$env/teammates/$id"
        params={{ env, id: j.teammateId }}
        search={{ thread: j.chatId }}
        className="underline-offset-4 hover:text-foreground hover:underline"
      >
        “{j.chatTitle || "New chat"}”
      </Link>
    </span>
  )
}

/**
 * A computer's jobs for its Details: the running ones, and the ones that ended this week
 * folded. Nothing when it has had none.
 */
export function ComputerJobs({
  env,
  sandboxId,
  children,
}: {
  env: string
  sandboxId: string
  /** The card around the list. */
  children: (list: ReactNode, running: number) => ReactNode
}) {
  const jobs = $api.useQuery("get", "/api/environments/{env}/jobs", {
    params: { path: { env }, query: { sandboxId, limit: 50 } },
  })
  const list = jobs.data ?? []
  if (list.length === 0) return null
  const now = list.filter((j) => running(j) || waiting(j))
  const ended = list.filter((j) => !running(j) && !waiting(j))
  return children(
    <div className="grid gap-2 text-xs">
      {now.length > 0 ? (
        <ul className="grid gap-2">
          {now.map((j) => (
            <JobRow key={j.id} env={env} job={j} chat />
          ))}
        </ul>
      ) : (
        <p className="text-muted-foreground">No job runs now.</p>
      )}
      {ended.length > 0 && (
        <Collapsible className="group/ended min-w-0">
          <CollapsibleTrigger className="flex items-center gap-1 text-muted-foreground outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring/30">
            <CaretRightIcon className="size-3 transition-transform group-data-[open]/ended:rotate-90" />
            {ended.length} ended this week
          </CollapsibleTrigger>
          <CollapsibleContent className="mt-2">
            <ul className="grid gap-2">
              {ended.map((j) => (
                <JobRow key={j.id} env={env} job={j} chat />
              ))}
            </ul>
          </CollapsibleContent>
        </Collapsible>
      )}
    </div>,
    now.filter(running).length
  )
}

type Ended = NonNullable<Approval["job"]>

/**
 * Jobs that ended with no chat to tell, on Home: one a terminal started, or whose chat is gone
 * or couldn't take the news. A computer's are one card, newest first, until you have seen it.
 */
export function JobEndedRecord({ approval }: { approval: Approval }) {
  const p = approval.job
  if (!p) return null
  const env = approval.environmentId
  const items = [p, ...(p.earlier ?? [])]
  return (
    <div className="grid min-w-0 gap-2 text-xs">
      <ul className="grid gap-2">
        {items.map((item, i) => (
          <EndedItem key={item.id} env={env} p={item} first={i === 0} />
        ))}
      </ul>
      {approval.status === "pending" && (
        <>
          {p.reason && <p className="text-muted-foreground">{p.reason}</p>}
          <div className="flex justify-end">
            <JobEndedActions approval={approval} />
          </div>
        </>
      )}
    </div>
  )
}

/** What happened to one job: how it ended, its command and its last lines. */
function EndedItem({
  env,
  p,
  first,
}: {
  env: string
  p: Ended
  first: boolean
}) {
  const how =
    p.event === "gone"
      ? "its computer's agent no longer knew it"
      : p.signal
        ? `ended by ${p.signal}`
        : `exited with code ${p.code}`
  const again = p.restarts
    ? `, after ${p.restarts} ${p.restarts === 1 ? "restart" : "restarts"} in a row`
    : ""
  return (
    <li
      className={cn(
        "grid min-w-0 gap-1",
        !first && "border-t border-border/60 pt-2"
      )}
    >
      <p className="flex min-w-0 flex-wrap items-baseline gap-x-1.5 text-muted-foreground">
        <span>
          <span className="font-mono text-foreground">{p.name}</span> on{" "}
          {p.computer}: {how}
          {again}, {dated(p.endedAt)}
        </span>
        <JobLogButton env={env} job={p} className="h-auto px-1 py-0" />
      </p>
      <p className="truncate font-mono text-muted-foreground" title={p.command}>
        {p.command}
      </p>
      {p.tail && (
        <pre className="max-h-48 overflow-auto rounded-(--radius) border bg-muted/40 px-2 py-1.5 font-mono text-caption whitespace-pre-wrap">
          {p.tail}
        </pre>
      )}
    </li>
  )
}

/** Home's card of ended jobs takes a Seen. */
export function JobEndedActions({ approval }: { approval: Approval }) {
  const decide = useDecideApproval()
  return (
    <Button
      size="sm"
      variant="outline"
      disabled={decide.isPending}
      onClick={() =>
        decide.mutate({
          params: { path: { env: approval.environmentId, id: approval.id } },
          body: { action: "dismiss", scope: "environment" },
        })
      }
    >
      {decide.isPending && <Spinner />}
      Seen
    </Button>
  )
}
