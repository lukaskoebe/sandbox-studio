import type { Mention } from "@/lib/mentions"
import { isOffline } from "@/lib/offline/state"
import { remoteState } from "@/lib/remote"

/**
 * What a composer holds but hasn't sent. feedbackFor is the approval of a push whose outcome
 * the text tells the agent, as review feedback put there to edit (putInDraft): the prompt
 * carries it, so the push isn't told again.
 */
export type Draft = {
  text: string
  files: File[]
  mentions: Mention[]
  feedbackFor?: string
}

const empty: Draft = { text: "", files: [], mentions: [] }

// The drafts of composers that aren't on screen, by key. Files stay in memory only; the text
// and mentions are also in sessionStorage, so a reload of the tab keeps them.
const drafts = new Map<string, Draft>()

const storageKey = (key: string) => `studio.draft.${key}`

/**
 * A draft written while a paired device is offline (docs/design/remote-access.md, "Offline on a
 * device") also goes to localStorage: the phone may end the app before Studio is back. It stays
 * there until it is sent or emptied, and is only ever read by the device that wrote it.
 */
const keptPrefix = "studio.kept-draft."

type StoredDraft = Partial<Draft> & { device?: string }

/** The draft a stored value holds, if it is one. */
function parseDraft(raw: string | null): (Draft & StoredDraft) | undefined {
  if (!raw) return undefined
  const d = JSON.parse(raw) as StoredDraft
  if (typeof d.text !== "string") return undefined
  return {
    text: d.text,
    files: [],
    mentions: Array.isArray(d.mentions) ? d.mentions : [],
    feedbackFor: typeof d.feedbackFor === "string" ? d.feedbackFor : undefined,
    device: typeof d.device === "string" ? d.device : undefined,
  }
}

/** Keeps the draft under key past the end of the app, or lets go of it. */
function keepDraft(key: string, stored: string | undefined) {
  const device = remoteState().device?.id
  if (!device) return
  const at = keptPrefix + key
  if (stored === undefined) localStorage.removeItem(at)
  // Back online, a draft that was kept is kept until it is sent.
  else if (isOffline() || localStorage.getItem(at) !== null)
    localStorage.setItem(at, stored)
}

/**
 * Lets go of the drafts written offline, but for those of device, such as when the browser is
 * paired again. Without one, on a sign-out or a revoke, this tab's drafts and sent messages go
 * as well.
 */
export function forgetKeptDrafts(device?: string) {
  try {
    if (!device) {
      drafts.clear()
      sent.clear()
      for (const at of Object.keys(sessionStorage))
        if (at.startsWith(storageKey("")) || at.startsWith(sentKey("")))
          sessionStorage.removeItem(at)
    }
    for (const at of Object.keys(localStorage)) {
      if (!at.startsWith(keptPrefix)) continue
      if (device && parseDraft(localStorage.getItem(at))?.device === device)
        continue
      localStorage.removeItem(at)
    }
  } catch {
    // No storage, so none were kept.
  }
}

/** The unsent draft of the composer under key, or an empty one. */
export function loadDraft(key: string | undefined): Draft {
  if (!key) return empty
  const kept = drafts.get(key)
  if (kept) return kept
  try {
    const here = parseDraft(sessionStorage.getItem(storageKey(key)))
    if (here) return here
    const offline = parseDraft(localStorage.getItem(keptPrefix + key))
    if (offline?.device && offline.device === remoteState().device?.id)
      return offline
  } catch {
    // No storage, or something else's value: the draft starts empty.
  }
  return empty
}

/** Whether a draft has files, which end with the page. */
export const draftsHoldFiles = () =>
  [...drafts.values()].some((d) => d.files.length > 0)

/** Keeps d as the draft under key; an empty draft forgets it. */
export function saveDraft(key: string | undefined, d: Draft) {
  if (!key) return
  const blank = !d.text && d.files.length === 0
  if (blank) drafts.delete(key)
  else drafts.set(key, d)
  try {
    if (!d.text) {
      sessionStorage.removeItem(storageKey(key))
      keepDraft(key, undefined)
    } else {
      const stored: StoredDraft = {
        text: d.text,
        mentions: d.mentions,
        feedbackFor: d.feedbackFor,
      }
      sessionStorage.setItem(storageKey(key), JSON.stringify(stored))
      keepDraft(
        key,
        JSON.stringify({ ...stored, device: remoteState().device?.id })
      )
    }
  } catch {
    // The in-memory draft still comes back when the user returns.
  }
}

type PutInDraft = (text: string, feedbackFor?: string, files?: File[]) => void

// The composers on screen, by draft key, which take text put in their draft at once.
const open = new Map<string, PutInDraft>()

/** Takes text put in the draft under key while the composer is on screen, until the returned call. */
export function listenForDraft(key: string | undefined, fn: PutInDraft) {
  if (!key) return () => {}
  open.set(key, fn)
  return () => {
    if (open.get(key) === fn) open.delete(key)
  }
}

/**
 * Adds text to the draft under key, after what it has, such as review feedback to edit before
 * it is sent: into the composer when it is on screen, else into the kept draft, which the
 * composer opens with. Files, such as ones shared from another app, are attached.
 */
export function putInDraft(
  key: string,
  text: string,
  feedbackFor?: string,
  files: File[] = []
) {
  const fn = open.get(key)
  if (fn) return fn(text, feedbackFor, files)
  const d = loadDraft(key)
  saveDraft(key, {
    ...d,
    text: joined(d.text, text),
    files: [...d.files, ...files],
    feedbackFor: feedbackFor ?? d.feedbackFor,
  })
}

/** A draft's text with more after it. */
export const joined = (text: string, more: string) =>
  text.trim() && more ? `${text}\n\n${more}` : more || text

// What the user sent from a composer, by its draft key, oldest first: the messages Up brings
// back, as a shell's history does. In sessionStorage, so a reload keeps them for the tab.
const sent = new Map<string, string[]>()
const sentKey = (key: string) => `studio.sent.${key}`
const maxSent = 50

/** The messages sent from the composer under key, oldest first. */
export function sentHistory(key: string | undefined): string[] {
  if (!key) return []
  const kept = sent.get(key)
  if (kept) return kept
  let list: string[] = []
  try {
    const raw = sessionStorage.getItem(sentKey(key))
    const parsed: unknown = raw ? JSON.parse(raw) : []
    if (Array.isArray(parsed))
      list = parsed.filter((t): t is string => typeof t === "string")
  } catch {
    // No storage, or something else's value: the history starts empty.
  }
  sent.set(key, list)
  return list
}

/** Adds text to the messages sent under key; the same text again moves to the end. */
export function rememberSent(key: string | undefined, text: string) {
  if (!key || !text.trim()) return
  const list = [...sentHistory(key).filter((t) => t !== text), text].slice(
    -maxSent
  )
  sent.set(key, list)
  try {
    sessionStorage.setItem(sentKey(key), JSON.stringify(list))
  } catch {
    // The in-memory history still serves this page.
  }
}

/**
 * The messages Up and Down walk through in a composer: the chat's own earlier messages, then
 * what this tab sent that they don't have yet, oldest first and each text once.
 */
export function recallList(earlier: string[], sentHere: string[]): string[] {
  const out: string[] = []
  for (const t of [...earlier, ...sentHere]) {
    const text = t.trim()
    if (!text) continue
    const at = out.indexOf(text)
    if (at >= 0) out.splice(at, 1)
    out.push(text)
  }
  return out
}
