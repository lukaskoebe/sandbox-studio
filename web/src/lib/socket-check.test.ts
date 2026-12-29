import assert from "node:assert/strict"
import { mock, test } from "node:test"
import { SocketCheck } from "./socket-check.ts"

test("a socket that says nothing is dead, and one that answers isn't", () => {
  mock.timers.enable({ apis: ["setTimeout", "Date"] })
  let pings = 0
  let dead = 0
  const check = new SocketCheck(
    () => pings++,
    () => dead++
  )
  check.ask(1000)
  mock.timers.tick(900)
  check.heard()
  mock.timers.tick(5000)
  assert.deepEqual([pings, dead], [1, 0])

  check.ask(10_000)
  mock.timers.tick(100)
  // The page came back: it is asked again, and has less time.
  check.ask(2500)
  // A later question doesn't give it more.
  check.ask(10_000)
  assert.equal(pings, 3)
  mock.timers.tick(2500)
  assert.equal(dead, 1)
  mock.timers.tick(20_000)
  assert.equal(dead, 1)
  mock.timers.reset()
})
