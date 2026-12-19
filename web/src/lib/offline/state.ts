import { useSyncExternalStore } from "react"

/**
 * Whether this paired device shows Studio as it last was, because Studio doesn't answer
 * (docs/design/remote-access.md, "Offline on a device"). Only a device goes offline: the
 * host's own pages never do. connection.ts decides it; this is what the rest of the page reads.
 */
export type Connection = {
  offline: boolean
  /** When Studio last answered, while offline. */
  asOf?: number
}

const online: Connection = { offline: false }
let state = online
const listeners = new Set<() => void>()

export function setConnection(next: Connection) {
  if (next.offline === state.offline && next.asOf === state.asOf) return
  state = next.offline ? next : online
  // What shows as going on stands still meanwhile (styles.css).
  document.documentElement.toggleAttribute("data-offline", state.offline)
  for (const l of [...listeners]) l()
}

/** Calls l whenever the page goes offline or comes back. Returns what stops it. */
export function onConnection(l: () => void): () => void {
  listeners.add(l)
  return () => void listeners.delete(l)
}

export const connection = () => state
export const isOffline = () => state.offline

export function useConnection(): Connection {
  return useSyncExternalStore(onConnection, connection)
}
export function useOffline(): boolean {
  return useConnection().offline
}

/** What hears that Studio answered a request of the page, or didn't: connection.ts. */
let hears: { answered: () => void; silent: () => void } | undefined
export function hearStudio(h: NonNullable<typeof hears>) {
  hears = h
}
export const studioAnswered = () => hears?.answered()
export const studioSilent = () => hears?.silent()

/** Why a control is off while the page is offline, for its tooltip. */
export const offlineShort = "Studio is offline. Do this once it is back."

/** What asking Studio for something answers while the page is offline. */
export class OfflineError extends Error {
  constructor(write = false) {
    super(
      write
        ? "Studio is offline, so nothing was sent. Try again once it is back."
        : "Studio is offline, and this isn't kept on this device."
    )
    this.name = "OfflineError"
  }
}
