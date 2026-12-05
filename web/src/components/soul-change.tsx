import { useMemo, useState } from "react"
import { DotsThreeIcon, EyeSlashIcon } from "@phosphor-icons/react"
import { useDecideApproval } from "@/components/approval-decision"
import { textareaClass } from "@/components/memory-dialogs"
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
import { diffSequences, type Edit } from "@/lib/myers"
import { cn } from "@/lib/utils"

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
function SoulDiff({ from, to }: { from: string; to: string }) {
  const runs = useMemo(() => diffWords(from, to), [from, to])
  return (
    <div
      aria-label="Changes"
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
 */
export function SoulChangeDecision({ approval }: { approval: Approval }) {
  const p = approval.soulChange
  const decide = useDecideApproval()
  const [editing, setEditing] = useState(false)
  const [text, setText] = useState(p?.soul ?? "")
  const [note, setNote] = useState("")
  if (!p) return null
  const who = p.teammateName
  const current = p.current ?? p.old
  // The user changed the instructions since the teammate wrote its proposal: saving it would
  // undo that, which the diff against the current ones shows.
  const moved = current !== p.old
  const edited = text.trim() !== p.soul
  const bytes = new TextEncoder().encode(text.trim()).length
  const invalid = !text.trim() || bytes > maxSoulBytes
  const params = { path: { env: approval.environmentId, id: approval.id } }
  const busy = (action: string) =>
    decide.isPending && decide.variables.body.action === action
  const save = () =>
    decide.mutate({
      params,
      body: {
        action: "allow",
        scope: "environment",
        soul: edited ? text.trim() : undefined,
      },
    })
  const decline = (action: "deny" | "dismiss") =>
    decide.mutate({
      params,
      body: {
        action,
        scope: "environment",
        note: action === "deny" ? note.trim() || undefined : undefined,
      },
    })
  return (
    <div className="grid min-w-0 gap-2 text-xs">
      <blockquote className="border-l-2 pl-2 break-words text-muted-foreground">
        {p.reason}
      </blockquote>
      {moved && (
        <p className="text-muted-foreground" role="note">
          The instructions changed since {who} proposed this: the changes are
          against them as they are now.
        </p>
      )}
      {editing ? (
        <div className="grid gap-1">
          <textarea
            aria-label={`${who}'s new instructions`}
            rows={10}
            spellCheck
            value={text}
            aria-invalid={invalid}
            onChange={(e) => setText(e.target.value)}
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
      <div className="flex flex-wrap items-center gap-1.5">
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
        <Button
          variant="ghost"
          size="sm"
          className="ml-auto"
          onClick={() => setEditing(!editing)}
        >
          {editing ? "Show changes" : "Edit"}
        </Button>
        <Popover>
          <PopoverTrigger
            render={
              <Button variant="outline" size="sm" disabled={decide.isPending} />
            }
          >
            {busy("deny") && <Spinner />}
            Decline…
          </PopoverTrigger>
          <PopoverContent align="end" className="grid w-80 max-w-[90vw] gap-2">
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
        <Button
          size="sm"
          disabled={decide.isPending || invalid}
          title={`Saves them as ${who}'s instructions, from its next session`}
          onClick={save}
        >
          {busy("allow") && <Spinner />}
          {edited ? "Save with my edits" : "Save"}
        </Button>
      </div>
    </div>
  )
}
