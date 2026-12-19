import type { PersistedQuery } from "@tanstack/query-persist-client-core"
import type { Chat, ChatItem, ChatTurn, QueuedPrompt } from "@/lib/chats"
import { newestChats, type ChatCopy } from "./chat-copies.ts"
import { readable, type Kept } from "./lifetime.ts"

/**
 * The browser's database of a paired device's copies. Every write names the device it is for,
 * and goes in only while the database is that device's, in one transaction: a page left open from
 * before the browser was paired again, or signed out in another tab, can't put its copies there.
 */

export type KeptChat = ChatCopy<Chat, ChatTurn, ChatItem, QueuedPrompt>

const name = "studio-offline"
const stores = ["device", "queries", "chats"] as const
/** The one key of the device store. */
const here = "here"

let opening: Promise<IDBDatabase> | undefined

function open(): Promise<IDBDatabase> {
  opening ??= new Promise<IDBDatabase>((resolve, reject) => {
    const r = indexedDB.open(name, 1)
    r.onupgradeneeded = () => {
      for (const s of stores) r.result.createObjectStore(s)
    }
    r.onerror = () => reject(r.error ?? new Error("no database"))
    r.onsuccess = () => {
      const db = r.result
      // Cleared by the browser or by Studio (Clear-Site-Data), or opened by a newer version:
      // the next use opens it again.
      const drop = () => {
        opening = undefined
      }
      db.onclose = drop
      db.onversionchange = () => {
        db.close()
        drop()
      }
      resolve(db)
    }
  })
  opening.catch(() => {
    opening = undefined
  })
  return opening
}

function done(tx: IDBTransaction): Promise<void> {
  return new Promise((resolve, reject) => {
    tx.oncomplete = () => resolve()
    tx.onabort = () => reject(tx.error ?? new Error("the write was undone"))
    tx.onerror = () => reject(tx.error ?? new Error("the write failed"))
  })
}

function result<T>(r: IDBRequest<T>): Promise<T> {
  return new Promise((resolve, reject) => {
    r.onsuccess = () => resolve(r.result)
    r.onerror = () => reject(r.error ?? new Error("the read failed"))
  })
}

/** Whose copies the database has, whether or not they can still be read. */
export async function readKept(): Promise<Kept | undefined> {
  const db = await open()
  const tx = db.transaction("device")
  return (await result(tx.objectStore("device").get(here))) as Kept | undefined
}

/**
 * Takes what Studio said about this device: whose the copies are, for how long they can be read
 * from now, and that it answered now. Copies of another device go, and all of them do once they
 * are turned off, or ran out before Studio answered.
 */
export async function bindKept(next: Kept): Promise<void> {
  const db = await open()
  const tx = db.transaction(stores, "readwrite")
  const ended = done(tx)
  const was = (await result(tx.objectStore("device").get(here))) as
    Kept | undefined
  if (
    was &&
    (was.device !== next.device ||
      next.days === 0 ||
      !readable(was, next.contact))
  ) {
    tx.objectStore("queries").clear()
    tx.objectStore("chats").clear()
  }
  if (next.days === 0) tx.objectStore("device").delete(here)
  else tx.objectStore("device").put(next, here)
  await ended
}

/**
 * Moves the last contact and the clock on, while the copies are still that device's. Only Studio's
 * word on the device (bindKept) makes copies possible again once they were wiped or turned off.
 */
export async function touchKept(next: Kept): Promise<void> {
  await write(next.device, "device", (s, kept) => {
    s.put(
      {
        ...kept,
        contact: Math.max(kept.contact, next.contact),
        clock: Math.max(kept.clock, next.clock),
      },
      here
    )
  })
}

/** Removes every copy, and whose they were. */
export async function wipeStore(): Promise<void> {
  const db = await open()
  const tx = db.transaction(stores, "readwrite")
  for (const s of stores) tx.objectStore(s).clear()
  await done(tx)
}

/** Writes to a store if the database is still device's. */
async function write(
  device: string,
  store: (typeof stores)[number],
  change: (s: IDBObjectStore, kept: Kept) => void
): Promise<void> {
  const db = await open()
  const tx = db.transaction(
    store === "device" ? [store] : ["device", store],
    "readwrite"
  )
  const ended = done(tx)
  const kept = (await result(tx.objectStore("device").get(here))) as
    Kept | undefined
  if (kept?.device === device) change(tx.objectStore(store), kept)
  await ended
}

async function entries<T>(
  store: (typeof stores)[number]
): Promise<[string, T][]> {
  const db = await open()
  const tx = db.transaction(store)
  const s = tx.objectStore(store)
  const [keys, values] = await Promise.all([
    result(s.getAllKeys()),
    result(s.getAll() as IDBRequest<T[]>),
  ])
  return keys.map((k, i) => [String(k), values[i]])
}

/** The kept answers, for query-copies.ts. */
export function queryStorage(device: () => string | undefined) {
  return {
    getItem: async (key: string) =>
      (await entries<PersistedQuery>("queries")).find(([k]) => k === key)?.[1],
    setItem: async (key: string, value: PersistedQuery) => {
      const d = device()
      if (d) await write(d, "queries", (s) => void s.put(value, key))
    },
    removeItem: async (key: string) => {
      const d = device()
      if (d) await write(d, "queries", (s) => void s.delete(key))
    },
    entries: () => entries<PersistedQuery>("queries"),
  }
}

export async function readChat(id: string): Promise<KeptChat | undefined> {
  const db = await open()
  const tx = db.transaction("chats")
  return (await result(tx.objectStore("chats").get(id))) as KeptChat | undefined
}

export async function readChats(): Promise<KeptChat[]> {
  return (await entries<KeptChat>("chats")).map(([, c]) => c)
}

/** Keeps a chat, and drops those past the number kept. */
export async function writeChat(device: string, copy: KeptChat): Promise<void> {
  const others = (await readChats()).filter((c) => c.chat.id !== copy.chat.id)
  const keep = newestChats(
    [copy.chat],
    others.map((c) => c.chat)
  )
  await write(device, "chats", (s) => {
    if (keep.has(copy.chat.id)) s.put(copy, copy.chat.id)
    for (const c of others) if (!keep.has(c.chat.id)) s.delete(c.chat.id)
  })
}

export async function removeChats(device: string, ids: string[]) {
  await write(device, "chats", (s) => {
    for (const id of ids) s.delete(id)
  })
}
