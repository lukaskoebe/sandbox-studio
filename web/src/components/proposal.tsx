import { useId, useRef, useState, type ReactNode } from "react"
import { CaretDownIcon, CaretRightIcon } from "@phosphor-icons/react"
import { toast } from "sonner"
import { useDecideApproval } from "@/components/approval-decision"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import { errorMessage, errorStatus, type Approval } from "@/lib/api/client"
import type { components } from "@/lib/api/schema.gen"
import { clock, dated } from "@/lib/time"
import { cn } from "@/lib/utils"

/**
 * Proposals (docs/design/gates-and-grants.md#proposals): a change to configuration an agent
 * proposes, whatever its kind: a network rule, a tool's policy, a teammate's instructions, a
 * task's schedule, an MCP server for a computer. Each card has one frame around the kind's own
 * body: the Proposed mark, what it changes in the environment file, the change as lines of that
 * file, why it can't be applied once what it was proposed against changed, and the same three
 * answers in the same place.
 */

type Proposed = components["schemas"]["ProposedChange"]
type PatchLine = components["schemas"]["PatchLine"]

/** The mark of a proposal: a dashed chip in the primary colour. */
export function ProposedChip({ className }: { className?: string }) {
  return (
    <span
      data-slot="proposed-chip"
      className={cn(
        "inline-flex h-4.5 shrink-0 items-center rounded-sm border border-dashed border-primary bg-primary/8 px-1.5 text-meta font-medium text-primary",
        className
      )}
    >
      Proposed
    </span>
  )
}

const verbs: Record<Proposed["verb"], string> = {
  adds: "Adds to",
  changes: "Changes",
  removes: "Removes from",
}

/** What a proposal changes in the environment file: "Adds to network.rules". */
export function ProposalPath({ approval }: { approval: Approval }) {
  const p = approval.proposed
  if (!p?.path) return null
  return (
    <p
      data-testid="proposal-path"
      className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-0.5"
    >
      <span>{verbs[p.verb]}</span>
      <code className="min-w-0 rounded-sm bg-muted px-1.5 font-mono [overflow-wrap:anywhere]">
        {p.path}
      </code>
    </p>
  )
}

const marks: Record<PatchLine["op"], string> = {
  add: "+ ",
  del: "- ",
  key: "  ",
  same: "  ",
  skip: "  ",
}

/** A proposal's change as lines of the environment file, added and removed ones marked. */
export function PatchLines({
  lines,
  id,
  label = "The change in the environment file",
}: {
  lines: PatchLine[]
  id?: string
  label?: string
}) {
  return (
    <div
      id={id}
      role="group"
      aria-label={label}
      data-testid="proposal-patch"
      className="max-h-72 overflow-auto rounded-(--radius) border py-1 font-mono text-xs/relaxed"
    >
      {lines.map((l, i) => {
        const text = l.op === "skip" ? "…" : l.text
        // A wrapped line goes on under its own indent, after the mark, so a continuation that
        // starts with a dash never reads as a removed line.
        const indent = text.length - text.trimStart().length
        return (
          <span
            key={i}
            data-op={l.op}
            className={cn(
              "grid min-w-0 grid-cols-[2ch_minmax(0,1fr)] px-2",
              l.op === "add" && "bg-emerald-500/15",
              l.op === "del" && "bg-destructive/10",
              (l.op === "key" || l.op === "skip") && "text-muted-foreground"
            )}
          >
            <span className="whitespace-pre select-none">{marks[l.op]}</span>
            <span
              className="break-words whitespace-pre-wrap"
              style={
                indent
                  ? { paddingLeft: `${indent}ch`, textIndent: `-${indent}ch` }
                  : undefined
              }
            >
              {text}
            </span>
          </span>
        )
      })}
    </div>
  )
}

/**
 * "As a change to the environment file": the proposal's lines of the file, behind a disclosure.
 * `open` and `onOpenChange` let a card open it from one of its buttons.
 */
export function ProposalPatch({
  approval,
  open,
  onOpenChange,
  edited,
}: {
  approval: Approval
  open: boolean
  onOpenChange: (open: boolean) => void
  /** The user is editing it: the lines are the proposal's, not the edit's. */
  edited?: boolean
}) {
  const id = useId()
  const lines = approval.proposed?.patch
  if (!lines?.length) return null
  const Caret = open ? CaretDownIcon : CaretRightIcon
  return (
    <div className="grid min-w-0 gap-1.5">
      <button
        type="button"
        aria-expanded={open}
        aria-controls={id}
        onClick={() => onOpenChange(!open)}
        className="inline-flex cursor-pointer items-center gap-1 justify-self-start rounded-sm text-muted-foreground outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring"
      >
        <Caret className="size-2.5" aria-hidden />
        {edited
          ? "As proposed, as a change to the environment file"
          : "As a change to the environment file"}
      </button>
      {open && <PatchLines id={id} lines={lines} />}
    </div>
  )
}

/** A proposal's file change with its own open state, for a card that has no footer of ours. */
export function ProposalFile({ approval }: { approval: Approval }) {
  const [open, setOpen] = useState(false)
  return (
    <ProposalPatch approval={approval} open={open} onOpenChange={setOpen} />
  )
}

/**
 * What an agent is told when the user asks it to propose a stale change again: why it wasn't
 * applied, and to make it against what is there now.
 */
function againNote(p: Proposed) {
  return `Not applied: ${p.stale} Look at it as it is now and propose the change again if it is still needed.`
}

/**
 * A proposal's footer: why it can't be applied when what it was proposed against changed, the
 * change as lines of the environment file, and its answers. While it can be applied they are
 * Decline…, Edit first where the kind takes an edit, and Apply. Once it can't, Apply gives way
 * to See both, which opens the lines against what is there now (unless the kind's body already
 * compares them), and to asking the agent to propose it again; an edit stays where the kind
 * saves one against what is there now.
 */
export function ProposalFoot({
  approval,
  decline,
  edit,
  apply,
  more,
  aside,
  edited,
  compared,
}: {
  approval: Approval
  /** Decline…, with the kind's own note. */
  decline: ReactNode
  /** Edit first, for a kind that takes an edit. */
  edit?: ReactNode
  apply: ReactNode
  /** The kind's rarer decisions, in a menu before the others. */
  more?: ReactNode
  /** Said beside the time it was proposed, such as that the agent doesn't wait. */
  aside?: ReactNode
  /** The user changed what is proposed: Apply takes the edit, the lines show the proposal. */
  edited?: boolean
  /** The kind's body already compares the setting now with the proposed one: no See both. */
  compared?: boolean
}) {
  const p = approval.proposed
  const decide = useDecideApproval()
  const [open, setOpen] = useState(false)
  const patch = useRef<HTMLDivElement>(null)
  const pending = approval.status === "pending"
  const stale = pending ? p?.stale : undefined
  const who = p?.by || "the agent"
  const seeBoth = () => {
    setOpen(true)
    requestAnimationFrame(() =>
      patch.current?.scrollIntoView({ block: "nearest", behavior: "smooth" })
    )
  }
  const askAgain = () => {
    if (!p) return
    decide
      .mutateAsync({
        params: { path: { env: approval.environmentId, id: approval.id } },
        body: { action: "deny", scope: "environment", note: againNote(p) },
      })
      .then(
        () => toast.success(`Asked ${who} to propose it again`),
        (err: unknown) => {
          if (errorStatus(err) === 409)
            toast.error("Not asked", { description: errorMessage(err) })
        }
      )
  }
  return (
    <div className="grid min-w-0 gap-2">
      {stale && (
        <p
          role="alert"
          data-testid="proposal-stale"
          className="rounded-(--radius) border border-(--st-waiting) px-2 py-1.5"
        >
          Can&apos;t apply it as it is. {stale}
          {p?.changedAt && ` The last change was at ${dated(p.changedAt)}.`}
        </p>
      )}
      <div ref={patch} className="grid min-w-0">
        <ProposalPatch
          approval={approval}
          open={open}
          onOpenChange={setOpen}
          edited={edited}
        />
      </div>
      {pending && (
        <div className="flex flex-wrap items-center gap-1.5 border-t pt-2">
          {more}
          <span className="mr-auto min-w-0 text-caption text-muted-foreground">
            {p?.path && (
              <>Proposed against the file as of {clock(approval.createdAt)}</>
            )}
            {p?.path && aside && " · "}
            {aside}
          </span>
          {/* The answers wrap as one group, on the right, rather than one by one. */}
          <div
            data-testid="proposal-answers"
            className="ml-auto flex max-w-full min-w-0 flex-wrap items-center justify-end gap-1.5"
          >
            {decline}
            {stale ? (
              <>
                {p?.patch?.length && !compared ? (
                  <Button size="sm" variant="outline" onClick={seeBoth}>
                    See both
                  </Button>
                ) : null}
                {p?.editable && edit}
                {p?.again && (
                  <Button
                    size="sm"
                    disabled={decide.isPending}
                    title={`Declines it with a note for ${who}: what changed, and to propose it again against what is there now`}
                    onClick={askAgain}
                    className="max-w-full min-w-0 shrink"
                  >
                    {decide.isPending && <Spinner />}
                    <span className="min-w-0 truncate">Ask {who} again</span>
                  </Button>
                )}
              </>
            ) : (
              <>
                {p?.editable && edit}
                {apply}
              </>
            )}
          </div>
        </div>
      )}
    </div>
  )
}
