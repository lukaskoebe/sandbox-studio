import type { RefObject } from "react"
import type { DiffLine } from "@/components/review-feedback"
import type { FindView } from "@/lib/find"
import {
  around,
  comparable,
  mark,
  maxMatches,
  nothing,
  rangeIn,
  reveal,
  startsIn,
  textNodes,
  unmark,
} from "@/lib/find-text"

/** A match in a diff: in line i of it, or in the name of the file that starts there. */
export type DiffMatch = { i: number; name: boolean; start: number; end: number }

/**
 * The matches of a query in a diff's lines, without their + and -, and in its files' names, in
 * the order they show. names has a name per file, or is empty where none show.
 */
export function diffMatches(
  lines: DiffLine[],
  names: string[],
  query: string,
  matchCase: boolean
) {
  const out: DiffMatch[] = []
  const wanted = comparable(query, matchCase)
  if (!wanted) return out
  const look = (text: string, i: number, name: boolean) => {
    const most = maxMatches - out.length
    for (const start of startsIn(comparable(text, matchCase), wanted, most))
      out.push({ i, name, start, end: start + wanted.length })
  }
  let file = -1
  for (let i = 0; i < lines.length && out.length < maxMatches; i++) {
    const l = lines[i]
    if (l.fileNo !== file) {
      file = l.fileNo
      const name = names.at(file)
      if (file >= 0 && name) look(name, i, true)
    }
    if (l.line !== undefined) look(l.text.slice(1), i, false)
  }
  return out
}

/** What a find needs of the view a diff is drawn in. */
export type DiffFindHost = {
  lines: DiffLine[]
  /** The files' names, where they show. */
  names: string[]
  /** The files drawn now, each with the root its lines are in. */
  drawn: () => { fileNo: number; root: ShadowRoot }[]
  /** The line of the diff a drawn row shows. */
  lineOf: (fileNo: number, row: HTMLElement) => number | undefined
  goToLine: (i: number) => void
  goToFile: (fileNo: number) => void
  /** The line at the top of what shows. */
  firstShown: () => number | undefined
}

/** How often the marks follow what the view draws, in ms. */
const follow = 120

/**
 * Finds in a diff. The view draws only the lines near where the reader is, so this looks in the
 * diff itself, goes to a match as to any line, and marks those that are drawn.
 */
export function findInDiff(host: RefObject<DiffFindHost>): FindView {
  return {
    label: "Find in changes",
    fills: true,
    start: (_, changed) => {
      let query = { text: "", matchCase: false }
      let lines = host.current.lines
      let matches: DiffMatch[] = []
      let current = -1
      let marked: Range[] = []
      let seen = ""
      // The current match is brought into view sideways once its line is drawn.
      let aside = false
      const found = () => ({ count: matches.length, current })

      const paint = () => {
        const drawn = host.current.drawn()
        const rows = drawn.map(({ fileNo, root }) => ({
          fileNo,
          root,
          rows: [...root.querySelectorAll<HTMLElement>("[data-line]")],
        }))
        const key = rows
          .map(
            (r) =>
              `${r.fileNo}:${r.rows.length}:${r.rows.at(0)?.dataset.line}:${r.rows.at(-1)?.dataset.line}`
          )
          .join()
        // The colors of a line come a moment after it, in new elements.
        const whole = marked.every(
          (r) => r.startContainer.isConnected && !r.collapsed
        )
        if (key === seen && whole && !aside) return
        seen = key
        const byLine = new Map<string, number[]>()
        matches.forEach((m, at) => {
          const k = `${m.name ? "name" : "line"}${m.i}`
          const known = byLine.get(k)
          if (known) known.push(at)
          else byLine.set(k, [at])
        })
        marked = []
        const here: Range[] = []
        const add = (el: Element | null, k: string) => {
          const at = el && byLine.get(k)
          if (!at) return
          const nodes = textNodes(el)
          for (const m of at) {
            const range = rangeIn(nodes, matches[m].start, matches[m].end)
            if (!range) continue
            marked.push(range)
            if (m === current) here.push(range)
          }
        }
        for (const r of rows) {
          const first = host.current.lines.findIndex(
            (l) => l.fileNo === r.fileNo
          )
          add(r.root.querySelector("[data-title]"), `name${first}`)
          for (const row of r.rows) {
            const i = host.current.lineOf(r.fileNo, row)
            if (i !== undefined) add(row, `line${i}`)
          }
        }
        mark(marked, here)
        if (aside && here.length) {
          aside = false
          reveal(here[0])
        }
      }
      const go = () => {
        seen = ""
        const m = matches.at(current)
        if (current >= 0 && m) {
          aside = true
          if (m.name) host.current.goToFile(host.current.lines[m.i].fileNo)
          else host.current.goToLine(m.i)
        }
        paint()
      }
      const search = (from: number) => {
        lines = host.current.lines
        matches = diffMatches(
          lines,
          host.current.names,
          query.text,
          query.matchCase
        )
        const next = matches.findIndex((m) => m.i >= from)
        current = matches.length ? Math.max(next, 0) : -1
      }
      const timer = window.setInterval(() => {
        if (!query.text) return
        if (host.current.lines !== lines) {
          search(matches.at(Math.max(current, 0))?.i ?? 0)
          seen = ""
          changed(found())
        }
        paint()
      }, follow)
      return {
        look: (q) => {
          const from = matches.at(Math.max(current, 0))?.i
          query = q
          if (!q.text) {
            matches = []
            current = -1
            marked = []
            unmark()
            return nothing
          }
          search(from ?? host.current.firstShown() ?? 0)
          go()
          return found()
        },
        step: (by) => {
          current = around(current, by, matches.length)
          go()
          return found()
        },
        end: () => {
          window.clearInterval(timer)
          unmark()
        },
      }
    },
  }
}
