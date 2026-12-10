import type { Approval, Terminal } from "@/lib/api/client"
import type { Chat } from "@/lib/chats"

/**
 * A teammate's threads (docs/design/teammate-computer.md): its chats, and its agent working in
 * a terminal with no chat behind it, which Start work's "in a terminal" starts.
 */
export type ThreadStatus =
  "working" | "waiting" | "background" | "terminal" | "done" | "ended"

/**
 * The approvals a chat waits on: its own permission asks, which its page answers. Its
 * computer's other asks, a push or a connection, name no chat: they count on the teammate and
 * wait on its home and Home.
 */
export function chatApprovals(chat: Chat, approvals: Approval[]): Approval[] {
  return approvals.filter((a) => a.chatPermission?.chatId === chat.id)
}

export function chatStatus(chat: Chat, waiting: number): ThreadStatus {
  if (waiting > 0) return "waiting"
  if (chat.state === "running") return "working"
  // Its turn is over and something it started still runs: a job, or a task of its harness.
  if ((chat.background ?? 0) > 0) return "background"
  if (chat.state === "terminal") return "terminal"
  if (chat.state === "orphaned") return "ended"
  return "done"
}

export const statusLabels: Record<ThreadStatus, string> = {
  working: "working",
  waiting: "needs you",
  background: "in the background",
  terminal: "in the terminal",
  done: "done",
  ended: "ended",
}

/**
 * The groups of the teammate's desk, in order (docs/design/agent-work-and-review.md, section 8):
 * the threads an ask holds up, the ones at work, the rest.
 */
export const deskGroups = ["needs", "working", "earlier"] as const
export type DeskGroup = (typeof deskGroups)[number]

export const deskGroupLabels: Record<DeskGroup, string> = {
  needs: "Needs you",
  working: "Working",
  earlier: "Earlier",
}

/** The desk's group for a thread in this state: a chat in the terminal counts as at work. */
export function deskGroup(status: ThreadStatus): DeskGroup {
  if (status === "waiting") return "needs"
  if (status === "working" || status === "background" || status === "terminal")
    return "working"
  return "earlier"
}

/** A teammate's agent in a terminal of one of its computers, with no chat behind it. */
export type AgentTerminal = Terminal & { sandboxId: string }

export function agentTerminals(
  list:
    | readonly { sandboxId: string; terminals?: readonly Terminal[] | null }[]
    | null
    | undefined,
  computers: Set<string>
): AgentTerminal[] {
  return (list ?? []).flatMap(({ sandboxId, terminals }) =>
    computers.has(sandboxId)
      ? (terminals ?? [])
          .filter((t) => t.harness && !t.chat)
          .map((t) => ({ ...t, sandboxId }))
      : []
  )
}

/** How long a finished thread stays among the sidebar's recent ones. */
const recentMs = 24 * 60 * 60 * 1000

/** How many finished threads the sidebar shows under a teammate besides the live ones. */
const recentCount = 2

/**
 * The chats the sidebar lists under a teammate, newest first: every one that runs, waits or is
 * in the terminal, then the two latest others of the last day, and the open one wherever it is.
 */
export function sidebarChats(
  chats: Chat[],
  waiting: (chat: Chat) => number,
  open?: string,
  now = Date.now()
): Chat[] {
  const sorted = [...chats].sort((a, b) =>
    b.updatedAt.localeCompare(a.updatedAt)
  )
  const live = (c: Chat) =>
    c.state === "running" ||
    c.state === "terminal" ||
    (c.background ?? 0) > 0 ||
    waiting(c) > 0
  const recent = sorted
    .filter((c) => !live(c) && now - Date.parse(c.updatedAt) < recentMs)
    .slice(0, recentCount)
  return sorted.filter((c) => live(c) || recent.includes(c) || c.id === open)
}
