import { useSyncExternalStore } from "react"

/**
 * The sign-in Studio's login window is open for, if any (docs/mcp.md#the-login-window). It
 * lives outside the card or page that opened it, so the window stays when the card closes
 * because the sign-in went through.
 */
export type LoginWindowTarget = {
  env: string
  server: { id: string; title: string }
  attempt: string
  /** The provider's page, for Open in my own browser instead. */
  url: string
  host: string
}

let current: LoginWindowTarget | undefined
const listeners = new Set<() => void>()

function emit() {
  for (const l of listeners) l()
}

/** Opens the login window for a sign-in, in place of any other the page shows. */
export function openLoginWindow(target: LoginWindowTarget) {
  current = target
  emit()
}

/** Takes the window off the page, when it shows the given sign-in. */
export function dropLoginWindow(attempt: string) {
  if (current?.attempt !== attempt) return
  current = undefined
  emit()
}

function subscribe(listener: () => void) {
  listeners.add(listener)
  return () => {
    listeners.delete(listener)
  }
}

export function useLoginWindow() {
  return useSyncExternalStore(subscribe, () => current)
}
