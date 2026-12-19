import { $api, type Approval } from "@/lib/api/client"
import { isSuggestion } from "@/lib/approval-kinds"

const pendingInit = { params: { query: { status: "pending" as const } } }
const polling = { refetchInterval: 15000, refetchIntervalInBackground: true }

const asking = (list: Approval[] | null) =>
  (list ?? []).filter((a) => !isSuggestion(a) && !a.alone)
const refused = (list: Approval[] | null) => (list ?? []).filter((a) => a.alone)
const suggested = (list: Approval[] | null) => (list ?? []).filter(isSuggestion)

/**
 * The pending approvals of every environment, loaded as the approval stack and presence load
 * them, so a page that counts them by sandbox shares the same request. It keeps polling in a
 * tab in the background, which is when a new one should notify.
 *
 * Suggested changes are left out (usePendingSuggestions has them): nobody waits on one, so it
 * neither counts, notifies nor holds up a thread (docs/design/agent-work-and-review.md#7). So is
 * what was refused while a teammate worked on its own (usePendingRefused).
 */
export function usePendingApprovals() {
  return $api.useQuery("get", "/api/approvals", pendingInit, {
    ...polling,
    select: asking,
  })
}

/** The suggested changes that wait, from the same request as usePendingApprovals. */
export function usePendingSuggestions() {
  return $api.useQuery("get", "/api/approvals", pendingInit, {
    ...polling,
    select: suggested,
  })
}

/**
 * What was refused while a teammate worked on its own (docs/approvals.md#nobody-to-ask), from
 * the same request: Home has a line of them.
 */
export function usePendingRefused() {
  return $api.useQuery("get", "/api/approvals", pendingInit, {
    ...polling,
    select: refused,
  })
}
