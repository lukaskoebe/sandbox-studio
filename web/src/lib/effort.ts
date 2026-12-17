import type { components } from "@/lib/api/schema.gen"

/** How long an agent thinks before it answers (docs/teammates.md#thinking-level). */
export type Effort = NonNullable<components["schemas"]["Chat"]["effort"]>

export const effortLabels: Record<Effort, string> = {
  low: "Low",
  medium: "Medium",
  high: "High",
  xhigh: "Extra high",
  max: "Maximum",
}
