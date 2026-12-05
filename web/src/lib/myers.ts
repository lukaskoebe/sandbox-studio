/** One element of a diff: removed, added or in both. */
export type Edit = { op: "+" | "-" | " "; text: string }

/**
 * The fewest elements removed from x and added to make y, as x's and y's elements in order:
 * the elements both start and end with stay out of the comparison, and between them Myers'
 * diff runs, removals first, so its cost grows with the size of the change rather than the
 * texts'. A change of more than limit elements shows all of x's middle removed and y's added.
 */
export function diffSequences(x: string[], y: string[], limit: number): Edit[] {
  let head = 0
  while (head < x.length && head < y.length && x[head] === y[head]) head++
  let tail = 0
  while (
    tail < x.length - head &&
    tail < y.length - head &&
    x[x.length - 1 - tail] === y[y.length - 1 - tail]
  )
    tail++
  const a = x.slice(head, x.length - tail)
  const b = y.slice(head, y.length - tail)
  const same = (text: string): Edit => ({ op: " ", text })
  const middle = myers(a, b, limit) ?? [
    ...a.map((text) => ({ op: "-" as const, text })),
    ...b.map((text) => ({ op: "+" as const, text })),
  ]
  return [
    ...x.slice(0, head).map(same),
    ...middle,
    ...x.slice(x.length - tail).map(same),
  ]
}

/**
 * Whether round d reaches diagonal k down from k+1, an element added, rather than right from
 * k−1, one removed; at is how far the previous round reached on a diagonal. On a tie it goes right,
 * so removals come before what replaces them.
 */
function down(at: (k: number) => number, k: number, d: number) {
  return k === -d || (k !== d && at(k - 1) < at(k + 1))
}

/**
 * Myers' O(ND) diff of x and y, or undefined if it takes more than limit elements removed
 * and added. v[k] is how far along x the furthest path on diagonal k (x index − y index) reaches;
 * each round d keeps a copy of its v, from −d to d, to walk the path back.
 */
function myers(x: string[], y: string[], limit: number): Edit[] | undefined {
  const n = x.length
  const m = y.length
  const off = n + m + 1
  const v = new Int32Array(2 * off + 1)
  const trace: Int32Array[] = []
  for (let d = 0; d <= Math.min(n + m, limit); d++) {
    for (let k = -d; k <= d; k += 2) {
      let i = down((j) => v[off + j], k, d)
        ? v[off + k + 1]
        : v[off + k - 1] + 1
      let j = i - k
      while (i < n && j < m && x[i] === y[j]) {
        i++
        j++
      }
      v[off + k] = i
      if (i >= n && j >= m) return walkBack(x, y, trace, d)
    }
    trace.push(v.slice(off - d, off + d + 1))
  }
  return undefined
}

/** The rows of the path myers found in round last, walked back through its rounds' copies. */
function walkBack(
  x: string[],
  y: string[],
  trace: Int32Array[],
  last: number
): Edit[] {
  const rows: Edit[] = []
  let i = x.length
  let j = y.length
  for (let d = last; d > 0; d--) {
    const prev = trace[d - 1]
    const at = (n: number) => prev[n + d - 1]
    const k = i - j
    const added = down(at, k, d)
    const fromK = added ? k + 1 : k - 1
    const fromI = at(fromK)
    const fromJ = fromI - fromK
    // The unchanged run after this round's one change, then the change.
    while (i > (added ? fromI : fromI + 1)) rows.push({ op: " ", text: x[--i] })
    rows.push(added ? { op: "+", text: y[fromJ] } : { op: "-", text: x[fromI] })
    i = fromI
    j = fromJ
  }
  while (i > 0) rows.push({ op: " ", text: x[--i] })
  return rows.reverse()
}
