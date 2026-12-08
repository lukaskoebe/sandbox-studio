import { useState } from "react"
import { Link } from "@tanstack/react-router"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import {
  HeartbeatIcon,
  ListChecksIcon,
  PlayIcon,
  PlusIcon,
} from "@phosphor-icons/react"
import { SectionHeader } from "@/components/section-header"
import { TaskDialog } from "@/components/task-dialog"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
import {
  Empty,
  EmptyDescription,
  EmptyHeader,
  EmptyTitle,
} from "@/components/ui/empty"
import { Spinner } from "@/components/ui/spinner"
import { $api, errorMessage } from "@/lib/api/client"
import {
  beatLabel,
  heartbeatSentence,
  runLabel,
  runTime,
  scheduleEnd,
  scheduleSentence,
  taskStatusLabels,
  type Task,
} from "@/lib/tasks"
import { formatAge } from "@/lib/utils"

type ActivityRow = {
  key: string
  at: string
  text: string
  chatId?: string
  /** A quiet run's task. */
  quiet?: string
}

/**
 * Folds quiet runs of one task in a row, newest first, into one line that counts them: "3
 * quiet runs of “Inbox”", opening the newest.
 */
function foldQuiet(rows: ActivityRow[], titles: Map<string, string>) {
  const out: (ActivityRow & { count?: number })[] = []
  for (const r of rows) {
    const prev = out.at(-1)
    if (r.quiet && prev?.quiet === r.quiet) {
      prev.count = (prev.count ?? 1) + 1
      prev.text = `${prev.count} quiet runs of “${titles.get(r.quiet) ?? "a task"}”`
      continue
    }
    out.push({ ...r })
  }
  return out
}

/**
 * A teammate's tasks and what ran them: check-ins that started a chat or were skipped, and the
 * runs of scheduled tasks. Shown in the profile's Tasks sheet.
 */
export function TeammateTasks({
  env,
  id,
  onCheckins,
}: {
  env: string
  id: string
  /** Opens the check-in settings. */
  onCheckins: () => void
}) {
  const queryClient = useQueryClient()
  const teammates = $api.useQuery("get", "/api/environments/{env}/teammates", {
    params: { path: { env } },
  })
  const tasks = $api.useQuery(
    "get",
    "/api/environments/{env}/teammates/{id}/tasks",
    { params: { path: { env, id } } }
  )
  // A schedule the teammate proposed runs on the computer that proposed it, which it names.
  const sandboxes = $api.useQuery("get", "/api/environments/{env}/sandboxes", {
    params: { path: { env } },
  })
  const computer = (sandboxId?: string) =>
    sandboxes.data?.find((s) => s.id === sandboxId)?.name ?? "its computer"
  const beats = $api.useQuery(
    "get",
    "/api/environments/{env}/teammates/{id}/heartbeats",
    { params: { path: { env, id } } }
  )
  const runs = $api.useQuery(
    "get",
    "/api/environments/{env}/teammates/{id}/task-runs",
    { params: { path: { env, id } } }
  )
  const [dialog, setDialog] = useState<{ open: boolean; task?: Task }>({
    open: false,
  })
  const teammate = teammates.data?.find((t) => t.id === id)
  const name = teammate?.name ?? "the teammate"
  const list = tasks.data ?? []
  const open = list.filter((t) => t.status !== "done").length

  const update = $api.useMutation(
    "put",
    "/api/environments/{env}/teammates/{id}/tasks/{task}",
    {
      onSuccess: () =>
        queryClient.invalidateQueries({
          queryKey: ["get", "/api/environments/{env}/teammates/{id}/tasks"],
        }),
      onError: (err) =>
        toast.error("Could not change the task", {
          description: errorMessage(err),
        }),
    }
  )

  const run = $api.useMutation(
    "post",
    "/api/environments/{env}/teammates/{id}/tasks/{task}/run",
    {
      onSuccess: () => {
        toast.success("The run started in a chat of its own")
        for (const path of [
          "/api/environments/{env}/teammates/{id}/tasks",
          "/api/environments/{env}/teammates/{id}/task-runs",
        ] as const)
          void queryClient.invalidateQueries({ queryKey: ["get", path] })
      },
      onError: (err) =>
        toast.error("The run did not start", {
          description: errorMessage(err),
        }),
    }
  )

  /**
   * Ticking a task marks it done; unticking reopens it. The task's other fields stay, as a PUT
   * keeps what it leaves out; done ends a repeating schedule.
   */
  const setDone = (task: Task, done: boolean) =>
    update.mutate({
      params: { path: { env, id, task: task.id } },
      body: { title: task.title, status: done ? "done" : "open" },
    })

  const titles = new Map(list.map((t) => [t.id, t.title]))
  const quietRuns = (runs.data ?? []).filter((r) => r.quiet).length
  const activity = foldQuiet(
    [
      ...(beats.data ?? []).map((b) => ({
        key: b.id,
        at: b.at,
        text: beatLabel(b),
        chatId: b.chatId,
      })),
      ...(runs.data ?? []).map((r) => ({
        key: r.id,
        at: r.at,
        text: runLabel(r, titles.get(r.taskId) ?? "a task"),
        chatId: r.chatId,
        quiet: r.quiet ? r.taskId : undefined,
      })),
    ].sort((a, b) => Date.parse(b.at) - Date.parse(a.at)),
    titles
  )

  return (
    <div className="max-w-3xl space-y-8">
      <section className="space-y-3">
        <SectionHeader
          title="Tasks"
          icon={ListChecksIcon}
          area="chat"
          count={tasks.data ? open : undefined}
          actions={
            <Button size="sm" onClick={() => setDialog({ open: true })}>
              <PlusIcon />
              Add task
            </Button>
          }
        />
        <p className="text-xs text-muted-foreground">
          What {name} works on. Its open tasks are what a check-in gives it to
          do, and it can add its own. A task with a schedule runs at its own
          times instead, each time in a new chat.
        </p>
        {tasks.isPending ? (
          <Spinner className="mx-auto block" />
        ) : tasks.isError ? (
          <p role="alert" className="text-xs text-destructive">
            {errorMessage(tasks.error)}
          </p>
        ) : list.length === 0 ? (
          <Empty>
            <EmptyHeader>
              <EmptyTitle>No tasks yet</EmptyTitle>
              <EmptyDescription>
                Add one for {name} to work on.
              </EmptyDescription>
            </EmptyHeader>
          </Empty>
        ) : (
          <ul className="divide-y rounded-lg ring-1 ring-foreground/10">
            {list.map((task) => (
              <li key={task.id} className="flex items-start gap-3 px-3 py-2.5">
                <Checkbox
                  className="mt-0.5"
                  aria-label={`Mark ${task.title} ${task.status === "done" ? "open" : "done"}`}
                  checked={task.status === "done"}
                  disabled={update.isPending}
                  onCheckedChange={(done) => setDone(task, done)}
                />
                <button
                  type="button"
                  className="min-w-0 flex-1 text-left outline-none focus-visible:underline"
                  onClick={() => setDialog({ open: true, task })}
                >
                  <span
                    className={
                      task.status === "done"
                        ? "block truncate text-title text-muted-foreground line-through"
                        : "block truncate text-title font-medium"
                    }
                  >
                    {task.title}
                  </span>
                  <span className="mt-0.5 flex flex-wrap gap-x-2 text-caption text-muted-foreground">
                    <span>{taskStatusLabels[task.status]}</span>
                    {task.due && <span>Due {task.due}</span>}
                    {task.createdBy === "teammate" && (
                      <span>Added by {name}</span>
                    )}
                  </span>
                  {task.schedule && task.status !== "done" && (
                    <span className="mt-0.5 flex flex-wrap gap-x-2 text-caption text-muted-foreground">
                      <span>
                        ⟳ {scheduleSentence(task.schedule)}
                        {scheduleEnd(task.schedule, task.scheduleRuns ?? 0)}
                        {task.schedule.quiet && " · quiet"}
                        {task.schedule.paused
                          ? " · paused"
                          : task.nextRunAt
                            ? ` · next ${runTime(task.nextRunAt)}`
                            : task.schedule.repeat === "once"
                              ? " · no run left"
                              : " · ended"}
                      </span>
                      {task.scheduleBy === "teammate" && (
                        <span>
                          Set by {name}, on {computer(task.sandboxId)}
                        </span>
                      )}
                      {task.lastRun && (
                        <span>
                          Last run {runTime(task.lastRun.at)},{" "}
                          {task.lastRun.quiet ? "quiet" : task.lastRun.outcome}
                        </span>
                      )}
                    </span>
                  )}
                </button>
                {task.schedule && task.status !== "done" && (
                  <Button
                    size="sm"
                    variant="outline"
                    disabled={run.isPending}
                    onClick={() =>
                      run.mutate({
                        params: { path: { env, id, task: task.id } },
                      })
                    }
                  >
                    {run.isPending &&
                    run.variables.params.path.task === task.id ? (
                      <Spinner />
                    ) : (
                      <PlayIcon />
                    )}
                    Run now
                  </Button>
                )}
              </li>
            ))}
          </ul>
        )}
      </section>

      <section className="space-y-3">
        <SectionHeader
          title="Check-ins and runs"
          icon={HeartbeatIcon}
          area="chat"
          count={beats.data || runs.data ? activity.length : undefined}
        />
        <p className="text-xs text-muted-foreground">
          {teammate?.heartbeat ? (
            <>
              It checks in {heartbeatSentence(teammate.heartbeat).toLowerCase()}
              , when it has open tasks.
            </>
          ) : (
            <>
              Check-ins are off. Turn them on in{" "}
              <button
                type="button"
                onClick={onCheckins}
                className="underline underline-offset-4"
              >
                Settings
              </button>
              .
            </>
          )}{" "}
          Only check-ins that started a chat or were skipped are listed, with
          the runs of scheduled tasks.
          {quietRuns > 0 && (
            <>
              {" "}
              {quietRuns === 1
                ? "One run was quiet"
                : `${quietRuns} runs were quiet`}
              : they changed nothing, so they weren&apos;t news.
            </>
          )}
        </p>
        {beats.isPending || runs.isPending ? (
          <Spinner className="mx-auto block" />
        ) : activity.length === 0 ? (
          <p className="text-xs text-muted-foreground">Nothing logged yet.</p>
        ) : (
          <ul className="divide-y rounded-lg ring-1 ring-foreground/10">
            {activity.map((b) => (
              <li
                key={b.key}
                className="flex flex-wrap items-center justify-between gap-x-3 gap-y-1 px-3 py-2 text-xs"
              >
                <span className="min-w-0">{b.text}</span>
                <span className="flex items-center gap-3 text-muted-foreground">
                  {b.chatId && (
                    <Link
                      to="/e/$env/teammates/$id"
                      params={{ env, id }}
                      search={{ thread: b.chatId }}
                      className="underline underline-offset-4"
                    >
                      Open thread
                    </Link>
                  )}
                  {formatAge(b.at)}
                </span>
              </li>
            ))}
          </ul>
        )}
      </section>

      <TaskDialog
        env={env}
        teammateId={id}
        task={dialog.task}
        open={dialog.open}
        onOpenChange={(next) => setDialog((d) => ({ ...d, open: next }))}
      />
    </div>
  )
}
