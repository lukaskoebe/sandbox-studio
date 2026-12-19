import assert from "node:assert/strict"
import { beforeEach, test } from "node:test"
import type { PersistedQuery } from "@tanstack/query-persist-client-core"
import { dayMs, rebind, type Kept } from "./lifetime.ts"
import {
  bindKept,
  dropOtherBuilds,
  queryStorage,
  readChat,
  readChats,
  readKept,
  removeChats,
  touchKept,
  wipeStore,
  writeChat,
  type KeptChat,
} from "./store.ts"

// As much of the browser's database as store.ts uses, in maps: requests answer later, and a
// transaction is over once none is left.
type Store = Map<string, unknown>
const data = new Map<string, Store>()

function request<T>(value: T, then?: () => void) {
  const r = { result: value, onsuccess: undefined as (() => void) | undefined }
  setImmediate(() => {
    r.onsuccess?.()
    then?.()
  })
  return r
}

function transaction() {
  let pending = 0
  const tx = {
    oncomplete: undefined as (() => void) | undefined,
    objectStore: (name: string) => {
      const s = data.get(name)!
      const ask = <T>(value: T) => {
        pending++
        return request(value, () => pending--)
      }
      return {
        get: (k: string) => ask(s.get(k)),
        getAll: () => ask([...s.values()]),
        getAllKeys: () => ask([...s.keys()]),
        put: (v: unknown, k: string) => ask(void s.set(k, v)),
        delete: (k: string) => ask(void s.delete(k)),
        clear: () => ask(s.clear()),
      }
    },
  }
  const end = () =>
    setImmediate(() => (pending > 0 ? end() : tx.oncomplete?.()))
  end()
  return tx
}

Object.assign(globalThis, {
  indexedDB: {
    open: () => {
      const db = {
        createObjectStore: (n: string) => data.set(n, new Map()),
        transaction,
      }
      const r = request(db) as ReturnType<typeof request<typeof db>> & {
        onupgradeneeded?: () => void
      }
      queueMicrotask(() => r.onupgradeneeded?.())
      return r
    },
  },
})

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
const one = kept()
const two = kept({ build: "/assets/index-two.js", contact: at + 1000 })

const chat = (id: string) =>
  ({
    env: "e",
    chat: { id, rev: 1, updatedAt: new Date(at).toISOString() },
    turns: [],
    items: [],
    queued: [],
    at,
  }) as unknown as KeptChat
const answer = { queryHash: "h" } as PersistedQuery

/** What a page of by finds. */
const found = async (by: Kept) => ({
  chats: (await readChats(by)).map((c) => c.chat.id),
  chat: (await readChat(by, "c1"))?.chat.id,
  queries: (await queryStorage(() => by).entries()).map(([k]) => k),
})
const none = { chats: [], chat: undefined, queries: [] }
/** What is there, whosever it is. */
const there = () => data.get("queries")!.size + data.get("chats")!.size

beforeEach(async () => {
  await wipeStore()
  await bindKept(one, true)
  await writeChat(one, chat("c1"))
  await queryStorage(() => one).setItem("q", answer)
})

test("a page reads the copies of its own device and build, and no others", async () => {
  assert.deepEqual(await found(one), {
    chats: ["c1"],
    chat: "c1",
    queries: ["q"],
  })
  assert.deepEqual(await found(two), none)
  assert.deepEqual(await found(kept({ device: "d2" })), none)
})

test("a page of another build opening without Studio drops the copies, not the last contact", async () => {
  await dropOtherBuilds(one.build)
  assert.equal(there(), 2)
  await dropOtherBuilds(two.build)
  assert.equal(there(), 0)
  assert.equal((await readKept())?.contact, at)
})

test("once Studio answers, a new build's page starts with none and keeps its own", async () => {
  await bindKept(two, true)
  assert.equal(there(), 0)
  await writeChat(two, chat("c1"))
  assert.equal((await found(two)).chat, "c1")
  // The next answers, with nothing new, leave them.
  await bindKept({ ...two, contact: at + 2000 }, false)
  assert.equal((await found(two)).chat, "c1")
})

test("a page left open from before an update can't write beside the new one's copies", async () => {
  await bindKept(two, true)
  await writeChat(two, chat("c2"))
  await queryStorage(() => two).setItem("q2", answer)
  // Studio answers the old page too, which then writes what it has.
  await bindKept({ ...one, contact: at + 5000 }, false)
  await writeChat(one, chat("c1"))
  await queryStorage(() => one).setItem("q", answer)
  await queryStorage(() => one).removeItem("q2")
  await removeChats(one, ["c2"])
  await touchKept({ ...one, contact: at + 9000 })
  assert.deepEqual(await found(two), {
    chats: ["c2"],
    chat: undefined,
    queries: ["q2"],
  })
  const now = await readKept()
  assert.equal(now?.build, two.build)
  assert.equal(now.contact, at + 5000)
})

test("whatever the build, turning the copies off and another device end them", () => {
  assert.deepEqual(rebind(two, kept({ days: 0 }), false), { clear: true })
  const other = kept({ device: "d2" })
  assert.deepEqual(rebind(two, other, false), { kept: other, clear: true })
  // Nor does an old page's answer save what ran out.
  const late = kept({ contact: at + 4 * dayMs, clock: at + 4 * dayMs })
  assert.equal(rebind(two, late, false).clear, true)
})
