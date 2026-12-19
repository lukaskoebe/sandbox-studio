/**
 * Which chats a paired device keeps to read without a connection, and how much of each. The
 * types are the part of the API's that this needs, so that the tests run without the app.
 */
type ChatPart = { id: string; rev: number; updatedAt: string }
type TurnPart = { id: string; seq: number }
type ItemPart = { turnId: string; seq: number }

export type ChatCopy<
  TChat extends ChatPart = ChatPart,
  TTurn extends TurnPart = TurnPart,
  TItem extends ItemPart = ItemPart,
  TQueued = unknown,
> = {
  env: string
  chat: TChat
  turns: TTurn[]
  items: TItem[]
  queued: TQueued[]
  /** The first turn with items; the ones before have only their header. */
  from?: number
  /** When Studio last said the chat is like this. */
  at: number
}

/** How many chats are kept, the last changed first, and how many items of each. */
export const maxChats = 20
export const maxItems = 200
/** A chat's items stop here too, as JSON: a few long outputs shouldn't fill a phone. */
export const maxChatSize = 1_000_000

/** A chat as it is kept: its last items, in order, and the turns' headers. */
export function trimChat<
  TChat extends ChatPart,
  TTurn extends TurnPart,
  TItem extends ItemPart,
  TQueued,
>(
  full: ChatCopy<TChat, TTurn, TItem, TQueued>
): ChatCopy<TChat, TTurn, TItem, TQueued> {
  const sorted = [...full.items].sort((a, b) => a.seq - b.seq)
  let size = 0
  let first = sorted.length
  while (first > 0 && sorted.length - first < maxItems) {
    size += JSON.stringify(sorted[first - 1]).length
    // The last item stays, however long: a chat without any says nothing.
    if (size > maxChatSize && first < sorted.length) break
    first--
  }
  const items = sorted.slice(first)
  if (first === 0) return { ...full, items }
  const seq = full.turns.find((t) => t.id === items[0].turnId)?.seq
  return { ...full, items, from: seq ?? full.from }
}

/** The ids of the chats to keep among those kept and those of a list: the last to change. */
export function newestChats(...lists: ChatPart[][]): Set<string> {
  const at = new Map<string, number>()
  for (const c of lists.flat())
    at.set(c.id, Math.max(at.get(c.id) ?? 0, Date.parse(c.updatedAt) || 0))
  return new Set(
    [...at]
      .sort((a, b) => b[1] - a[1])
      .slice(0, maxChats)
      .map(([id]) => id)
  )
}
