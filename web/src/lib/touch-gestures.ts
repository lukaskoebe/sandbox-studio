/** A point in client pixels, or a distance. */
export type Point = { x: number; y: number }

/** What fingers on a surface mean, for the live view of a teammate's browser. */
export type GestureActions = {
  /** A finger landed, before it means anything. */
  touch?: (at: Point) => void
  /** A finger came and went without moving: count is 2 for the second of a double tap. */
  tap: (at: Point, count: number) => void
  /** One finger moves, since the last call. from is where it landed. */
  slide: (by: Point, from: Point) => void
  /** The sliding finger left, at a speed in pixels a millisecond. */
  slideEnd?: (speed: Point, from: Point) => void
  /** A finger rested, then: hold starts a drag, which ends in drop. */
  hold: (at: Point) => void
  drag: (by: Point, at: Point) => void
  drop: (at: Point) => void
  /** Two fingers move: how far, and how much further apart, around the point between them. */
  two: (by: Point, zoom: number, around: Point) => void
}

/** A finger that moved less than this hasn't moved. */
const still = 8
/** Resting this long starts a drag. */
const holdAfter = 450
/** Two taps this close in time and place are a double tap. */
const doubleTap = 300
const doubleTapNear = 24
/** The speed a slide ends with is that of its last moves. */
const speedOver = 80

type State =
  | { kind: "none" }
  | { kind: "down"; id: number; from: Point }
  | { kind: "slide"; id: number; from: Point }
  | { kind: "drag"; id: number }
  /** Two fingers, or what is left of them: nothing else starts until every finger is gone. */
  | { kind: "two" }

/**
 * Reads the fingers on a surface as taps, slides, drags and two-finger moves. Give it every
 * pointer event of the surface; it calls back with what they mean, one meaning at a time.
 */
export class Gestures {
  private fingers = new Map<number, Point>()
  private state: State = { kind: "none" }
  private timer: ReturnType<typeof setTimeout> | undefined
  private lastTap: { at: Point; time: number; count: number } | undefined
  private moves: { at: Point; time: number }[] = []

  constructor(private readonly actions: () => GestureActions) {}

  down(id: number, at: Point) {
    this.fingers.set(id, at)
    if (this.fingers.size === 1) {
      this.state = { kind: "down", id, from: at }
      this.moves = []
      this.actions().touch?.(at)
      this.timer = setTimeout(() => {
        if (this.state.kind !== "down") return
        const now = this.fingers.get(id) ?? at
        this.state = { kind: "drag", id }
        this.actions().hold(now)
      }, holdAfter)
      return
    }
    // A second finger: whatever the first one was doing is over.
    clearTimeout(this.timer)
    const first = this.state
    if (first.kind === "drag")
      this.actions().drop(this.fingers.get(first.id) ?? at)
    this.state = { kind: "two" }
  }

  move(id: number, at: Point, time: number) {
    const last = this.fingers.get(id)
    if (!last) return
    const s = this.state
    if (s.kind === "two") {
      const before = this.pair()
      this.fingers.set(id, at)
      const after = this.pair()
      if (before && after)
        this.actions().two(
          minus(after.middle, before.middle),
          before.apart > 0 ? after.apart / before.apart : 1,
          after.middle
        )
      return
    }
    if (s.kind === "none" || s.id !== id) return
    if (s.kind === "drag") {
      this.fingers.set(id, at)
      this.actions().drag(minus(at, last), at)
      return
    }
    if (s.kind === "down") {
      if (Math.hypot(at.x - s.from.x, at.y - s.from.y) < still) return
      clearTimeout(this.timer)
      this.state = { kind: "slide", id, from: s.from }
    }
    this.fingers.set(id, at)
    this.moves = [
      ...this.moves.filter((m) => time - m.time < speedOver),
      { at, time },
    ]
    this.actions().slide(minus(at, last), s.from)
  }

  up(id: number, at: Point, time: number) {
    if (!this.fingers.delete(id)) return
    clearTimeout(this.timer)
    const s = this.state
    if (s.kind === "two") {
      if (this.fingers.size === 0) this.state = { kind: "none" }
      return
    }
    this.state = { kind: "none" }
    if (s.kind === "drag") this.actions().drop(at)
    else if (s.kind === "slide") {
      const recent = this.moves.filter((m) => time - m.time < speedOver)
      const first = recent.at(0)
      const last = recent.at(-1)
      const ms = first && last ? last.time - first.time : 0
      this.actions().slideEnd?.(
        first && last && ms > 0
          ? {
              x: (last.at.x - first.at.x) / ms,
              y: (last.at.y - first.at.y) / ms,
            }
          : { x: 0, y: 0 },
        s.from
      )
    } else if (s.kind === "down") {
      const t = this.lastTap
      const again =
        t &&
        time - t.time < doubleTap &&
        Math.hypot(at.x - t.at.x, at.y - t.at.y) < doubleTapNear
      const count = again ? t.count + 1 : 1
      this.lastTap = { at, time, count }
      this.actions().tap(s.from, count)
    }
  }

  /** The system took the fingers away, as for its own gesture: a drag ends, nothing else happens. */
  cancel(id: number) {
    const at = this.fingers.get(id)
    if (!at) return
    this.fingers.delete(id)
    clearTimeout(this.timer)
    if (this.state.kind === "drag") this.actions().drop(at)
    this.state = this.fingers.size > 0 ? { kind: "two" } : { kind: "none" }
  }

  /** The surface is gone: nothing more is called. */
  stop() {
    clearTimeout(this.timer)
    this.fingers.clear()
    this.state = { kind: "none" }
  }

  private pair() {
    if (this.fingers.size < 2) return undefined
    const [a, b] = this.fingers.values()
    return {
      middle: { x: (a.x + b.x) / 2, y: (a.y + b.y) / 2 },
      apart: Math.hypot(a.x - b.x, a.y - b.y),
    }
  }
}

const minus = (a: Point, b: Point): Point => ({ x: a.x - b.x, y: a.y - b.y })

/** How the live view is magnified: zoom times its size, moved by x and y. */
export type ViewZoom = { zoom: number; x: number; y: number }
export const noZoom: ViewZoom = { zoom: 1, x: 0, y: 0 }
const maxZoom = 6

/**
 * The view after two fingers moved it by `by` and zoomed it around a point of its box, kept
 * over the whole of the box: size is the frame's unzoomed, box what shows of it.
 */
export function zoomView(
  v: ViewZoom,
  by: Point,
  zoom: number,
  around: Point,
  size: { width: number; height: number },
  box: { width: number; height: number }
): ViewZoom {
  const z = Math.min(maxZoom, Math.max(1, v.zoom * zoom))
  // Close to its own size it is its own size, so a pinch back needn't be exact.
  if (z < 1.03) return noZoom
  const k = z / v.zoom
  return keepOver(
    {
      zoom: z,
      x: around.x - (around.x - v.x) * k + by.x,
      y: around.y - (around.y - v.y) * k + by.y,
    },
    size,
    box
  )
}

/** The view moved the least so that it covers its box. */
export function keepOver(
  v: ViewZoom,
  size: { width: number; height: number },
  box: { width: number; height: number }
): ViewZoom {
  const within = (at: number, full: number, room: number) =>
    Math.min(0, Math.max(Math.min(0, room - full), at))
  return {
    zoom: v.zoom,
    x: within(v.x, size.width * v.zoom, box.width),
    y: within(v.y, size.height * v.zoom, box.height),
  }
}
