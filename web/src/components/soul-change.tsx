import { useMemo, useState } from "react"
import { DotsThreeIcon, EyeSlashIcon } from "@phosphor-icons/react"
import { useDecideApproval } from "@/components/approval-decision"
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
import { toast } from "sonner"
import { errorStatus, fetchClient, type Approval } from "@/lib/api/client"
import type { paths } from "@/lib/api/schema.gen"
import { diffSequences, type Edit } from "@/lib/myers"
import {
  carriedFrom,
  dropSoulDraft,
  keepSoulDraft,
  soulDraft,
} from "@/lib/soul-drafts"
import { cn } from "@/lib/utils"

type DecideBody =
  paths["/api/environments/{env}/approvals/{id}/decide"]["post"]["requestBody"]["content"]["application/json"]

/** The teammate form's limit of the instructions, as the server checks it. */
const maxSoulBytes = 16 * 1024

/**
 * The most words a soul's diff looks for: a larger change shows as all removed and all added,
 * which is what a rewrite of that size reads as anyway.
 */
const maxEdits = 1500

/** A run of the diff: words and the spaces between them, all removed, added or kept. */
type Run = { op: Edit["op"]; text: string }

/**
 * A word diff of two texts, as runs to show inline: the instructions are prose, where a line
 * diff would mark a whole paragraph for a word changed in it.
 */
function diffWords(a: string, b: string): Run[] {
  const words = (t: string) => t.match(/\s+|[^\s]+/g) ?? []
  const runs: Run[] = []
  for (const e of diffSequences(words(a), words(b), maxEdits)) {
    const last = runs.at(-1)
    if (last?.op === e.op) last.text += e.text
    else runs.push({ ...e })
  }
  return runs
}

/** The change as one text, removed words struck through and added ones marked. */
export function SoulDiff({
  from,
  to,
  label = "Changes",
}: {
  from: string
  to: string
  label?: string
}) {
  const runs = useMemo(() => diffWords(from, to), [from, to])
  return (
    <div
      aria-label={label}
      className="max-h-72 overflow-y-auto rounded-md bg-muted/50 p-2 font-mono text-xs/relaxed break-words whitespace-pre-wrap"
    >
      {runs.map((r, i) =>
        r.op === "+" ? (
          <ins
            key={i}
            className="rounded-sm bg-emerald-500/15 text-emerald-800 no-underline dark:text-emerald-300"
          >
            {r.text}
          </ins>
        ) : r.op === "-" ? (
          <del
            key={i}
            className="rounded-sm bg-destructive/10 text-destructive"
          >
            {r.text}
          </del>
        ) : (
          <span key={i}>{r.text}</span>
        )
      )}
    </div>
  )
}

/**
 * Answers a teammate.soul card: the teammate proposes new instructions for itself (its soul),
 * with its reason. The card shows the change against the instructions as they are, and the
 * user saves it, edits it first, or declines it with a note the teammate reads. Studio saves it
 * as the teammate's settings would, so its computers get it at their next session.
 *
 * An edit is kept per teammate (lib/soul-drafts.ts): closing the card keeps it, and a newer
 * proposal that replaces the card opens with it, beside what the newer proposal changes.
 */
export function SoulChangeDecision({ approval }: { approval: Approval }) {
  const p = approval.soulChange
  const decide = useDecideApproval()
  const [draft] = useState(() => soulDraft(approval))
  const [editing, setEditing] = useState(draft !== undefined)
  const [text, setText] = useState(draft?.text ?? p?.soul ?? "")
  // The earlier proposal the user's edit began from, when a newer one took its card's place.
  const [carried, setCarried] = useState(() => carriedFrom(approval, draft))
  const [note, setNote] = useState("")
  if (!p) return null
  const who = p.teammateName
  const current = p.current ?? p.old
  // The user changed the instructions since the teammate wrote its proposal: saving it would
  // undo that, which the diff against the current ones shows.
  const moved = !!approval.proposed?.stale || current.trim() !== p.old.trim()
  const edited = text.trim() !== p.soul
  const bytes = new TextEncoder().encode(text.trim()).length
  const invalid = !text.trim() || bytes > maxSoulBytes
  const params = { path: { env: approval.environmentId, id: approval.id } }
  const busy = (action: string) =>
    decide.isPending && decide.variables.body.action === action
  const edit = (next: string, from = carried) => {
    setText(next)
    if (next.trim() === p.soul && from === undefined) dropSoulDraft(approval)
    else
      keepSoulDraft(approval, {
        approvalId: approval.id,
        base: p.soul,
        text: next,
        carried: from,
      })
  }
  const takeNewer = () => {
    setCarried(undefined)
    edit(p.soul, undefined)
  }
  // Settles the card: a decision that lost the race says so, as the refetch takes the card away
  // before a callback of this component could.
  const send = (body: DecideBody, verb: string) =>
    decide.mutateAsync({ params, body }).then(
      () => dropSoulDraft(approval),
      async (err: unknown) => {
        if (errorStatus(err) !== 409) return
        const { data } = await fetchClient
          .GET("/api/environments/{env}/approvals/{id}", { params })
          .catch(() => ({ data: undefined }))
        if (data?.soulChange?.state === "replaced") {
          toast.error(`Not ${verb}: ${who} sent a newer proposal first`, {
            description: soulDraft(approval)
              ? "Your edit is kept on the newer one."
              : "Review the newer one instead.",
          })
          return
        }
        dropSoulDraft(approval)
        toast.error(`Not ${verb}: the proposal was already decided`, {
          description: "Perhaps in another window.",
        })
      }
    )
  const save = () =>
    send(
      {
        action: "allow",
        scope: "environment",
        soul: edited ? text.trim() : undefined,
      },
      "saved"
    )
  const decline = (action: "deny" | "dismiss") =>
    send(
      {
        action,
        scope: "environment",
        note: action === "deny" ? note.trim() || undefined : undefined,
      },
      action === "deny" ? "declined" : "closed"
    )
  return (
    <div className="grid min-w-0 gap-2 text-xs">
      <ProposalPath approval={approval} />
      <blockquote className="border-l-2 pl-2 break-words text-muted-foreground">
        {p.reason}
      </blockquote>
      {/* Once Studio calls it stale, the footer's box says so; this note is for the rest. */}
      {moved &&
        !(approval.status === "pending" && approval.proposed?.stale) && (
          <p className="text-muted-foreground" role="note">
            The changes are against the instructions as they are now. Edit the
            proposal to keep what you changed, or ask {who} to propose it again.
          </p>
        )}
      {carried !== undefined && (
        <div className="grid gap-1" data-testid="soul-newer">
          <p role="note">
            {who} sent a newer proposal since you began editing, and your edit
            is kept.{" "}
            {carried === p.soul
              ? "The newer proposal is the same text as the one you edited."
              : "What the newer one changes from the one you edited:"}
          </p>
          {carried !== p.soul && (
            <SoulDiff
              from={carried}
              to={p.soul}
              label="The newer proposal's changes"
            />
          )}
          <Button
            variant="outline"
            size="sm"
            className="justify-self-start"
            onClick={takeNewer}
          >
            Use the newer proposal
          </Button>
        </div>
      )}
      {editing ? (
        <div className="grid gap-1">
          <textarea
            aria-label={`${who}'s new instructions`}
            rows={10}
            spellCheck
            value={text}
            aria-invalid={invalid}
            onChange={(e) => edit(e.target.value)}
            className={cn(
              textareaClass,
              "max-h-96 min-h-32 aria-invalid:border-destructive"
            )}
          />
          {bytes > maxSoulBytes && (
            <p className="text-destructive" role="alert">
              The instructions are limited to 16 KiB.
            </p>
          )}
        </div>
      ) : (
        <SoulDiff from={current} to={edited ? text.trim() : p.soul} />
      )}
      <ProposalFoot
        approval={approval}
        edited={edited}
        // The diff above is already the instructions now against the proposed ones.
        compared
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
                disabled={decide.isPending}
                onClick={() => decline("dismiss")}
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
        edit={
          <>
            <Button
              variant="outline"
              size="sm"
              onClick={() => setEditing(!editing)}
            >
              {editing ? "Show changes" : "Edit first"}
            </Button>
            {/* Against changed instructions only the user's own edit of it saves. */}
            {moved && edited && (
              <Button
                size="sm"
                variant="outline"
                disabled={decide.isPending || invalid}
                title={`Saves your edit as ${who}'s instructions, from its next session`}
                onClick={save}
              >
                {busy("allow") && <Spinner />}
                Apply with my edits
              </Button>
            )}
          </>
        }
        decline={
          <Popover>
            <PopoverTrigger
              render={
                <Button
                  variant="outline"
                  size="sm"
                  disabled={decide.isPending}
                />
              }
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
                disabled={decide.isPending}
                onClick={() => decline("deny")}
              >
                Decline the change
              </Button>
            </PopoverContent>
          </Popover>
        }
        apply={
          <Button
            size="sm"
            disabled={decide.isPending || invalid}
            title={`Saves them as ${who}'s instructions, from its next session`}
            onClick={save}
          >
            {busy("allow") && <Spinner />}
            {edited ? "Apply with my edits" : "Apply"}
          </Button>
        }
      />
    </div>
  )
}
