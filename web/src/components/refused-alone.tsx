import { useState } from "react"
import { CaretRightIcon, ProhibitIcon } from "@phosphor-icons/react"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import { decideEach, refreshDecisions } from "@/components/approval-decision"
import { NeedsYouList } from "@/components/needs-you"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import { usePendingRefused } from "@/hooks/use-pending-approvals"
import { $api, type Approval } from "@/lib/api/client"
import { approvalTeammateId, plural } from "@/lib/approval-kinds"
import { cn } from "@/lib/utils"

/**
 * What Studio refused while a teammate worked on its own (docs/approvals.md#nobody-to-ask): one
 * line per teammate, which neither notifies nor counts. Opened, it has the requests as rows,
 * to allow for the next time.
 */
export function RefusedAlone({
  env,
  teammate,
}: {
  env: string
  /** Only this teammate's. */
  teammate?: string
}) {
  const refused = usePendingRefused()
  const mine = (refused.data ?? []).filter((a) => a.environmentId === env)
  const enabled = mine.length > 0
  const path = { params: { path: { env } } }
  const sandboxes = $api.useQuery(
    "get",
    "/api/environments/{env}/sandboxes",
    path,
    { enabled }
  )
  const teammates = $api.useQuery(
    "get",
    "/api/environments/{env}/teammates",
    path,
    { enabled }
  )
  const byOwner = new Map<string, Approval[]>()
  for (const a of mine) {
    const id =
      a.teammate?.id ??
      approvalTeammateId(a) ??
      sandboxes.data?.find((s) => s.id === a.sandboxId)?.teammateId ??
      ""
    if (teammate && id !== teammate) continue
    byOwner.set(id, [...(byOwner.get(id) ?? []), a])
  }
  return [...byOwner].map(([id, approvals]) => (
    <RefusedLine
      key={id}
      name={teammates.data?.find((t) => t.id === id)?.name ?? "A teammate"}
      approvals={approvals}
    />
  ))
}

function RefusedLine({
  name,
  approvals,
}: {
  name: string
  approvals: Approval[]
}) {
  const [open, setOpen] = useState(false)
  const [working, setWorking] = useState(false)
  const queryClient = useQueryClient()
  const dismiss = async () => {
    setWorking(true)
    const failure = await decideEach(approvals, () => ({
      action: "dismiss",
      scope: "environment",
    }))
    setWorking(false)
    refreshDecisions(queryClient)
    if (failure)
      toast.error("Could not dismiss them all", { description: failure })
  }
  return (
    <section
      aria-label={`Refused while ${name} worked on its own`}
      className="grid min-w-0 gap-2"
    >
      <div className="flex min-w-0 items-center gap-2 rounded-(--radius) border px-3 py-1.5 text-xs">
        <button
          type="button"
          aria-expanded={open}
          onClick={() => setOpen(!open)}
          className="flex min-w-0 flex-1 cursor-pointer items-center gap-2 rounded-sm text-left outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          <CaretRightIcon
            className={cn("size-3 shrink-0", open && "rotate-90")}
            aria-hidden
          />
          <ProhibitIcon
            className="size-3.5 shrink-0 text-muted-foreground"
            aria-hidden
          />
          <span className="min-w-0">
            Refused while {name} worked on its own:{" "}
            <span className="font-medium">
              {plural(approvals.length, "request")}
            </span>
          </span>
        </button>
        <Button
          size="xs"
          variant="ghost"
          disabled={working}
          title="Clears them; they stay refused, and a new attempt is recorded again"
          onClick={() => void dismiss()}
        >
          {working && <Spinner />}
          Dismiss
        </Button>
      </div>
      {open && (
        <>
          <p className="px-1 text-xs text-muted-foreground">
            Nothing waits on these. Allow one, and it goes through the next time{" "}
            {name} tries.
          </p>
          <NeedsYouList approvals={approvals} />
        </>
      )}
    </section>
  )
}
