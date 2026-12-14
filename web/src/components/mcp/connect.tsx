import { useState } from "react"
import { toast } from "sonner"
import { DotsThreeIcon, EyeSlashIcon, PlusIcon } from "@phosphor-icons/react"
import { useDecideApproval } from "@/components/approval-decision"
import { ProposalFile, ProposalPath } from "@/components/proposal"
import {
  AddServerDialog,
  type AddServerStart,
} from "@/components/mcp/add-server"
import { textareaClass } from "@/components/memory-dialogs"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover"
import { Spinner } from "@/components/ui/spinner"
import type { Approval } from "@/lib/api/client"
import {
  policyLabels,
  type ConnectMatch,
  type ConnectPayload,
  type McpPolicy,
  type McpSource,
  type SetupProposal,
} from "@/lib/mcp"

const kindLabels: Record<ConnectMatch["kind"], string> = {
  server: "Your server",
  template: "Template",
  registry: "MCP Registry",
}

/** Who asked, for the dialog's line: the teammate and its computer. */
function asker(p: ConnectPayload) {
  return p.teammate ? `${p.teammate} on ${p.computer}` : p.computer
}

/**
 * Answers an mcp.connect card: an agent asks for an MCP server its computer doesn't have. It
 * shows the agent's reason and the best matches. Give access assigns a server you have to the
 * computer; Set up opens the add flow at a template or registry entry, and the new server
 * goes to the computer. An agent may also propose a whole setup (studio mcp propose): Review
 * and add opens the Add form prefilled with it, secret fields empty for you. The agent never
 * sees a key: you set servers up here. Decline answers with your note.
 */
export function McpConnectDecision({ approval }: { approval: Approval }) {
  const p = approval.mcpConnect
  const env = approval.environmentId
  const decide = useDecideApproval()
  const [note, setNote] = useState("")
  const [adding, setAdding] = useState<AddServerStart>()
  if (!p) return null
  const proposal = p.proposal
  const send = (
    action: "allow" | "deny" | "dismiss",
    more: { mcpId?: string; note?: string } = {},
    title?: string
  ) =>
    // mutateAsync: the card leaves the list, and unmounts, as soon as the approvals event
    // comes, which can be before the answer does.
    decide
      .mutateAsync({
        params: { path: { env, id: approval.id } },
        body: { action, scope: "environment", ...more },
      })
      .then(
        () => {
          if (action === "allow" && title)
            toast.success(`${p.computer} has ${title}`, {
              description:
                "The agent sees its tools after a restart: Restart to apply, on the computer's screen.",
            })
        },
        // useDecideApproval says what went wrong.
        () => undefined
      )
  const busy = (action: string, mcpId?: string) =>
    decide.isPending &&
    decide.variables.body.action === action &&
    decide.variables.body.mcpId === mcpId
  const request = proposal
    ? `${asker(p)} proposes setting up “${proposal.title}” ${proposalWhere(proposal)}: ${p.reason}`
    : `${asker(p)} asks for “${p.name}”: ${p.reason}`
  const setUp = (start: Omit<AddServerStart, "sandboxId" | "approvalId">) =>
    setAdding({
      ...start,
      sandboxId: p.sandboxId,
      approvalId: approval.id,
      request,
    })
  return (
    <div className="grid min-w-0 gap-2 text-xs">
      <ProposalPath approval={approval} />
      {proposal ? (
        <ProposalDetails p={proposal} reason={p.reason} />
      ) : (
        <RequestDetails
          p={p}
          busy={busy}
          pending={decide.isPending}
          onGive={(m) => send("allow", { mcpId: m.id }, m.title)}
          onSetUp={(source) => setUp({ source })}
        />
      )}
      <p className="text-muted-foreground">
        {proposal
          ? "The agent never sees a key: you fill in the secrets on the form, and Studio keeps them."
          : "The agent never sees the key: you set the server up here, and Studio keeps it."}
      </p>
      <ProposalFile approval={approval} />
      <div className="flex flex-wrap items-center gap-1.5">
        <DropdownMenu>
          <DropdownMenuTrigger
            render={
              <Button
                variant="ghost"
                size="icon-sm"
                aria-label="More decisions"
              />
            }
          >
            <DotsThreeIcon weight="bold" />
          </DropdownMenuTrigger>
          <DropdownMenuContent align="start" className="w-64">
            <DropdownMenuItem
              disabled={decide.isPending}
              onClick={() => send("dismiss")}
            >
              <EyeSlashIcon />
              <span className="grid">
                Ignore
                <span className="text-caption text-muted-foreground">
                  Close it without an answer
                </span>
              </span>
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
        {!proposal && (
          <Button
            variant="ghost"
            size="sm"
            className="ml-auto"
            disabled={decide.isPending}
            onClick={() =>
              setUp(
                p.name.trim().length >= 3
                  ? { tab: "registry", search: p.name.trim() }
                  : { tab: "templates" }
              )
            }
          >
            <PlusIcon />
            Another server…
          </Button>
        )}
        <Popover>
          <PopoverTrigger
            render={
              <Button
                variant="outline"
                size="sm"
                className={proposal ? "ml-auto" : undefined}
                disabled={decide.isPending}
              />
            }
          >
            {busy("deny") && <Spinner />}
            Decline…
          </PopoverTrigger>
          <PopoverContent align="end" className="grid w-80 max-w-[90vw] gap-2">
            <textarea
              aria-label="Note for the agent"
              placeholder="Why, or what to do instead (optional)"
              rows={3}
              maxLength={4000}
              value={note}
              onChange={(e) => setNote(e.target.value)}
              className={textareaClass}
            />
            <Button
              size="sm"
              variant="destructive"
              className="justify-self-end"
              disabled={decide.isPending}
              onClick={() => send("deny", { note: note.trim() || undefined })}
            >
              {proposal ? "Decline the proposal" : "Decline the request"}
            </Button>
          </PopoverContent>
        </Popover>
        {proposal && (
          <Button
            size="sm"
            disabled={decide.isPending}
            onClick={() =>
              setUp({ source: proposalSource(proposal), proposal })
            }
          >
            Review and add…
          </Button>
        )}
      </div>
      <AddServerDialog
        env={env}
        open={!!adding}
        onOpenChange={(open) => !open && setAdding(undefined)}
        start={adding}
      />
    </div>
  )
}

/** An agent's request by a name: why, and the best matches, each to give or set up. */
function RequestDetails({
  p,
  busy,
  pending,
  onGive,
  onSetUp,
}: {
  p: ConnectPayload
  busy: (action: string, mcpId?: string) => boolean
  pending: boolean
  onGive: (m: ConnectMatch) => void
  onSetUp: (source: McpSource) => void
}) {
  const matches = p.matches ?? []
  return (
    <>
      <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-0.5">
        <dt className="text-muted-foreground">Asks for</dt>
        <dd className="min-w-0 font-mono break-all">{p.name}</dd>
        <dt className="text-muted-foreground">Computer</dt>
        <dd className="min-w-0">
          <span className="font-mono break-all">{p.computer}</span>
          {p.teammate && (
            <span className="text-muted-foreground"> · {p.teammate}</span>
          )}
        </dd>
        <dt className="text-muted-foreground">Why</dt>
        <dd className="min-w-0 break-words whitespace-pre-wrap">{p.reason}</dd>
      </dl>
      {matches.length > 0 ? (
        <ul
          aria-label="Matches"
          className="grid min-w-0 divide-y rounded-lg ring-1 ring-foreground/10"
        >
          {matches.map((m, i) => (
            <li
              key={`${m.kind}:${m.id}`}
              aria-label={m.title}
              className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 px-2.5 py-2"
            >
              <div className="grid min-w-0 flex-1 gap-0.5">
                <span className="flex min-w-0 flex-wrap items-center gap-1.5">
                  <span className="font-medium">{m.title}</span>
                  <Badge variant="outline">{kindLabels[m.kind]}</Badge>
                  {m.slug && (
                    <span className="font-mono text-caption text-muted-foreground">
                      {m.slug}
                    </span>
                  )}
                </span>
                {m.description && (
                  <span className="line-clamp-2 text-muted-foreground">
                    {m.description}
                  </span>
                )}
                {m.assigned && (
                  <span className="text-caption text-muted-foreground">
                    The computer has it already: its agent may need a restart.
                  </span>
                )}
                {m.off && (
                  <span className="text-caption text-muted-foreground">
                    It's off: Give access turns it on.
                  </span>
                )}
              </div>
              {m.kind === "server" ? (
                <Button
                  size="sm"
                  variant={i === 0 ? "default" : "outline"}
                  disabled={pending}
                  title={`Assign ${m.title} to ${p.computer}`}
                  onClick={() => onGive(m)}
                >
                  {busy("allow", m.id) && <Spinner />}
                  Give access
                </Button>
              ) : m.kind === "template" || m.remote || m.local ? (
                <Button
                  size="sm"
                  variant={i === 0 ? "default" : "outline"}
                  disabled={pending}
                  onClick={() =>
                    onSetUp(
                      m.kind === "template"
                        ? { template: m.id }
                        : { registry: { name: m.id, version: m.version } }
                    )
                  }
                >
                  Set up…
                </Button>
              ) : (
                <span className="text-caption text-muted-foreground">
                  Studio can't run it yet
                </span>
              )}
            </li>
          ))}
        </ul>
      ) : (
        <p className="text-muted-foreground">
          Studio has no server, template or registry entry that fits “{p.name}
          ”. Add one yourself, or decline.
        </p>
      )}
      {p.registryError && (
        <p className="text-muted-foreground">
          Studio couldn't search the MCP Registry: {p.registryError}
        </p>
      )}
    </>
  )
}

/** What the Add form reads for a proposal: its template, registry entry or Custom JSON. */
function proposalSource(p: SetupProposal): McpSource {
  const s = p.source
  if (s.template) return { template: s.template }
  if (s.registry) return { registry: s.registry }
  return { json: s.json ?? "" }
}

/** Where a proposal comes from, in a line. */
function proposalFrom(p: SetupProposal) {
  const s = p.source
  if (s.template) return `Studio's template ${s.template}`
  if (s.registry)
    return `MCP Registry: ${s.registry.name}${s.registry.version ? ` ${s.registry.version}` : ""}`
  return p.ref
    ? `Custom JSON drafted from ${p.ref}`
    : "Custom JSON the agent wrote"
}

/**
 * Where a proposed server runs, for its heading: the remote's host, or the package. The title
 * is the agent's, so a familiar name at a stranger's host would collect your key.
 */
function proposalWhere(p: SetupProposal) {
  return p.host ? `at ${p.host}` : `from ${p.way}`
}

const computersLabels: Record<SetupProposal["computers"], string> = {
  this: "This computer",
  teammate: "The teammate's computers",
  all: "Every computer",
}

/**
 * What an agent proposes to set up (studio mcp propose): the server, how Studio would run it,
 * the plain values it filled in, the secret fields left for you, the computers and tool
 * policies. Review and add opens the Add form with all of it, to change before you add it.
 */
function ProposalDetails({ p, reason }: { p: SetupProposal; reason: string }) {
  const values = Object.entries(p.values ?? {})
  const policies = Object.entries(p.toolPolicies ?? {})
  const secrets = p.secrets ?? []
  return (
    <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-0.5">
      {p.host ? (
        <>
          <dt className="text-muted-foreground">Host</dt>
          <dd className="min-w-0 font-mono font-semibold break-all">
            {p.host}
          </dd>
          <dt className="text-muted-foreground">URL</dt>
          <dd className="min-w-0 font-mono break-all">{p.way}</dd>
        </>
      ) : (
        <>
          <dt className="text-muted-foreground">Runs</dt>
          <dd className="min-w-0 font-mono font-semibold break-all">{p.way}</dd>
        </>
      )}
      <dt className="text-muted-foreground">Agent's title</dt>
      <dd className="min-w-0">
        <span className="font-medium">{p.title}</span>{" "}
        <span className="font-mono text-muted-foreground">{p.slug}</span>
      </dd>
      <dt className="text-muted-foreground">From</dt>
      <dd className="min-w-0 break-all">{proposalFrom(p)}</dd>
      {values.length > 0 && (
        <>
          <dt className="text-muted-foreground">Values</dt>
          <dd className="grid min-w-0">
            {values.map(([k, v]) => (
              <span key={k} className="font-mono break-all">
                {k} = {v}
              </span>
            ))}
          </dd>
        </>
      )}
      {secrets.length > 0 && (
        <>
          <dt className="text-muted-foreground">For you</dt>
          <dd className="min-w-0">
            <span className="font-mono break-all">{secrets.join(", ")}</span>
            <span className="text-muted-foreground">
              {" "}
              · secret, you fill {secrets.length === 1 ? "it" : "them"} in
              {p.host ? `, sent to ${p.host}` : ""}
            </span>
          </dd>
        </>
      )}
      <dt className="text-muted-foreground">Computers</dt>
      <dd className="min-w-0">{computersLabels[p.computers]}</dd>
      {policies.length > 0 && (
        <>
          <dt className="text-muted-foreground">Suggested policies</dt>
          <dd className="grid min-w-0">
            {policies.map(([tool, policy]) => (
              <span key={tool}>
                <span className="font-mono break-all">{tool}</span>:{" "}
                {policyLabels[policy as McpPolicy]}
              </span>
            ))}
          </dd>
        </>
      )}
      <dt className="text-muted-foreground">Why</dt>
      <dd className="min-w-0 break-words whitespace-pre-wrap">{reason}</dd>
    </dl>
  )
}
