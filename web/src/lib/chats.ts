import { useCallback, useEffect, useReducer, useRef } from "react"
import { errorMessage, fetchClient } from "@/lib/api/client"
import type { components } from "@/lib/api/schema.gen"
import { markChatSeen } from "@/lib/chat-seen"
import { followChat } from "@/lib/live"
import { keepChat, keptChat } from "@/lib/offline/chats"
import { isOffline, onConnection } from "@/lib/offline/state"

export type Chat = components["schemas"]["Chat"]
export type ChatItem = components["schemas"]["Item"]
export type ChatTurn = components["schemas"]["Turn"]
export type ToolBody = components["schemas"]["ToolBody"]
export type PermissionOption = components["schemas"]["PermissionOption"]
export type QueuedPrompt = components["schemas"]["QueuedPrompt"]

/** How many turns a chat loads at a time, from its last; the server also stops at 500 items. */
const pageTurns = 40

/** At most this many bytes of attachments per prompt, as the server enforces. */
export const maxAttachmentBytes = 10 << 20

/**
 * Whether the user wrote the message: not Studio, Lead or another teammate, nor a run's prompt or
 * the agent's own next step, which stand in a thread as messages too.
 */
export function isOwnMessage(i: ChatItem) {
  const u = i.user
  if (i.kind !== "user" || !u) return false
  return !(
    u.run ||
    u.lead ||
    u.watch ||
    u.job ||
    u.reminder ||
    u.scan ||
    u.peer ||
    u.review ||
    u.next
  )
}

/** A chat's title, or a stand-in until the agent names it. */
export function chatTitle(c: Chat) {
  return c.title || "New chat"
}

/**
 * Whether the chat is a routine's thread, a task's or a teammate's check-ins': a conversation
 * the user takes part in too, unlike a run's or a check-in's chat of its own
 * (store.Chat.RoutineThread).
 */
export function routineThread(c: Chat) {
  return (c.heartbeat || !!c.taskId) && !!c.titleSet
}

type State = {
  /** The chat this state follows. */
  of?: string
  status: "loading" | "ready" | "error"
  error?: string
  /** Gone: the chat was deleted. */
  gone: boolean
  /** Whether the live stream is connected. */
  live: boolean
  chat?: Chat
  turns: Map<string, ChatTurn>
  items: Map<string, ChatItem>
  /** Prompts that go once the running turn ends, in order. */
  queued: QueuedPrompt[]
  /** The last rev seen, where a reconnect resumes. */
  rev: number
  /**
   * The seq of the first turn whose items are loaded; the turns before it have only their
   * header. Undefined once every item is.
   */
  from?: number
  /** Whether earlier turns are loading. */
  loadingEarlier: boolean
}

type Action =
  | { type: "reset"; of?: string }
  | {
      type: "loaded"
      chat: Chat
      turns: ChatTurn[]
      items: ChatItem[]
      queued: QueuedPrompt[]
      from?: number
    }
  | { type: "loadingEarlier"; loading: boolean }
  | {
      type: "earlier"
      chatId: string
      turns: ChatTurn[]
      items: ChatItem[]
      from?: number
    }
  | { type: "failed"; error: string; gone: boolean }
  | { type: "live"; live: boolean }
  | { type: "chat"; chat: Chat; rev: number }
  | { type: "turn"; turn: ChatTurn; rev: number }
  | { type: "item"; item: ChatItem; rev: number }
  | { type: "queue"; queued: QueuedPrompt[] }

const initial: State = {
  status: "loading",
  gone: false,
  live: false,
  turns: new Map(),
  items: new Map(),
  queued: [],
  rev: 0,
  loadingEarlier: false,
}

/** Keeps the newer of two versions of a row: rows only move forward in rev. */
function upsert<T extends { id: string; rev: number }>(
  m: Map<string, T>,
  row: T
) {
  const old = m.get(row.id)
  if (old && old.rev > row.rev) return m
  const next = new Map(m)
  next.set(row.id, row)
  return next
}

/** A turn's newer version, which keeps its message when it comes from the stream without. */
function upsertTurn(m: Map<string, ChatTurn>, turn: ChatTurn) {
  const prompt = m.get(turn.id)?.prompt
  return upsert(m, turn.prompt || !prompt ? turn : { ...turn, prompt })
}

function reduce(s: State, a: Action): State {
  switch (a.type) {
    case "reset":
      // Nothing loaded for that chat yet: as it is, which saves a render.
      return s.of === a.of && s.status === "loading" && !s.chat
        ? s
        : { ...initial, of: a.of }
    case "loaded":
      return {
        ...s,
        status: "ready",
        error: undefined,
        chat: a.chat,
        turns: new Map(a.turns.map((t) => [t.id, t])),
        items: new Map(a.items.map((i) => [i.id, i])),
        queued: a.queued,
        rev: a.chat.rev,
        from: a.from,
      }
    case "loadingEarlier":
      return { ...s, loadingEarlier: a.loading }
    case "earlier": {
      if (s.chat?.id !== a.chatId) return s
      let turns = s.turns
      for (const t of a.turns) turns = upsertTurn(turns, t)
      let items = s.items
      for (const i of a.items) items = upsert(items, i)
      return { ...s, turns, items, from: a.from, loadingEarlier: false }
    }
    case "failed":
      return { ...s, status: "error", error: a.error, gone: a.gone }
    case "live":
      // Connecting again after a failed reload clears its error.
      return a.live && s.chat
        ? { ...s, live: true, status: "ready", error: undefined }
        : { ...s, live: a.live }
    case "chat":
      return { ...s, chat: a.chat, rev: Math.max(s.rev, a.rev) }
    case "turn":
      return {
        ...s,
        turns: upsertTurn(s.turns, a.turn),
        rev: Math.max(s.rev, a.rev),
      }
    case "item":
      return {
        ...s,
        items: upsert(s.items, a.item),
        rev: Math.max(s.rev, a.rev),
      }
    case "queue":
      return { ...s, queued: a.queued }
  }
}

/**
 * A chat kept current from its stream: getChat for the log, then its events from the log's
 * rev, over the tab's socket (lib/live.ts). Every event carries its rev; after a disconnect
 * the chat is followed again from the last one, so nothing is missed and nothing is applied
 * twice out of order. Without a chat id there is nothing to follow, so the log stays empty.
 *
 * The chat isn't followed while the tab is hidden, and is followed again from the rev when the
 * tab is back.
 */
export function useChat(env: string, chatId: string | undefined) {
  const [kept, dispatch] = useReducer(reduce, chatId, (of) => ({
    ...initial,
    of,
  }))
  // Right after a switch to another chat, until the effect below resets it, the state is still
  // the last chat's: it reads as nothing loaded yet, so that what opens for the new chat never
  // takes the last one for it, as the composer would, which sends or forgets a first message.
  const state = kept.of === chatId ? kept : { ...initial, of: chatId }

  useEffect(() => {
    dispatch({ type: "reset", of: chatId })
    if (!chatId) return
    // An object, so the async callbacks see the cleanup's write.
    const done = { closed: false }
    let unfollow: (() => void) | undefined
    let retry: ReturnType<typeof setTimeout> | undefined
    let rev = 0
    let live = false
    const setLive = (on: boolean) => {
      if (live === on) return
      live = on
      dispatch({ type: "live", live: on })
    }

    const connect = () => {
      if (done.closed || unfollow) return
      if (document.visibilityState === "hidden") return
      unfollow = followChat(env, chatId, {
        after: () => rev,
        event: (e) => {
          setLive(true)
          // The queue is whole each time, and not part of the log, so it moves no rev.
          if (e.event === "queue") {
            dispatch({
              type: "queue",
              queued: (e.data as QueuedPrompt[] | null) ?? [],
            })
            return
          }
          rev = Math.max(rev, e.rev)
          if (e.event === "chat")
            dispatch({ type: "chat", chat: e.data as Chat, rev })
          if (e.event === "turn")
            dispatch({ type: "turn", turn: e.data as ChatTurn, rev })
          if (e.event === "item")
            dispatch({ type: "item", item: e.data as ChatItem, rev })
        },
        // The socket follows the chat again from the rev once it is back.
        lost: () => setLive(false),
        // A deleted chat ends with a 404, which load reports.
        end: () => {
          unfollow = undefined
          setLive(false)
          if (!done.closed) retry = setTimeout(reload, 2000)
        },
      })
    }
    const disconnect = () => {
      unfollow?.()
      unfollow = undefined
    }

    const load = async () => {
      const { data, error, response } = await fetchClient.GET(
        "/api/environments/{env}/chats/{chat}",
        { params: { path: { env, chat: chatId }, query: { last: pageTurns } } }
      )
      if (done.closed) return
      if (!data) {
        const gone = response.status === 404
        dispatch({
          type: "failed",
          error: gone ? "This chat was deleted." : errorMessage(error),
          gone,
        })
        if (!gone) retry = setTimeout(reload, 5000)
        return
      }
      if (rev === 0) {
        rev = data.chat.rev
        dispatch({
          type: "loaded",
          chat: data.chat,
          turns: data.turns ?? [],
          items: data.items ?? [],
          queued: data.queued ?? [],
          from: data.from || undefined,
        })
      }
      connect()
    }

    // On a paired device that is offline: the chat as it was kept, or that it wasn't. Its rev
    // stays 0, so the log loads once Studio is back.
    const loadKept = async () => {
      const copy = await keptChat(env, chatId)
      if (done.closed || !isOffline()) return
      if (copy)
        dispatch({
          type: "loaded",
          chat: copy.chat,
          turns: copy.turns,
          items: copy.items,
          queued: copy.queued,
          from: copy.from,
        })
      else
        dispatch({
          type: "failed",
          error: "This thread isn't kept on this device.",
          gone: false,
        })
    }

    // Studio unreachable: say so and keep trying.
    const reload = () => {
      retry = undefined
      if (isOffline()) {
        void loadKept()
        return
      }
      void load().catch((err: unknown) => {
        if (done.closed) return
        if (isOffline()) return reload()
        dispatch({ type: "failed", error: errorMessage(err), gone: false })
        retry = setTimeout(reload, 5000)
      })
    }
    // Gone offline before the log loaded, or back: read it from where it is now.
    const stopConnection = onConnection(() => {
      if (done.closed || rev !== 0) return
      clearTimeout(retry)
      reload()
    })
    // Hidden: stop following. Back in view: follow again from the rev, or load the log if it
    // never loaded. A retry already waiting does either by itself.
    const visibility = () => {
      if (done.closed) return
      if (document.visibilityState === "hidden") {
        disconnect()
        return
      }
      if (unfollow || retry !== undefined || isOffline()) return
      if (rev === 0) reload()
      else connect()
    }
    reload()
    document.addEventListener("visibilitychange", visibility)
    return () => {
      done.closed = true
      clearTimeout(retry)
      stopConnection()
      disconnect()
      document.removeEventListener("visibilitychange", visibility)
    }
  }, [env, chatId])

  // A chat followed on a page in view is seen (lib/chat-seen.ts), up to its last change.
  const seenRev = state.chat ? state.rev : undefined
  useEffect(() => {
    if (!chatId || seenRev === undefined) return
    const mark = () => {
      if (document.visibilityState === "visible") markChatSeen(chatId, seenRev)
    }
    mark()
    document.addEventListener("visibilitychange", mark)
    return () => document.removeEventListener("visibilitychange", mark)
  }, [chatId, seenRev])

  // A paired device keeps the chats it showed, to read offline (lib/offline).
  useEffect(() => {
    const chat = state.chat
    if (!state.live || !chat) return
    keepChat(chat.id, () => ({
      env,
      chat,
      turns: [...state.turns.values()],
      items: [...state.items.values()],
      queued: state.queued,
      from: state.from,
    }))
  }, [
    env,
    state.live,
    state.chat,
    state.turns,
    state.items,
    state.queued,
    state.from,
  ])

  // Loads the turns before the first loaded one, once at a time: asked again meanwhile, it is the
  // load under way.
  const from = state.from
  const loading = useRef<Promise<void>>(undefined)
  const load = useCallback(async () => {
    if (!chatId || from === undefined) return
    dispatch({ type: "loadingEarlier", loading: true })
    try {
      const { data, error } = await fetchClient.GET(
        "/api/environments/{env}/chats/{chat}",
        {
          params: {
            path: { env, chat: chatId },
            query: { last: pageTurns, before: from },
          },
        }
      )
      if (!data) throw new Error(errorMessage(error))
      dispatch({
        type: "earlier",
        chatId,
        turns: data.turns ?? [],
        items: data.items ?? [],
        from: data.from || undefined,
      })
    } catch (err) {
      dispatch({ type: "loadingEarlier", loading: false })
      throw err
    }
  }, [env, chatId, from])
  const loadEarlier = useCallback(() => {
    loading.current ??= load().finally(() => {
      loading.current = undefined
    })
    return loading.current
  }, [load])

  const turns = [...state.turns.values()].sort((a, b) => a.seq - b.seq)
  // Items the stream brings for a turn not loaded yet wait for it, so the thread doesn't show
  // them out of their place.
  const turnSeq = new Map(turns.map((t) => [t.id, t.seq]))
  const items = [...state.items.values()]
    .filter(
      (i) => from === undefined || (turnSeq.get(i.turnId) ?? from) >= from
    )
    .sort((a, b) => a.seq - b.seq)
  /** The turns whose items aren't loaded, first to last. */
  const earlier = from === undefined ? [] : turns.filter((t) => t.seq < from)
  return { ...state, items, turns, earlier, loadEarlier }
}

/** Reads a file as base64 for a prompt attachment. */
export function readBase64(file: File): Promise<string> {
  return new Promise((resolve, reject) => {
    const r = new FileReader()
    r.onload = () => {
      const url = String(r.result)
      resolve(url.slice(url.indexOf(",") + 1))
    }
    r.onerror = () => reject(r.error ?? new Error("Could not read the file"))
    r.readAsDataURL(file)
  })
}

/** How many files a turn changed, counting those left off the list. */
export function changeCount(t: ChatTurn) {
  return (t.changes?.files?.length ?? 0) + (t.changes?.more ?? 0)
}
