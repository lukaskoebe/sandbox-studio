import type { Terminal as XTerm } from "@xterm/xterm"
import { urlAt } from "./touch-links"
import { ordered, span, stretched, wordAt, type Cell } from "./touch-select"

/** A finger rests this long to select, a little before the browser's own menu would open. */
const longPress = 400
/** A finger that moved less than this rests. */
const still = 8

/** What fingers selected, and where its ends are in the terminal's box, in pixels. */
export type Selected = {
  text: string
  start: { left: number; top: number }
  end: { left: number; top: number }
  /** A row's height. */
  line: number
}

export type SelectEnd = "start" | "end"

/** Whether data is what xterm sends a program for the mouse, which it takes for typing. */
const mouseReport = (data: string) =>
  data.startsWith("\x1b[<") || data.startsWith("\x1b[M")

/**
 * Selecting in a terminal with fingers, which xterm.js doesn't do: a long press takes the word
 * under the finger, dragging on takes more, and each end can be moved afterwards. It is xterm's
 * selection, as tmux and full-screen programs take a mouse's drag themselves. The text is what
 * stood there when it was selected, as a program may write on under it.
 */
export class FingerSelection {
  private readonly term: XTerm
  private readonly el: HTMLElement
  private readonly onChange: (s: Selected | undefined) => void
  private range: [Cell, Cell] | undefined
  /** The word a drag began at, while the finger that pressed it is down. */
  private word: [Cell, Cell] | undefined
  private timer: ReturnType<typeof setTimeout> | undefined
  private at = { x: 0, y: 0 }
  private quietUntil = 0
  /** The finger that is down rested on a blank, which opened the menu. */
  private rested = false
  /** The finger that is down neither moved nor rested yet, and ended no selection. */
  private tapping = false
  /** xterm dropped the selection just now, and it was put back. */
  private dropped = false
  private readonly sub: { dispose: () => void }

  constructor(
    term: XTerm,
    el: HTMLElement,
    onChange: (s: Selected | undefined) => void
  ) {
    this.term = term
    this.el = el
    this.onChange = onChange
    // xterm drops its selection for much that isn't the user's doing: a program that asks for the
    // mouse again, or the mouse move Chrome on Android makes of a long press. It is put back then;
    // typing ends it (typed).
    this.sub = term.onSelectionChange(() => {
      const range = this.range
      if (!range || term.hasSelection()) return
      this.dropped = true
      queueMicrotask(() => (this.dropped = false))
      this.mark(range)
    })
  }

  /** Whether something is selected. */
  get active(): boolean {
    return this.range !== undefined
  }

  /**
   * The terminal sends data. xterm drops the selection right before what the user typed, but not
   * before a program's answers, such as where its cursor is.
   */
  typed(data: string) {
    if (this.dropped && !mouseReport(data)) this.clear()
  }

  /** Whether the finger that is down selects, so it doesn't scroll. */
  get dragging(): boolean {
    return this.word !== undefined
  }

  /**
   * Whether the events the browser makes of the last touch are for nobody: it selected, or it
   * ended a selection, and tmux would take the click.
   */
  get quiet(): boolean {
    return this.dragging || performance.now() < this.quietUntil
  }

  /**
   * The web address the finger that is about to leave taps, or undefined when it selected, rested
   * or moved. The browser's own click is for nobody then: the program would open it a second time.
   */
  tapped(x: number, y: number): { url: string; joined: boolean } | undefined {
    if (!this.tapping || Math.hypot(x - this.at.x, y - this.at.y) >= still)
      return undefined
    const cell = this.cellAt(x, y)
    const link = cell && urlAt((n) => this.cells(n), cell, this.term.cols)
    if (link) this.hush()
    return link
  }

  /** A finger landed. blank is called when it rests where there is no word. */
  down(x: number, y: number, blank: () => void) {
    clearTimeout(this.timer)
    this.at = { x, y }
    this.tapping = !this.range
    if (this.range) {
      this.clear()
      this.hush()
    }
    this.timer = setTimeout(() => {
      this.tapping = false
      const cell = this.cellAt(x, y)
      const word = cell && this.wordAt(cell)
      if (!word) {
        this.rested = true
        return blank()
      }
      this.word = word
      ;(navigator as Partial<Navigator>).vibrate?.(10)
      this.show(word)
    }, longPress)
  }

  move(x: number, y: number) {
    if (this.word) {
      const cell = this.cellAt(x, y)
      if (cell) this.show(stretched(...this.word, cell))
    } else if (Math.hypot(x - this.at.x, y - this.at.y) >= still) {
      this.tapping = false
      clearTimeout(this.timer)
    }
  }

  up() {
    clearTimeout(this.timer)
    if (this.word || this.rested) this.hush()
    this.word = undefined
    this.rested = false
    this.tapping = false
  }

  /** Moves one end to the cell at x, y, and says which end that is now: they may pass each other. */
  drag(end: SelectEnd, x: number, y: number): SelectEnd {
    const cell = this.cellAt(x, y)
    if (!this.range || !cell) return end
    const fixed = this.range[end === "start" ? 1 : 0]
    const next = ordered(fixed, cell)
    this.show(next)
    return next[0] === fixed ? "end" : "start"
  }

  clear() {
    clearTimeout(this.timer)
    this.word = undefined
    if (!this.range) return
    this.range = undefined
    this.term.clearSelection()
    this.onChange(undefined)
  }

  dispose() {
    clearTimeout(this.timer)
    this.sub.dispose()
    this.range = undefined
    this.onChange(undefined)
  }

  private hush() {
    this.quietUntil = performance.now() + 500
  }

  private screen() {
    const box = this.el.querySelector(".xterm-screen")?.getBoundingClientRect()
    if (!box || box.width === 0 || box.height === 0) return undefined
    return {
      box,
      width: box.width / this.term.cols,
      height: box.height / this.term.rows,
    }
  }

  private cellAt(x: number, y: number): Cell | undefined {
    const s = this.screen()
    if (!s) return undefined
    const within = (n: number, count: number) =>
      Math.min(count - 1, Math.max(0, Math.floor(n)))
    return {
      x: within((x - s.box.left) / s.width, this.term.cols),
      y:
        within((y - s.box.top) / s.height, this.term.rows) +
        this.term.buffer.active.viewportY,
    }
  }

  /** A row's cells: "" for the second half of a wide character. */
  private cells(y: number): string[] | undefined {
    const row = this.term.buffer.active.getLine(y)
    return (
      row &&
      Array.from({ length: row.length }, (_, i) => {
        const cell = row.getCell(i)
        return !cell || cell.getWidth() === 0 ? "" : cell.getChars() || " "
      })
    )
  }

  private wordAt({ x, y }: Cell): [Cell, Cell] | undefined {
    const cells = this.cells(y)
    const word = cells && wordAt(cells, x)
    return (
      word && [
        { x: word[0], y },
        { x: word[1], y },
      ]
    )
  }

  /** Selects range in xterm. */
  private mark(range: [Cell, Cell]) {
    // Selecting first drops the selection before, which isn't the end of this one.
    this.range = undefined
    this.term.select(range[0].x, range[0].y, span(range, this.term.cols))
    this.range = range
  }

  private show(range: [Cell, Cell]) {
    const s = this.screen()
    if (!s) return
    const [from, to] = range
    this.mark(range)
    const outer = this.el.getBoundingClientRect()
    const left = s.box.left - outer.left
    const top = s.box.top - outer.top
    const row = (c: Cell) =>
      top + (c.y - this.term.buffer.active.viewportY + 1) * s.height
    this.onChange({
      text: this.term.getSelection(),
      start: { left: left + from.x * s.width, top: row(from) },
      end: { left: left + (to.x + 1) * s.width, top: row(to) },
      line: s.height,
    })
  }
}
