/** At most this many matches are marked: past it a find counts no further. */
export const maxMatches = 5000

/** What a find came to: how many matches, and which is the current one, or -1. */
export type Found = { count: number; current: number }

export const nothing: Found = { count: 0, current: -1 }

/** The match by steps on from i, going round. */
export const around = (i: number, by: number, count: number) =>
  count > 0 ? (((i + by) % count) + count) % count : -1

/**
 * The text as a find compares it, as long as it was, so that a place in one is the same place in
 * the other: any white space is a space, and without matchCase capitals are small. The few
 * letters whose small form is longer, such as İ, stay.
 */
export function comparable(text: string, matchCase: boolean) {
  const flat = text.replace(/\s/g, " ")
  if (matchCase) return flat
  const small = flat.toLowerCase()
  if (small.length === flat.length) return small
  return Array.from(flat, (c) => {
    const s = c.toLowerCase()
    return s.length === c.length ? s : c
  }).join("")
}

/** Where a query, as comparable, starts in a text as comparable, without overlaps. */
export function startsIn(text: string, query: string, most = maxMatches) {
  const out: number[] = []
  if (!query) return out
  for (
    let at = text.indexOf(query);
    at >= 0 && out.length < most;
    at = text.indexOf(query, at + query.length)
  )
    out.push(at)
  return out
}

/** Elements that stand in a line of text: any other one ends it. */
const inline = new Set(
  "A ABBR B BDI BDO CITE CODE DEL DFN EM FONT I INS KBD MARK Q S SAMP SMALL SPAN STRONG SUB SUP TIME U VAR WBR".split(
    " "
  )
)

/** What a find passes by: what isn't text on the page, or is only for a screen reader. */
const skipped =
  "script, style, noscript, template, textarea, select, svg, canvas, iframe, [hidden], [inert], [aria-hidden='true'], .sr-only, .xterm, [data-find-skip]"

/**
 * The texts under root, each the nodes of one block: a match may run over a bold word or a link,
 * but not from one paragraph into the next.
 */
function* blocksOf(root: Node): Generator<Text[]> {
  let nodes: Text[] = []
  const walk = document.createTreeWalker(
    root,
    NodeFilter.SHOW_ELEMENT | NodeFilter.SHOW_TEXT,
    (n) =>
      n instanceof Element && n.matches(skipped)
        ? NodeFilter.FILTER_REJECT
        : NodeFilter.FILTER_ACCEPT
  )
  /** The nearest element around a node that isn't part of a line. */
  const blockOf = (n: Node) => {
    let el = n.parentElement
    while (el && el !== root && inline.has(el.tagName)) el = el.parentElement
    return el
  }
  let block: Element | null = null
  for (let n = walk.nextNode(); n; n = walk.nextNode()) {
    if (n instanceof Text) {
      const own = blockOf(n)
      if (own !== block && nodes.length) {
        yield nodes
        nodes = []
      }
      block = own
      nodes.push(n)
    } else if (nodes.length && !inline.has((n as Element).tagName)) {
      // A <br> or a block within the paragraph ends its line.
      yield nodes
      nodes = []
      block = null
    }
  }
  if (nodes.length) yield nodes
}

/** The range from start to end of the texts of nodes, put one after the other. */
export function rangeIn(nodes: Text[], start: number, end: number) {
  const range = document.createRange()
  let at = 0
  let open = false
  for (const n of nodes) {
    const to = at + n.length
    if (!open && start < to) {
      range.setStart(n, start - at)
      open = true
    }
    if (open && end <= to) {
      range.setEnd(n, end - at)
      return range
    }
    at = to
  }
  return undefined
}

/** The text nodes under root, in order. */
export function textNodes(root: Node) {
  const out: Text[] = []
  const walk = document.createTreeWalker(root, NodeFilter.SHOW_TEXT)
  for (let n = walk.nextNode(); n; n = walk.nextNode()) out.push(n as Text)
  return out
}

/** The matches of a query in the text shown under root, in order. */
export function rangesOf(root: Node, query: string, matchCase: boolean) {
  const out: Range[] = []
  const wanted = comparable(query, matchCase)
  if (!wanted) return out
  for (const nodes of blocksOf(root)) {
    const text = comparable(nodes.map((n) => n.data).join(""), matchCase)
    for (const at of startsIn(text, wanted, maxMatches - out.length)) {
      const range = rangeIn(nodes, at, at + wanted.length)
      const el = range?.startContainer.parentElement
      // A folded part or a tab behind another has its text on the page without showing it.
      if (range && el?.checkVisibility({ visibilityProperty: true }))
        out.push(range)
    }
    if (out.length >= maxMatches) break
  }
  return out
}

const all = "studio-find"
const one = "studio-find-current"

/** The styles of the marks, for a shadow root, which styles.css doesn't reach. */
export const markCSS = `
::highlight(${all}) { background-color: var(--find-mark); }
::highlight(${one}) { background-color: var(--find-current); color: var(--find-current-fg); }
`

/**
 * Marks matches on the page without touching its elements, which React and the diffs own. A
 * browser without highlights (Firefox before 140) still goes to them.
 */
export function mark(ranges: Range[], current: Range[]) {
  if (typeof Highlight === "undefined") return
  const here = new Highlight(...current)
  // Over the others where both are.
  here.priority = 1
  CSS.highlights.set(all, new Highlight(...ranges))
  CSS.highlights.set(one, here)
}

export function unmark() {
  if (typeof Highlight === "undefined") return
  CSS.highlights.delete(all)
  CSS.highlights.delete(one)
}

/** The room kept above and below a match that is scrolled to, which the find bar may cover. */
const margin = 64

/** Scrolls what scrolls around a range until it shows, and leaves it alone when it does. */
export function reveal(range: Range) {
  const start = range.startContainer
  let el = start instanceof Element ? start : start.parentElement
  for (; el; el = el.parentElement) {
    const down = el.scrollHeight > el.clientHeight + 1
    const across = el.scrollWidth > el.clientWidth + 1
    if (!down && !across) continue
    const style = getComputedStyle(el)
    const box = el.getBoundingClientRect()
    const at = range.getBoundingClientRect()
    if (down && /auto|scroll/.test(style.overflowY)) {
      const room = Math.min(margin, box.height / 4)
      if (at.top < box.top + room || at.bottom > box.bottom - room)
        el.scrollTop += at.top - box.top - box.height / 3
    }
    if (across && /auto|scroll/.test(style.overflowX)) {
      if (at.left < box.left || at.right > box.right)
        el.scrollLeft += at.left - box.left - box.width / 3
    }
  }
}

/** The first of the ranges that starts at or after a place on the screen, or else the last. */
export function firstBelow(ranges: Range[], top: number) {
  let lo = 0
  let hi = ranges.length
  while (lo < hi) {
    const mid = (lo + hi) >> 1
    if (ranges[mid].getBoundingClientRect().bottom < top) lo = mid + 1
    else hi = mid
  }
  return Math.min(lo, ranges.length - 1)
}

/** The first of the ranges that starts at or after another, or undefined when none does. */
export function firstFrom(ranges: Range[], from: Range) {
  if (!from.startContainer.isConnected) return undefined
  let lo = 0
  let hi = ranges.length
  while (lo < hi) {
    const mid = (lo + hi) >> 1
    if (ranges[mid].compareBoundaryPoints(Range.START_TO_START, from) < 0)
      lo = mid + 1
    else hi = mid
  }
  return lo < ranges.length ? lo : undefined
}
