import { useSyncExternalStore } from "react"
import { isOffline, offlineShort, useOffline } from "@/lib/offline/state"

/**
 * Where this page talks to Studio from (docs/design/remote-access.md): the host's own browser
 * or app ("local"), or a paired device on the remote listener. A device can follow, chat and
 * approve ("steer"); with a passkey for this name it can also push and change settings after a
 * passkey check ("step-up"). It never reads secrets. /api/auth/status says which.
 */
export type AuthTier = "local" | "steer" | "step-up"

/** A passkey of a paired device, as Studio lists it. */
export type RemotePasskey = {
  id: string
  /** The listener's name it belongs to. */
  name: string
  createdAt: string
  lastUsed?: string
  /** It may sync through iCloud Keychain, Google Password Manager or a password manager. */
  synced: boolean
  provider?: string
}

/** The paired device this page runs on, as /api/auth/status names it. */
export type RemoteDevice = {
  id: string
  name: string
  userAgent?: string
  pairedAt?: string
  lastSeen?: string
  lastIp?: string
  passkeys?: RemotePasskey[] | null
  signedOut?: boolean
  stepUpUntil?: string
  passkeyWindowUntil?: string
}

export type RemoteState = {
  /** The page came in over the remote listener. */
  remote: boolean
  tier: AuthTier
  device?: RemoteDevice
  /** The device's pairing expired, and its passkey signs it in again. */
  signIn?: boolean
  /** The name passkeys belong to here; none when the page was opened by an address. */
  passkeyName?: string
  /** The address devices should open, by the listener's name. */
  url?: string
  /** The host lets devices open previews of the ports of computers. */
  previews?: boolean
}

/** What a device is told about a control only the host has. */
export const hostOnly =
  "Do this on the computer running Studio. A paired device can follow, chat and approve, and with a passkey push and change settings, but never read secrets."

/** The short form, for a disabled button's tooltip. */
export const hostOnlyShort = "Do this on the computer running Studio."

/** Why a step-up control is off on a device that has no passkey for this name. */
export const needsPasskeyShort =
  "Add a passkey in Settings → Remote access to do this here."

let state: RemoteState = { remote: false, tier: "local" }
let stateKey = JSON.stringify(state)
const listeners = new Set<() => void>()

/** Takes what /api/auth/status said about where the page runs. */
export function setRemoteState(next: RemoteState) {
  const key = JSON.stringify(next)
  if (key === stateKey) return
  state = next
  stateKey = key
  for (const l of listeners) l()
}

/** Takes the device's own view after a passkey check or a new passkey. */
export function setRemoteDevice(device: RemoteDevice) {
  if (!state.remote) return
  const usable = (device.passkeys ?? []).some(
    (p) => p.name === state.passkeyName
  )
  setRemoteState({
    ...state,
    device,
    signIn: false,
    tier: usable ? "step-up" : "steer",
  })
}

/** Reads the remote fields of an /api/auth/status answer. */
export function remoteStateOf(result: unknown): RemoteState {
  const r = (result ?? {}) as {
    remote?: unknown
    tier?: unknown
    device?: unknown
    signIn?: unknown
    passkeyName?: unknown
    url?: unknown
    previews?: unknown
  }
  const device =
    r.device && typeof r.device === "object" && "id" in r.device
      ? (r.device as RemoteDevice)
      : undefined
  const remote = r.remote === true
  return {
    remote,
    tier: !remote ? "local" : r.tier === "step-up" ? "step-up" : "steer",
    device,
    signIn: r.signIn === true,
    passkeyName: typeof r.passkeyName === "string" ? r.passkeyName : undefined,
    url: typeof r.url === "string" ? r.url : undefined,
    previews: r.previews === true,
  }
}

// While a claimed phone waits for the host and then offers a passkey, the pairing page is in
// charge: the device cookie arrives in that time, and the gate mustn't swap the offer for
// Studio. The page goes on to Studio itself once the user adds a passkey or skips it.
let gateHeld = false

/** Keeps the auth gate on the pairing page, or lets it go. */
export function holdAuthGate(hold: boolean) {
  gateHeld = hold
}

/** Whether the pairing page holds the auth gate. */
export function authGateHeld(): boolean {
  return gateHeld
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

/** The page's remote state, outside React. */
export function remoteState(): RemoteState {
  return state
}

/**
 * Whether the page came from the remote listener, before Studio said so: it is TLS only, and
 * the host's own pages are plain HTTP on loopback.
 */
export function remoteOrigin(): boolean {
  return window.location.protocol === "https:"
}

/** Whether the page runs on a paired device, outside React. */
export function onDevice(): boolean {
  return state.remote
}

/** Why a step-up control is off here, or undefined when it works (after a passkey check). */
function stepUpBlock(s: RemoteState): string | undefined {
  if (!s.remote || s.tier === "step-up") return undefined
  return s.passkeyName ? needsPasskeyShort : hostOnlyShort
}

/**
 * Why step-up controls (pushes, rules, writing secrets, …) are off on this page, or undefined
 * when they work: off on a device without a passkey for this name. With one, they work after
 * a passkey check. Offline they are off too.
 */
export function useStepUpBlock(): string | undefined {
  const offline = useOffline()
  const block = stepUpBlock(useRemote())
  return offline ? offlineShort : block
}

/** Whether step-up controls are off on this page, outside React. */
export function stepUpBlocked(): boolean {
  return isOffline() || stepUpBlock(state) !== undefined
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
