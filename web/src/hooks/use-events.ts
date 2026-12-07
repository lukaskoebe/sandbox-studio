import { useEffect } from "react"
import { useQueryClient, type QueryClient } from "@tanstack/react-query"
import { studioQuit } from "@/lib/power"

/** The API queries each change topic makes stale. */
const stale: Record<string, string[]> = {
  // A device paired, was revoked or seen from a new address, or remote access changed.
  remote: [
    "/api/remote",
    "/api/remote/devices",
    "/api/remote/log",
    "/api/remote/pairings/{id}",
  ],
  sessions: ["/api/environments/{env}/sessions"],
  approvals: [
    "/api/approvals",
    "/api/environments/{env}/approvals",
    "/api/environments/{env}/approvals/{id}",
    "/api/environments/{env}/lead",
    "/api/environments/{env}/lead/days/{day}",
    "/api/environments/{env}/lead/plans",
    "/api/environments/{env}/lead/plans/{plan}",
    "/api/environments/{env}/lead/orders",
  ],
  // Lead wrote a day or began to, answered a question, changed a plan or a standing order, or its
  // settings changed.
  lead: [
    "/api/environments/{env}/lead",
    "/api/environments/{env}/lead/days/{day}",
    "/api/environments/{env}/lead/days/{day}/asks",
    "/api/environments/{env}/lead/plans",
    "/api/environments/{env}/lead/plans/{plan}",
    "/api/environments/{env}/lead/orders",
  ],
  rules: ["/api/environments/{env}/rules"],
  // An MCP server, its tools, its calls or where it goes changed; a computer may need a restart.
  mcp: [
    "/api/environments/{env}/mcp",
    "/api/environments/{env}/mcp/{id}",
    "/api/environments/{env}/mcp/{id}/tools",
    "/api/environments/{env}/mcp/{id}/calls",
    "/api/environments/{env}/mcp/watches",
    "/api/environments/{env}/mcp/{id}/log",
    "/api/environments/{env}/mcp/{id}/companions/{name}/log",
    "/api/environments/{env}/sandboxes/{id}/mcp",
  ],
  secrets: ["/api/environments/{env}/secrets"],
  // A teammate's soul shows in its proposals' cards, against the instructions as they are now.
  teammates: [
    "/api/environments/{env}/teammates",
    "/api/environments/{env}/providers",
    "/api/approvals",
    "/api/environments/{env}/approvals",
    "/api/environments/{env}/approvals/{id}",
  ],
  tasks: [
    "/api/environments/{env}/teammates/{id}/tasks",
    "/api/environments/{env}/teammates/{id}/heartbeats",
    "/api/environments/{env}/teammates/{id}/task-runs",
    "/api/environments/{env}/teammates/{id}/tasks/{task}/runs",
    "/api/environments/{env}/teammates/{id}/timeline",
  ],
  // A turn that began or ended changes today's day so far. A chat's agent that started or
  // stopped changes whether its computer needs a restart for its MCP servers.
  chats: [
    "/api/environments/{env}/chats",
    "/api/environments/{env}/sandboxes/{id}/mcp",
    "/api/environments/{env}/sessions",
    "/api/environments/{env}/lead",
    "/api/environments/{env}/lead/days/{day}",
    "/api/environments/{env}/sandboxes/{id}/chats",
    "/api/environments/{env}/teammates/{id}/timeline",
  ],
  sandboxes: [
    "/api/environments/{env}/sandboxes",
    "/api/environments/{env}/sessions",
    "/api/environments/{env}/sandboxes/{id}",
    "/api/environments/{env}/sandboxes/{id}/checkpoints",
    "/api/environments/{env}/sandboxes/{id}/checkpoint-schedule",
    "/api/environments/{env}/sandboxes/{id}/lineage",
    "/api/environments/{env}/sandboxes/{id}/merges",
    "/api/environments/{env}/merges/{merge}",
    "/api/environments/{env}/lineage",
    "/api/environments/{env}/sandboxes/{id}/mcp",
  ],
  terminals: [
    "/api/environments/{env}/terminals",
    "/api/environments/{env}/sandboxes/{id}/terminals",
    "/api/environments/{env}/sandboxes/{id}/mcp",
  ],
  // A new step in the action log can come from a run that just started: the status too.
  browser: [
    "/api/environments/{env}/teammates/{teammate}/browser",
    "/api/environments/{env}/teammates/{teammate}/browser/actions",
  ],
  builds: [
    "/api/environments/{env}/builds",
    "/api/environments/{env}/builds/{id}",
    "/api/environments/{env}/builds/{id}/log",
  ],
}

/** The longest wait between two tries to reopen the stream. */
const maxBackoff = 30_000

/**
 * Reads each query that is still on its first read again once that read lands. Invalidating
 * leaves a first read under way to finish rather than start it over (React Query restarts only
 * a query with data), and its answer may be from before the stream opened. Returns what stops
 * the waiting.
 */
function rereadFirstReads(queryClient: QueryClient): () => void {
  const cache = queryClient.getQueryCache()
  const waiting = new Set(
    cache
      .findAll({ fetchStatus: "fetching" })
      .filter((query) => query.state.data === undefined)
  )
  if (waiting.size === 0) return () => {}
  const stop = cache.subscribe(({ type, query }) => {
    if (!waiting.has(query)) return
    if (type !== "removed" && query.state.fetchStatus !== "idle") return
    waiting.delete(query)
    if (type !== "removed")
      void queryClient.invalidateQueries({
        queryKey: query.queryKey,
        exact: true,
      })
    if (waiting.size === 0) stop()
  })
  return stop
}

/**
 * Keeps the API queries current from the server's change stream. Events say what changed,
 * so the affected queries refetch.
 *
 * EventSource retries a dropped connection by itself, but gives up for good after an answer
 * that isn't the stream, such as a 502 while Studio restarts. Then the stream is opened again
 * with a growing wait, and at once when the network or the tab comes back.
 */
export function useEvents() {
  const queryClient = useQueryClient()
  useEffect(() => {
    let source: EventSource | undefined
    let retry: ReturnType<typeof setTimeout> | undefined
    let backoff = 1000
    let closed = false
    let stopRereads = () => {}

    const connect = () => {
      clearTimeout(retry)
      retry = undefined
      source?.close()
      source = new EventSource("/api/events")
      source.onopen = () => {
        backoff = 1000
        // Studio listens for this stream's changes from here on. What was read before, or is
        // still being read, may have missed one in between: at the start a page's first
        // queries race the stream, and a later open follows an error. Those read again.
        void queryClient.invalidateQueries()
        stopRereads()
        stopRereads = rereadFirstReads(queryClient)
      }
      source.onmessage = (msg: MessageEvent<string>) => {
        const change = JSON.parse(msg.data) as { topic: string; id?: string }
        // Studio is quitting, from wherever it was told to: the page says so, and the app
        // closes with it.
        if (change.topic === "studio" && change.id === "quit") {
          closed = true
          source?.close()
          studioQuit()
          return
        }
        for (const path of stale[change.topic] ?? []) {
          queryClient.invalidateQueries({ queryKey: ["get", path] })
        }
      }
      source.onerror = () => {
        if (closed || source?.readyState !== EventSource.CLOSED) return
        retry = setTimeout(connect, backoff)
        backoff = Math.min(backoff * 2, maxBackoff)
      }
    }
    // Back online or in view again: a stream that gave up opens now, not after its wait.
    const wake = () => {
      if (document.visibilityState !== "visible") return
      if (source?.readyState === EventSource.CLOSED) {
        backoff = 1000
        connect()
      }
    }
    connect()
    window.addEventListener("online", wake)
    document.addEventListener("visibilitychange", wake)
    return () => {
      closed = true
      clearTimeout(retry)
      stopRereads()
      source?.close()
      window.removeEventListener("online", wake)
      document.removeEventListener("visibilitychange", wake)
    }
  }, [queryClient])
}
