import assert from "node:assert/strict"
import { test } from "node:test"
import { urlAt } from "./touch-links.ts"

const at = (rows: string[], x: number, y: number, cols = 30) => {
  const lines = new Map(rows.map((r, n) => [n, [...r]]))
  return urlAt((n) => lines.get(n), { x, y }, cols)
}

test("the address under a finger, without what ends the sentence", () => {
  const rows = ["see https://a.dev/x?y=1. Then"]
  assert.deepEqual(at(rows, 4, 0), {
    url: "https://a.dev/x?y=1",
    joined: false,
  })
  assert.deepEqual(at(rows, 20, 0)?.url, "https://a.dev/x?y=1")
  assert.equal(at(rows, 1, 0), undefined)
  assert.equal(at(rows, 27, 0), undefined)
})

test("an address a program broke over rows is whole from each of them", () => {
  const rows = [
    "  https://github.com/an/reposi",
    "  tory/pull/12/files/a-long-na",
    "  me#r3 and then",
    "  more",
  ]
  const url = "https://github.com/an/repository/pull/12/files/a-long-name#r3"
  for (const y of [0, 1, 2])
    assert.deepEqual(at(rows, 4, y), { url, joined: true })
  assert.equal(at(rows, 10, 2), undefined)
  assert.equal(at(rows, 3, 3), undefined)
})

test("an address that ends before the edge, or before a word, stays as it is", () => {
  assert.equal(
    at(["https://a.dev/x", "next/line"], 3, 0)?.url,
    "https://a.dev/x"
  )
  assert.equal(
    at(["https://a.dev/exactly-the-row", "and it goes on"], 3, 0, 29)?.url,
    "https://a.dev/exactly-the-row"
  )
  assert.equal(
    at(["https://a.dev/exactly-the-row", "https://b.dev"], 3, 0, 29)?.url,
    "https://a.dev/exactly-the-row"
  )
})
