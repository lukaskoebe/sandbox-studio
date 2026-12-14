import type { ReactNode } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import { AlarmIcon, CaretRightIcon } from "@phosphor-icons/react"
import { StatusDot, type Status } from "@/components/status-dot"
import { Button } from "@/components/ui/button"
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/components/ui/collapsible"
import { Spinner } from "@/components/ui/spinner"
import { $api, errorMessage, type Approval } from "@/lib/api/client"
import type { components } from "@/lib/api/schema.gen"
import { dated, when } from "@/lib/time"
import { cn } from "@/lib/utils"

/** A reminder an agent set with `studio remind`: a note Studio writes into its chat once. */
export type Reminder = components["schemas"]["Reminder"]

type ReminderRecord = NonNullable<Approval["chatReminder"]>

const stateDots: Record<Reminder["state"], { status: Status; label: string }> =
  {
    pending: { status: "waiting", label: "Set" },
    sent: { status: "stopped", label: "Sent" },
    cancelled: { status: "stopped", label: "Cancelled" },
    dropped: { status: "stopped", label: "Dropped" },
    failed: { status: "failed", label: "Failed" },
  }

const path = "/api/environments/{env}/reminders"

/** The environment's reminders: a chat's, a computer's, or all; pending ones first. */
export function useReminders(
  env: string,
  filter: { sandboxId?: string; chatId?: string; live?: boolean },
  enabled = true
) {
  return $api.useQuery(
    "get",
    path,
    { params: { path: { env }, query: { ...filter, limit: 50 } } },
    { enabled }
  )
}

/** Why a reminder ended without being sent, in the user's words. */
function endWords(r: { state: string; reason?: string }) {
  switch (r.state) {
    case "cancelled":
      return r.reason ? `Cancelled: ${r.reason}.` : "Cancelled."
    case "dropped":
    case "failed":
      return r.reason
  }
  return undefined
}

function CancelButton({ env, r }: { env: string; r: Reminder }) {
  const queryClient = useQueryClient()
  const cancel = $api.useMutation(
    "post",
    "/api/environments/{env}/reminders/{id}/cancel",
    {
      onSettled: () =>
        void queryClient.invalidateQueries({ queryKey: ["get", path] }),
      onError: (err) =>
        toast.error("Could not cancel the reminder", {
          description: errorMessage(err),
        }),
    }
  )
  return (
    <Button
      size="xs"
      variant="outline"
      disabled={cancel.isPending}
      aria-label={`Cancel the reminder of ${dated(r.dueAt)}`}
      onClick={() => cancel.mutate({ params: { path: { env, id: r.id } } })}
    >
      {cancel.isPending && <Spinner />}
      Cancel
    </Button>
  )
}

/** One reminder: its time, its chat, its note, and how it ended. */
function ReminderRow({
  env,
  r,
  show,
}: {
  env: string
  r: Reminder
  show: "chat" | "time"
}) {
  const dot = stateDots[r.state]
  const pending = r.state === "pending"
  const ended = endWords(r)
  return (
    <li
      aria-label={`Reminder of ${dated(r.dueAt)}`}
      className={cn(
        "flex min-w-0 items-start gap-2.5 border-t border-border/60 py-2 first:border-t-0 first:pt-0 last:pb-0",
        !pending && "text-muted-foreground"
      )}
    >
      <span className="grid min-w-0 flex-1 gap-0.5">
        <span className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-0.5">
          <span className="text-foreground tabular-nums">{dated(r.dueAt)}</span>
          <StatusDot status={dot.status} label={dot.label} />
        </span>
        <span className="text-muted-foreground">
          {show === "chat" && <>{r.chat || "Untitled chat"} · </>}
          set {when(r.createdAt)}
          {!pending && r.endedAt && <> · ended {when(r.endedAt)}</>}
        </span>
        <span className="break-words">{r.note}</span>
        {pending && r.reason && (
          <span className="break-words text-muted-foreground">
            Waits: {r.reason}.
          </span>
        )}
        {ended && <span className="break-words">{ended}</span>}
      </span>
      {pending && <CancelButton env={env} r={r} />}
    </li>
  )
}

/**
 * A computer's reminders, for its Details tab: the pending ones, and those that ended this week
 * folded under their count. Nothing when it has none.
 */
export function ComputerReminders({
  env,
  sandboxId,
  children,
}: {
  env: string
  sandboxId: string
  /** The card around the list. */
  children: (list: ReactNode, pending: number) => ReactNode
}) {
  const reminders = useReminders(env, { sandboxId })
  const list = reminders.data ?? []
  if (list.length === 0) return null
  const pending = list.filter((r) => r.state === "pending")
  const ended = list.filter((r) => r.state !== "pending")
  return children(
    <div className="grid gap-2 text-xs">
      {pending.length > 0 ? (
        <ul className="grid">
          {pending.map((r) => (
            <ReminderRow key={r.id} env={env} r={r} show="chat" />
          ))}
        </ul>
      ) : (
        <p className="text-muted-foreground">No reminder is set.</p>
      )}
      {ended.length > 0 && (
        <Collapsible className="group/ended min-w-0">
          <CollapsibleTrigger className="flex items-center gap-1 text-muted-foreground outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring/30">
            <CaretRightIcon className="size-3 transition-transform group-data-[open]/ended:rotate-90" />
            {ended.length} ended this week
          </CollapsibleTrigger>
          <CollapsibleContent className="mt-2">
            <ul className="grid">
              {ended.map((r) => (
                <ReminderRow key={r.id} env={env} r={r} show="chat" />
              ))}
            </ul>
          </CollapsibleContent>
        </Collapsible>
      )}
    </div>,
    pending.length
  )
}

/** How many of a chat's reminders show above its composer before the rest fold away. */
const chatShown = 3

/** One of a chat's pending reminders above its composer: its time, its note, Cancel. */
function ChatReminderRow({ env, r }: { env: string; r: Reminder }) {
  return (
    <li
      aria-label={`Reminder of ${dated(r.dueAt)}`}
      className="flex items-start gap-2 border-t border-dashed py-1.5 pr-1 pl-3 first:border-t-0"
    >
      <div className="min-w-0 flex-1 py-0.5">
        <p className="line-clamp-3 break-words whitespace-pre-wrap">
          <span className="mr-1.5 text-muted-foreground tabular-nums">
            {dated(r.dueAt)}
          </span>
          {r.note}
        </p>
        {r.reason && (
          <p className="text-xs break-words text-muted-foreground">
            Waits: {r.reason}.
          </p>
        )}
      </div>
      <CancelButton env={env} r={r} />
    </li>
  )
}

/**
 * The chat's pending reminders, above its composer, soonest first: when Studio writes each of
 * the agent's notes into the chat, with Cancel. Past a few, the later ones fold away.
 */
export function ChatReminder({
  env,
  chatId,
  teammateName,
}: {
  env: string
  chatId: string
  teammateName: string
}) {
  const reminders = useReminders(env, { chatId, live: true })
  const list = reminders.data ?? []
  if (list.length === 0) return null
  const shown = list.length > chatShown + 1 ? list.slice(0, chatShown) : list
  const folded = list.slice(shown.length)
  return (
    <section aria-label="Reminders in this chat" className="grid gap-1">
      <p className="flex items-center gap-1.5 px-1 text-caption text-muted-foreground">
        <AlarmIcon className="size-3" aria-hidden />
        {list.length === 1
          ? `Reminder ${teammateName} set: Studio writes it here at ${dated(list[0].dueAt)}`
          : `${list.length} reminders ${teammateName} set: Studio writes each here at its time`}
      </p>
      <div className="rounded-lg border border-dashed bg-muted/30 text-xs/relaxed">
        <ul className="grid">
          {shown.map((r) => (
            <ChatReminderRow key={r.id} env={env} r={r} />
          ))}
        </ul>
        {folded.length > 0 && (
          <Collapsible className="group/later min-w-0 border-t border-dashed">
            <CollapsibleTrigger className="flex w-full items-center gap-1 px-3 py-1.5 text-muted-foreground outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring/30">
              <CaretRightIcon className="size-3 transition-transform group-data-[open]/later:rotate-90" />
              {folded.length} later
            </CollapsibleTrigger>
            <CollapsibleContent>
              <ul className="grid border-t border-dashed">
                {folded.map((r) => (
                  <ChatReminderRow key={r.id} env={env} r={r} />
                ))}
              </ul>
            </CollapsibleContent>
          </Collapsible>
        )}
      </div>
    </section>
  )
}

/** A reminder's record in Activity: its note, and why it ended when it wasn't sent. */
export function ReminderDetails({ approval }: { approval: Approval }) {
  const p = approval.chatReminder
  if (!p) return null
  const ended = endWords({
    state: p.event,
    reason:
      p.cancelled === "replaced"
        ? "replaced by a newer one"
        : p.cancelled === "agent"
          ? "by its agent"
          : p.cancelled === "user"
            ? "by you"
            : p.reason,
  })
  return (
    <div className="grid min-w-0">
      <span className="block truncate" title={p.note}>
        {p.note}
      </span>
      {ended && (
        <span className="block truncate" title={ended}>
          {ended}
        </span>
      )}
    </div>
  )
}

/** Cancel, on a reminder's "set" record in Activity while the reminder is still to come. */
export function ReminderRecordActions({
  env,
  approval,
  pending,
}: {
  env: string
  approval: Approval
  pending: Reminder[]
}) {
  const p: ReminderRecord | undefined = approval.chatReminder
  const r = p?.event === "set" && pending.find((x) => x.id === p.id)
  if (!r) return null
  return <CancelButton env={env} r={r} />
}
