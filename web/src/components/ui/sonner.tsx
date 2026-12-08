"use client"

import { useEffect } from "react"
import { Toaster as Sonner, type ToasterProps } from "sonner"
import {
  CheckCircleIcon,
  InfoIcon,
  WarningIcon,
  XCircleIcon,
  SpinnerIcon,
} from "@phosphor-icons/react"

import { useThemeMode } from "@/lib/theme"

/** A toast leaves up, or sideways as a phone's own notifications do. */
const swipeDirections: ToasterProps["swipeDirections"] = [
  "top",
  "left",
  "right",
]

/** How far a finger goes on a toast before its swipe takes a direction, in px. */
const swipeSlop = 10

/**
 * Sonner fixes a swipe's direction at its first move past a pixel. A thumb that swiped a toast
 * up began a hair sideways, so the swipe went sideways, where a toast on top couldn't leave, and
 * the toast stayed. A touch's moves are held back from the toast until it has gone a few pixels,
 * so the way it goes decides.
 */
function useSwipeSlop() {
  useEffect(() => {
    const starts = new Map<number, { x: number; y: number }>()
    const down = (e: PointerEvent) => {
      if (e.pointerType === "mouse") return
      if (!(e.target instanceof Element)) return
      if (!e.target.closest("[data-sonner-toast]")) return
      starts.set(e.pointerId, { x: e.clientX, y: e.clientY })
    }
    const move = (e: PointerEvent) => {
      const start = starts.get(e.pointerId)
      if (!start) return
      if (Math.hypot(e.clientX - start.x, e.clientY - start.y) < swipeSlop)
        e.stopPropagation()
      else starts.delete(e.pointerId)
    }
    const end = (e: PointerEvent) => starts.delete(e.pointerId)
    const listeners = [
      ["pointerdown", down],
      ["pointermove", move],
      ["pointerup", end],
      ["pointercancel", end],
    ] as const
    // On the window as it captures, before React's own listeners see the move.
    for (const [type, fn] of listeners) window.addEventListener(type, fn, true)
    return () => {
      for (const [type, fn] of listeners)
        window.removeEventListener(type, fn, true)
    }
  }, [])
}

const Toaster = ({ ...props }: ToasterProps) => {
  // Sonner colours a toast's text by its own theme: "system" follows the OS, so dark picked in
  // Studio on a light OS put light-theme grey on the dark popover.
  const theme = useThemeMode()
  useSwipeSlop()
  return (
    <Sonner
      theme={theme}
      className="toaster group"
      swipeDirections={swipeDirections}
      icons={{
        success: <CheckCircleIcon className="size-4" />,
        info: <InfoIcon className="size-4" />,
        warning: <WarningIcon className="size-4" />,
        error: <XCircleIcon className="size-4" />,
        loading: <SpinnerIcon className="size-4 animate-spin" />,
      }}
      style={
        {
          "--normal-bg": "var(--popover)",
          "--normal-text": "var(--popover-foreground)",
          "--normal-border": "var(--border)",
          "--border-radius": "var(--radius)",
          // The close button sits on the top right corner, where a dialog's is.
          "--toast-close-button-start": "unset",
          "--toast-close-button-end": "0",
          "--toast-close-button-transform": "translate(35%, -35%)",
        } as React.CSSProperties
      }
      toastOptions={{
        classNames: {
          toast: "cn-toast",
          description: "text-muted-foreground!",
          closeButton: "rounded-full!",
        },
      }}
      {...props}
    />
  )
}

export { Toaster }
