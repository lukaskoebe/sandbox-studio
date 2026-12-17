import { useEffect, useLayoutEffect, useRef, useState } from "react"
import { CursorClickIcon, HandTapIcon } from "@phosphor-icons/react"
import { Button } from "@/components/ui/button"
import { Gestures, type GestureActions } from "@/lib/touch-gestures"
import type { TouchMode } from "@/lib/touch-mode"
import { cn } from "@/lib/utils"

/** The pointer handlers that read an element's touches as gestures; anything else is not theirs. */
export function useGestures(actions: GestureActions) {
  const current = useRef(actions)
  useLayoutEffect(() => {
    current.current = actions
  })
  const [gestures] = useState(() => new Gestures(() => current.current))
  useEffect(() => () => gestures.stop(), [gestures])
  const at = (e: React.PointerEvent) => ({ x: e.clientX, y: e.clientY })
  return {
    down: (e: React.PointerEvent) => {
      // No mouse events after the touch, and no focus moved by it.
      e.preventDefault()
      e.currentTarget.setPointerCapture(e.pointerId)
      gestures.down(e.pointerId, at(e))
    },
    move: (e: React.PointerEvent) =>
      gestures.move(e.pointerId, at(e), e.timeStamp),
    up: (e: React.PointerEvent) => gestures.up(e.pointerId, at(e), e.timeStamp),
    cancel: (e: React.PointerEvent) => gestures.cancel(e.pointerId),
  }
}

const modes = [
  { mode: "touch", label: "Touch", icon: HandTapIcon },
  { mode: "pointer", label: "Pointer", icon: CursorClickIcon },
] as const

/** Picks what a finger is in the page: its own, or a trackpad's. */
export function TouchModeSwitch({
  mode,
  onMode,
}: {
  mode: TouchMode
  onMode: (mode: TouchMode) => void
}) {
  return (
    <div
      role="group"
      aria-label="What your finger does"
      className="grid w-full grid-cols-2 gap-1"
    >
      {modes.map((m) => (
        <button
          key={m.mode}
          type="button"
          aria-pressed={mode === m.mode}
          onPointerDown={(e) => e.preventDefault()}
          onClick={() => onMode(m.mode)}
          className={cn(
            "flex min-h-9 items-center justify-center gap-1.5 rounded-md border border-input px-2 text-xs font-medium text-muted-foreground focus-visible:ring-2 focus-visible:ring-ring",
            mode === m.mode && "border-primary bg-primary/10 text-foreground"
          )}
        >
          <m.icon className="size-4" />
          {m.label}
        </button>
      ))}
    </div>
  )
}

/** The trackpad under the page in Pointer mode, with its two buttons. */
export function Trackpad({
  actions,
  onClick,
}: {
  actions: GestureActions
  onClick: (button: "left" | "right") => void
}) {
  const g = useGestures(actions)
  // Chrome sends no click for a tap right after a slide, so a finger's counts as it lifts, and
  // the click that may follow doesn't.
  const lifted = useRef(-Infinity)
  return (
    <div className="grid w-full gap-1">
      <div
        role="application"
        aria-label="Trackpad"
        className="grid h-40 touch-none place-items-center rounded-md border border-dashed px-6 text-center text-xs text-muted-foreground select-none"
        onPointerDown={g.down}
        onPointerMove={g.move}
        onPointerUp={g.up}
        onPointerCancel={g.cancel}
        onContextMenu={(e) => e.preventDefault()}
      >
        Slide to move the pointer. Tap to click, two fingers to scroll, hold to
        drag.
      </div>
      <div className="grid grid-cols-2 gap-1">
        {(["left", "right"] as const).map((b) => (
          <Button
            key={b}
            variant="outline"
            className="min-h-10"
            onPointerDown={(e) => e.preventDefault()}
            onPointerUp={(e) => {
              if (e.pointerType === "mouse") return
              const r = e.currentTarget.getBoundingClientRect()
              const inside =
                e.clientX >= r.left &&
                e.clientX <= r.right &&
                e.clientY >= r.top &&
                e.clientY <= r.bottom
              lifted.current = e.timeStamp
              if (inside) onClick(b)
            }}
            onClick={(e) => {
              if (e.timeStamp - lifted.current > 700) onClick(b)
            }}
          >
            {b === "left" ? "Click" : "Right-click"}
          </Button>
        ))}
      </div>
    </div>
  )
}

/** The pointer a trackpad moves, at fractions of the frame, at its own size however the view is zoomed. */
export function PointerArrow({
  u,
  v,
  zoom,
}: {
  u: number
  v: number
  zoom: number
}) {
  return (
    <svg
      aria-hidden
      data-testid="page-pointer"
      viewBox="0 0 24 24"
      className="pointer-events-none absolute size-6 origin-top-left"
      style={{
        left: `${u * 100}%`,
        top: `${v * 100}%`,
        transform: `scale(${1 / zoom})`,
      }}
    >
      <path
        d="M0 0l15 10.500-6.500 1.300L5 18z"
        fill="#111"
        stroke="#fff"
        strokeWidth="1.6"
      />
    </svg>
  )
}
