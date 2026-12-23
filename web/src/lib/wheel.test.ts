import assert from "node:assert/strict"
import { test } from "node:test"
import { isNotch, WheelGlide } from "./wheel.ts"

test("a mouse's notch is told from a trackpad", () => {
  const at = (deltaY: number, wheelDeltaY?: number, deltaMode = 0) => ({
    deltaX: 0,
    deltaY,
    deltaMode,
    wheelDeltaX: 0,
    wheelDeltaY,
  })
  assert.equal(isNotch(at(100, -120)), true)
  assert.equal(isNotch(at(-240, 240)), true)
  assert.equal(isNotch(at(3, -120, 1)), true) // lines
  assert.equal(isNotch(at(4, -12)), false)
  assert.equal(isNotch(at(61, -183)), false) // a flick
  assert.equal(isNotch(at(100)), false)
})

test("a notch is spread over a few frames, and comes to all of it", () => {
  const g = new WheelGlide()
  let now = 1000
  const steps = [g.add({ x: 0, y: 120 }, now).y]
  while (g.going) steps.push(g.step((now += 16)).y)
  assert.equal(
    steps.reduce((a, b) => a + b, 0),
    120
  )
  // It starts at once, slows down, and is over within a fifth of a second or so.
  assert.ok(steps[0] > 30 && steps[0] < 45, `${steps[0]}`)
  assert.ok(steps.every((s, i) => i === 0 || s <= steps[i - 1] + 1))
  assert.ok(now - 1000 < 260, `${now - 1000} ms`)
})

test("notches add up, also back again, and the rest comes at once when asked", () => {
  const g = new WheelGlide()
  const a = g.add({ x: 0, y: 100 }, 0)
  const b = g.add({ x: 0, y: 100 }, 16)
  const c = g.add({ x: 0, y: -150 }, 32)
  assert.equal(a.y + b.y + c.y + g.rest().y, 50)
  assert.equal(g.going, false)
  assert.deepEqual(g.step(48), { x: 0, y: 0 })
})
