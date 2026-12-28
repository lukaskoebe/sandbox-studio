import assert from "node:assert/strict"
import { test } from "node:test"
import { TouchScroll } from "./touch-scroll.ts"

test("a finger moving down scrolls up by whole lines, and the rest adds up", () => {
  const s = new TouchScroll()
  s.down(1, 100, 0)
  assert.equal(s.move(1, 104, 10, 20), 0) // a tap that trembles
  assert.equal(s.move(1, 130, 20, 20), -1)
  assert.equal(s.move(1, 142, 30, 20), -1)
  assert.equal(s.move(1, 90, 200, 20), 2)
})

test("only a quick finger's scroll goes on, and it ends", () => {
  const s = new TouchScroll()
  const going = () => s.going
  s.down(1, 0, 0)
  s.move(1, 50, 20, 10)
  s.move(1, 100, 40, 10)
  s.up(1, 45)
  assert.equal(going(), true)
  let lines = 0
  let time = 45
  for (; going() && time < 5000; time += 16) lines += s.glide(time, 10)
  assert.equal(going(), false)
  assert.ok(lines < -20 && lines > -100, String(lines))

  s.down(1, 0, 6000)
  s.move(1, 100, 6040, 10)
  s.up(1, 6400) // it rested first
  assert.equal(going(), false)
})

test("a tap, a second finger and a new touch scroll nothing", () => {
  const s = new TouchScroll()
  s.down(1, 100, 0)
  s.up(1, 50)
  assert.equal(s.going, false)
  s.down(1, 100, 100)
  s.down(2, 300, 110)
  assert.equal(s.move(2, 400, 120, 10), 0)
  s.move(1, 200, 130, 10)
  s.up(1, 135)
  assert.equal(s.going, true)
  s.down(3, 50, 150)
  assert.equal(s.going, false)
})
