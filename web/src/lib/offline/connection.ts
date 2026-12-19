import { onlineManager, type QueryClient } from "@tanstack/react-query"
import {
  readLoginState,
  UnreachableError,
  type AuthBootstrapResult,
} from "@/lib/auth"
import { remoteOrigin, remoteState, setRemoteState } from "@/lib/remote"
import { keepChatsCurrent } from "./chats"
import { pageBuild } from "./build"
import {
  adoptCopies,
  forgetCopies,
  keptNow,
  leaveCopies,
  onCopiesEnded,
  touchCopies,
} from "./copies"
import { dayMs, readable } from "./lifetime"
import { keepQueries, restoreQueries } from "./query-copies"
import { hearStudio, isOffline, setConnection } from "./state"
import { queryStorage, readKept } from "./store"

/**
 * When a paired device goes offline and comes back. Studio's answers decide it, not the
 * phone's own idea of being online: away from home without the VPN, the phone has a network
 * and Studio doesn't answer. Offline, the page asks every few seconds whether Studio is back.
 */

/** How long a page that has copies waits for Studio before it shows them. */
const showAfter = 1500
/** How long Studio has to answer when the page asks whether it is there. */
const answerWithin = 5000
/** How often an offline page asks whether Studio is back. */
const askEvery = 5000
/** How often an open page notes the last contact, and whether its copies ran out. */
const noteEvery = 30_000

/** How long the browser's database has to open. */
const databaseWithin = 3000

const after = (ms: number) =>
  new Promise<undefined>((r) => setTimeout(() => r(undefined), ms))

let client: QueryClient | undefined
let writing: ReturnType<typeof keepQueries> | undefined
/** When Studio last answered this page. */
let contact = 0
const storage = queryStorage(keptNow)

/**
 * Opens the page: with Studio's answer, or on a paired device with what it kept when Studio
 * doesn't answer soon. Called once, before the app renders.
 */
export async function openStudio(
  queryClient: QueryClient,
  boot: Promise<AuthBootstrapResult>
): Promise<AuthBootstrapResult> {
  if (!remoteOrigin()) return boot
  client = queryClient
  watch(queryClient)
  // Studio's answer, or a database that doesn't open, doesn't hold the page up.
  const copies = await Promise.race([
    readKept().catch(() => undefined),
    boot.then((b) => (b.unreachable ? after(databaseWithin) : undefined)),
  ])
  if (!copies) return boot
  if (!readable(copies, Date.now())) {
    await forgetCopies({ drafts: false })
    return boot
  }
  // After an update the page starts anew: the copies may have another shape than it reads.
  if (copies.build !== pageBuild()) {
    await leaveCopies(copies)
    return boot
  }
  const first = await Promise.race([
    boot,
    after(navigator.onLine ? showAfter : 0),
  ])
  if (first && !first.unreachable) return first
  adoptCopies(copies)
  // Until Studio says otherwise, the device may do the least a device can.
  setRemoteState({
    remote: true,
    tier: "steer",
    device: { id: copies.device, name: copies.deviceName },
  })
  await goOffline(queryClient)
  // Studio may still answer the first question.
  void boot.then((answer) => {
    if (!isOffline() || answer.unreachable) return
    if (answer.authenticated) goOnline(queryClient)
    else ended()
  })
  return { authenticated: true }
}

function watch(queryClient: QueryClient) {
  hearStudio({
    answered: () => {
      contact = Date.now()
      if (isOffline()) void ask()
    },
    silent: () => void ask(),
  })
  // Studio's answers say whether the page is online (above).
  onlineManager.setEventListener(() => undefined)
  writing = keepQueries(queryClient, storage)
  keepChatsCurrent(queryClient)
  document.addEventListener("visibilitychange", () => {
    if (document.visibilityState === "visible") void ask()
    else void writing?.write()
  })
  window.addEventListener("pagehide", () => void writing?.write())
  window.addEventListener("offline", () => void ask())
  window.addEventListener("online", () => void ask())
  setInterval(() => {
    if (isOffline() && document.visibilityState === "visible") void ask()
  }, askEvery)
  // Copies run out under an open page too.
  setInterval(() => void note(), noteEvery)
  // Signed out or paired again in another tab.
  onCopiesEnded(ended)
}

async function note() {
  await touchCopies(contact)
  const k = keptNow()
  if (!k || readable(k, Date.now())) return
  await forgetCopies({ drafts: false })
  if (isOffline()) ended()
}

/** Leaves the app for the page that says what comes next: pairing, signing in, or waiting. */
function ended() {
  client?.clear()
  setConnection({ offline: false })
  onlineManager.setOnline(true)
  window.dispatchEvent(new Event("studio-auth-expired"))
}

let asking: Promise<void> | undefined

/**
 * Asks Studio whether it is there and what it says about this device, and goes offline or
 * comes back with its answer. Whatever fails to reach Studio has it ask.
 */
export function ask(): Promise<void> {
  const queryClient = client
  if (!queryClient || !remoteState().device) return Promise.resolve()
  asking ??= (async () => {
    try {
      const state = await readLoginState(AbortSignal.timeout(answerWithin))
      if (!state.authenticated) ended()
      else if (isOffline()) goOnline(queryClient)
      contact = Date.now()
    } catch (err) {
      if (err instanceof UnreachableError && !isOffline())
        await goOffline(queryClient)
    }
  })().finally(() => {
    asking = undefined
  })
  return asking
}

async function goOffline(queryClient: QueryClient) {
  await writing?.write()
  const k = keptNow()
  // First, so that none of the copies is fetched again or dropped as they go in.
  setConnection({
    offline: true,
    asOf: Math.max(k?.contact ?? 0, contact) || Date.now(),
  })
  onlineManager.setOnline(false)
  if (k)
    await restoreQueries(queryClient, storage, k.days * dayMs).catch(() => {})
  // A first answer that won't come now: its page says so rather than wait.
  for (const q of queryClient.getQueryCache().getAll()) {
    if (q.state.data !== undefined || q.state.fetchStatus === "idle") continue
    void q.cancel({ silent: true }).then(() => {
      if (!isOffline() || q.getObserversCount() === 0) return
      q.setOptions({ ...q.options, networkMode: "always" })
      q.fetch().catch(() => {})
    })
  }
}

function goOnline(queryClient: QueryClient) {
  setConnection({ offline: false })
  onlineManager.setOnline(true)
  // What no page shows was there for offline only.
  queryClient.removeQueries({ type: "inactive" })
  void queryClient.invalidateQueries()
}
