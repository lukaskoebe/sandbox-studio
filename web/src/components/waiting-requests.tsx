import { useState, type ReactNode } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import { CaretDownIcon } from "@phosphor-icons/react"
import {
  decideEach,
  decisionBody,
  decisionLabel,
  LifetimeToggle,
  refreshDecisions,
  ScopeToggle,
  type DecisionScope,
  type Lifetime,
} from "@/components/approval-decision"
import { Ident } from "@/components/ident"
import { StatusDot } from "@/components/status-dot"
import { Button } from "@/components/ui/button"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import { Spinner } from "@/components/ui/spinner"
import { $api, type Approval, type Sandbox } from "@/lib/api/client"
import { heldFor, useHoldClock } from "@/lib/connection-holds"
import { hostPort } from "@/lib/utils"
import { left as leftTime } from "@/lib/time"

/** What an approval asks to reach. */
export function approvalHost(a: Approval) {
  return a.network ? hostPort(a.network.host, a.network.port) : a.subject
}

export type ConnectionAction = "allow" | "deny" | "dismiss"
type Action = ConnectionAction

/**
 * The answers to one connection or several, the same wherever they're answered (the count on
 * a computer's screen, Connections, a Needs you row of a computer's requests): Ignore refuses
 * them this time and leaves no rule, Deny, and Allow, whose caret allows for another length.
 * Allow and Deny decide for lifetime; many says "all". The caller sends the answer.
 */
export function ConnectionAnswerButtons({
  many = false,
  lifetime = "always",
  sayLifetime = false,
  once = false,
  gaveUp = false,
  primary = true,
  title,
  working,
  disabled = false,
  size = "sm",
  onAnswer,
}: {
  many?: boolean
  /** What Allow and Deny decide for. */
  lifetime?: Lifetime
  /** Whether Allow and Deny say their lifetime, where it can be changed beside them. */
  sayLifetime?: boolean
  /** Whether the caret offers Allow once: the connections are held. */
  once?: boolean
  /** Nothing holds them open any more: Ignore forgets them, and the next attempt asks again. */
  gaveUp?: boolean
  /** Whether Allow is the filled button. */
  primary?: boolean
  /** Who the rules cover and for how long, on Allow and Deny. */
  title?: string
  /** The answer being sent, which shows a spinner. */
  working?: Action
  disabled?: boolean
  size?: "xs" | "sm"
  onAnswer: (action: Action, lifetime?: Lifetime) => void
}) {
  const label = (action: "allow" | "deny") =>
    sayLifetime
      ? decisionLabel(action, lifetime, many)
      : `${action === "allow" ? "Allow" : "Deny"}${many ? " all" : ""}`
  const others = (["always", "hour", "once"] as const).filter(
    (l) => l !== lifetime && (l !== "once" || once)
  )
  const spin = (action: Action) =>
    working === action && (
      <Spinner className={size === "xs" ? "size-3" : undefined} />
    )
  return (
    <>
      <Button
        variant="ghost"
        size={size}
        disabled={disabled}
        title={
          gaveUp
            ? `Forget ${many ? "them" : "it"}; the next attempt asks again`
            : `Refuse ${many ? "them" : "it"} this time without creating ${many ? "rules" : "a rule"}`
        }
        onClick={() => onAnswer("dismiss")}
      >
        {spin("dismiss")}
        {many ? "Ignore all" : "Ignore"}
      </Button>
      <Button
        variant="outline"
        size={size}
        title={title}
        disabled={disabled}
        onClick={() => onAnswer("deny", lifetime)}
      >
        {spin("deny")}
        {label("deny")}
      </Button>
      <span className="inline-flex">
        <Button
          variant={primary ? "default" : "outline"}
          size={size}
          title={title}
          disabled={disabled}
          onClick={() => onAnswer("allow", lifetime)}
          className="rounded-r-none"
        >
          {spin("allow")}
          {label("allow")}
        </Button>
        <DropdownMenu>
          <DropdownMenuTrigger
            render={
              <Button
                variant={primary ? "default" : "outline"}
                size={size}
                aria-label={
                  many ? "Other ways to allow them all" : "Other ways to allow"
                }
                disabled={disabled}
                className={
                  primary
                    ? "h-auto rounded-l-none border-l border-l-primary-foreground/25 px-1.5"
                    : "-ml-px h-auto rounded-l-none px-1.5"
                }
              />
            }
          >
            <CaretDownIcon aria-hidden className="size-3" />
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" className="w-52">
            {others.map((l) => (
              <DropdownMenuItem key={l} onClick={() => onAnswer("allow", l)}>
                {decisionLabel("allow", l, many)}
                {l === "once" && (
                  <span className="text-muted-foreground">, with no rule</span>
                )}
              </DropdownMenuItem>
            ))}
          </DropdownMenuContent>
        </DropdownMenu>
      </span>
    </>
  )
}

/**
 * Answers a sandbox's waiting connections as a rule per host, for the scope and time given: the
 * way a single card's Allow and Deny do, for the host it asked about. Says what failed.
 */
export function useAnswerConnections() {
  const queryClient = useQueryClient()
  const [working, setWorking] = useState<string>()
  async function answer(
    key: string,
    approvals: Approval[],
    action: Action,
    choice: { scope: DecisionScope; lifetime: Lifetime }
  ) {
    setWorking(key)
    const failure = await decideEach(approvals, (a) =>
      action === "dismiss"
        ? { action, scope: choice.scope }
        : decisionBody(a, action, {
            ...choice,
            reach: "browser",
            host: a.network?.host,
          })
    )
    if (failure) {
      toast.error(`Could not ${action} every host`, { description: failure })
    }
    await refreshDecisions(queryClient)
    setWorking(undefined)
  }
  return { working, answer }
}

/** A host and what to do about it, as a row of the Connections list. */
function WaitingRow({
  approval,
  status,
  detail,
  children,
}: {
  approval: Approval
  status: "waiting" | "stopped"
  detail?: string
  children: ReactNode
}) {
  return (
    <li
      data-testid="waiting-request"
      className="flex flex-wrap items-center gap-x-2 gap-y-1 py-1 text-xs"
    >
      <StatusDot
        status={status}
        compact
        label={status === "waiting" ? "held" : "no longer held"}
        className="shrink-0"
      />
      <Ident className="min-w-0 flex-1 basis-40">
        {approvalHost(approval)}
      </Ident>
      {detail && (
        <span className="shrink-0 font-mono text-caption whitespace-nowrap text-muted-foreground tabular-nums">
          {detail}
        </span>
      )}
      <span className="ml-auto flex shrink-0 gap-1.5">{children}</span>
    </li>
  )
}

/** The words for a scope and a time, as the folded Options say them. */
function optionsSummary(
  scope: DecisionScope,
  lifetime: Lifetime,
  owner?: string
) {
  const who =
    scope === "environment"
      ? "every computer"
      : scope === "teammate"
        ? `${owner ?? "the teammate"}'s computers`
        : "only this computer"
  const how =
    lifetime === "hour" ? "1 hour" : lifetime === "once" ? "once" : "always"
  return `Options: ${who}, ${how}`
}

/**
 * What of a sandbox's connections waits for an answer, on top of its Connections list. A
 * connection still held can be answered in time. One that nothing holds open any more has
 * failed for its client, so an answer is for its next attempt.
 */
export function WaitingRequests({
  approvals,
  sandbox,
}: {
  approvals: Approval[]
  sandbox: Sandbox
}) {
  const owner = approvals.at(0)?.teammate
  const [chosenScope, setScope] = useState<DecisionScope>()
  const scope = chosenScope ?? owner?.approvalScope ?? "environment"
  const [lifetime, setLifetime] = useState<Lifetime>("always")
  const [optionsOpen, setOptionsOpen] = useState(false)
  const { working, answer } = useAnswerConnections()
  const now = useHoldClock(approvals)
  const envName = $api
    .useQuery("get", "/api/environments")
    .data?.find((e) => e.id === sandbox.environmentId)?.name
  if (approvals.length === 0) return null

  const held = approvals.filter((a) => heldFor(a, now) !== undefined)
  const gone = approvals.filter((a) => heldFor(a, now) === undefined)
  // "Once" answers only connections that are held, so it does nothing for the ones that aren't.
  const later: Lifetime = lifetime === "once" ? "always" : lifetime
  const busy = working !== undefined
  // Answers for the connections of list under key; a key's answer in flight shows its spinner.
  const answers = (
    key: string,
    list: Approval[],
    more: { many?: boolean; primary?: boolean } = {}
  ) => {
    const holding = !gone.includes(list[0])
    const [k, sending] = working?.split(":") ?? []
    return (
      <ConnectionAnswerButtons
        {...more}
        size="xs"
        sayLifetime
        lifetime={holding ? lifetime : later}
        once={holding}
        gaveUp={!holding}
        working={k === key ? (sending as Action) : undefined}
        disabled={busy}
        onAnswer={(action, l) =>
          void answer(`${key}:${action}`, list, action, {
            scope,
            lifetime: l ?? (holding ? lifetime : later),
          })
        }
      />
    )
  }
  const options = (
    <div className="grid gap-2 pt-1">
      <Button
        variant="ghost"
        size="xs"
        className="justify-self-start px-0 text-muted-foreground"
        aria-expanded={optionsOpen}
        onClick={() => setOptionsOpen(!optionsOpen)}
      >
        {optionsSummary(scope, held.length > 0 ? lifetime : later, owner?.name)}
      </Button>
      {optionsOpen && (
        <>
          <ScopeToggle
            value={scope}
            onChange={setScope}
            sandboxName={sandbox.name}
            owner={owner?.name}
            envName={envName}
          />
          <LifetimeToggle
            value={held.length > 0 ? lifetime : later}
            onChange={setLifetime}
            browser={false}
            once={held.length > 0}
          />
        </>
      )}
    </div>
  )

  return (
    <div className="grid gap-3 px-4 pb-3">
      {held.length > 0 && (
        <section
          aria-label="Needs you"
          data-testid="waiting-held"
          className="rounded-md border bg-card px-3 py-2"
        >
          <div className="flex flex-wrap items-center justify-between gap-2 pb-1">
            <h3 className="section-label text-muted-foreground">
              Needs you · {held.length}
            </h3>
            {held.length > 1 && (
              <span className="flex flex-wrap gap-1.5">
                {answers("held", held, { many: true })}
              </span>
            )}
          </div>
          <ul>
            {held.map((a) => (
              <WaitingRow
                key={a.id}
                approval={a}
                status="waiting"
                detail={leftTime(heldFor(a, now) ?? 0)}
              >
                {answers(a.id, [a], { primary: held.length === 1 })}
              </WaitingRow>
            ))}
          </ul>
          {options}
        </section>
      )}
      {gone.length > 0 && (
        <section
          aria-label="Gave up waiting"
          data-testid="waiting-gone"
          className="rounded-md border px-3 py-2"
        >
          <div className="flex flex-wrap items-center justify-between gap-2 pb-1">
            <h3 className="section-label text-muted-foreground">
              Gave up waiting · {gone.length}
            </h3>
            {gone.length > 1 && (
              <span className="flex flex-wrap gap-1.5">
                {answers("gone", gone, { many: true, primary: false })}
              </span>
            )}
          </div>
          <ul>
            {gone.map((a) => (
              <WaitingRow key={a.id} approval={a} status="stopped">
                {answers(a.id, [a], { primary: false })}
              </WaitingRow>
            ))}
          </ul>
          <p className="pt-1 text-xs text-muted-foreground">
            Nothing holds these open any more. Allow one, then have the client
            try again.
          </p>
          {held.length === 0 && options}
        </section>
      )}
    </div>
  )
}
