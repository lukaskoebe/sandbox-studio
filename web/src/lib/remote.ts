import { useSyncExternalStore } from "react"

/**
 * Where this page talks to Studio from (docs/design/remote-access.md): the host's own browser
 * or app ("local"), or a paired device on the remote listener ("steer"), which can follow,
 * chat and approve but not change settings, push or read secrets. /api/auth/status says which.
 */
export type AuthTier = "local" | "steer"

/** The paired device this page runs on, as /api/auth/status names it. */
export type RemoteDevice = {
  id: string
  name: string
  userAgent?: string
  pairedAt?: string
  lastSeen?: string
  lastIp?: string
}

export type RemoteState = {
  /** The page came in over the remote listener. */
  remote: boolean
  tier: AuthTier
  device?: RemoteDevice
}

/** What a device is told about a control only the host has. */
export const hostOnly =
  "Do this on the computer running Studio. A paired device can follow, chat and approve, but not change settings, push, or read secrets."

/** The short form, for a disabled button's tooltip. */
export const hostOnlyShort = "Do this on the computer running Studio."

let state: RemoteState = { remote: false, tier: "local" }
const listeners = new Set<() => void>()

/** Takes what /api/auth/status said about where the page runs. */
export function setRemoteState(next: RemoteState) {
  if (
    next.remote === state.remote &&
    next.tier === state.tier &&
    next.device?.id === state.device?.id &&
    next.device?.name === state.device?.name
  )
    return
  state = next
  for (const l of listeners) l()
}

/** Reads the remote fields of an /api/auth/status answer. */
export function remoteStateOf(result: unknown): RemoteState {
  const r = (result ?? {}) as {
    remote?: unknown
    tier?: unknown
    device?: unknown
  }
  const device =
    r.device && typeof r.device === "object" && "id" in r.device
      ? (r.device as RemoteDevice)
      : undefined
  return {
    remote: r.remote === true,
    tier: r.tier === "steer" ? "steer" : "local",
    device,
  }
}

function subscribe(l: () => void) {
  listeners.add(l)
  return () => listeners.delete(l)
}

/** The page's remote state, for a component. */
export function useRemote(): RemoteState {
  return useSyncExternalStore(subscribe, () => state)
}

/** Whether the page runs on a paired device, for a component. */
export function useOnDevice(): boolean {
  return useRemote().remote
}

/** Whether the page runs on a paired device, outside React. */
export function onDevice(): boolean {
  return state.remote
}

/** Where a browser runs, from its user agent: "iPhone · Safari". */
export function describeAgent(ua: string): string {
  const platform = /iPhone/.test(ua)
    ? "iPhone"
    : /iPad/.test(ua)
      ? "iPad"
      : /Android/.test(ua)
        ? "Android"
        : /Mac OS X/.test(ua)
          ? "Mac"
          : /Windows/.test(ua)
            ? "Windows"
            : /Linux/.test(ua)
              ? "Linux"
              : ""
  const browser = /Firefox|FxiOS/.test(ua)
    ? "Firefox"
    : /EdgA?\//.test(ua)
      ? "Edge"
      : /Chrome|CriOS/.test(ua)
        ? "Chrome"
        : /Safari/.test(ua)
          ? "Safari"
          : ""
  return [platform, browser].filter(Boolean).join(" · ") || "A browser"
}
