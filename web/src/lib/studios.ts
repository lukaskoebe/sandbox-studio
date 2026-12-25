import type { ComponentProps } from "react"
import type { StatusDot } from "@/components/status-dot"
import type { components } from "@/lib/api/schema.gen"

export type Studio = components["schemas"]["Studio"]
type State = Studio["state"]
type EnvironmentSummary = components["schemas"]["EnvironmentSummary"]

/** How the connection to another computer's Studio shows as a dot. */
export function studioDot(state: State): ComponentProps<typeof StatusDot> {
  if (state === "connected") return { status: "running", label: "Connected" }
  if (state === "connecting")
    return { status: "running", label: "Connecting", pulse: true }
  return { status: "failed", label: "Not connected" }
}

/** Why a Studio can't be reached, which Studio says without a full stop. */
export function asSentence(problem: string) {
  return /[.!?…]$/.test(problem) ? problem : `${problem}.`
}

/** What waits and what works in another Studio: null while it isn't connected or can't say. */
export function studioCounts(s: Studio) {
  const envs = s.summary?.environments
  if (!envs) return null
  const sum = (of: (e: EnvironmentSummary) => number) =>
    envs.reduce((n, e) => n + of(e), 0)
  const waits = envs.filter((e) => e.waiting > 0)
  return {
    waiting: sum((e) => e.waiting),
    working: sum((e) => e.working),
    waits,
    /** Whether naming an environment tells the user anything. */
    several: envs.length > 1,
  }
}

/** The page to open there: the Home where most waits, else the one it opens by itself. */
export function studioHome(s: Studio): string | undefined {
  const most = [...(studioCounts(s)?.waits ?? [])].sort(
    (a, b) => b.waiting - a.waiting
  )
  return most.length > 0 ? `/e/${most[0].id}` : undefined
}

/** "2 need you", as Home's own line says it. */
export function needYou(n: number) {
  return `${n} ${n === 1 ? "needs" : "need"} you`
}

export type StudioRequest = components["schemas"]["RequestSummary"]
type There<T> = T & { env: string; envName: string }

/** The teammates of another Studio, of all its environments, those who need you or work first. */
export function studioTeammates(s: Studio) {
  const all = each(s, (e) => e.teammates)
  const rank = (t: (typeof all)[number]) => (t.waiting ? 0 : t.working ? 1 : 2)
  return all
    .map((t, i) => ({ t, i }))
    .sort((a, b) => rank(a.t) - rank(b.t) || a.i - b.i)
    .map(({ t }) => t)
}

/** What waits there, newest first. */
export function studioRequests(s: Studio) {
  return each(s, (e) => e.requests).sort((a, b) => b.at.localeCompare(a.at))
}

/** The threads that changed last there, newest first. */
export function studioThreads(s: Studio) {
  return each(s, (e) => e.threads).sort((a, b) => b.at.localeCompare(a.at))
}

function each<T>(
  s: Studio,
  of: (e: EnvironmentSummary) => T[] | null | undefined
): There<T>[] {
  return (s.summary?.environments ?? []).flatMap((e) =>
    (of(e) ?? []).map((v) => ({ ...v, env: e.id, envName: e.name }))
  )
}

/** Where something of another Studio is, as a list of this one says it: "on nas". */
export function studioPlace(s: Studio, envName: string) {
  return (s.summary?.environments?.length ?? 0) > 1
    ? `${envName} on ${s.name}`
    : `on ${s.name}`
}
