import { useSyncExternalStore } from "react"

/**
 * Another computer's Studio, shown at an address of its own by the Studio on this computer
 * (docs/design/connected-studios.md). The page is that Studio's; /api/auth/status, which this
 * computer's answers in between, says what it is called here and the way back.
 */
export type Connected = {
  /** What this computer's Studio calls this one. */
  name: string
  /** The address of this computer's Studio. */
  home: string
}

let state: Connected | null = null
const listeners = new Set<() => void>()

/** Takes what /api/auth/status said about where the page is shown. */
export function takeConnected(result: unknown) {
  const c = (
    result as { connected?: { name?: unknown; home?: unknown } } | null
  )?.connected
  if (typeof c?.name !== "string" || typeof c.home !== "string") return
  if (!/^http:\/\/[^/]+$/.test(c.home)) return
  if (state?.name === c.name && state.home === c.home) return
  // The tabs of two Studios are told apart by it.
  document.title = document.title.replace(
    /^(\(\d+\) )?.*$/,
    `$1${c.name.replaceAll("$", "$$$$")} · Sandbox Studio`
  )
  state = { name: c.name, home: c.home }
  for (const l of listeners) l()
}

/** The Studio this page shows, when it is another computer's; else null. */
export function connected() {
  return state
}

export function useConnected() {
  return useSyncExternalStore((l) => {
    listeners.add(l)
    return () => listeners.delete(l)
  }, connected)
}

/** The page of this computer's Studio that connects to this one and opens it again. */
export function openAgain(c: Connected) {
  const id = window.location.hostname.replace(/^studio-|\.localhost$/g, "")
  const next = window.location.pathname + window.location.search
  return `${c.home}/studios/${id}?${new URLSearchParams({ next }).toString()}`
}

/** What a preview or DevTools of another computer's Studio says, until they come through too. */
export function notHereYet(what: string) {
  return `${what} of ${state?.name ?? "a connected Studio"} open on its own computer only, for now.`
}
