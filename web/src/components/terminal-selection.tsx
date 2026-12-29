import { useRef } from "react"
import { ClipboardTextIcon, CopyIcon, XIcon } from "@phosphor-icons/react"
import { Button } from "@/components/ui/button"
import type { SelectEnd, Selected } from "@/lib/terminal-select"
import { cn } from "@/lib/utils"

/** A handle's width, with the room around it that takes the finger. */
const handleSize = 36

/** The bar's height with its distance to the text. */
const barHeight = 48

/**
 * What fingers selected in a terminal: a handle at each end to move it, and a bar to copy it. It
 * lies over the terminal's box; the rest of the box still takes touches.
 */
export function TerminalSelection({
  selected,
  onDrag,
  onCopy,
  onPaste,
  onClose,
}: {
  selected: Selected
  onDrag: (end: SelectEnd, x: number, y: number) => SelectEnd
  onCopy: () => void
  onPaste?: () => void
  onClose: () => void
}) {
  const { start, end, line } = selected
  const above = start.top - line - barHeight
  return (
    <div className="pointer-events-none absolute inset-0 z-10">
      <Handle
        end="start"
        at={start}
        line={line}
        onDrag={onDrag}
        className="-translate-x-full rounded-tr-none"
      />
      <Handle
        end="end"
        at={end}
        line={line}
        onDrag={onDrag}
        className="rounded-tl-none"
      />
      <div
        role="toolbar"
        aria-label="Selected text"
        // The keyboard stays as it is.
        onPointerDown={(e) => e.preventDefault()}
        onMouseDown={(e) => e.preventDefault()}
        className="pointer-events-auto absolute left-1/2 flex -translate-x-1/2 gap-1 rounded-lg border bg-popover p-1 text-popover-foreground shadow-md"
        style={
          above >= 0
            ? { top: above }
            : { top: `min(${end.top + 28}px, 100% - ${barHeight}px)` }
        }
      >
        <Button size="sm" variant="ghost" onClick={onCopy}>
          <CopyIcon />
          Copy
        </Button>
        {onPaste && (
          <Button size="sm" variant="ghost" onClick={onPaste}>
            <ClipboardTextIcon />
            Paste
          </Button>
        )}
        <Button
          size="icon-sm"
          variant="ghost"
          aria-label="End the selection"
          onClick={onClose}
        >
          <XIcon />
        </Button>
      </div>
    </div>
  )
}

function Handle({
  end,
  at,
  line,
  onDrag,
  className,
}: {
  end: SelectEnd
  at: { left: number; top: number }
  line: number
  onDrag: (end: SelectEnd, x: number, y: number) => SelectEnd
  className: string
}) {
  // The end this finger moves: past the other end it is that one. And how far the finger is from
  // the text it moves, which lies above it.
  const held = useRef<{ end: SelectEnd; dx: number; dy: number }>(undefined)
  return (
    <span
      data-handle={end}
      className={cn(
        "pointer-events-auto absolute touch-none rounded-full p-2 pt-1",
        "before:block before:size-5 before:rounded-[inherit] before:bg-primary before:content-['']",
        className
      )}
      // At the first or last column it moves in, as half of it would be off the screen.
      style={{
        left:
          end === "start"
            ? `max(${at.left}px, ${handleSize}px)`
            : `min(${at.left}px, 100% - ${handleSize}px)`,
        // Little of it reaches over the text, where a tap ends the selection.
        top: at.top - 4,
      }}
      onPointerDown={(e) => {
        e.preventDefault()
        e.currentTarget.setPointerCapture(e.pointerId)
        const outer =
          e.currentTarget.offsetParent?.getBoundingClientRect() ?? new DOMRect()
        held.current = {
          end,
          dx: e.clientX - (outer.left + at.left + (end === "start" ? 1 : -1)),
          dy: e.clientY - (outer.top + at.top - line / 2),
        }
      }}
      onPointerMove={(e) => {
        const h = held.current
        if (h) h.end = onDrag(h.end, e.clientX - h.dx, e.clientY - h.dy)
      }}
      onPointerUp={() => (held.current = undefined)}
      onPointerCancel={() => (held.current = undefined)}
      onContextMenu={(e) => e.preventDefault()}
    />
  )
}
