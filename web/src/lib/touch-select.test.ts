import assert from "node:assert/strict"
import { test } from "node:test"
import { ordered, span, stretched, wordAt } from "./touch-select.ts"

test("a word is a path or an address, without its quotes", () => {
  const row = [..."see 'web/src/a.ts:12' │ ok"]
  assert.deepEqual(wordAt(row, 8), [5, 19])
  assert.deepEqual(wordAt(row, 5), [5, 19])
  assert.deepEqual(wordAt(row, 0), [0, 2])
  assert.equal(wordAt(row, 3), undefined)
  assert.equal(wordAt(row, 22), undefined)
  assert.equal(wordAt(row, 99), undefined)
  // A wide character takes two cells, the second one empty.
  assert.deepEqual(wordAt(["日", "", "本", "", " "], 1), [0, 3])
})

test("a selection grows from the word to the finger, either way", () => {
  const from = { x: 5, y: 3 }
  const to = { x: 9, y: 3 }
  assert.deepEqual(stretched(from, to, { x: 7, y: 3 }), [from, to])
  assert.deepEqual(stretched(from, to, { x: 2, y: 4 }), [from, { x: 2, y: 4 }])
  assert.deepEqual(stretched(from, to, { x: 60, y: 2 }), [{ x: 60, y: 2 }, to])
  assert.deepEqual(ordered(to, from), [from, to])
  assert.equal(span([from, to], 80), 5)
  assert.equal(span([from, { x: 2, y: 4 }], 80), 78)
})
