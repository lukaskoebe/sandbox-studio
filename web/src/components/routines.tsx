import { useState, type ReactNode } from "react"
import { Link } from "@tanstack/react-router"
import { useQueryClient, type QueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import {
  ArrowsClockwiseIcon,
  CalendarXIcon,
  PlayIcon,
  XIcon,
} from "@phosphor-icons/react"
import { Notice } from "@/components/notice"
import { SectionHeader } from "@/components/section-header"
import { StatusDot, type Status } from "@/components/status-dot"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import { $api, errorMessage } from "@/lib/api/client"
import type { components } from "@/lib/api/schema.gen"
import { hourLabel, scheduleEnd, scheduleSentence } from "@/lib/tasks"
import { ago, clock, dated } from "@/lib/time"
import { cn } from "@/lib/utils"

/** What starts a teammate's turn without the user: check-ins, a schedule, a reminder or a watch. */
export type Routine = components["schemas"]["Routine"]
type Problem = NonNullable<Routine["problem"]>

const path = "/api/environments/{env}/routines"

/** The queries a routine's action changes, besides the routines. */
const touched = [
  path,
  "/api/environments/{env}/teammates/{id}/tasks",
  "/api/environments/{env}/teammates/{id}/task-runs",
  "/api/environments/{env}/reminders",
  "/api/environments/{env}/mcp/watches",
] as const

function refresh(queryClient: QueryClient) {
  for (const p of touched)
    void queryClient.invalidateQueries({ queryKey: ["get", p] })
}

/** A teammate's routines, or every teammate's, soonest next first. */
export function useRoutines(env: string, teammateId?: string) {
  return $api.useQuery("get", path, {
    params: { path: { env }, query: teammateId ? { teammateId } : {} },
  })
}

const dots: Record<Routine["state"], { status: Status; label: string }> = {
  active: { status: "running", label: "On" },
  paused: { status: "stopped", label: "Paused" },
  ended: { status: "stopped", label: "Ended" },
  waiting: { status: "waiting", label: "Waiting for you" },
  skipped: { status: "waiting", label: "Skipped" },
  missed: { status: "failed", label: "Missed" },
}

/** A sentence's first letter in lower case, to follow a dot in a sub line. */
function lower(s: string) {
  return s.charAt(0).toLowerCase() + s.slice(1)
}

/** A watch's interval: "every 5 min". */
function every(seconds: number) {
  if (seconds % 3600 === 0) return `every ${seconds / 3600} h`
  if (seconds % 60 === 0) return `every ${seconds / 60} min`
  return `every ${seconds} s`
}

/** The model a routine starts on, when it isn't the teammate's default: " · on claude-haiku-5". */
function onModel(model: string | undefined) {
  return model ? ` · on ${model}` : ""
}

/**
 * What it does and when: "every 4 h, 09:00–18:00", "every weekday at 09:00, 2 of 5 runs", with
 * the model it starts on when that isn't the default.
 */
/** Whether a schedule's runs share a thread; nothing for one that runs once. */
function threadWords(s: NonNullable<Routine["schedule"]>) {
  if (s.repeat === "once" || s.runs === 1) return ""
  return s.thread === "new" ? " · a thread per run" : " · one thread"
}

function what(r: Routine) {
  switch (r.kind) {
    case "checkin": {
      const h = r.heartbeat!
      return (
        `every ${h.everyHours} h, ${hourLabel(h.fromHour)}–${hourLabel(h.toHour)}` +
        (h.thread === "new" ? " · a thread per check-in" : " · one thread") +
        (h.quiet ? " · quiet" : "") +
        onModel(h.model)
      )
    }
    case "schedule":
      return (
        lower(scheduleSentence(r.schedule!)) +
        scheduleEnd(r.schedule!, r.scheduleRuns ?? 0) +
        threadWords(r.schedule!) +
        (r.schedule!.quiet ? " · quiet" : "") +
        onModel(r.schedule!.model)
      )
    case "reminder":
      return `once, ${dated(r.nextAt!)}`
    case "watch":
      return `watch on ${r.server} · ${every(r.everySeconds ?? 60)}`
  }
}

/** Who set it: "set by you", "set by Iris on dev", "reminder set by Iris in “Release 2.4”". */
function setBy(r: Routine) {
  if (r.setBy === "user") return "set by you"
  const by = `set by ${r.teammate}`
  const where = r.chat
    ? ` in “${r.chat}”`
    : r.computer && r.kind !== "watch"
      ? ` on ${r.computer}`
      : ""
  return r.kind === "reminder" ? `reminder ${by}${where}` : `${by}${where}`
}

/** What it last did: "last: started 10:00", "last call 2 min ago". */
function last(r: Routine) {
  const l = r.last
  if (!l) return undefined
  if (r.kind === "watch")
    return l.reason ? `last call ${ago(l.at)} failed` : `last call ${ago(l.at)}`
  const word =
    l.outcome === "started" || l.outcome === "done"
      ? l.quiet
        ? "quiet"
        : "started"
      : l.outcome
  return `last: ${word} ${dated(l.at)}`
}

/** When it next starts a turn, or why it doesn't. */
function next(r: Routine) {
  if (r.state === "paused") return "paused"
  if (r.state === "ended") return "ended"
  if (r.state === "waiting") return "starts once you allow it"
  if (r.kind === "reminder") return undefined
  if (r.problem?.retryUntil) return undefined
  return r.nextAt ? `next ${dated(r.nextAt)}` : undefined
}

/** A skipped or missed run in words: "skipped 09:00: provider claude needs a sign-in". */
export function problemWords(p: Problem) {
  const at = dated(p.dueAt)
  const why = p.outcome === "missed" ? `missed ${at}` : `skipped ${at}`
  const retry = p.retryUntil
    ? `; Studio tries again until ${clock(p.retryUntil)}`
    : ""
  return `${why}: ${p.reason}${retry}`
}

/** The sub line: what · when · who set it · next · last, or the run that couldn't start. */
function subLine(r: Routine) {
  const parts = [what(r), setBy(r), next(r)]
  parts.push(r.problem ? problemWords(r.problem) : last(r))
  return parts.filter(Boolean).join(" · ")
}

/**
 * What clears a skipped run's reason, where the user does it: the provider's sign-in or key,
 * the teammate's provider or turns, or its computer.
 */
export function FixButton({
  env,
  routine: r,
}: {
  env: string
  routine: Routine
}) {
  const p = r.problem
  if (!p?.fix) return null
  const settings = (open?: string) => (
    <Link
      to="/e/$env/teammates/$id"
      params={{ env, id: r.teammateId }}
      search={{ profile: "settings", ...(open ? { open } : {}) }}
    />
  )
  const button = (label: string, render: ReturnType<typeof settings>) => (
    <Button size="sm" render={render}>
      {label}
    </Button>
  )
  switch (p.fix) {
    case "sign-in":
    case "api-key":
      return button(
        p.fix === "sign-in" ? "Sign in" : "Add key",
        <Link
          to="/e/$env/settings/providers"
          params={{ env }}
          search={{ signIn: p.providerId }}
        />
      )
    case "provider":
    case "terminal-only":
      return button(
        p.fix === "provider" ? "Choose provider" : "Use an API key",
        settings()
      )
    case "budget":
      return button("More turns", settings("turns"))
    case "computer":
      return button(
        "Open computer",
        p.sandboxId ? (
          <Link to="/e/$env/sandboxes/$id" params={{ env, id: p.sandboxId }} />
        ) : (
          <Link to="/e/$env/teammates/$id" params={{ env, id: r.teammateId }} />
        )
      )
  }
}

/** Run now for a scheduled task's routine. */
export function RunNowButton({
  env,
  routine: r,
  variant = "outline",
}: {
  env: string
  routine: Routine
  variant?: "outline" | "default"
}) {
  const queryClient = useQueryClient()
  const run = $api.useMutation(
    "post",
    "/api/environments/{env}/teammates/{id}/tasks/{task}/run",
    {
      onSuccess: () => toast.success("The run started in a chat of its own"),
      onSettled: () => refresh(queryClient),
      onError: (err) =>
        toast.error("The run did not start", {
          description: errorMessage(err),
        }),
    }
  )
  return (
    <Button
      size="sm"
      variant={variant}
      disabled={run.isPending}
      onClick={() =>
        run.mutate({
          params: { path: { env, id: r.teammateId, task: r.id } },
        })
      }
    >
      {run.isPending ? <Spinner /> : <PlayIcon />}
      Run now
    </Button>
  )
}

function CancelReminder({
  env,
  routine: r,
}: {
  env: string
  routine: Routine
}) {
  const queryClient = useQueryClient()
  const cancel = $api.useMutation(
    "post",
    "/api/environments/{env}/reminders/{id}/cancel",
    {
      onSettled: () => refresh(queryClient),
      onError: (err) =>
        toast.error("Could not cancel the reminder", {
          description: errorMessage(err),
        }),
    }
  )
  return (
    <Button
      size="sm"
      variant="outline"
      disabled={cancel.isPending}
      aria-label={`Cancel the reminder ${r.name}`}
      onClick={() => cancel.mutate({ params: { path: { env, id: r.id } } })}
    >
      {cancel.isPending && <Spinner />}
      Cancel
    </Button>
  )
}

function StopWatch({ env, routine: r }: { env: string; routine: Routine }) {
  const queryClient = useQueryClient()
  const stop = $api.useMutation(
    "post",
    "/api/environments/{env}/mcp/watches/{id}/stop",
    {
      onSettled: () => refresh(queryClient),
      onError: (err) =>
        toast.error("Could not stop the watch", {
          description: errorMessage(err),
        }),
    }
  )
  return (
    <Button
      size="sm"
      variant="outline"
      disabled={stop.isPending}
      aria-label={`Stop the watch of ${r.name}`}
      onClick={() => stop.mutate({ params: { path: { env, id: r.id } } })}
    >
      {stop.isPending && <Spinner />}
      Stop
    </Button>
  )
}

/** A routine's actions: Edit for check-ins, the fix and Run now, Cancel, Stop. */
function Actions({
  env,
  routine: r,
  onCheckins,
}: {
  env: string
  routine: Routine
  onCheckins: () => void
}) {
  switch (r.kind) {
    case "checkin":
      return (
        <Button
          size="sm"
          variant="outline"
          aria-label="Edit the check-ins"
          onClick={onCheckins}
        >
          Edit
        </Button>
      )
    case "schedule":
      return (
        <>
          <FixButton env={env} routine={r} />
          {r.state !== "ended" && <RunNowButton env={env} routine={r} />}
        </>
      )
    case "reminder":
      return <CancelReminder env={env} routine={r} />
    case "watch":
      return <StopWatch env={env} routine={r} />
  }
}

/** The kind of a routine, for screen readers and the row's name. */
const kindWords: Record<Routine["kind"], string> = {
  checkin: "Check-ins",
  schedule: "Scheduled task",
  reminder: "Reminder",
  watch: "Watch",
}

/** One routine: its dot, its name, the sub line, and its action. */
function RoutineRow({
  env,
  routine: r,
  onCheckins,
  onTask,
}: {
  env: string
  routine: Routine
  onCheckins: () => void
  onTask?: (id: string) => void
}) {
  const dot = dots[r.state]
  const name: ReactNode =
    r.kind === "watch" ? <span className="font-mono">{r.name}</span> : r.name
  return (
    <li
      aria-label={`${kindWords[r.kind]}: ${r.name}`}
      data-kind={r.kind}
      className="flex flex-wrap items-center gap-x-3 gap-y-2 px-3 py-2.5"
    >
      <StatusDot
        status={dot.status}
        label={dot.label}
        compact
        className="mt-0.5 self-start pt-1"
      />
      <div className="grid min-w-0 flex-1 basis-56 gap-0.5">
        {r.kind === "schedule" && onTask ? (
          <button
            type="button"
            onClick={() => onTask(r.id)}
            className="truncate text-left text-title font-medium outline-none hover:underline focus-visible:underline"
          >
            {name}
          </button>
        ) : (
          <span
            className={cn(
              "truncate text-title font-medium",
              r.kind === "reminder" && "font-normal"
            )}
            title={r.kind === "reminder" ? r.name : undefined}
          >
            {name}
          </span>
        )}
        <span
          className={cn(
            "text-caption [overflow-wrap:anywhere] text-muted-foreground",
            r.problem && "text-foreground"
          )}
        >
          {subLine(r)}
        </span>
      </div>
      <div className="ml-auto flex shrink-0 items-center gap-2">
        <Actions env={env} routine={r} onCheckins={onCheckins} />
      </div>
    </li>
  )
}

/**
 * A teammate's routines: everything that starts its turn without the user, in one list, soonest
 * first. Check-ins are edited in its settings and tasks in the list below; a proposed schedule
 * waits on its card until the user allows it, then shows here.
 */
export function RoutinesList({
  env,
  teammateId,
  name,
  onCheckins,
  onTask,
}: {
  env: string
  teammateId: string
  name: string
  /** Opens the check-in settings. */
  onCheckins: () => void
  /** Opens a scheduled task. */
  onTask?: (id: string) => void
}) {
  const routines = useRoutines(env, teammateId)
  const list = routines.data ?? []
  const checkins = list.some((r) => r.kind === "checkin")
  return (
    <section aria-label="Routines" className="space-y-3">
      <SectionHeader
        title="Routines"
        icon={ArrowsClockwiseIcon}
        area="chat"
        count={routines.data ? list.length : undefined}
      />
      <p className="text-xs text-muted-foreground">
        What starts {name}&apos;s turns without you: its check-ins, its
        scheduled tasks, and the reminders and watches its agent set.
        {!checkins && (
          <>
            {" "}
            Check-ins are off; turn them on in{" "}
            <button
              type="button"
              onClick={onCheckins}
              className="underline underline-offset-4"
            >
              Settings
            </button>
            .
          </>
        )}
      </p>
      {routines.isPending ? (
        <Spinner className="mx-auto block" />
      ) : routines.isError ? (
        <p role="alert" className="text-xs text-destructive">
          {errorMessage(routines.error)}
        </p>
      ) : list.length === 0 ? (
        <p className="text-xs text-muted-foreground">
          Nothing starts a turn on its own yet.
        </p>
      ) : (
        <ul className="divide-y rounded-lg ring-1 ring-foreground/10">
          {list.map((r) => (
            <RoutineRow
              key={`${r.kind}-${r.id}`}
              env={env}
              routine={r}
              onCheckins={onCheckins}
              onTask={onTask}
            />
          ))}
        </ul>
      )}
    </section>
  )
}

const dismissedKey = "studio.skipped-runs-dismissed"

function readDismissed(): string[] {
  try {
    const v = JSON.parse(localStorage.getItem(dismissedKey) ?? "[]")
    return Array.isArray(v) ? v.filter((x) => typeof x === "string") : []
  } catch {
    return []
  }
}

/**
 * Home's line for each scheduled run that couldn't start, skipped or missed: the task, whose,
 * when and why, with the fix and Run now. It goes once a run starts, or when closed.
 */
export function SkippedRunsNotice({ env }: { env: string }) {
  const routines = useRoutines(env)
  const [dismissed, setDismissed] = useState(readDismissed)
  const shown = (routines.data ?? []).filter(
    (r) => r.problem && !dismissed.includes(r.problem.runId)
  )
  if (shown.length === 0) return null
  const dismiss = (runId: string) => {
    // Only the runs still shown are kept, so the list stays short.
    const kept = [
      ...dismissed.filter((id) =>
        (routines.data ?? []).some((r) => r.problem?.runId === id)
      ),
      runId,
    ]
    setDismissed(kept)
    try {
      localStorage.setItem(dismissedKey, JSON.stringify(kept))
    } catch {
      // Private mode: it stays dismissed until the page reloads.
    }
  }
  return (
    <>
      {shown.map((r) => {
        const p = r.problem!
        return (
          <Notice
            key={p.runId}
            aria-label={`The run of ${r.name}`}
            data-testid="skipped-run"
            tone="waiting"
            icon={<CalendarXIcon />}
            actions={
              <>
                <FixButton env={env} routine={r} />
                <RunNowButton
                  env={env}
                  routine={r}
                  variant={p.fix ? "outline" : "default"}
                />
                <Button
                  size="icon-sm"
                  variant="ghost"
                  aria-label={`Dismiss the run of ${r.name}`}
                  onClick={() => dismiss(p.runId)}
                >
                  <XIcon />
                </Button>
              </>
            }
          >
            <Link
              to="/e/$env/teammates/$id"
              params={{ env, id: r.teammateId }}
              search={{ profile: "tasks" }}
              className="font-medium [overflow-wrap:anywhere] underline-offset-4 hover:underline"
            >
              {r.name}
            </Link>
            <span className="text-muted-foreground"> · {r.teammate}</span>{" "}
            {p.outcome === "missed" ? "missed its run" : "didn't start"} at{" "}
            {dated(p.dueAt)}:{" "}
            <span className="[overflow-wrap:anywhere]">{p.reason}</span>.
            {p.retryUntil && (
              <span className="text-muted-foreground">
                {" "}
                It starts once that&apos;s fixed, until {clock(p.retryUntil)}.
              </span>
            )}
          </Notice>
        )
      })}
    </>
  )
}
