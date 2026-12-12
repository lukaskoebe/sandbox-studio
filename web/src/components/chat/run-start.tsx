import {
  ArrowsInSimpleIcon,
  CalendarBlankIcon,
  CaretDownIcon,
  CaretRightIcon,
} from "@phosphor-icons/react"
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/components/ui/collapsible"
import { Marker, MarkerContent, MarkerIcon } from "@/components/ui/marker"
import type { ChatItem } from "@/lib/chats"
import { clock, dated } from "@/lib/time"

export type FromRun = NonNullable<NonNullable<ChatItem["user"]>["run"]>

const weekday = new Intl.DateTimeFormat(undefined, { weekday: "short" })

/** A run's time: "Mon 09:00" within the week, else its day: "8 Dec 09:00". */
function runTime(at: string, now = Date.now()) {
  const d = new Date(at)
  const days = (now - d.getTime()) / 86_400_000
  return days >= 0 && days < 6 ? `${weekday.format(d)} ${clock(d)}` : dated(d)
}

/** What a run's divider says: "Scheduled run · Mon 09:00 · quiet", "Check-in · Sat 09:00". */
export function runLine(run: FromRun) {
  const head = run.checkIn
    ? `Check-in · ${runTime(run.dueAt ?? run.at)}`
    : run.dueAt
      ? `Scheduled run · ${runTime(run.dueAt)}`
      : `Run now · ${runTime(run.at)}`
  return [
    head,
    run.steered &&
      (run.checkIn
        ? "sent while the last check-in worked"
        : "sent while the last run worked"),
    run.fresh && "new session",
    run.quiet && "quiet",
  ]
    .filter(Boolean)
    .join(" · ")
}

/**
 * Where a scheduled run of a task begins in the task's thread, or a check-in in the teammate's
 * check-in thread (docs/teammates.md#scheduled-tasks): a divider with the run's time, and
 * Studio's message to the agent, folded. A quiet run folds to its divider, which opens it.
 * Studio's /compact after a run is a quiet line of its own.
 */
export function RunStart({
  item,
  run,
  folded,
  onFold,
}: {
  item: ChatItem
  run: FromRun
  /** Whether the run's turn is folded away: a quiet run, until opened. */
  folded?: boolean
  /** Opens or folds a quiet run. */
  onFold?: (folded: boolean) => void
}) {
  if (run.compact)
    return (
      <Marker data-testid="run-compact">
        <MarkerIcon>
          <ArrowsInSimpleIcon />
        </MarkerIcon>
        <MarkerContent>
          Studio asked to compact the conversation: the context was half full,
          and the next {run.checkIn ? "check-in" : "run"} goes on from the
          summary.
        </MarkerContent>
      </Marker>
    )
  const line = runLine(run)
  return (
    <div className="grid gap-1.5" data-testid="run-start">
      <Marker variant="separator">
        <MarkerIcon>
          <CalendarBlankIcon />
        </MarkerIcon>
        <MarkerContent>
          {run.quiet && onFold ? (
            <button
              type="button"
              aria-expanded={!folded}
              onClick={() => onFold(!folded)}
              className="inline-flex items-center gap-1 rounded-sm outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring/30"
            >
              {line}
              {folded ? (
                <CaretRightIcon className="size-3" aria-hidden />
              ) : (
                <CaretDownIcon className="size-3" aria-hidden />
              )}
            </button>
          ) : (
            line
          )}
        </MarkerContent>
      </Marker>
      {!folded && item.user?.text && (
        <Collapsible className="group/run justify-self-end text-meta text-muted-foreground">
          <CollapsibleTrigger className="inline-flex items-center gap-1 outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring/30">
            <CaretRightIcon
              className="size-3 transition-transform group-data-[open]/run:rotate-90"
              aria-hidden
            />
            Studio's message to the agent
          </CollapsibleTrigger>
          <CollapsibleContent>
            <p className="mt-1 max-w-prose rounded-md bg-muted p-2 text-xs whitespace-pre-wrap text-foreground">
              {item.user.text}
            </p>
          </CollapsibleContent>
        </Collapsible>
      )}
    </div>
  )
}
