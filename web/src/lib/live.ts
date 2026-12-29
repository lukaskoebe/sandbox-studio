import { isOffline, onConnection, studioSilent } from "@/lib/offline/state"
import { askWait, onWake, SocketCheck, wokeWait } from "@/lib/socket-check"

/**
 * The tab's one socket to Studio (GET /api/live, internal/api/live.go): the change notices of
 * /api/events, and the chats the tab follows, with the events of their streams.
 *
 * Studio speaks HTTP/1.1, on loopback and over remote access, and there a browser keeps six
 * connections to it for all its tabs. An event stream for each tab and one for each chat open
 * in it took them all, and the next chat or request waited for one to close. Browsers keep
 * WebSockets apart from those six, so one socket per tab leaves them to requests.
 *
 * The socket opens while anything listens or follows, and opens again with a growing wait
 * after it drops, at once when the network or the tab comes back.
 */

/** A change notice: what changed, not its new state (internal/events). */
export type Change = {
  topic: string
  environmentId?: string
  id?: string
  teammateId?: string
  sandboxId?: string
}

/** An event of a followed chat, as its stream sends it (GET …/chats/{chat}/stream). */
export type ChatEvent = {
  event: "chat" | "turn" | "item" | "queue"
  rev: number
  data: unknown
}

type Listener = {
  /** The socket opened: notices from here on arrive, and those before may have been missed. */
  open: () => void
  change: (c: Change) => void
}

type Follow = {
  env: string
  chat: string
  /** The rev to follow from, asked each time the socket opens. */
  after: () => number
  event: (e: ChatEvent) => void
  /** The socket is down: events stop until it opens again, which follows the chat again. */
  lost: () => void
  /** Studio ended the follow: the chat is gone (404), or couldn't be read. */
  end: (status: number) => void
}

type Message =
  | { type: "change"; change: Change }
  | ({ type: "chat"; sub: number } & ChatEvent)
  | { type: "end"; sub: number; status: number }
  | { type: "pong" }

/** The longest wait between two tries to open the socket. */
const maxBackoff = 10_000

const listeners = new Set<Listener>()
const follows = new Map<number, Follow>()
let lastSub = 0
let socket: WebSocket | undefined
let open = false
let retry: ReturnType<typeof setTimeout> | undefined
let backoff = 1000
let stopped = false
let waking = false

const check = new SocketCheck(
  () => send({ type: "ping" }),
  () => socket && lost(socket, true)
)

function wanted() {
  return !stopped && (listeners.size > 0 || follows.size > 0)
}

function send(msg: object) {
  if (open) socket?.send(JSON.stringify(msg))
}

function sendFollow(sub: number, f: Follow) {
  send({ type: "follow", sub, env: f.env, chat: f.chat, after: f.after() })
}

function connect() {
  clearTimeout(retry)
  retry = undefined
  if (socket || !wanted()) return
  wakeUp()
  const proto = location.protocol === "https:" ? "wss:" : "ws:"
  const ws = new WebSocket(`${proto}//${location.host}/api/live`)
  socket = ws
  ws.onopen = () => {
    if (socket !== ws) return
    open = true
    check.heard()
    backoff = 1000
    for (const [sub, f] of follows) sendFollow(sub, f)
    for (const l of [...listeners]) l.open()
  }
  ws.onmessage = (e: MessageEvent<string>) => {
    if (socket !== ws) return
    check.heard()
    const msg = JSON.parse(e.data) as Message
    if (msg.type === "pong") return
    if (msg.type === "change") {
      for (const l of [...listeners]) l.change(msg.change)
    } else if (msg.type === "chat") {
      follows.get(msg.sub)?.event(msg)
    } else {
      const f = follows.get(msg.sub)
      follows.delete(msg.sub)
      f?.end(msg.status)
    }
  }
  ws.onclose = () => lost(ws, false)
}

/** The socket ws closed, or says nothing more: the next one follows, at once if again says so. */
function lost(ws: WebSocket, again: boolean) {
  if (socket !== ws) return
  socket = undefined
  check.heard()
  const was = open
  open = false
  if (was) for (const f of [...follows.values()]) f.lost()
  // The browser may take minutes to say that it closed.
  ws.close()
  if (!wanted()) return
  if (again) return connect()
  studioSilent()
  retry = setTimeout(connect, backoff)
  backoff = Math.min(backoff * 2, maxBackoff)
}

/** Closes the socket once nothing needs it, a moment later, so that a remount keeps it. */
function release() {
  setTimeout(() => {
    if (wanted()) return
    clearTimeout(retry)
    retry = undefined
    const ws = socket
    socket = undefined
    open = false
    ws?.close()
  })
}

/**
 * Back online or in view again, a socket waiting to open again opens now, and an open one has to
 * show that it still answers.
 */
function wakeUp() {
  if (waking) return
  waking = true
  const now = () => {
    if (document.visibilityState !== "visible" || retry === undefined) return
    backoff = 1000
    connect()
  }
  onWake(
    () => {
      if (open) check.ask(wokeWait)
      // One that began to open before the page was put away may never.
      else if (socket) lost(socket, true)
      else now()
    },
    () => {
      if (open) check.ask(askWait)
    }
  )
  onConnection(() => {
    if (!isOffline()) now()
  })
}

/** Listens for change notices. Returns what stops listening. */
export function listen(l: Listener): () => void {
  listeners.add(l)
  if (open) l.open()
  else connect()
  return () => {
    listeners.delete(l)
    release()
  }
}

/**
 * Follows a chat: its events from after() on, and again from after() each time the socket
 * opens again. A follow made while the socket is down is lost until it opens. Returns what
 * stops following.
 */
export function followChat(
  env: string,
  chat: string,
  handlers: Omit<Follow, "env" | "chat">
): () => void {
  const sub = ++lastSub
  const f = { env, chat, ...handlers }
  follows.set(sub, f)
  if (open) sendFollow(sub, f)
  else {
    f.lost()
    connect()
  }
  return () => {
    if (!follows.delete(sub)) return
    send({ type: "unfollow", sub })
    release()
  }
}

/** Closes the socket for good, as Studio quits; a reload opens it again. */
export function stopLive() {
  stopped = true
  clearTimeout(retry)
  retry = undefined
  const ws = socket
  socket = undefined
  open = false
  ws?.close()
}
