import { useSyncExternalStore, type ReactNode } from "react"
import { createPortal } from "react-dom"

/**
 * Places in the breadcrumb row for what belongs to the page below it: "status" right after the
 * crumbs, such as what a teammate is doing, "tabs" after the computer, for a page that has no
 * row of its own for them, and "controls" at the row's right end, such as a
 * teammate's layout switch. The row renders each TopBarSlot once; a page puts its parts there
 * with InTopBar, and they go when the page does.
 */
type SlotName = "status" | "tabs" | "controls"

const slots: Record<SlotName, HTMLElement | null> = {
  status: null,
  tabs: null,
  controls: null,
}
const listeners = new Set<() => void>()

const subscribe = (l: () => void) => {
  listeners.add(l)
  return () => void listeners.delete(l)
}

const setSlot = (name: SlotName) => (el: HTMLElement | null) => {
  if (slots[name] === el) return
  slots[name] = el
  listeners.forEach((l) => l())
}
// Stable refs, so React doesn't detach and reattach a slot on every render.
const refs: Record<SlotName, (el: HTMLElement | null) => void> = {
  status: setSlot("status"),
  tabs: setSlot("tabs"),
  controls: setSlot("controls"),
}

/**
 * The breadcrumb row's place for a page's controls, or for its status: in the row's list, or
 * with line, in the second line of a phone's header.
 */
export function TopBarSlot({
  name = "controls",
  line,
}: {
  name?: SlotName
  line?: boolean
}) {
  if (name === "tabs")
    return (
      // As wide as the row has room for, so its tabs know whether their names fit.
      <li
        ref={refs.tabs}
        className="@container/tabs ml-1.5 flex h-full min-w-40 flex-1 empty:hidden"
      />
    )
  return name === "status" ? (
    line ? (
      <span
        ref={refs.status}
        className="flex min-w-0 items-center gap-1.5 empty:hidden"
      />
    ) : (
      <li
        ref={refs.status}
        className="ml-1.5 flex min-w-0 shrink items-center gap-1.5 empty:hidden"
      />
    )
  ) : (
    <div
      ref={refs.controls}
      className="flex shrink-0 items-center empty:hidden"
    />
  )
}

/** Shows children in one of the breadcrumb row's places while the calling page is mounted. */
export function InTopBar({
  slot = "controls",
  children,
}: {
  slot?: SlotName
  children: ReactNode
}) {
  const el = useSyncExternalStore(subscribe, () => slots[slot])
  return el ? createPortal(children, el) : null
}
