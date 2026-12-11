import type { Mention } from "@/lib/mentions"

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

/** The unsent draft of the composer under key, or an empty one. */
export function loadDraft(key: string | undefined): Draft {
  if (!key) return empty
  const kept = drafts.get(key)
  if (kept) return kept
  try {
    const raw = sessionStorage.getItem(storageKey(key))
    if (raw) {
      const d = JSON.parse(raw) as Partial<Draft>
      if (typeof d.text === "string")
        return {
          text: d.text,
          files: [],
          mentions: Array.isArray(d.mentions) ? d.mentions : [],
          feedbackFor:
            typeof d.feedbackFor === "string" ? d.feedbackFor : undefined,
        }
    }
  } catch {
    // No storage, or something else's value: the draft starts empty.
  }
  return empty
}

/** Keeps d as the draft under key; an empty draft forgets it. */
export function saveDraft(key: string | undefined, d: Draft) {
  if (!key) return
  const blank = !d.text && d.files.length === 0
  if (blank) drafts.delete(key)
  else drafts.set(key, d)
  try {
    if (!d.text) sessionStorage.removeItem(storageKey(key))
    else
      sessionStorage.setItem(
        storageKey(key),
        JSON.stringify({
          text: d.text,
          mentions: d.mentions,
          feedbackFor: d.feedbackFor,
        })
      )
  } catch {
    // The in-memory draft still comes back when the user returns.
  }
}

// The composers on screen, by draft key, which take text put in their draft at once.
const open = new Map<string, (text: string, feedbackFor?: string) => void>()

/** Takes text put in the draft under key while the composer is on screen, until the returned call. */
export function listenForDraft(
  key: string | undefined,
  fn: (text: string, feedbackFor?: string) => void
) {
  if (!key) return () => {}
  open.set(key, fn)
  return () => {
    if (open.get(key) === fn) open.delete(key)
  }
}

/**
 * Adds text to the draft under key, after what it has, such as review feedback to edit before
 * it is sent: into the composer when it is on screen, else into the kept draft, which the
 * composer opens with.
 */
export function putInDraft(key: string, text: string, feedbackFor?: string) {
  const fn = open.get(key)
  if (fn) return fn(text, feedbackFor)
  const d = loadDraft(key)
  saveDraft(key, {
    ...d,
    text: d.text.trim() ? `${d.text}\n\n${text}` : text,
    feedbackFor: feedbackFor ?? d.feedbackFor,
  })
}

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
