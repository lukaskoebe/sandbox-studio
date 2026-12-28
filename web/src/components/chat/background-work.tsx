import { useState } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { Link } from "@tanstack/react-router"
import { toast } from "sonner"
import {
  CaretDownIcon,
  FileTextIcon,
  PowerIcon,
  RobotIcon,
  TerminalWindowIcon,
} from "@phosphor-icons/react"
import {
  JobLogButton,
  StopJobButton,
  TaskOutputDialog,
  commandLine,
  jobWhen,
  restartPolicy,
  refreshJobs,
  type HarnessTask,
  type Job,
} from "@/components/jobs"
import { StatusDot } from "@/components/status-dot"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/components/ui/collapsible"
import { Spinner } from "@/components/ui/spinner"
import { $api, errorMessage } from "@/lib/api/client"
import type { Chat } from "@/lib/chats"
import { dated } from "@/lib/time"
import { harnessLabels } from "@/lib/teammates"
import { cn } from "@/lib/utils"

const harnessName = (h: string): string =>
  h in harnessLabels ? harnessLabels[h as keyof typeof harnessLabels] : h

function plural(n: number, one: string, many = `${one}s`) {
  return `${n} ${n === 1 ? one : many}`
}

/**
 * What runs in the background for a chat, above its composer: the jobs its agent started
 * (docs/agent-cli.md#jobs) and the background tasks its harness reports. Folded to a line;
 * open, a job has Logs and Stop, a harness's task its output, and End background work shuts the
 * idle agent down, ending the harness's tasks. Nothing shows while nothing runs.
 */
export function BackgroundWork({
  env,
  chat,
  computer,
}: {
  env: string
  chat: Chat
  /** The name of the chat's computer. */
  computer?: string
}) {
  const [open, setOpen] = useState(false)
  // The task whose output is open, which stays so when the task ends.
  const [shown, setShown] = useState<HarnessTask>()
  const work = $api.useQuery(
    "get",
    "/api/environments/{env}/chats/{chat}/background",
    { params: { path: { env, chat: chat.id } } }
  )
  const data = work.data
  const output = shown && (
    <TaskOutputDialog
      env={env}
      chat={chat.id}
      task={shown}
      who={harnessName(shown.harness)}
      onClose={() => setShown(undefined)}
    />
  )
  if (!data || data.running === 0) return <>{output}</>
  const jobs = (data.jobs ?? []).filter(
    (j) => j.state === "running" || j.waits === "retry"
  )
  const tasks = data.tasks ?? []
  const parts = [
    jobs.length ? plural(jobs.length, "job") : "",
    tasks.length
      ? `${plural(tasks.length, `${harnessName(tasks[0].harness)} task`)}`
      : "",
  ].filter(Boolean)
  return (
    <>
      {output}
      <Collapsible
        open={open}
        onOpenChange={setOpen}
        render={<section aria-label="Background work" />}
        className="group/bg grid rounded-lg border bg-card text-xs"
      >
        <CollapsibleTrigger className="flex min-w-0 items-center gap-2 rounded-lg px-3 py-1.5 text-left outline-none hover:bg-muted/40 focus-visible:ring-2 focus-visible:ring-ring/30">
          <StatusDot status="running" compact label="Running" />
          <span className="font-medium">
            {data.running} running in the background
          </span>
          <span className="min-w-0 flex-1 truncate text-muted-foreground">
            · {parts.join(" · ")}
          </span>
          <span className="flex shrink-0 items-center gap-1 text-muted-foreground">
            <CaretDownIcon className="size-3 transition-transform group-data-[open]/bg:rotate-180" />
            {open ? "Hide" : "Show"}
          </span>
        </CollapsibleTrigger>
        <CollapsibleContent>
          <ul className="grid divide-y border-t">
            {jobs.map((j) => (
              <JobItem key={j.id} env={env} job={j} />
            ))}
            {tasks.map((t) => (
              <TaskItem key={t.id} task={t} onOutput={() => setShown(t)} />
            ))}
          </ul>
          <Footer env={env} chat={chat} computer={computer} tasks={tasks} />
        </CollapsibleContent>
      </Collapsible>
    </>
  )
}

function JobItem({ env, job: j }: { env: string; job: Job }) {
  return (
    <li
      className="flex min-w-0 items-center gap-2.5 px-3 py-2"
      data-job={j.name}
    >
      <TerminalWindowIcon
        className="size-3.5 shrink-0 text-muted-foreground"
        aria-hidden
      />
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
        <span className="text-meta text-muted-foreground">
          Job · {jobWhen(j)}
          {restartPolicy(j) && ` · ${restartPolicy(j)}`}
        </span>
      </span>
      <JobLogButton env={env} job={j} />
      <StopJobButton env={env} job={j} />
    </li>
  )
}

function TaskItem({
  task: t,
  onOutput,
}: {
  task: HarnessTask
  onOutput: () => void
}) {
  const who = harnessName(t.harness)
  return (
    <li
      className="flex min-w-0 items-center gap-2.5 px-3 py-2"
      data-task={t.id}
    >
      <RobotIcon
        className="size-3.5 shrink-0 text-muted-foreground"
        aria-hidden
      />
      <span className="grid min-w-0 flex-1 gap-0.5 leading-snug">
        <span className="flex min-w-0 items-baseline gap-2">
          <span
            className={cn(
              "truncate",
              t.runs ? "max-w-[60%] shrink-0" : "min-w-0"
            )}
            title={t.name}
          >
            {t.name}
          </span>
          {t.runs && (
            <span
              className="min-w-0 truncate font-mono text-muted-foreground"
              title={t.runs}
            >
              {t.runs}
            </span>
          )}
        </span>
        <span className="flex min-w-0 items-center gap-1.5 text-meta text-muted-foreground">
          <Badge variant="outline">{who}'s</Badge>
          since {dated(t.since)}
        </span>
      </span>
      <Button
        size="xs"
        variant="ghost"
        aria-label={`Output of the task ${t.name}`}
        onClick={onOutput}
      >
        <FileTextIcon />
        Output
      </Button>
    </li>
  )
}

/** End background work, with where the computer's jobs all are. */
function Footer({
  env,
  chat,
  computer,
  tasks,
}: {
  env: string
  chat: Chat
  computer?: string
  tasks: HarnessTask[]
}) {
  const queryClient = useQueryClient()
  const end = $api.useMutation(
    "post",
    "/api/environments/{env}/chats/{chat}/background/end",
    {
      onSettled: () => refreshJobs(queryClient),
      onError: (err) =>
        toast.error("Could not end the background work", {
          description: errorMessage(err),
        }),
    }
  )
  const turn = chat.state === "running"
  const who = tasks.length ? harnessName(tasks[0].harness) : undefined
  return (
    <div className="flex min-w-0 flex-wrap items-center gap-x-2.5 gap-y-1 border-t px-3 py-1.5">
      {who && (
        <>
          <Button
            size="xs"
            variant="outline"
            disabled={turn || end.isPending}
            title={turn ? "Stop the turn first" : undefined}
            onClick={() =>
              end.mutate({ params: { path: { env, chat: chat.id } } })
            }
          >
            {end.isPending ? <Spinner /> : <PowerIcon />}
            End background work
          </Button>
          <span className="min-w-0 flex-1 text-meta text-muted-foreground">
            {turn
              ? "Once this turn ends: it shuts the idle agent down."
              : `Shuts the idle agent down, ending ${who}'s tasks. Jobs have their own Stop.`}
          </span>
        </>
      )}
      <Link
        to="/e/$env/teammates/$id"
        params={{ env, id: chat.teammateId }}
        search={{ thread: chat.id, computer: chat.sandboxId, tab: "details" }}
        className="ml-auto shrink-0 text-meta text-muted-foreground underline-offset-4 hover:text-foreground hover:underline"
      >
        All on {computer ?? "its computer"}
      </Link>
    </div>
  )
}
