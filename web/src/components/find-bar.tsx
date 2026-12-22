import type { ReactNode, RefObject } from "react"
import { CaretDownIcon, CaretUpIcon, XIcon } from "@phosphor-icons/react"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import type { Query } from "@/lib/find"
import { maxMatches, type Found } from "@/lib/find-text"
import { cn } from "@/lib/utils"

/**
 * What to find, how many matches there are and which is current. Enter goes to the next match,
 * Shift+Enter to the one before, and Escape closes it.
 */
export function FindBar({
  input,
  label,
  query,
  found,
  most = maxMatches,
  status,
  onQuery,
  onStep,
  onClose,
  className,
  children,
}: {
  input: RefObject<HTMLInputElement | null>
  /** What the box is called, such as "Find in file". */
  label: string
  query: Query
  found: Found
  /** How many matches a find counts at most. */
  most?: number
  /** What to say in place of the count, such as while it looks. */
  status?: string
  onQuery: (q: Query) => void
  onStep: (by: 1 | -1) => void
  onClose: () => void
  className?: string
  /** What goes under the box. */
  children?: ReactNode
}) {
  const { count, current } = found
  return (
    <div role="search" className={cn("grid shrink-0 gap-1", className)}>
      <div className="flex min-w-0 items-center gap-1">
        <Input
          ref={input}
          autoFocus
          aria-label={label}
          placeholder={label}
          value={query.text}
          onChange={(e) => onQuery({ ...query, text: e.target.value })}
          onKeyDown={(e) => {
            if (e.key === "Enter") {
              e.preventDefault()
              if (count > 0) onStep(e.shiftKey ? -1 : 1)
            } else if (e.key === "Escape") {
              e.preventDefault()
              e.stopPropagation()
              onClose()
            }
          }}
          className="h-7 min-w-0 flex-1 text-xs"
        />
        <span
          aria-live="polite"
          className="shrink-0 text-caption whitespace-nowrap text-muted-foreground tabular-nums"
        >
          {status ??
            (!query.text
              ? ""
              : count === 0
                ? "No results"
                : `${current + 1} of ${count}${count >= most ? "+" : ""}`)}
        </span>
        <Button
          variant={query.matchCase ? "secondary" : "ghost"}
          size="icon-xs"
          aria-pressed={query.matchCase}
          aria-label="Match case"
          title="Match case"
          onClick={() => onQuery({ ...query, matchCase: !query.matchCase })}
          className="font-mono text-[0.6875rem]"
        >
          Aa
        </Button>
        <Button
          variant="ghost"
          size="icon-xs"
          aria-label="Previous match"
          title="Previous match (Shift+Enter)"
          disabled={count === 0}
          onClick={() => onStep(-1)}
        >
          <CaretUpIcon />
        </Button>
        <Button
          variant="ghost"
          size="icon-xs"
          aria-label="Next match"
          title="Next match (Enter)"
          disabled={count === 0}
          onClick={() => onStep(1)}
        >
          <CaretDownIcon />
        </Button>
        <Button
          variant="ghost"
          size="icon-xs"
          aria-label="Close find"
          title="Close (Esc)"
          onClick={onClose}
        >
          <XIcon />
        </Button>
      </div>
      {children}
    </div>
  )
}
