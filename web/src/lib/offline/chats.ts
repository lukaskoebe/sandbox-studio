import type { QueryClient } from "@tanstack/react-query"
import { fetchClient } from "@/lib/api/client"
import type { Chat, ChatItem, ChatTurn, QueuedPrompt } from "@/lib/chats"
import { newestChats, trimChat } from "./chat-copies"
import { copyDevice, keptNow } from "./copies"
import { dayMs } from "./lifetime"
import { isOffline } from "./state"
import { readChat, readChats, removeChats, writeChat } from "./store"

/**
 * The chats a paired device keeps: the ones on screen as they settle, and in the background the
 * rest of the last changed ones, a chat at a time.
 */

/** A chat that streams is written at most this often, not on every token. */
const writeEvery = 10_000
/** A chat that keeps changing is read again in the background at most this often. */
const readEvery = 60_000
/** Once the chat list arrives, the page comes first. */
const startAfter = 3000
/** The same as the thread reads (lib/chats.ts): the server stops at 500 items too. */
const lastTurns = 40

type Shown = {
  env: string
  chat: Chat
  turns: ChatTurn[]
  items: ChatItem[]
  queued: QueuedPrompt[]
  from?: number
}

const waiting = new Map<string, () => Shown>()
let timer: ReturnType<typeof setTimeout> | undefined

/** Keeps a chat as the page shows it now, together with what changes in the next seconds. */
export function keepChat(id: string, shown: () => Shown) {
  if (!copyDevice() || isOffline()) return
  waiting.set(id, shown)
  timer ??= setTimeout(() => void writeWaiting(), writeEvery)
}

async function writeWaiting() {
  clearTimeout(timer)
  timer = undefined
  const list = [...waiting.values()]
  waiting.clear()
  for (const shown of list) await put(shown()).catch(() => {})
}

async function put(c: Shown) {
  const device = copyDevice()
  if (device) await writeChat(device, trimChat({ ...c, at: Date.now() }))
}

/** The kept copy of a chat, unless it is older than the copies may be. */
export async function keptChat(env: string, id: string) {
  const k = keptNow()
  if (!k) return undefined
  const copy = await readChat(id).catch(() => undefined)
  return copy?.env === env && Date.now() - copy.at <= k.days * dayMs
    ? copy
    : undefined
}

const readAt = new Map<string, number>()
let reading = false

/** Keeps the last changed chats current as the lists that name them arrive. */
export function keepChatsCurrent(queryClient: QueryClient) {
  document.addEventListener("visibilitychange", () => {
    if (document.visibilityState === "hidden") void writeWaiting()
  })
  window.addEventListener("pagehide", () => void writeWaiting())
  let next: ReturnType<typeof setTimeout> | undefined
  queryClient.getQueryCache().subscribe((e) => {
    if (e.type !== "updated" || e.action.type !== "success" || e.action.manual)
      return
    const [, path, init] = e.query.queryKey as [
      string,
      string | undefined,
      { params?: { path?: { env?: string } } } | undefined,
    ]
    const env = init?.params?.path?.env
    if (path !== "/api/environments/{env}/chats" || !env) return
    clearTimeout(next)
    next = setTimeout(() => {
      void readMissing(env, (e.query.state.data as Chat[] | null) ?? [])
    }, startAfter)
  })
}

async function readMissing(env: string, list: Chat[]) {
  if (reading || isOffline() || document.visibilityState === "hidden") return
  reading = true
  try {
    const device = copyDevice()
    if (!device) return
    const kept = await readChats()
    const listed = new Set(list.map((c) => c.id))
    const gone = kept.filter((c) => c.env === env && !listed.has(c.chat.id))
    if (gone.length > 0)
      await removeChats(
        device,
        gone.map((c) => c.chat.id)
      )
    const keep = newestChats(
      list,
      kept.filter((c) => c.env !== env).map((c) => c.chat)
    )
    const have = new Map(kept.map((c) => [c.chat.id, c]))
    for (const chat of list.filter((c) => keep.has(c.id))) {
      if (isOffline() || copyDevice() !== device) return
      const copy = have.get(chat.id)
      const now = Date.now()
      if (copy && copy.chat.rev >= chat.rev) {
        // As it was: the copy is good from now on.
        if (now - copy.at > readEvery)
          await writeChat(device, { ...copy, at: now })
        continue
      }
      if (now - (readAt.get(chat.id) ?? 0) < readEvery) continue
      readAt.set(chat.id, now)
      const { data } = await fetchClient.GET(
        "/api/environments/{env}/chats/{chat}",
        {
          params: {
            path: { env, chat: chat.id },
            query: { last: lastTurns },
          },
        }
      )
      if (data)
        await put({
          env,
          chat: data.chat,
          turns: data.turns ?? [],
          items: data.items ?? [],
          queued: data.queued ?? [],
          from: data.from || undefined,
        })
    }
  } catch {
    // Studio went away, or storage is full: the next list tries again.
  } finally {
    reading = false
  }
}
