/** The speed a scroll ends with is that of the finger's last moves, over this many ms. */
const speedOver = 80
/** A finger that moved less than this hasn't moved: it taps, or rests for the menu. */
const still = 8
/** A let-go scroll slows to a third in this many ms, as a phone's own does. */
const pace = 325
/** Slower than this, in pixels a ms, a scroll stands still. */
const slowest = 0.05

/**
 * Scrolls by lines from one finger's moves, and goes on for a while after a quick one lets go.
 * Give it every touch of a surface and call glide each frame while it is going; each returns the
 * whole lines to scroll, up (towards older text) below zero, as a finger moving down asks for.
 */
export class TouchScroll {
  private id: number | undefined
  private from = 0
  private last = 0
  private moved = false
  private rest = 0
  private moves: { y: number; time: number }[] = []
  private speed = 0
  private at = 0

  /** Whether it goes on by itself. */
  get going(): boolean {
    return this.speed !== 0
  }

  /** A finger landed: a scroll going on stops there. A second finger scrolls nothing. */
  down(id: number, y: number, time: number) {
    this.speed = 0
    if (this.id !== undefined) return
    this.id = id
    this.from = this.last = y
    this.moved = false
    this.rest = 0
    this.moves = [{ y, time }]
  }

  move(id: number, y: number, time: number, line: number): number {
    if (id !== this.id) return 0
    if (!this.moved && Math.abs(y - this.from) < still) return 0
    this.moved = true
    const by = this.last - y
    this.last = y
    this.moves = [
      ...this.moves.filter((m) => time - m.time < speedOver),
      { y, time },
    ]
    return this.lines(by, line)
  }

  up(id: number, time: number) {
    if (id !== this.id) return
    this.id = undefined
    if (!this.moved) return
    const recent = this.moves.filter((m) => time - m.time < speedOver)
    const first = recent.at(0)
    const last = recent.at(-1)
    if (!first || !last || last.time <= first.time) return
    const speed = (first.y - last.y) / (last.time - first.time)
    if (Math.abs(speed) < slowest * 4) return
    this.speed = speed
    this.at = time
  }

  /** The system took the finger away, or the surface is gone. */
  stop() {
    this.id = undefined
    this.speed = 0
  }

  glide(time: number, line: number): number {
    const ms = Math.max(0, Math.min(100, time - this.at))
    this.at = time
    const by = this.speed * ms
    this.speed *= Math.exp(-ms / pace)
    if (Math.abs(this.speed) < slowest) this.speed = 0
    return this.lines(by, line)
  }

  private lines(by: number, line: number): number {
    if (!(line > 0)) return 0
    this.rest += by / line
    const whole = Math.trunc(this.rest)
    this.rest -= whole
    return whole
  }
}
