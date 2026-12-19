import assert from "node:assert/strict"
import { test } from "node:test"
import { dayMs, daysOf, readable, type Kept } from "./lifetime.ts"

const at = Date.UTC(2026, 0, 10, 12)
const kept = (over: Partial<Kept> = {}): Kept => ({
  device: "d1",
  deviceName: "Phone",
  build: "/assets/index-one.js",
  days: 3,
  contact: at,
  clock: at,
  ...over,
})

test("copies can be read for their days after the last contact", () => {
  assert.equal(readable(kept(), at), true)
  assert.equal(readable(kept(), at + 3 * dayMs), true)
  assert.equal(readable(kept(), at + 3 * dayMs + 1), false)
  assert.equal(readable(kept({ days: 1 }), at + 2 * dayMs), false)
  assert.equal(readable(kept({ days: 0 }), at), false)
})

test("a clock set back ends them, one set right by the network doesn't", () => {
  // The page was open two days after the contact, and then the clock went back to it.
  const seen = kept({ clock: at + 2 * dayMs })
  assert.equal(readable(seen, at + 2 * dayMs - 60_000), true)
  assert.equal(readable(seen, at + dayMs), false)
  assert.equal(readable(kept(), at - dayMs), false)
})

test("an answer without days, or with odd ones, keeps nothing", () => {
  assert.equal(daysOf({ offlineDays: 7 }), 7)
  for (const odd of [{}, null, { offlineDays: "3" }, { offlineDays: 365 }])
    assert.equal(daysOf(odd), 0)
})
