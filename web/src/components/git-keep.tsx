import { ClockIcon, SealCheckIcon, WarningIcon } from "@phosphor-icons/react"
import { DropdownMenuItem } from "@/components/ui/dropdown-menu"
import { Ident } from "@/components/ident"
import type { Approval } from "@/lib/api/client"
import { keepable } from "@/lib/git-rules"

/** The lifetimes a git card's allow can be kept for, besides once. */
export type Kept = "always" | "1h"

/**
 * The menu items that allow what a git card asks and keep the answer for its repository. None
 * where the answer holds once only.
 */
export function KeepItems({
  approval,
  disabled,
  onKeep,
}: {
  approval: Approval
  disabled?: boolean
  onKeep: (lifetime: Kept) => void
}) {
  const keep = keepable(approval)
  if (!keep) return null
  return (
    <>
      <DropdownMenuItem disabled={disabled} onClick={() => onKeep("always")}>
        <SealCheckIcon />
        <span className="grid min-w-0">
          Always allow for this repository
          <span className="text-caption wrap-anywhere text-muted-foreground">
            Approves this, and from now on {keep.what} on {keep.repository}{" "}
            don&rsquo;t ask
          </span>
        </span>
      </DropdownMenuItem>
      <DropdownMenuItem disabled={disabled} onClick={() => onKeep("1h")}>
        <ClockIcon />
        <span className="grid min-w-0">
          Allow for 1 hour
          <span className="text-caption wrap-anywhere text-muted-foreground">
            Approves this, and until then {keep.what} on {keep.repository}{" "}
            don&rsquo;t ask
          </span>
        </span>
      </DropdownMenuItem>
    </>
  )
}

/** What a card has to say before its diff: the CI files it changes, and why it asks at all. */
export function GitCautions({
  ciFiles,
  asks,
  what,
}: {
  ciFiles?: string[] | null
  asks?: string
  /** What the rules allow, such as "this push". */
  what: string
}) {
  const files = ciFiles ?? []
  if (!files.length && !asks) return null
  return (
    <div className="grid gap-1 text-xs">
      {files.length > 0 && (
        <p className="flex items-start gap-1.5 text-amber-700 dark:text-amber-400">
          <WarningIcon className="mt-px size-3.5 shrink-0" />
          <span className="min-w-0 wrap-anywhere">
            Changes what CI runs, with the repository&rsquo;s secrets:{" "}
            {files.map((f, i) => (
              <span key={f}>
                {i > 0 && ", "}
                <Ident>{f}</Ident>
              </span>
            ))}
          </span>
        </p>
      )}
      {asks && (
        <p className="wrap-anywhere text-muted-foreground">
          The repository&rsquo;s rules allow {what}, but {asks}, so it asks.
        </p>
      )}
    </div>
  )
}
