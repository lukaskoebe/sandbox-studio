import { useSyncExternalStore } from "react"
import { problemTypes } from "@/lib/passkey"

/**
 * A step-up operation Studio refused on a paired device (docs/design/remote-access.md): it
 * needs a passkey check in the last 10 minutes ("step-up"), or the device has no passkey
 * ("no-passkey"). The dialog (components/step-up-dialog.tsx) asks; the API client retries
 * once the check passed.
 */
export type StepUpAsk = {
  kind: "step-up" | "no-passkey"
  detail: string
  /** Ends the ask: true once the check passed. */
  done: (passed: boolean) => void
}

let current: StepUpAsk | null = null
let pending: Promise<boolean> | null = null
const listeners = new Set<() => void>()

function set(next: StepUpAsk | null) {
  current = next
  for (const l of listeners) l()
}

/** Whether an API problem is one the step-up dialog answers. */
export function isStepUpProblem(p: unknown): p is {
  type: string
  detail?: string
} {
  const t = (p as { type?: unknown } | null)?.type
  return t === problemTypes.stepUp || t === problemTypes.noPasskey
}

/**
 * Shows the step-up dialog for a refusal, and answers true once a passkey check passed.
 * Refusals that come in together share one dialog.
 */
export function askStepUp(problem: {
  type: string
  detail?: string
}): Promise<boolean> {
  if (pending) return pending
  pending = new Promise<boolean>((resolve) => {
    set({
      kind: problem.type === problemTypes.noPasskey ? "no-passkey" : "step-up",
      detail: problem.detail ?? "",
      done: (passed) => {
        pending = null
        set(null)
        resolve(passed)
      },
    })
  })
  return pending
}

function subscribe(l: () => void) {
  listeners.add(l)
  return () => listeners.delete(l)
}

/** The refusal the dialog asks about now, if any. */
export function useStepUpAsk(): StepUpAsk | null {
  return useSyncExternalStore(subscribe, () => current)
}
