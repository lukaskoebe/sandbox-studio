/** How far a wheel turned, in CSS pixels of the page. */
export type WheelDelta = { x: number; y: number }

// How fast a glide goes: what is left of it shrinks to a third in this many ms, so a notch is
// over after about 150 ms, as in a desktop browser.
const pace = 45

/**
 * Whether a wheel event is a notch of a mouse's wheel, which a desktop browser scrolls smoothly,
 * and not the finger's own movement on a trackpad, which is smooth already. A notch is in lines or
 * pages, or a multiple of 120 in the older wheelDelta fields, which every browser keeps for it.
 */
export function isNotch(e: {
  deltaX: number
  deltaY: number
  deltaMode: number
  wheelDeltaX?: number
  wheelDeltaY?: number
}): boolean {
  if (e.deltaMode !== 0) return true
  if (Math.max(Math.abs(e.deltaX), Math.abs(e.deltaY)) < 40) return false
  const turned = Math.abs(e.wheelDeltaY || e.wheelDeltaX || 0)
  return turned > 0 && turned % 120 === 0
}

/**
 * Spreads a wheel's notches over the next frames. The remote page takes each wheel message as one
 * jump, so a notch sent whole moves it 100 pixels at once. Another notch on the way adds to it.
 */
export class WheelGlide {
  private left: WheelDelta = { x: 0, y: 0 }
  private last = 0

  /** Adds a notch, and returns what to scroll at once. */
  add(delta: WheelDelta, now: number): WheelDelta {
    if (!this.going) this.last = now - 1000 / 60
    this.left = { x: this.left.x + delta.x, y: this.left.y + delta.y }
    return this.step(now)
  }

  get going(): boolean {
    return this.left.x !== 0 || this.left.y !== 0
  }

  /** What to scroll now, since the last step. */
  step(now: number): WheelDelta {
    const share =
      1 - Math.exp(-Math.max(0, Math.min(100, now - this.last)) / pace)
    this.last = now
    const by = {
      x: part(this.left.x, share),
      y: part(this.left.y, share),
    }
    this.left = { x: this.left.x - by.x, y: this.left.y - by.y }
    return by
  }

  /** All that is left, for an event that has to come after it. */
  rest(): WheelDelta {
    const by = this.left
    this.left = { x: 0, y: 0 }
    return by
  }
}

/** A share of what is left in whole pixels, at least one, so that a glide ends. */
function part(left: number, share: number) {
  if (Math.abs(left) <= 1) return left
  const by = Math.trunc(left * share)
  return by === 0 && share > 0 ? Math.sign(left) : by
}
