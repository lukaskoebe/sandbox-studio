/** A cell of the terminal: its column, and its row in the whole buffer, both from 0. */
export type Cell = { x: number; y: number }

/** What ends a word: blanks, quotes, brackets, and the lines programs draw boxes with. */
const edge = /[\s"'`()[\]{}<>,;|\u2500-\u259f]/

/** The first and last column of the word at x in a row's cells, or undefined on a blank or an edge. */
export function wordAt(
  cells: string[],
  x: number
): [number, number] | undefined {
  const inWord = (i: number) =>
    i >= 0 && i < cells.length && !(cells[i] !== "" && edge.test(cells[i]))
  // The second half of a wide character is an empty cell; a blank one is a space.
  if (!inWord(x)) return undefined
  let from = x
  let to = x
  while (inWord(from - 1)) from--
  while (inWord(to + 1)) to++
  return [from, to]
}

const before = (a: Cell, b: Cell) => a.y < b.y || (a.y === b.y && a.x < b.x)

/** The two cells as the first and the last of a selection. */
export function ordered(a: Cell, b: Cell): [Cell, Cell] {
  return before(b, a) ? [b, a] : [a, b]
}

/** The word from..to with everything up to the cell the finger is at. */
export function stretched(from: Cell, to: Cell, at: Cell): [Cell, Cell] {
  if (before(at, from)) return [at, to]
  if (before(to, at)) return [from, at]
  return [from, to]
}

/** How many cells a selection from the first to the last takes, over rows of cols. */
export const span = ([from, to]: [Cell, Cell], cols: number) =>
  (to.y - from.y) * cols + to.x - from.x + 1
