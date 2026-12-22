import { useEffect, useRef, type RefObject } from "react"
import {
  around,
  firstBelow,
  firstFrom,
  mark,
  rangesOf,
  reveal,
  unmark,
  type Found,
} from "@/lib/find-text"

/** What to look for. */
export type Query = { text: string; matchCase: boolean }

/** A find under way in one view. */
export type Finding = {
  /** Looks for something else, and goes to the match nearest to what shows. */
  look: (q: Query) => Found | Promise<Found>
  /** Goes to the next match, or the one before. */
  step: (by: 1 | -1) => Found | Promise<Found>
  /** Takes the marks off. */
  end: () => void
}

/** A view that text can be found in. */
export type FindView = {
  /** What the find box is called, such as "Find in chat". */
  label: string
  /** Its find is the one for what is around it too, as a review's diff is for its panel. */
  fills?: boolean
  /** Starts a find. changed says what a find comes to when the view changes under it. */
  start: (el: HTMLElement, changed: (f: Found) => void) => Finding
  /** How many matches it counts at most, when not maxMatches. */
  most?: number
  /** What of the view isn't loaded, and how to load it. */
  more?: () => { label: string; load: () => Promise<unknown> } | undefined
}

/** A view with a find of its own, as Files has for the file shown: false when it has none now. */
export type OwnFind = { fills?: boolean; open: () => boolean }

type Registered = { current: FindView | OwnFind }

const views = new Map<HTMLElement, Registered>()

/** Lets Ctrl+F find in a view: el's text, or as view says. */
export function useFindView(
  el: RefObject<HTMLElement | null>,
  view: FindView | OwnFind
) {
  const latest = useRef(view)
  useEffect(() => {
    latest.current = view
  })
  // After every render, as the element may come and go with what the view shows.
  const known = useRef<HTMLElement>(undefined)
  useEffect(() => {
    const now = el.current ?? undefined
    if (known.current === now) return
    if (known.current) views.delete(known.current)
    known.current = now
    if (now) views.set(now, latest)
  })
  useEffect(
    () => () => {
      if (known.current) views.delete(known.current)
      known.current = undefined
    },
    []
  )
}

const shows = (el: HTMLElement) =>
  el.isConnected && el.checkVisibility() && el.getClientRects().length > 0

/**
 * The view a find from an element is for: the one it is in or, going outwards, the first that
 * something around it holds. From nowhere in particular, it is the first on the page.
 */
export function viewFor(from: Element | null | undefined) {
  const shown = [...views]
    .filter(([el]) => shows(el))
    .sort(([a], [b]) =>
      a.compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING ? -1 : 1
    )
  let at: Element | null = from ?? document.body
  for (; at; at = at.parentElement) {
    const near: Element = at
    const held = shown.filter(([el]) => near.contains(el))
    if (!held.length) continue
    // In document order, so what holds the others comes before them.
    const [outer] = held
    const [el, view] =
      held.find(
        ([a, v]) => a !== outer[0] && outer[0].contains(a) && v.current.fills
      ) ?? outer
    return { el, view: view.current }
  }
  return undefined
}

/** What of a view isn't loaded now, which changes while its find is open. */
export function moreOf(el: HTMLElement) {
  const view = views.get(el)?.current
  return view && !("open" in view) ? view.more?.() : undefined
}

/** For how many frames a match that was gone to is kept in view while the page takes shape. */
const settling = 40

/** Finds in the text an element shows. */
export function findText(label: string): FindView {
  return {
    label,
    start: (el, changed) => {
      let query: Query = { text: "", matchCase: false }
      let ranges: Range[] = []
      let current = -1
      // Which match is being gone to; it changes when the reader scrolls instead.
      let going = 0
      const leave = () => void going++
      const show = () => {
        mark(ranges, current < 0 ? [] : [ranges[current]])
        return { count: ranges.length, current }
      }
      const go = () => {
        if (current < 0) return
        const to = ranges[current]
        const nth = ++going
        // A message off the screen takes its real height as it scrolls in, which moves the rest.
        const keep = (frames: number) => {
          if (nth !== going || !to.startContainer.isConnected) return
          reveal(to)
          if (frames > 0) requestAnimationFrame(() => keep(frames - 1))
        }
        keep(settling)
      }
      const search = (from?: Range) => {
        ranges = rangesOf(el, query.text, query.matchCase)
        const next = from && firstFrom(ranges, from)
        current = !ranges.length
          ? -1
          : (next ??
            firstBelow(ranges, Math.max(el.getBoundingClientRect().top, 0)))
      }
      // The view goes on while a find is open: a chat's next message, or its earlier ones.
      let due: number | undefined
      const watch = new MutationObserver(() => {
        if (!query.text) return
        due ??= window.setTimeout(() => {
          due = undefined
          search(ranges.at(current < 0 ? 0 : current))
          changed(show())
        }, 250)
      })
      watch.observe(el, { childList: true, characterData: true, subtree: true })
      const moves = ["wheel", "touchmove", "pointerdown"] as const
      for (const m of moves) el.addEventListener(m, leave, { passive: true })
      return {
        look: (q) => {
          const was = current < 0 ? undefined : ranges[current]
          query = q
          search(was)
          go()
          return show()
        },
        step: (by) => {
          current = around(current, by, ranges.length)
          go()
          return show()
        },
        end: () => {
          leave()
          for (const m of moves) el.removeEventListener(m, leave)
          watch.disconnect()
          window.clearTimeout(due)
          unmark()
        },
      }
    },
  }
}

/** How long the bar waits for the next key before it asks the agents' browser, in ms. */
const typing = 200

/** Finds in the page the agents' browser shows, by asking it. */
export function findInBrowser(
  ask: (q: Query, go: number) => Promise<Found>
): FindView {
  return {
    label: "Find in page",
    fills: true,
    most: 1000,
    start: () => {
      let query: Query = { text: "", matchCase: false }
      let current = -1
      let count = 0
      let due: number | undefined
      const go = async (to: number) => {
        const found = await ask(query, to)
        ;({ count, current } = found)
        return found
      }
      return {
        look: (q) => {
          query = q
          window.clearTimeout(due)
          return new Promise((done, fail) => {
            due = window.setTimeout(() => void go(-1).then(done, fail), typing)
          })
        },
        step: (by) => go(around(current, by, count)),
        end: () => {
          window.clearTimeout(due)
          // The marks go; a page that is gone has none.
          if (count > 0)
            ask({ text: "", matchCase: false }, -1).catch(() => undefined)
        },
      }
    },
  }
}

/** Asks for the find bar as Ctrl+F does: in the view that shows an element, or the page's. */
export const openFind = (from?: Element | null) =>
  window.dispatchEvent(
    new CustomEvent<Element | null>("studio-find", { detail: from ?? null })
  )
