import type { Cell } from "./touch-select"

const start = /https?:\/\/[^\s"'!*(){}|\\^<>`]+/gi
const more = /^( *)([^\s"'!*(){}|\\^<>`\u2500-\u259f]+)/
const trailing = /[:,.!?~[\]]+$/
/** A program breaks a long address this close to the right edge. */
const margin = 5
/** How many rows an address may take. */
const most = 12

/** A row as text, with the column of each of its characters. */
function textOf(cells: string[]) {
  let text = ""
  const columns: number[] = []
  cells.forEach((chars, x) => {
    for (let i = 0; i < chars.length; i++) columns.push(x)
    text += chars
  })
  return { text: text.trimEnd(), columns }
}

/**
 * The web address at a cell, whole when it goes on over several rows: a program such as Codex
 * breaks it itself, so the terminal doesn't know the rows as one line. joined says that it was put
 * together so, which is a guess. row gives a row's cells, undefined past the ends.
 */
export function urlAt(
  row: (y: number) => string[] | undefined,
  at: Cell,
  cols: number
): { url: string; joined: boolean } | undefined {
  for (let y = at.y; y >= 0 && y > at.y - most; y--) {
    const cells = row(y)
    if (!cells) return undefined
    const line = textOf(cells)
    for (const m of line.text.matchAll(start)) {
      let url = m[0]
      let joined = false
      const end = m.index + url.length
      let hit =
        y === at.y &&
        at.x >= line.columns[m.index] &&
        at.x <= line.columns[end - 1]
      let full =
        end === line.text.length && line.columns[end - 1] >= cols - margin
      for (let next = y + 1; full && next < y + most; next++) {
        const cells = row(next)
        const line = cells && textOf(cells)
        const part = line && more.exec(line.text)
        if (!part || /^https?:\/\//i.test(part[2])) break
        const rest = line.text.slice(part[0].length)
        // A word of the text after an address that just fits its row.
        if (/^[a-z]+[.,:;]?$/i.test(part[2]) && rest.trim()) break
        url += part[2]
        joined = true
        const last = part[0].length - 1
        hit ||=
          next === at.y &&
          at.x >= line.columns[part[1].length] &&
          at.x <= line.columns[last]
        full = rest === "" && line.columns[last] >= cols - margin
      }
      if (!hit) continue
      url = url.replace(trailing, "")
      if (URL.canParse(url)) return { url, joined }
    }
  }
  return undefined
}
