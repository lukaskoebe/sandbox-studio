import { useCallback, useSyncExternalStore } from "react"

/**
 * What a finger is in a teammate's browser (docs/browser.md): the page's own finger, which taps
 * and scrolls where it lands, or a trackpad's, which moves a pointer.
 */
export type TouchMode = "touch" | "pointer"

const key = "studio.browser.touch"
const listeners = new Set<() => void>()
// What was picked when the browser keeps nothing.
let picked: TouchMode | undefined

function read(): TouchMode {
  if (picked) return picked
  try {
    return localStorage.getItem(key) === "pointer" ? "pointer" : "touch"
  } catch {
    return "touch"
  }
}

const subscribe = (onChange: () => void) => {
  listeners.add(onChange)
  return () => listeners.delete(onChange)
}

/** The mode picked in this browser, and a way to pick the other. */
export function useTouchMode() {
  const mode = useSyncExternalStore(subscribe, read)
  const set = useCallback((next: TouchMode) => {
    picked = next
    try {
      localStorage.setItem(key, next)
    } catch {
      // It holds until the page is loaded again.
    }
    for (const l of listeners) l()
  }, [])
  return [mode, set] as const
}
