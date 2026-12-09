import { useState, type ReactNode } from "react"
import { useQueryClient, type QueryClient } from "@tanstack/react-query"
import { useNavigate } from "@tanstack/react-router"
import { toast } from "sonner"
import { heldFor, isConnection, useHoldClock } from "@/lib/connection-holds"
import { CaretDownIcon } from "@phosphor-icons/react"
import { HoldStatus } from "@/components/hold-status"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
import { Input } from "@/components/ui/input"
import { Spinner } from "@/components/ui/spinner"
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group"
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip"
import {
  $api,
  errorMessage,
  fetchClient,
  errorStatus,
  type Approval,
} from "@/lib/api/client"
import type { paths } from "@/lib/api/schema.gen"
import { cn } from "@/lib/utils"
import { stepUpBlocked } from "@/lib/remote"

type DecideBody =
  paths["/api/environments/{env}/approvals/{id}/decide"]["post"]["requestBody"]["content"]["application/json"]

/** Forges whose git also answers over SSH on port 22, where an HTTPS forge does better. */
const sshForgeHosts = new Set([
  "github.com",
  "gitlab.com",
  "codeberg.org",
  "bitbucket.org",
])

/**
 * Git over SSH to a forge's host (git@github.com:…) asks for port 22. Studio's git remote
 * works over HTTPS, with the forge's token, so the card offers that instead: the forge
 * Studio has for the host, or the Add forge dialog for it.
 */
function SSHForgeHint({ approval }: { approval: Approval }) {
  const net = approval.network
  const env = approval.environmentId
  const navigate = useNavigate()
  const forges = $api.useQuery("get", "/api/environments/{env}/forges", {
    params: { path: { env } },
  }).data
  if (!net || net.port !== 22) return null
  const host = net.host.toLowerCase()
  const forge = forges?.find((f) => {
    try {
      return f.kind !== "ssh" && new URL(f.baseUrl).hostname === host
    } catch {
      return false
    }
  })
  if (!forge && !sshForgeHosts.has(host)) return null
  return (
    <div className="grid gap-1.5 rounded-md bg-muted px-2.5 py-2 text-xs/relaxed text-muted-foreground">
      {forge ? (
        <p>
          This is git over SSH. Studio has the forge{" "}
          <span className="text-foreground">{forge.name}</span> for {host}: the
          repository's <span className="font-mono">https://{host}/</span> URL
          goes through Studio's git remote, with no key in the computer.
        </p>
      ) : (
        <>
          <p>
            This is git over SSH. With a forge for {host}, the repository's{" "}
            <span className="font-mono">https://{host}/</span> URL goes through
            Studio's git remote instead, with no key in the computer.
          </p>
          <div>
            <Button
              size="xs"
              variant="outline"
              onClick={() =>
                void navigate({
                  to: "/e/$env/settings/forges",
                  params: { env },
                  search: { add: `https://${host}/` },
                })
              }
            >
              Add forge for {host}
            </Button>
          </div>
        </>
      )}
    </div>
  )
}

/** The host-pattern toggle's value for a rule that names a request's method and path. */
const REQUEST_LEVEL = "request"

/** The ports a request is decided for by default: HTTP and HTTPS together, else the requested port. */
function defaultPorts(port: number) {
  return port === 80 || port === 443 ? "ports 80 and 443" : `port ${port}`
}

/**
 * Refetches what a decision changes: the approvals, and the rules a decision may create. It
 * resolves once the lists are back, so a card stays busy until it leaves them.
 */
export function refreshDecisions(queryClient: QueryClient) {
  return Promise.all([
    queryClient.invalidateQueries({ queryKey: ["get", "/api/approvals"] }),
    queryClient.invalidateQueries({
      queryKey: ["get", "/api/environments/{env}/approvals"],
    }),
    queryClient.invalidateQueries({
      queryKey: ["get", "/api/environments/{env}/rules"],
    }),
  ])
}

/** The level of a host pattern the server suggests: the wildcard of a domain, or the host itself. */
function patternLevel(pattern: string) {
  return pattern.startsWith("*.") ? "wildcard" : "exact"
}

/** Allow, deny or dismiss an approval; refreshes the lists the decision changes. */
export function useDecideApproval() {
  const queryClient = useQueryClient()
  return $api.useMutation(
    "post",
    "/api/environments/{env}/approvals/{id}/decide",
    {
      onSettled: () => refreshDecisions(queryClient),
      onError: (err, vars) => {
        // 409: the approval was already decided; the refetch shows that.
        if (errorStatus(err) === 409) return
        toast.error(`Could not ${vars.body.action} the request`, {
          description: errorMessage(err),
        })
      },
    }
  )
}

/** Who a rule covers: the whole environment, or only the sandbox that asked. */
export type DecisionScope = "environment" | "teammate" | "sandbox"

/**
 * Who a browser request's rule covers: the teammate's browser (the sandbox's, without a
 * teammate), every browser of the environment, or the browsers and the sandboxes.
 */
export type BrowserReach = "browser" | "browsers" | "everywhere"

/**
 * How long a decision lasts: a rule, a rule for an hour, the browser session (browser requests
 * only, without a rule), or this request only.
 */
export type Lifetime = "always" | "hour" | "session" | "once"

/**
 * Whether an approval is a browser's request, which names its method. The one other request that
 * asks is a sandbox's write to a host of the curated list, which is decided like a connection.
 */
export function isBrowserRequest(a: Approval) {
  return !!a.network?.method && !a.network.write
}

/** Where a browser request's decision starts: the teammate's choice of scope, else its browser. */
export function defaultReach(a: Approval): BrowserReach {
  return a.teammate?.approvalScope === "environment" ? "browsers" : "browser"
}

/** The scope a rule gets from a request's choices. */
function scopeOf(
  a: Approval,
  scope: DecisionScope,
  reach: BrowserReach
): DecisionScope {
  if (!isBrowserRequest(a)) return scope
  if (reach !== "browser") return "environment"
  return a.teammate ? "teammate" : "sandbox"
}

/**
 * The decision for an approval: allow or deny, for the lifetime chosen. Always and an hour make
 * a rule for the host pattern and the scope (a browser request's reach). The browser session
 * allows a navigation's site, or another request's host pattern, in the teammate's browser
 * without a rule; denying for it denies once. Once answers the held connections of this request.
 * A rule keeps the note; without one the server writes what was asked, by whom and when.
 */
export function decisionBody(
  a: Approval,
  action: "allow" | "deny",
  choice: {
    lifetime: Lifetime
    scope: DecisionScope
    reach: BrowserReach
    host?: string
    ports?: number[]
    method?: string
    pathPrefix?: string
    note?: string
  }
): DecideBody {
  const scope = scopeOf(a, choice.scope, choice.reach)
  if (
    choice.lifetime === "once" ||
    (choice.lifetime === "session" && action === "deny")
  )
    return { action, lifetime: "once", scope }
  // A navigation to a new site is allowed for its site, which Studio picks when no pattern
  // is named; any other request for the hosts the pattern covers.
  if (choice.lifetime === "session")
    return a.network?.navigation && a.network.site
      ? { action, lifetime: "session", scope }
      : { action, lifetime: "session", host: choice.host, scope }
  return {
    action,
    scope,
    host: choice.host,
    ports: choice.ports,
    method: choice.method,
    pathPrefix: choice.pathPrefix,
    ...(choice.note?.trim() ? { note: choice.note.trim() } : {}),
    ...(isBrowserRequest(a) && choice.reach !== "everywhere"
      ? { browserOnly: true }
      : {}),
    // Studio counts the hour, so every client's hour is the same one.
    ...(choice.lifetime === "hour" ? { lifetime: "1h" } : {}),
  }
}

/**
 * Answers the approvals in turn. A host that an earlier rule of this run already covers answers
 * 409 and is skipped. Gives the first failure, if there is one, and never throws: a request
 * that doesn't get through, as while Studio restarts, is a failure, and the rest still go.
 */
export async function decideEach(
  approvals: Approval[],
  body: (a: Approval) => DecideBody
): Promise<string | undefined> {
  let failure: string | undefined
  for (const a of approvals) {
    try {
      const { error, response } = await fetchClient.POST(
        "/api/environments/{env}/approvals/{id}/decide",
        {
          params: { path: { env: a.environmentId, id: a.id } },
          body: body(a),
        }
      )
      if (error && response.status !== 409) failure ??= errorMessage(error)
    } catch (e) {
      failure ??= errorMessage(e)
    }
  }
  return failure
}

/**
 * What an Allow or Deny decides that its label doesn't say, who the rule covers and for how
 * long, as the line a card shows while its Options are folded. many is for a card of several
 * hosts, which gives each its own rule.
 */
export function ruleSummary({
  lifetime,
  scope,
  reach,
  browser,
  sandboxName,
  owner,
  envName,
  many = false,
}: {
  lifetime: Lifetime
  scope: DecisionScope
  reach: BrowserReach
  browser: boolean
  sandboxName?: string
  owner?: string
  envName?: string
  many?: boolean
}) {
  if (lifetime === "once")
    return many
      ? "Only these requests, with no rule."
      : "Only this request, with no rule."
  if (lifetime === "session")
    return many
      ? "Each host for this browser session, with no lasting rule."
      : "For this browser session, with no lasting rule."
  const who = ruleWho({ scope, reach, browser, sandboxName, owner, envName })
  const rule = lifetime === "hour" ? "a rule for 1 hour" : "a lasting rule"
  return many
    ? `Each host gets ${rule} for ${who}.`
    : `${rule.charAt(0).toUpperCase()}${rule.slice(1)} for ${who}.`
}

/** Who a rule covers, as "Ada's computers" or "every browser in Default". */
export function ruleWho({
  scope,
  reach,
  browser,
  sandboxName,
  owner,
  envName,
}: {
  scope: DecisionScope
  reach: BrowserReach
  browser: boolean
  sandboxName?: string
  owner?: string
  envName?: string
}) {
  const env = envName ?? "this environment"
  if (browser)
    return reach === "browser"
      ? owner
        ? `${owner}'s browser`
        : "this browser"
      : reach === "browsers"
        ? `every browser in ${env}`
        : `every browser and computer in ${env}`
  return scope === "environment"
    ? `every computer in ${env}`
    : scope === "teammate" && owner
      ? `${owner}'s computers`
      : (sandboxName ?? "this computer")
}

/**
 * A scope as a choice, worded as ruleWho words it: "Only shop-v7u7lp", "Ada's computers",
 * "Every computer in Default". Every list of them goes narrowest first.
 */
export function scopeChoice(
  scope: DecisionScope,
  names: { sandboxName?: string; owner?: string; envName?: string }
) {
  const who = ruleWho({ scope, reach: "browser", browser: false, ...names })
  const label = scope === "sandbox" ? `Only ${who}` : who
  return label.charAt(0).toUpperCase() + label.slice(1)
}

/** The label of the allow or deny button for a lifetime, such as "Allow for 1 hour". */
export function decisionLabel(
  action: "allow" | "deny",
  lifetime: Lifetime,
  all = false
) {
  const verb = `${action === "allow" ? "Allow" : "Deny"}${all ? " all" : ""}`
  switch (lifetime) {
    case "hour":
      return `${verb} for 1 hour`
    case "session":
      return action === "allow" ? `${verb} for session` : `${verb} once`
    case "once":
      return `${verb} once`
  }
  return `Always ${verb.toLowerCase()}`
}

/** The scope choice of a network decision: this computer, its teammate's, or every one. */
export function ScopeToggle({
  value,
  onChange,
  sandboxName,
  owner,
  envName,
}: {
  value: DecisionScope
  onChange: (scope: DecisionScope) => void
  sandboxName?: string
  /** The teammate that owns the sandbox, which adds its sandboxes as a scope. */
  owner?: string
  envName?: string
}) {
  const scopes: DecisionScope[] = owner
    ? ["sandbox", "teammate", "environment"]
    : ["sandbox", "environment"]
  return (
    <ToggleGroup
      aria-label="Scope"
      variant="outline"
      value={[value]}
      onValueChange={(v) => {
        const next = scopes.find((s) => s === v[0])
        if (next) onChange(next)
      }}
      className="w-full"
    >
      {scopes.map((s) => {
        const label = scopeChoice(s, { sandboxName, owner, envName })
        return (
          <ToggleGroupItem
            key={s}
            value={s}
            size="sm"
            title={label}
            className="min-w-0 flex-1 shrink"
          >
            <span className="truncate">{label}</span>
          </ToggleGroupItem>
        )
      })}
    </ToggleGroup>
  )
}

/** A labeled row of the Options: what the toggles below it decide. */
function OptionRow({
  label,
  children,
}: {
  label: string
  children: ReactNode
}) {
  return (
    <div className="grid grid-cols-1 gap-1">
      <span className="text-xs text-muted-foreground">{label}</span>
      {children}
    </div>
  )
}

/**
 * Who a browser request's rule covers. The session and once answers make no rule, so the
 * choice is off for them.
 */
export function ReachToggle({
  value,
  onChange,
  owner,
  disabled,
}: {
  value: BrowserReach
  onChange: (reach: BrowserReach) => void
  owner?: string
  disabled?: boolean
}) {
  const items: { value: BrowserReach; label: string; title: string }[] = [
    {
      value: "browser",
      label: owner ? `${owner}'s browser` : "This browser",
      title: "The rule covers what this browser loads",
    },
    {
      value: "browsers",
      label: "All browsers",
      title: "The rule covers what every browser of the environment loads",
    },
    {
      value: "everywhere",
      label: "Browsers and computers",
      title:
        "The rule covers the browsers and the computers' own connections too",
    },
  ]
  return (
    <ToggleGroup
      aria-label="Who"
      variant="outline"
      value={[value]}
      disabled={disabled}
      onValueChange={(v) => {
        const next = items.find((i) => i.value === v[0])
        if (next) onChange(next.value)
      }}
      className="w-full"
    >
      {items.map((i) => (
        <ToggleGroupItem
          key={i.value}
          value={i.value}
          size="sm"
          title={i.title}
          className="min-w-0 flex-1 shrink"
        >
          <span className="truncate">{i.label}</span>
        </ToggleGroupItem>
      ))}
    </ToggleGroup>
  )
}

/** How long a decision lasts. The browser session is offered for browser requests only. */
export function LifetimeToggle({
  value,
  onChange,
  browser,
  once = true,
}: {
  value: Lifetime
  onChange: (lifetime: Lifetime) => void
  browser: boolean
  /** Whether "Once" is a choice: it answers only connections held right now. */
  once?: boolean
}) {
  const items: { value: Lifetime; label: string; title: string }[] = [
    { value: "always", label: "Always", title: "A rule that stays" },
    { value: "hour", label: "1 hour", title: "A rule that expires in an hour" },
    ...(browser
      ? [
          {
            value: "session" as const,
            label: "This session",
            title:
              "Until the browser stops, without a rule; the computers still ask",
          },
        ]
      : []),
    ...(once
      ? [
          {
            value: "once" as const,
            label: "Once",
            title: "Only this request, without a rule; the next one asks again",
          },
        ]
      : []),
  ]
  return (
    <ToggleGroup
      aria-label="For"
      variant="outline"
      value={[value]}
      onValueChange={(v) => {
        const next = items.find((i) => i.value === v[0])
        if (next) onChange(next.value)
      }}
      className="w-full"
    >
      {items.map((i) => (
        <ToggleGroupItem
          key={i.value}
          value={i.value}
          size="sm"
          title={i.title}
          className="min-w-0 flex-1 shrink"
        >
          <span className="truncate">{i.label}</span>
        </ToggleGroupItem>
      ))}
    </ToggleGroup>
  )
}

/**
 * What a network approval's decision starts as, which is what Allow and Deny decide when nothing
 * is changed: the pattern at the level its owner picked last, writes like this one for a write,
 * the owner's scope, and a lasting rule.
 */
export function initialDecision(approval: Approval) {
  const net = approval.network
  const owner = approval.teammate
  // Without patterns from the server, the requested host itself is the one choice.
  const patterns = net?.patterns?.length ? net.patterns : net ? [net.host] : []
  // A paired device may allow the exact host, and a wildcard only after a passkey check
  // (docs/design/remote-access.md).
  const usable = stepUpBlocked()
    ? patterns.filter((p) => !p.includes("*"))
    : patterns
  return {
    patterns,
    pattern:
      usable.find((p) => patternLevel(p) === owner?.patternLevel) ??
      (usable.length > 0 ? usable[0] : (net?.host ?? patterns[0])),
    // A write starts as an allow of writes like it, not of every write to the host. One whose
    // headers name another method could be any method upstream, which an allow of its own
    // method doesn't cover, so it starts at the host.
    requestLevel: !!net?.write && !!net.pathPattern && !net.override,
    // A teammate's sandbox starts with the scope its teammate sets, the environment otherwise.
    scope: owner?.approvalScope ?? "environment",
    reach: defaultReach(approval),
    lifetime: "always" as Lifetime,
  }
}

/**
 * The body of deciding a network approval as it starts (initialDecision), or with another
 * lifetime or scope, as the quick choices of a row in a Needs you list pick.
 */
export function initialDecisionBody(
  approval: Approval,
  action: "allow" | "deny",
  over: {
    lifetime?: Lifetime
    scope?: DecisionScope
    reach?: BrowserReach
  } = {}
) {
  const d = initialDecision(approval)
  const net = approval.network
  return decisionBody(approval, action, {
    lifetime: over.lifetime ?? d.lifetime,
    scope: over.scope ?? d.scope,
    reach: over.reach ?? d.reach,
    host: d.pattern,
    note: "",
    ...(d.requestLevel && net?.method && net.pathPattern
      ? { method: ruleMethod(net), pathPrefix: net.pathPattern }
      : {}),
  })
}

/**
 * The method a request rule names: for a CORS preflight the request it announces, since that
 * rule covers the preflight too, where an OPTIONS rule would leave the request to ask again.
 */
function ruleMethod(net: { method?: string; preflight?: string }) {
  return net.preflight || net.method
}

/**
 * Decides one network approval: the host pattern to allow or deny, who the rule covers and for
 * how long. A sandbox's request picks the scope and the ports; a browser's request picks the
 * browser, every browser, or the browsers and the sandboxes, and can be allowed for the browser
 * session. Allow and Deny say the lifetime they decide for. Compact keeps the pattern and the
 * buttons visible and folds the other choices behind an Options disclosure.
 */
export function ApprovalDecision({
  approval,
  compact = false,
}: {
  approval: Approval
  compact?: boolean
}) {
  const net = approval.network
  const owner = approval.teammate
  const browser = isBrowserRequest(approval)
  const initial = initialDecision(approval)
  const patterns = initial.patterns
  const [pattern, setPattern] = useState(initial.pattern)
  // A browser request can also be allowed by its method and path, such as GET /repos/*.
  const requestPattern =
    net?.method && net.pathPattern
      ? `${ruleMethod(net)} ${net.pathPattern}`
      : undefined
  const [requestLevel, setRequestLevel] = useState(initial.requestLevel)
  const [anyPort, setAnyPort] = useState(false)
  const defaultScope = initial.scope
  const [scope, setScope] = useState<DecisionScope>(defaultScope)
  const [reach, setReach] = useState<BrowserReach>(initial.reach)
  const [picked, setLifetime] = useState<Lifetime>(initial.lifetime)
  // A connection nothing holds open any more can only be answered for its next attempt.
  const connection = isConnection(approval) || !!net?.write
  const now = useHoldClock(connection ? [approval] : [])
  const gaveUp = connection && heldFor(approval, now) === undefined
  const lifetime = gaveUp && picked === "once" ? "always" : picked
  const [note, setNote] = useState("")
  const [optionsOpen, setOptionsOpen] = useState(false)
  const decide = useDecideApproval()
  const envs = $api.useQuery("get", "/api/environments")
  const [chosen, setChosen] = useState<string>()
  const busy = (choice: string) => decide.isPending && chosen === choice
  // A folded choice that differs from the default still shows on the Options button.
  const changed =
    anyPort ||
    lifetime !== "always" ||
    note.trim() !== "" ||
    (browser ? reach !== defaultReach(approval) : scope !== defaultScope)

  const act = (choice: "allow" | "deny" | "dismiss") => {
    setChosen(choice)
    const params = {
      params: { path: { env: approval.environmentId, id: approval.id } },
    }
    if (choice === "dismiss")
      return decide.mutate({ ...params, body: { action: choice, scope } })
    decide.mutate({
      ...params,
      body: decisionBody(approval, choice, {
        lifetime,
        scope,
        reach,
        host: pattern,
        ports: anyPort ? [] : undefined,
        note,
        ...(requestLevel && net?.method && net.pathPattern
          ? { method: ruleMethod(net), pathPrefix: net.pathPattern }
          : {}),
      }),
    })
  }

  return (
    <div className="grid grid-cols-1 gap-2">
      {connection && <HoldStatus approvals={[approval]} now={now} />}
      <SSHForgeHint approval={approval} />
      {net?.method && (
        <div className="grid gap-0.5 text-xs">
          <p
            className="truncate font-mono"
            title={`${net.preflight || net.method} ${net.path}`}
          >
            {net.preflight || net.method} {net.path}
          </p>
          {net.preflight && (
            <p className="text-muted-foreground">
              The browser asks first whether the page may send it (a CORS
              preflight). Once lets both through.
            </p>
          )}
          {net.initiator && (
            <p className="truncate text-muted-foreground" title={net.initiator}>
              From {net.initiator}
            </p>
          )}
          {net.write && (
            <p className="text-muted-foreground">
              A write. The curated list allows only reads on this host.
            </p>
          )}
        </div>
      )}
      {(patterns.length > 1 || requestPattern) && (
        <ToggleGroup
          aria-label="Host pattern"
          variant="outline"
          value={[requestLevel ? REQUEST_LEVEL : pattern]}
          onValueChange={(v) => {
            if (v[0] === REQUEST_LEVEL) setRequestLevel(true)
            else if (v[0]) {
              setPattern(v[0])
              setRequestLevel(false)
            }
          }}
          className="w-full"
        >
          {patterns.map((p) => (
            <ToggleGroupItem
              key={p}
              value={p}
              size="sm"
              title={p}
              className="min-w-0 flex-1 shrink font-mono"
            >
              <span className="truncate">{p}</span>
            </ToggleGroupItem>
          ))}
          {requestPattern && (
            <ToggleGroupItem
              value={REQUEST_LEVEL}
              size="sm"
              title={`Only ${requestPattern} requests`}
              className="min-w-0 flex-1 shrink font-mono"
            >
              <span className="truncate">{requestPattern}</span>
            </ToggleGroupItem>
          )}
        </ToggleGroup>
      )}
      {compact && !optionsOpen && (
        <p className="text-caption text-muted-foreground">
          {ruleSummary({
            lifetime,
            scope,
            reach,
            browser,
            sandboxName: net?.sandboxName,
            owner: owner?.name,
            envName: envs.data?.find((e) => e.id === approval.environmentId)
              ?.name,
          })}
        </p>
      )}
      {(!compact || optionsOpen) && (
        <>
          {browser ? (
            <OptionRow label="Who">
              <ReachToggle
                value={reach}
                onChange={setReach}
                owner={owner?.name}
                disabled={lifetime === "session" || lifetime === "once"}
              />
            </OptionRow>
          ) : (
            <>
              <label className="flex items-center gap-2 text-xs">
                <Checkbox checked={anyPort} onCheckedChange={setAnyPort} />
                Any port
                {!anyPort && net && (
                  <span className="ml-auto text-muted-foreground">
                    Default: {defaultPorts(net.port)}
                  </span>
                )}
              </label>
              <OptionRow label="Who">
                <ScopeToggle
                  value={scope}
                  onChange={setScope}
                  sandboxName={net?.sandboxName}
                  owner={owner?.name}
                  envName={
                    envs.data?.find((e) => e.id === approval.environmentId)
                      ?.name
                  }
                />
              </OptionRow>
            </>
          )}
          <OptionRow label="For">
            <LifetimeToggle
              value={lifetime}
              onChange={setLifetime}
              browser={browser}
              once={!gaveUp}
            />
          </OptionRow>
          {browser && lifetime === "session" && (
            <p className="text-xs text-muted-foreground">
              {net?.navigation && net.site
                ? `Allows the site ${net.site} in this browser until it stops.`
                : `Allows ${pattern} in this browser until it stops.`}
            </p>
          )}
          {(lifetime === "always" || lifetime === "hour") && (
            <Input
              aria-label="Why? (saved on the rule)"
              placeholder="Why? (saved on the rule)"
              maxLength={500}
              value={note}
              onChange={(e) => setNote(e.target.value)}
              className="h-7 text-xs"
            />
          )}
        </>
      )}
      <div className="flex flex-wrap items-center justify-end gap-1.5">
        <Tooltip>
          <TooltipTrigger
            render={
              <Button
                variant="ghost"
                size="xs"
                disabled={decide.isPending}
                onClick={() => act("dismiss")}
              />
            }
          >
            {busy("dismiss") && <Spinner className="size-3" />}
            Ignore
          </TooltipTrigger>
          <TooltipContent>
            {gaveUp
              ? "Forget this request; the next attempt asks again"
              : "Refuse this time without creating a rule"}
          </TooltipContent>
        </Tooltip>
        {compact && (
          <Button
            variant="ghost"
            size="xs"
            className="ml-auto"
            aria-expanded={optionsOpen}
            onClick={() => setOptionsOpen(!optionsOpen)}
          >
            Options
            {changed && (
              <span
                className="size-1.5 rounded-full bg-primary"
                title="Changed from the default"
              />
            )}
            <CaretDownIcon
              className={cn(
                "transition-transform",
                optionsOpen && "rotate-180"
              )}
            />
          </Button>
        )}
        <Button
          variant="outline"
          size="sm"
          className={cn(!compact && "ml-auto")}
          disabled={decide.isPending}
          onClick={() => act("deny")}
        >
          {busy("deny") && <Spinner />}
          {decisionLabel("deny", lifetime)}
        </Button>
        <Button
          size="sm"
          disabled={decide.isPending}
          onClick={() => act("allow")}
        >
          {busy("allow") && <Spinner />}
          {decisionLabel("allow", lifetime)}
        </Button>
      </div>
    </div>
  )
}
