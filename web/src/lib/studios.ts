import type { ComponentProps } from "react"
import type { StatusDot } from "@/components/status-dot"
import type { components } from "@/lib/api/schema.gen"

type State = components["schemas"]["Studio"]["state"]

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
