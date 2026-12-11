import { useState } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import {
  decideEach,
  initialDecision,
  LifetimeToggle,
  refreshDecisions,
  ruleWho,
  ScopeToggle,
  type DecisionScope,
  type Lifetime,
} from "@/components/approval-decision"
import { HoldStatus } from "@/components/hold-status"
import { Ident } from "@/components/ident"
import { errorMessage, fetchClient, type Approval } from "@/lib/api/client"
import { approvalSource } from "@/lib/approval-kinds"
import type { Scan } from "@/lib/approval-groups"
import { isConnection, useHoldClock } from "@/lib/connection-holds"

/**
 * A scan's requests are answered together (docs/network.md#scans): Ignore all is the first
 * choice, the reverse of an ordinary group, since a computer that scans is looking for
 * something it should say. Allow range makes one rule for the scan's network on its port, or
 * for its address on the ports it tried, and Each splits it into a row per request.
 */

/** "Allow range…" for a scan of addresses, "Allow ports…" for one of ports. */
export function scanAllowWord(scan: Scan) {
  return scan.kind === "ports" ? "Allow ports" : "Allow range"
}

/** What one rule for the whole scan covers: "198.18.0.0/24 on port 8080". */
export function scanRuleWhat(scan: Scan) {
  return scan.kind === "ports"
    ? `${scan.host} on ports ${scan.portRange?.from ?? scan.from} to ${scan.portRange?.to ?? scan.to}`
    : `${scan.host} on port ${scan.port}`
}

/** Dismisses every request of the scan: refused this time, with no rule. */
async function ignoreAll(approvals: Approval[]) {
  return decideEach(approvals, (a) => ({
    action: "dismiss",
    scope: initialDecision(a).scope,
  }))
}

/** A scan's row folded: Each, Allow range… (which opens it) and Ignore all. */
export function ScanActions({
  approvals,
  scan,
  onSplit,
  onOpen,
}: {
  approvals: Approval[]
  scan: Scan
  onSplit: () => void
  onOpen: () => void
}) {
  const queryClient = useQueryClient()
  const [working, setWorking] = useState(false)
  async function ignore() {
    setWorking(true)
    const failure = await ignoreAll(approvals)
    if (failure)
      toast.error("Could not ignore the scan", { description: failure })
    await refreshDecisions(queryClient)
    setWorking(false)
  }
  return (
    <>
      <Button size="sm" variant="ghost" onClick={onSplit}>
        Each
      </Button>
      <Button size="sm" variant="outline" onClick={onOpen}>
        {scanAllowWord(scan)}…
      </Button>
      <Button
        size="sm"
        disabled={working}
        title="Refuse the scan's requests this time without creating rules"
        onClick={() => void ignore()}
      >
        {working && <Spinner />}
        Ignore all
      </Button>
    </>
  )
}

/**
 * A scan's row opened: what it tried, and one rule for all of it, for whom and how long the
 * options say. The rule is made from one of its requests with the option range; the others are
 * settled by it.
 */
export function ScanBody({
  approvals,
  scan,
  envName,
  onReview,
}: {
  approvals: Approval[]
  scan: Scan
  envName?: string
  onReview: () => void
}) {
  const queryClient = useQueryClient()
  const first = approvals[0]
  const owner = first.teammate
  const [scope, setScope] = useState<DecisionScope>(
    owner?.approvalScope ?? "environment"
  )
  const [lifetime, setLifetime] = useState<Lifetime>("always")
  const [working, setWorking] = useState<"allow" | "dismiss">()
  const connections = isConnection(first)
  const now = useHoldClock(connections ? approvals : [])
  const who = ruleWho({
    scope,
    reach: "everywhere",
    browser: false,
    sandboxName: first.network?.sandboxName,
    owner: owner?.name,
    envName,
  })

  async function allow() {
    setWorking("allow")
    try {
      const { error } = await fetchClient.POST(
        "/api/environments/{env}/approvals/{id}/decide",
        {
          params: { path: { env: first.environmentId, id: first.id } },
          body: {
            action: "allow",
            scope,
            options: { range: true },
            ...(lifetime === "hour" ? { lifetime: "1h" } : {}),
          },
        }
      )
      if (error)
        toast.error(`Could not ${scanAllowWord(scan).toLowerCase()}`, {
          description: errorMessage(error),
        })
    } catch (e) {
      toast.error(`Could not ${scanAllowWord(scan).toLowerCase()}`, {
        description: errorMessage(e),
      })
    }
    await refreshDecisions(queryClient)
    setWorking(undefined)
  }

  async function ignore() {
    setWorking("dismiss")
    const failure = await ignoreAll(approvals)
    if (failure)
      toast.error("Could not ignore the scan", { description: failure })
    await refreshDecisions(queryClient)
    setWorking(undefined)
  }

  return (
    <div className="grid gap-2" data-testid="scan-body">
      {connections && <HoldStatus approvals={approvals} now={now} />}
      <p className="text-xs/relaxed text-muted-foreground">
        {scan.refused > 0
          ? `${approvals.length} of its requests wait here. ${scan.refused} later ${scan.refused === 1 ? "attempt was" : "attempts were"} refused at once, asking the agent to say what it looks for.`
          : `${approvals.length} of its requests wait here. Studio refuses the next ones at once, asking the agent to say what it looks for.`}
      </p>
      <p className="text-xs">
        One rule for the whole scan: <Ident>{scanRuleWhat(scan)}</Ident>,{" "}
        {lifetime === "hour" ? "for 1 hour" : "lasting"}, for {who}.
      </p>
      <ScopeToggle
        value={scope}
        onChange={setScope}
        sandboxName={approvalSource(first)}
        owner={owner?.name}
        envName={envName}
      />
      <LifetimeToggle
        value={lifetime}
        onChange={setLifetime}
        browser={false}
        once={false}
      />
      <div className="flex flex-wrap items-center gap-1.5">
        <Button variant="ghost" size="xs" onClick={onReview}>
          Each
        </Button>
        <Button
          variant="outline"
          size="sm"
          className="ml-auto"
          disabled={working !== undefined}
          onClick={() => void ignore()}
        >
          {working === "dismiss" && <Spinner />}
          Ignore all
        </Button>
        <Button
          size="sm"
          disabled={working !== undefined}
          onClick={() => void allow()}
        >
          {working === "allow" && <Spinner />}
          {scanAllowWord(scan)}
          {lifetime === "hour" ? " for 1 hour" : ""}
        </Button>
      </div>
    </div>
  )
}
