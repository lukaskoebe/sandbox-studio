import { useState } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import { RunModelField } from "@/components/chat/model-picker"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import {
  Field,
  FieldDescription,
  FieldError,
  FieldLabel,
} from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { Spinner } from "@/components/ui/spinner"
import { Switch } from "@/components/ui/switch"
import { Textarea } from "@/components/ui/textarea"
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group"
import { $api, errorMessage, errorStatus } from "@/lib/api/client"
import {
  hourLabel,
  maxTaskDetailsBytes,
  scheduleEnd,
  scheduleSentence,
  taskStatusLabels,
  weekdays,
  type Task,
  type TaskSchedule,
  type Weekday,
} from "@/lib/tasks"

/** Limit of a task's title in characters, as the server counts them. */
const maxTitleChars = 200

type Repeat = "off" | TaskSchedule["repeat"]

const repeatLabels: Record<Exclude<Repeat, "cron">, string> = {
  off: "Off",
  once: "Once",
  days: "Days",
  hours: "Every N hours",
}

const fromHours = Object.fromEntries(
  Array.from({ length: 24 }, (_, h) => [String(h), hourLabel(h)])
)
const toHours = Object.fromEntries(
  Array.from({ length: 24 }, (_, h) => [String(h + 1), hourLabel(h + 1)])
)

/** The sandbox picker's value for the teammate's latest sandbox. */
const latest = "latest"

/** How a repeating schedule ends: never, after its last day, or after a number of runs. */
type Ends = "never" | "until" | "runs"

const endsLabels: Record<Ends, string> = {
  never: "Never",
  until: "On a day",
  runs: "After a number of runs",
}

/** The day in days' time as YYYY-MM-DD in local time: 1 is tomorrow. */
function inDays(days: number) {
  const d = new Date()
  d.setDate(d.getDate() + days)
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`
}

/** Tomorrow: where a new one-off schedule starts. */
function tomorrow() {
  return inDays(1)
}

/** Adds a task to a teammate's list, or edits one. */
export function TaskDialog({
  env,
  teammateId,
  task,
  open,
  onOpenChange,
}: {
  env: string
  teammateId: string
  /** The task to edit; absent to add one. */
  task?: Task
  open: boolean
  onOpenChange: (open: boolean) => void
}) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-xl lg:max-w-2xl">
        <DialogHeader>
          <DialogTitle>{task ? "Edit task" : "New task"}</DialogTitle>
          <DialogDescription>
            {task
              ? "Its details are markdown. Done tasks stay in the list."
              : "A task the teammate works on in its check-ins, at its scheduled times, or when you ask it to."}
          </DialogDescription>
        </DialogHeader>
        <TaskForm
          key={task?.id ?? "new"}
          env={env}
          teammateId={teammateId}
          task={task}
          onSaved={() => onOpenChange(false)}
        />
      </DialogContent>
    </Dialog>
  )
}

function TaskForm({
  env,
  teammateId,
  task,
  onSaved,
}: {
  env: string
  teammateId: string
  task?: Task
  onSaved: () => void
}) {
  const queryClient = useQueryClient()
  const [title, setTitle] = useState(task?.title ?? "")
  const [details, setDetails] = useState(task?.details ?? "")
  const [due, setDue] = useState(task?.due ?? "")
  const [status, setStatus] = useState<Task["status"]>(task?.status ?? "open")
  const current = task?.schedule
  // A schedule a teammate's Studio repository sets as a cron line: the file is where it
  // changes, so the form shows it and leaves it as it is.
  const cronLine = current?.repeat === "cron" ? current : undefined
  const [repeat, setRepeat] = useState<Repeat>(current?.repeat ?? "off")
  const [date, setDate] = useState(current?.date ?? tomorrow())
  const [time, setTime] = useState(current?.time ?? "09:00")
  const [days, setDays] = useState<Weekday[]>(
    current?.days ?? ["mon", "tue", "wed", "thu", "fri"]
  )
  const [everyHours, setEveryHours] = useState(current?.everyHours ?? 4)
  const [fromHour, setFromHour] = useState(current?.fromHour ?? 8)
  const [toHour, setToHour] = useState(current?.toHour ?? 20)
  const [paused, setPaused] = useState(current?.paused ?? false)
  const [ends, setEnds] = useState<Ends>(
    current?.runs ? "runs" : current?.until ? "until" : "never"
  )
  const [until, setUntil] = useState(current?.until ?? inDays(30))
  const [runs, setRuns] = useState(current?.runs ?? 10)
  const [quiet, setQuiet] = useState(current?.quiet ?? false)
  const [oneThread, setOneThread] = useState(current?.thread !== "new")
  const [model, setModel] = useState(current?.model ?? "")
  const [sandboxId, setSandboxId] = useState(task?.sandboxId || latest)
  const [formError, setFormError] = useState<string>()
  const sandboxes = $api.useQuery("get", "/api/environments/{env}/sandboxes", {
    params: { path: { env } },
  })
  const teammate = $api.useQuery(
    "get",
    "/api/environments/{env}/teammates/{id}",
    { params: { path: { env, id: teammateId } } }
  ).data
  const owned = (sandboxes.data ?? []).filter(
    (s) => s.teammateId === teammateId
  )
  const sandboxItems: Record<string, string> = {
    [latest]: "Latest computer",
    ...Object.fromEntries(owned.map((s) => [s.id, s.name])),
  }

  // The end, quiet, model and thread go with every schedule, empty to clear them: a PUT
  // keeps what it leaves out of a schedule's end, quiet, model and thread.
  const end = {
    until: repeat !== "once" && ends === "until" ? until : "",
    runs: repeat !== "once" && ends === "runs" ? runs : 0,
    quiet,
    model,
    thread: oneThread ? ("same" as const) : ("new" as const),
  }
  const schedule: TaskSchedule | undefined =
    repeat === "off" || repeat === "cron"
      ? undefined
      : repeat === "once"
        ? { repeat, date, time, paused: paused || undefined, ...end }
        : repeat === "days"
          ? { repeat, days, time, paused: paused || undefined, ...end }
          : {
              repeat,
              everyHours,
              fromHour,
              toHour,
              paused: paused || undefined,
              ...end,
            }
  const scheduleError =
    repeat === "once" && (!date || !time)
      ? "Choose a day and a time."
      : repeat === "days" && (days.length === 0 || !time)
        ? "Choose at least one day and a time."
        : repeat === "hours" &&
            (!Number.isInteger(everyHours) || everyHours < 1 || everyHours > 24)
          ? "Runs are every 1 to 24 hours."
          : repeat === "hours" && fromHour >= toHour
            ? "The window must end after it starts."
            : repeat !== "once" && ends === "until" && !until
              ? "Choose the last day."
              : repeat !== "once" &&
                  ends === "runs" &&
                  (!Number.isInteger(runs) || runs < 1 || runs > 1000)
                ? "A schedule ends after 1 to 1,000 runs."
                : undefined

  const titleChars = Array.from(title.trim()).length
  const detailsBytes = new TextEncoder().encode(details).length
  const valid =
    titleChars > 0 &&
    titleChars <= maxTitleChars &&
    detailsBytes <= maxTaskDetailsBytes &&
    scheduleError === undefined

  const saved = () => {
    void queryClient.invalidateQueries({
      queryKey: ["get", "/api/environments/{env}/teammates/{id}/tasks"],
    })
    onSaved()
  }
  const onFailed = (err: unknown) => {
    if (errorStatus(err) === 422) setFormError(errorMessage(err))
    else
      toast.error("Could not save the task", {
        description: errorMessage(err),
      })
  }
  const create = $api.useMutation(
    "post",
    "/api/environments/{env}/teammates/{id}/tasks",
    { onSuccess: saved, onError: onFailed }
  )
  const update = $api.useMutation(
    "put",
    "/api/environments/{env}/teammates/{id}/tasks/{task}",
    { onSuccess: saved, onError: onFailed }
  )
  const saving = create.isPending || update.isPending

  const submit = () => {
    if (!valid || saving) return
    setFormError(undefined)
    // Every field is sent, empty to clear it: a PUT keeps what it leaves out.
    const body = {
      title: title.trim(),
      details: details.trim(),
      due,
      schedule,
      sandboxId: cronLine
        ? (task?.sandboxId ?? "")
        : schedule && sandboxId !== latest
          ? sandboxId
          : "",
    }
    if (task)
      update.mutate({
        params: { path: { env, id: teammateId, task: task.id } },
        body: {
          ...body,
          status,
          removeSchedule:
            !schedule && !!task.schedule && !cronLine ? true : undefined,
        },
      })
    else create.mutate({ params: { path: { env, id: teammateId } }, body })
  }

  return (
    <form
      className="grid gap-4"
      onSubmit={(e) => {
        e.preventDefault()
        submit()
      }}
    >
      <Field data-invalid={titleChars > maxTitleChars || undefined}>
        <FieldLabel htmlFor="task-title">Title</FieldLabel>
        <Input
          id="task-title"
          autoFocus
          aria-invalid={titleChars > maxTitleChars}
          value={title}
          onChange={(e) => setTitle(e.target.value)}
        />
        {titleChars > maxTitleChars ? (
          <FieldError>The title is limited to 200 characters.</FieldError>
        ) : (
          <FieldDescription>One line.</FieldDescription>
        )}
      </Field>
      <Field data-invalid={detailsBytes > maxTaskDetailsBytes || undefined}>
        <FieldLabel htmlFor="task-details">Details</FieldLabel>
        <Textarea
          id="task-details"
          rows={6}
          className="font-mono text-xs/relaxed"
          placeholder={"Context, steps, and what done means"}
          aria-invalid={detailsBytes > maxTaskDetailsBytes}
          value={details}
          onChange={(e) => setDetails(e.target.value)}
        />
        {detailsBytes > maxTaskDetailsBytes ? (
          <FieldError>The details are limited to 8 KiB.</FieldError>
        ) : (
          <FieldDescription>Markdown, up to 8 KiB.</FieldDescription>
        )}
      </Field>
      {task?.notes?.length ? <TaskNotes notes={task.notes} /> : null}
      <div className="grid gap-4 sm:grid-cols-2">
        <Field>
          <FieldLabel htmlFor="task-due">Due</FieldLabel>
          <Input
            id="task-due"
            type="date"
            value={due}
            onChange={(e) => setDue(e.target.value)}
          />
          <FieldDescription>Optional.</FieldDescription>
        </Field>
        {task && (
          <Field>
            <FieldLabel htmlFor="task-status">Status</FieldLabel>
            <Select
              value={status}
              onValueChange={(v) => {
                if (v) setStatus(v)
              }}
              items={taskStatusLabels}
            >
              <SelectTrigger id="task-status" className="w-full">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {(Object.keys(taskStatusLabels) as Task["status"][]).map(
                  (s) => (
                    <SelectItem key={s} value={s}>
                      {taskStatusLabels[s]}
                    </SelectItem>
                  )
                )}
              </SelectContent>
            </Select>
          </Field>
        )}
      </div>
      {cronLine ? (
        <Field data-testid="task-cron">
          <FieldLabel>Schedule</FieldLabel>
          <p className="text-sm">
            {scheduleSentence(cronLine)}
            {scheduleEnd(cronLine)}
            {cronLine.paused && ", paused"}{" "}
            <code className="rounded-sm bg-muted px-1 font-mono text-xs whitespace-nowrap text-muted-foreground">
              {cronLine.cron}
            </code>
          </p>
          <FieldDescription>
            Set by{" "}
            <span className="font-mono">
              tasks/{task?.repoName || "…"}/schedule
            </span>{" "}
            in the teammate&apos;s Studio repository: edit the file to change
            it.
          </FieldDescription>
        </Field>
      ) : (
        <Field>
          <FieldLabel htmlFor="task-schedule">Schedule</FieldLabel>
          <Select
            value={repeat}
            onValueChange={(v) => {
              if (v) setRepeat(v)
            }}
            items={repeatLabels}
          >
            <SelectTrigger id="task-schedule" className="w-full">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {(Object.keys(repeatLabels) as (keyof typeof repeatLabels)[]).map(
                (r) => (
                  <SelectItem key={r} value={r}>
                    {repeatLabels[r]}
                  </SelectItem>
                )
              )}
            </SelectContent>
          </Select>
          {repeat === "off" && (
            <FieldDescription>
              Run the task in a chat of its own at set times.
            </FieldDescription>
          )}
        </Field>
      )}
      {repeat === "once" && (
        <div className="grid gap-4 sm:grid-cols-2">
          <Field>
            <FieldLabel htmlFor="task-run-date">Day</FieldLabel>
            <Input
              id="task-run-date"
              type="date"
              value={date}
              onChange={(e) => setDate(e.target.value)}
            />
          </Field>
          <Field>
            <FieldLabel htmlFor="task-run-time">Time</FieldLabel>
            <Input
              id="task-run-time"
              type="time"
              value={time}
              onChange={(e) => setTime(e.target.value)}
            />
          </Field>
        </div>
      )}
      {repeat === "days" && (
        <div className="grid gap-4 sm:grid-cols-[1fr_auto]">
          <Field>
            <FieldLabel>Days</FieldLabel>
            <ToggleGroup
              aria-label="Days"
              variant="outline"
              size="sm"
              multiple
              value={days}
              onValueChange={(v) => setDays(v as Weekday[])}
              className="w-full flex-wrap"
            >
              {weekdays.map(([d, name]) => (
                <ToggleGroupItem key={d} value={d} className="flex-1">
                  {name}
                </ToggleGroupItem>
              ))}
            </ToggleGroup>
          </Field>
          <Field>
            <FieldLabel htmlFor="task-run-time">Time</FieldLabel>
            <Input
              id="task-run-time"
              type="time"
              value={time}
              onChange={(e) => setTime(e.target.value)}
            />
          </Field>
        </div>
      )}
      {repeat === "hours" && (
        <div className="grid gap-4 sm:grid-cols-3">
          <Field>
            <FieldLabel htmlFor="task-run-every">Every (hours)</FieldLabel>
            <Input
              id="task-run-every"
              type="number"
              min={1}
              max={24}
              value={Number.isNaN(everyHours) ? "" : everyHours}
              onChange={(e) => setEveryHours(Number(e.target.value))}
            />
          </Field>
          <Field>
            <FieldLabel htmlFor="task-run-from">From</FieldLabel>
            <Select
              value={String(fromHour)}
              onValueChange={(v) => {
                if (v) setFromHour(Number(v))
              }}
              items={fromHours}
            >
              <SelectTrigger id="task-run-from" className="w-full">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {Object.entries(fromHours).map(([h, label]) => (
                  <SelectItem key={h} value={h}>
                    {label}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </Field>
          <Field>
            <FieldLabel htmlFor="task-run-to">To</FieldLabel>
            <Select
              value={String(toHour)}
              onValueChange={(v) => {
                if (v) setToHour(Number(v))
              }}
              items={toHours}
            >
              <SelectTrigger id="task-run-to" className="w-full">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {Object.entries(toHours).map(([h, label]) => (
                  <SelectItem key={h} value={h}>
                    {label}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </Field>
        </div>
      )}
      {schedule && (
        <>
          {scheduleError ? (
            <FieldError>{scheduleError}</FieldError>
          ) : (
            <FieldDescription>
              {scheduleSentence(schedule, true)}
              {scheduleEnd(schedule)}, in this Studio&apos;s local time.
            </FieldDescription>
          )}
          {repeat !== "once" && (
            <div className="grid gap-4 sm:grid-cols-2">
              <Field>
                <FieldLabel htmlFor="task-ends">Ends</FieldLabel>
                <Select
                  value={ends}
                  onValueChange={(v) => {
                    if (v) setEnds(v)
                  }}
                  items={endsLabels}
                >
                  <SelectTrigger id="task-ends" className="w-full">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {(Object.keys(endsLabels) as Ends[]).map((e) => (
                      <SelectItem key={e} value={e}>
                        {endsLabels[e]}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </Field>
              {ends === "until" && (
                <Field>
                  <FieldLabel htmlFor="task-until">Last day</FieldLabel>
                  <Input
                    id="task-until"
                    type="date"
                    value={until}
                    onChange={(e) => setUntil(e.target.value)}
                  />
                </Field>
              )}
              {ends === "runs" && (
                <Field>
                  <FieldLabel htmlFor="task-runs">Runs</FieldLabel>
                  <Input
                    id="task-runs"
                    type="number"
                    min={1}
                    max={1000}
                    value={Number.isNaN(runs) ? "" : runs}
                    onChange={(e) => setRuns(Number(e.target.value))}
                  />
                  {task?.scheduleRuns ? (
                    <FieldDescription>
                      {task.scheduleRuns} ran so far.
                    </FieldDescription>
                  ) : null}
                </Field>
              )}
            </div>
          )}
          <label className="flex items-start gap-2 text-xs">
            <Switch
              className="mt-0.5"
              checked={quiet}
              onCheckedChange={setQuiet}
            />
            <span className="grid gap-0.5">
              <span>Only tell me when something changed</span>
              <span className="text-muted-foreground">
                A run that raised no card, made no write call, pushed nothing
                and changed no files is marked quiet and isn&apos;t news. Studio
                decides from what it saw, not from what the agent says.
              </span>
            </span>
          </label>
          {repeat !== "once" && (
            <label className="flex items-start gap-2 text-xs">
              <Switch
                className="mt-0.5"
                checked={oneThread}
                onCheckedChange={setOneThread}
              />
              <span className="grid gap-0.5">
                <span>Continue in one thread</span>
                <span className="text-muted-foreground">
                  {oneThread
                    ? "Every run goes into the task's thread, and the agent keeps the conversation from run to run. Studio compacts it when the context is half full."
                    : "Every run opens a thread of its own and starts the conversation afresh."}
                </span>
              </span>
            </label>
          )}
          <div className="grid gap-4 sm:grid-cols-2">
            <Field>
              <FieldLabel htmlFor="task-sandbox">Computer</FieldLabel>
              <Select
                value={sandboxId}
                onValueChange={(v) => {
                  if (v) setSandboxId(v)
                }}
                items={sandboxItems}
              >
                <SelectTrigger id="task-sandbox" className="w-full">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {Object.entries(sandboxItems).map(([v, label]) => (
                    <SelectItem key={v} value={v}>
                      {label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </Field>
            <RunModelField
              id="task-model"
              teammate={teammate}
              value={model}
              onChange={setModel}
              description="Each run starts on it; the chat can switch later."
            />
            {task?.schedule && (
              <label className="flex items-center gap-2 self-end pb-2 text-xs">
                <Switch checked={paused} onCheckedChange={setPaused} />
                Paused
              </label>
            )}
          </div>
        </>
      )}
      {formError && <FieldError>{formError}</FieldError>}
      <DialogFooter>
        <Button type="submit" disabled={!valid || saving}>
          {saving && <Spinner />}
          {task ? "Save" : "Add task"}
        </Button>
      </DialogFooter>
    </form>
  )
}

/** The notes the teammate left on the task with task_add_note, newest first: read-only, apart
 * from the details. A teammate with a Studio repository keeps them as files there instead. */
function TaskNotes({ notes }: { notes: NonNullable<Task["notes"]> }) {
  return (
    <Field>
      <FieldLabel id="task-notes-label">Notes</FieldLabel>
      <ol
        aria-labelledby="task-notes-label"
        className="grid max-h-48 gap-3 overflow-y-auto rounded-md border bg-muted/40 p-3 text-xs/relaxed"
      >
        {[...notes].reverse().map((n, i) => (
          <li key={notes.length - i}>
            <time
              dateTime={n.at}
              className="block font-medium text-muted-foreground"
            >
              {new Date(n.at).toLocaleString()}
            </time>
            <p className="font-mono break-words whitespace-pre-wrap">
              {n.text}
            </p>
          </li>
        ))}
      </ol>
      <FieldDescription>
        What the teammate noted for its next runs. Studio keeps the newest 8
        KiB.
      </FieldDescription>
    </Field>
  )
}
