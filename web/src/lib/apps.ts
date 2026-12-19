import { $api } from "@/lib/api/client"
import type { components } from "@/lib/api/schema.gen"

/**
 * The apps teammates keep for the user (docs/design/apps.md): small tools, each a page of the
 * teammate's Studio repository or a program in its computer.
 */
export type App = components["schemas"]["AppState"]
export type AppChange = components["schemas"]["AppChange"]
export type AppView = components["schemas"]["AppView"]

/** The apps of an environment, or of one teammate. The apps topic says when one changes. */
export function useApps(env: string, teammateId?: string) {
  return $api.useQuery(
    "get",
    "/api/environments/{env}/apps",
    {
      params: {
        path: { env },
        query: teammateId ? { teammateId } : undefined,
      },
    },
    // An app that starts changes fast; the rest is told by events.
    {
      refetchInterval: (q) =>
        q.state.data?.some((a) => a.state === "starting") ? 2000 : 30_000,
    }
  )
}

/** One app, as the list has it or read by itself. */
export function useApp(env: string, id: string) {
  return $api.useQuery(
    "get",
    "/api/environments/{env}/apps/{id}",
    { params: { path: { env, id } } },
    {
      retry: false,
      refetchInterval: (q) =>
        q.state.data?.state === "starting" ? 1000 : 30_000,
    }
  )
}

/** When a served app runs, as its card and its proposal say it. */
export function runsWhen(
  a: { start?: string; idleStop?: number } | undefined
): string {
  if (!a?.start) return ""
  if (a.start === "keep") return "Runs for as long as its computer does"
  return `Starts when you open it, stops ${minutes(a.idleStop ?? 30)} after its last use`
}

function minutes(n: number): string {
  if (n % 60 === 0) return n === 60 ? "an hour" : `${n / 60} hours`
  return n === 1 ? "a minute" : `${n} minutes`
}
