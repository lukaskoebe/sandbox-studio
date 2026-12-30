import { useEffect } from "react"
import {
  useQueryClient,
  type Query,
  type QueryClient,
  type QueryKey,
} from "@tanstack/react-query"
import { listen, stopLive } from "@/lib/live"
import { ask } from "@/lib/offline/connection"
import { studioQuit } from "@/lib/power"
import { onDevice } from "@/lib/remote"

/** The API queries each change topic makes stale. */
const stale: Record<string, string[]> = {
  // A device paired, was revoked or seen from a new address, or remote access changed.
  remote: [
    "/api/remote",
    "/api/remote/unticked",
    "/api/remote/devices",
    "/api/remote/log",
    "/api/remote/pairings/{id}",
  ],
  // Another computer's Studio was added or removed, or its connection changed.
  studios: ["/api/studios"],
  sessions: ["/api/environments/{env}/sessions"],
  approvals: [
    "/api/approvals",
    "/api/environments/{env}/routines",
    "/api/environments/{env}/approvals",
    "/api/environments/{env}/approvals/{id}",
    "/api/environments/{env}/grants",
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
  // The rules, the standing answers they are among, and what an environment does with a
  // request nothing answers, which the environment list carries.
  rules: [
    "/api/environments/{env}/rules",
    "/api/environments/{env}/git-rules",
    "/api/environments/{env}/grants",
    "/api/environments",
  ],
  // An MCP server, its tools, its calls or where it goes changed; a computer may need a restart.
  mcp: [
    "/api/environments/{env}/mcp",
    "/api/environments/{env}/mcp/{id}",
    "/api/environments/{env}/mcp/{id}/tools",
    "/api/environments/{env}/mcp/{id}/calls",
    "/api/environments/{env}/mcp/{id}/views",
    "/api/environments/{env}/mcp/watches",
    "/api/environments/{env}/routines",
    "/api/environments/{env}/mcp/{id}/log",
    "/api/environments/{env}/mcp/{id}/companions/{name}/log",
    "/api/environments/{env}/sandboxes/{id}/mcp",
    "/api/environments/{env}/grants",
  ],
  secrets: ["/api/environments/{env}/secrets"],
  // A message to the channel of "Also tell me in" went or failed.
  notify: ["/api/environments/{env}/notifications/elsewhere"],
  // A teammate's soul shows in its proposals' cards, against the instructions as they are now.
  teammates: [
    "/api/environments/{env}/teammates",
    "/api/environments/{env}/routines",
    "/api/environments/{env}/teammates/{id}/turns",
    "/api/environments/{env}/teammates/{id}/fallback",
    "/api/environments/{env}/providers",
    "/api/approvals",
    "/api/environments/{env}/approvals",
    "/api/environments/{env}/approvals/{id}",
  ],
  tasks: [
    "/api/environments/{env}/teammates/{id}/tasks",
    "/api/environments/{env}/routines",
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
    "/api/environments/{env}/reminders",
    "/api/environments/{env}/routines",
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
    "/api/system/harness-updates",
    "/api/environments/{env}/sandboxes/{id}/mcp",
  ],
  terminals: [
    "/api/environments/{env}/terminals",
    "/api/environments/{env}/sandboxes/{id}/terminals",
    "/api/environments/{env}/sandboxes/{id}/terminals/{name}/pictures",
    "/api/environments/{env}/sandboxes/{id}/sessions",
    "/api/environments/{env}/sandboxes/{id}/mcp",
  ],
  // A new step in the action log can come from a run that just started: the status too.
  browser: [
    "/api/environments/{env}/teammates/{teammate}/browser",
    "/api/environments/{env}/teammates/{teammate}/browser/actions",
  ],
  // A job started or ended, or a chat's harness reported its background tasks.
  jobs: [
    "/api/environments/{env}/chats/{chat}/background",
    "/api/environments/{env}/chats/{chat}/background/{task}/output",
    "/api/environments/{env}/jobs",
    "/api/environments/{env}/jobs/{id}/log",
  ],
  // An app was added, changed or removed, started, stopped or failed; or main of a teammate's
  // Studio repository moved, and with it the pages its apps show.
  apps: [
    "/api/environments/{env}/apps",
    "/api/environments/{env}/apps/{id}",
    "/api/environments/{env}/teammates/{id}/artifact",
    "/api/environments/{env}/teammates/{id}/artifacts",
  ],
  builds: [
    "/api/environments/{env}/builds",
    "/api/environments/{env}/builds/{id}",
    "/api/environments/{env}/builds/{id}/log",
  ],
}

/**
 * Reads the queries that are still on their first read again once that read lands. Invalidating
 * leaves a first read under way to finish rather than start it over (React Query restarts only
 * a query with data), and its answer may be from before what made it stale.
 */
function firstReads(queryClient: QueryClient) {
  const cache = queryClient.getQueryCache()
  const waiting = new Set<Query>()
  const stop = cache.subscribe(({ type, query }) => {
    if (!waiting.has(query)) return
    if (type !== "removed" && query.state.fetchStatus !== "idle") return
    waiting.delete(query)
    if (type !== "removed")
      void queryClient.invalidateQueries({
        queryKey: query.queryKey,
        exact: true,
      })
  })
  return {
    /** Has those under way now read again, all of them or the ones under queryKey. */
    again: (queryKey?: QueryKey) => {
      for (const query of cache.findAll({ queryKey, fetchStatus: "fetching" }))
        if (query.state.data === undefined) waiting.add(query)
    },
    stop,
  }
}

/**
 * Keeps the API queries current from the server's change notices, which come over the tab's
 * socket (lib/live.ts). Notices say what changed, so the affected queries refetch. The socket
 * stays open while the tab is hidden, for the notifications.
 */
export function useEvents() {
  const queryClient = useQueryClient()
  useEffect(() => {
    const reads = firstReads(queryClient)
    const stop = listen({
      open: () => {
        // Studio sends this tab the changes from here on. What was read before, or is still
        // being read, may have missed one in between: at the start a page's first queries
        // race the socket, and a later open follows a drop. Those read again.
        void queryClient.invalidateQueries()
        reads.again()
      },
      change: (change) => {
        // Studio is quitting, from wherever it was told to: the page says so, and the app
        // closes with it.
        if (change.topic === "studio" && change.id === "quit") {
          stopLive()
          studioQuit()
          return
        }
        // How long a device may keep its offline copies is in Studio's word on the device.
        if (change.topic === "remote" && onDevice()) void ask()
        for (const path of stale[change.topic] ?? []) {
          const queryKey = ["get", path]
          void queryClient.invalidateQueries({ queryKey })
          reads.again(queryKey)
        }
      },
    })
    return () => {
      reads.stop()
      stop()
    }
  }, [queryClient])
}
