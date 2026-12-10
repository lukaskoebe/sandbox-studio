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
import type { ConnectMatch, ConnectPayload } from "@/lib/mcp"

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
 * goes to the computer. The agent never sees a key: you set servers up here. Decline answers
 * with your note.
 */
export function McpConnectDecision({ approval }: { approval: Approval }) {
  const p = approval.mcpConnect
  const env = approval.environmentId
  const decide = useDecideApproval()
  const [note, setNote] = useState("")
  const [adding, setAdding] = useState<AddServerStart>()
  if (!p) return null
  const matches = p.matches ?? []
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
  const request = `${asker(p)} asks for “${p.name}”: ${p.reason}`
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
                  disabled={decide.isPending}
                  title={`Assign ${m.title} to ${p.computer}`}
                  onClick={() => send("allow", { mcpId: m.id }, m.title)}
                >
                  {busy("allow", m.id) && <Spinner />}
                  Give access
                </Button>
              ) : m.kind === "template" || m.remote || m.local ? (
                <Button
                  size="sm"
                  variant={i === 0 ? "default" : "outline"}
                  disabled={decide.isPending}
                  onClick={() =>
                    setUp({
                      source:
                        m.kind === "template"
                          ? { template: m.id }
                          : { registry: { name: m.id, version: m.version } },
                    })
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
      <p className="text-muted-foreground">
        The agent never sees the key: you set the server up here, and Studio
        keeps it.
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
        <Popover>
          <PopoverTrigger
            render={
              <Button variant="outline" size="sm" disabled={decide.isPending} />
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
              Decline the request
            </Button>
          </PopoverContent>
        </Popover>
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
