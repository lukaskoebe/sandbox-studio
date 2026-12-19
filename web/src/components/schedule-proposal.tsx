import { useState } from "react"
import { DotsThreeIcon, EyeSlashIcon } from "@phosphor-icons/react"
import { useDecideApproval } from "@/components/approval-decision"
import { Markdown } from "@/components/chat/markdown"
import { textareaClass } from "@/components/memory-dialogs"
import { ProposalFoot, ProposalPath } from "@/components/proposal"
import { Button } from "@/components/ui/button"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover"
import { Spinner } from "@/components/ui/spinner"
import type { Approval } from "@/lib/api/client"
import { plural } from "@/lib/approval-kinds"
import { dated } from "@/lib/time"
import {
  runTime,
  scheduleEnd,
  scheduleSentence,
  type TaskSchedule,
} from "@/lib/tasks"

type Action = "allow" | "deny" | "dismiss"

/** Sends the user's answer to a card, and says which is under way. */
export function useAnswer(approval: Approval) {
  const decide = useDecideApproval()
  const send = (action: Action, note?: string) =>
    decide.mutate({
      params: { path: { env: approval.environmentId, id: approval.id } },
      body: { action, scope: "environment", note: note || undefined },
    })
  const busy = (action: Action) =>
    decide.isPending && decide.variables.body.action === action
  return { send, busy, pending: decide.isPending }
}

/**
 * A schedule in words, with its end, whether each run opens a thread, whether its runs are quiet
 * and the model they start on.
 */
export function scheduleWords(s: TaskSchedule) {
  return `${scheduleSentence(s)}${scheduleEnd(s)}${s.thread === "new" ? ", a thread per run" : ""}${s.quiet ? ", quiet" : ""}${s.model ? `, on ${s.model}` : ""}`
}

/**
 * Answers a task.schedule card: a teammate proposes a schedule for one of its tasks, or taking
 * one away (docs/design/scheduled-tasks.md#schedules-agents-propose). The card shows the whole
 * task, the schedule in Studio's time with its end, the computer the runs go to and, for a
 * change, the schedule before. Allow gives the task the schedule; Decline keeps it as it was,
 * with an optional note the teammate reads.
 */
export function TaskScheduleDecision({ approval }: { approval: Approval }) {
  const p = approval.taskSchedule
  const { send, busy, pending } = useAnswer(approval)
  const [note, setNote] = useState("")
  if (!p) return null
  const who = p.teammateName
  const taking = !p.schedule
  return (
    <div className="grid min-w-0 gap-2 text-xs">
      <ProposalPath approval={approval} />
      {p.reason && (
        <blockquote className="border-l-2 pl-2 break-words text-muted-foreground">
          {p.reason}
        </blockquote>
      )}
      <div
        className="grid max-h-60 min-w-0 gap-1 overflow-y-auto rounded-(--radius) border bg-muted/30 px-3 py-2"
        aria-label="The task"
      >
        <p className="font-medium break-words text-foreground">{p.title}</p>
        {p.details ? (
          <Markdown text={p.details} className="text-muted-foreground" />
        ) : (
          <p className="text-muted-foreground">No details.</p>
        )}
      </div>
      <dl className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-1">
        {p.before && (
          <>
            {/* The schedule it was proposed against; once that changed, it is no longer now. */}
            <dt className="text-muted-foreground">
              {approval.proposed?.stale ? "When proposed" : "Now"}
            </dt>
            <dd className="min-w-0 break-words">
              {scheduleWords(p.before)}
              <span className="text-muted-foreground">
                {" "}
                · set by {p.beforeBy === "teammate" ? who : "you"}
                {p.beforeSandbox
                  ? `, on ${p.beforeSandbox}`
                  : ", on its latest computer"}
              </span>
            </dd>
          </>
        )}
        <dt className="text-muted-foreground">
          {p.before ? "Proposed" : "Schedule"}
        </dt>
        <dd className="min-w-0 break-words">
          {p.schedule ? (
            <>
              <span className="font-medium">{scheduleWords(p.schedule)}</span>
              <span className="text-muted-foreground">
                {" "}
                · Studio&apos;s time, {p.zone}
              </span>
            </>
          ) : (
            <span className="font-medium">No schedule</span>
          )}
        </dd>
        {p.schedule && (
          <>
            <dt className="text-muted-foreground">Runs on</dt>
            <dd className="min-w-0 break-words">
              {p.sandboxName}
              <span className="text-muted-foreground">
                {" "}
                · each run in a chat of its own; the schedule ends with the
                computer
              </span>
            </dd>
            {p.firstRun && (
              <>
                <dt className="text-muted-foreground">First run</dt>
                <dd>{runTime(p.firstRun)}</dd>
              </>
            )}
          </>
        )}
      </dl>
      {p.schedule && (
        <p className="text-muted-foreground">
          Each run reads the task as it is then, and {who} can add notes to it.
          {p.schedule.quiet &&
            " A quiet run that changed nothing doesn't notify you."}
        </p>
      )}
      <ProposalFoot
        approval={approval}
        more={
          <DropdownMenu>
            <DropdownMenuTrigger
              render={
                <Button
                  variant="ghost"
                  size="icon-sm"
                  aria-label="More decisions"
                />
              }
            >
              <DotsThreeIcon weight="bold" />
            </DropdownMenuTrigger>
            <DropdownMenuContent align="start" className="w-64">
              <DropdownMenuItem
                disabled={pending}
                onClick={() => send("dismiss")}
              >
                <EyeSlashIcon />
                <span className="grid">
                  Ignore
                  <span className="text-caption text-muted-foreground">
                    Close it without a note
                  </span>
                </span>
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        }
        decline={
          <Popover>
            <PopoverTrigger
              render={<Button variant="outline" size="sm" disabled={pending} />}
            >
              {busy("deny") && <Spinner />}
              Decline…
            </PopoverTrigger>
            <PopoverContent
              align="end"
              className="grid w-80 max-w-[90vw] gap-2"
            >
              <textarea
                aria-label={`Note for ${who}`}
                placeholder={`Why, for ${who} (optional)`}
                rows={3}
                maxLength={4000}
                value={note}
                onChange={(e) => setNote(e.target.value)}
                className={textareaClass}
              />
              <Button
                size="sm"
                variant="destructive"
                className="justify-self-end"
                disabled={pending}
                onClick={() => send("deny", note.trim())}
              >
                Decline the schedule
              </Button>
            </PopoverContent>
          </Popover>
        }
        apply={
          <Button
            size="sm"
            disabled={pending}
            title={
              taking
                ? "Takes the schedule away from the task"
                : "Gives the task the schedule"
            }
            onClick={() => send("allow")}
          >
            {busy("allow") && <Spinner />}
            Apply
          </Button>
        }
      />
    </div>
  )
}

/** The words of a turn budget card's buttons. */
function budgetWords(more: number) {
  return { allow: `Allow ${more} more`, deny: "Not today" }
}

const turnKinds: [string, string][] = [
  ["schedule", "schedule run"],
  ["reminder", "reminder"],
  ["watch", "watch message"],
  ["job", "job message"],
  ["scan", "scan message"],
  ["ask", "message between teammates"],
  ["next", "next step"],
  ["own", "turn of its own"],
]

/** What the turns were: "30 schedule runs, 10 watch messages and 8 turns of its own". */
export function turnsWords(kinds: Record<string, number> | undefined) {
  const parts = turnKinds
    .filter(([k]) => (kinds?.[k] ?? 0) > 0)
    .map(([k, noun]) =>
      k === "own"
        ? `${kinds![k]} ${kinds![k] === 1 ? noun : "turns of its own"}`
        : plural(kinds![k], noun)
    )
  if (parts.length <= 1) return parts.join("")
  return `${parts.slice(0, -1).join(", ")} and ${parts.at(-1)}`
}

/** The list's buttons for a turn budget card: Not today / Allow 24 more. */
export function TurnBudgetActions({ approval }: { approval: Approval }) {
  const { send, busy, pending } = useAnswer(approval)
  const words = budgetWords(approval.turnBudget?.more ?? 24)
  return (
    <>
      <Button
        size="sm"
        variant="outline"
        disabled={pending}
        onClick={() => send("deny")}
      >
        {busy("deny") && <Spinner />}
        {words.deny}
      </Button>
      <Button size="sm" disabled={pending} onClick={() => send("allow")}>
        {busy("allow") && <Spinner />}
        {words.allow}
      </Button>
    </>
  )
}

/**
 * Answers a teammate.budget card: the teammate's agent started its turns of the day without
 * you, from schedules, reminders, watches, jobs and its own background work. While the card
 * waits, its scheduled runs and reminders wait, watch news goes to Home and its own turns stop.
 * Allow gives more turns today; Not today holds them until tomorrow.
 */
export function TurnBudgetDecision({ approval }: { approval: Approval }) {
  const p = approval.turnBudget
  const { send, busy, pending } = useAnswer(approval)
  if (!p) return null
  const words = budgetWords(p.more)
  const what = turnsWords(p.kinds)
  return (
    <div className="grid min-w-0 gap-2 text-xs">
      <p className="text-muted-foreground">
        <span className="text-foreground">{p.teammateName}</span>{" "}
        {p.week ? (
          <>
            used about {Math.round(p.week.used)}% of the subscription&apos;s
            week, and may use {p.week.share}% before it stops working without
            you. The week ends {dated(p.week.resetsAt)}.
          </>
        ) : (
          <>
            started {plural(p.used, "turn")} today without you
            {what ? `: ${what}` : ""}. Its budget is {plural(p.limit, "turn")} a
            day.
          </>
        )}{" "}
        Until you answer, its scheduled runs and reminders wait, watch news
        comes here to Home, and turns it starts on its own stop. The budget is
        in its settings.
      </p>
      <div className="flex flex-wrap items-center justify-end gap-1.5">
        <Button
          size="sm"
          variant="outline"
          disabled={pending}
          onClick={() => send("deny")}
        >
          {busy("deny") && <Spinner />}
          {words.deny}
        </Button>
        <Button size="sm" disabled={pending} onClick={() => send("allow")}>
          {busy("allow") && <Spinner />}
          {words.allow}
        </Button>
      </div>
    </div>
  )
}
