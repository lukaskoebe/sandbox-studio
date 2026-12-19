import assert from "node:assert/strict"
import { test } from "node:test"
import {
  maxChats,
  maxChatSize,
  maxItems,
  newestChats,
  trimChat,
} from "./chat-copies.ts"

const chat = (id: string, day: number) => ({
  id,
  rev: 1,
  updatedAt: new Date(Date.UTC(2026, 0, day)).toISOString(),
})
const copyOf = (items: { turnId: string; seq: number; text?: string }[]) => ({
  env: "e",
  chat: chat("c", 1),
  turns: [
    { id: "t1", seq: 1 },
    { id: "t2", seq: 2 },
  ],
  items,
  queued: [],
  at: 0,
})

test("a chat keeps its last items, and says where they begin", () => {
  const items = Array.from({ length: maxItems + 50 }, (_, i) => ({
    turnId: i < 100 ? "t1" : "t2",
    seq: i,
  }))
  const kept = trimChat(copyOf([...items].reverse()))
  assert.equal(kept.items.length, maxItems)
  assert.equal(kept.items.at(-1)?.seq, maxItems + 49)
  assert.equal(kept.from, 1)
  const short = trimChat(copyOf(items.slice(0, 3)))
  assert.equal(short.items.length, 3)
  assert.equal(short.from, undefined)
})

test("a chat of long items keeps fewer, and always its last", () => {
  const long = "x".repeat(maxChatSize / 2)
  const items = [1, 2, 3].map((seq) => ({ turnId: "t2", seq, text: long }))
  assert.deepEqual(
    trimChat(copyOf(items)).items.map((i) => i.seq),
    [3]
  )
  const huge = [{ turnId: "t2", seq: 1, text: long + long + long }]
  assert.equal(trimChat(copyOf(huge)).items.length, 1)
})

test("the last changed chats are kept", () => {
  const many = Array.from({ length: 30 }, (_, i) => chat(`c${i}`, i + 1))
  const keep = newestChats(many.slice(0, 15), many.slice(15))
  assert.equal(keep.size, maxChats)
  assert.ok(keep.has("c29") && keep.has("c10") && !keep.has("c9"))
})
