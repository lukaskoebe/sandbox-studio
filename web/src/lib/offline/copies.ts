import { forgetKeptDrafts } from "@/lib/drafts"
import { dropShared } from "@/lib/shared"
import type { RemoteState } from "@/lib/remote"
import { pageBuild } from "./build"
import { daysOf, type Kept } from "./lifetime"
import { bindKept, dropOtherBuilds, touchKept, wipeStore } from "./store"

/**
 * Whose copies this browser keeps, as Studio last said, and wiping them. /api/auth/status
 * decides both (lib/auth.ts).
 */

let mine: Kept | undefined
/** Nothing is kept, so another answer that ends the copies has nothing to wipe. */
let clean = false
/** This page took the copies as its own already, so it no longer opens. */
let bound = false
/** When Studio last answered, if what is kept here is from another build than the page's. */
let before: number | undefined
/** The changes of the database, one after the other. */
let last: Promise<void> = Promise.resolve()
const endedHere = new Set<() => void>()

// Storage may be off or full, as in some private windows: the page works on without copies.
const then = (f: () => Promise<void>) => (last = last.then(f).catch(() => {}))

// Another tab's wipe ends what this one shows of the copies.
const tabs =
  typeof BroadcastChannel === "undefined"
    ? undefined
    : new BroadcastChannel("studio-offline")
if (tabs)
  tabs.onmessage = (e: MessageEvent) => {
    if (e.data !== "ended" || !mine) return
    mine = undefined
    for (const l of endedHere) l()
  }

/** Calls l when the device this page shows isn't this browser's any more, as another tab found. */
export function onCopiesEnded(l: () => void) {
  endedHere.add(l)
}

/** The last contact, on a page that opened without Studio after an update: it has no copies yet. */
export const contactBeforeUpdate = () => before

export const keptNow = () => mine

/** Takes the copies a page opened with before Studio answered. */
export function adoptCopies(k: Kept) {
  mine = k
  bound = true
}

/** Drops the copies another build left, k's. What the user wrote stays. */
export function leaveCopies(k: Kept): Promise<void> {
  // Studio may have answered meanwhile.
  if (!bound) before = k.contact
  return then(() => dropOtherBuilds(pageBuild()))
}

/**
 * Takes an answer of /api/auth/status: a device that is signed in may keep copies for the days
 * the host says, from now. Any other answer ends them.
 */
export function takeStatus(answer: unknown, remote: RemoteState) {
  if (!remote.remote) return
  before = undefined
  const { authenticated } = answer as { authenticated?: unknown }
  if (authenticated !== true || !remote.device) {
    // A device that only has to sign in again keeps what its user wrote.
    void forgetCopies({ drafts: !remote.signIn })
    return
  }
  const now = Date.now()
  const next: Kept = {
    device: remote.device.id,
    deviceName: remote.device.name,
    build: pageBuild(),
    days: daysOf(answer),
    contact: now,
    clock: now,
  }
  if (mine && mine.device !== next.device) {
    // Paired again since: what this page and the others show is the old device's.
    tabs?.postMessage("ended")
    for (const l of endedHere) l()
  }
  mine = next.days > 0 ? next : undefined
  clean = false
  const opening = !bound
  bound = true
  void then(() => bindKept(next, opening))
  // With the copies off, no draft stays past the end of the app either.
  forgetKeptDrafts(next.days > 0 ? next.device : "none")
}

/** Notes the time, and when Studio last answered this page. */
export function touchCopies(contact: number): Promise<void> {
  if (!mine) return Promise.resolve()
  const next = {
    ...mine,
    contact: Math.max(mine.contact, contact),
    clock: Math.max(mine.clock, Date.now()),
  }
  mine = next
  return then(() => touchKept(next))
}

/** Wipes the copies, here and in the other tabs, and unless told not to, the kept drafts. */
export function forgetCopies({ drafts = true } = {}): Promise<void> {
  if (drafts) {
    forgetKeptDrafts()
    void dropShared().catch(() => {})
  }
  if (mine) tabs?.postMessage("ended")
  mine = undefined
  if (clean) return last
  clean = true
  return then(wipeStore)
}
