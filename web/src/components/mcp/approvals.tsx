import { useState } from "react"
import { Link } from "@tanstack/react-router"
import { toast } from "sonner"
import { DotsThreeIcon, EyeSlashIcon } from "@phosphor-icons/react"
import { useDecideApproval } from "@/components/approval-decision"
import { CodeBlock } from "@/components/chat/markdown"
import {
  ReadOnlyBadge,
  ToolDescription,
  ToolPolicySwitch,
  useSetToolPolicy,
} from "@/components/mcp/tools"
import { textareaClass } from "@/components/memory-dialogs"
import { UnifiedDiff } from "@/components/review-feedback"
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
import { $api, fetchClient, type Approval } from "@/lib/api/client"
import {
  definitionDiff,
  oneLine,
  type CallPayload,
  resultFailed,
  resultText,
  toolDescription,
} from "@/lib/mcp"

const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms))

/**
 * Follows an allowed call until it ends, in a toast: the card leaves the list once decided,
 * and the call runs on in Studio. The result goes to the agent; the toast says how it went.
 */
async function followCall(env: string, id: string, label: string) {
  const toastId = toast.loading(`Running ${label}…`)
  // Studio gives a call 5 minutes, and a minute to connect.
  for (let i = 0; i < 360; i++) {
    await sleep(1000)
    const { data } = await fetchClient
      .GET("/api/environments/{env}/approvals/{id}", {
        params: { path: { env, id } },
      })
      .catch(() => ({ data: undefined }))
    const c = data?.mcpCall
    if (c?.state === "done") {
      const text = resultText(c.result)
      const description = text ? oneLine(text) : undefined
      if (resultFailed(c.result))
        toast.error(`${label} returned an error`, { id: toastId, description })
      else toast.success(`${label} ran`, { id: toastId, description })
      return
    }
    if (c?.state === "failed") {
      toast.error(`${label} failed`, { id: toastId, description: c.error })
      return
    }
  }
  toast(`${label} is still running`, {
    id: toastId,
    description: "Activity shows how it ends.",
  })
}

/** Decides an mcp.call card, and follows an allowed call to its end. */
function useDecideCall(approval: Approval) {
  const decide = useDecideApproval()
  const p = approval.mcpCall
  const send = (
    action: "allow" | "deny" | "dismiss",
    more: { remember?: boolean; note?: string } = {}
  ) =>
    // mutateAsync rather than mutate's onSuccess: the card leaves the list, and unmounts, as
    // soon as the approvals event comes, which can be before the answer does.
    decide
      .mutateAsync({
        params: { path: { env: approval.environmentId, id: approval.id } },
        body: { action, scope: "environment", ...more },
      })
      .then(
        () => {
          if (action === "allow" && p)
            void followCall(approval.environmentId, approval.id, p.tool)
        },
        // useDecideApproval says what went wrong.
        () => undefined
      )
  const busy = (action: string, remember = false) =>
    decide.isPending &&
    decide.variables.body.action === action &&
    !!decide.variables.body.remember === remember
  return { send, busy, pending: decide.isPending }
}

/** Deny and Allow on an mcp.call row, folded: each answers this call only. */
export function McpCallActions({ approval }: { approval: Approval }) {
  const { send, busy, pending } = useDecideCall(approval)
  return (
    <>
      <Button
        size="sm"
        variant="outline"
        title="Deny this call"
        disabled={pending}
        onClick={() => send("deny")}
      >
        {busy("deny") && <Spinner />}
        Deny
      </Button>
      <Button
        size="sm"
        title="Allow this call once"
        disabled={pending}
        onClick={() => send("allow")}
      >
        {busy("allow") && <Spinner />}
        Allow
      </Button>
    </>
  )
}

/** The server, the tool and the computer of a call, as label and value pairs. */
function CallFacts({ p }: { p: CallPayload }) {
  return (
    <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-0.5">
      <dt className="text-muted-foreground">Tool</dt>
      <dd className="flex min-w-0 flex-wrap items-center gap-1.5">
        <span className="font-mono break-all">{p.tool}</span>
        {p.readOnly && <ReadOnlyBadge />}
      </dd>
      <dt className="text-muted-foreground">Server</dt>
      <dd className="min-w-0">
        {p.title}{" "}
        <span className="font-mono text-muted-foreground">{p.mcp}</span>
      </dd>
      <dt className="text-muted-foreground">Computer</dt>
      <dd className="min-w-0 font-mono break-all">{p.computer}</dd>
    </dl>
  )
}

/**
 * Answers an mcp.call card: an agent calls a tool that is at review. It shows the tool, its
 * server and the computer, the tool's description, and the arguments exactly as Allow sends
 * them. Always allow this tool sets it to Allow from now on.
 */
export function McpCallDecision({ approval }: { approval: Approval }) {
  const p = approval.mcpCall
  const { send, busy, pending } = useDecideCall(approval)
  const [note, setNote] = useState("")
  if (!p) return null
  const description = p.description ?? ""
  return (
    <div className="grid min-w-0 gap-2 text-xs">
      <CallFacts p={p} />
      {description && (
        <details className="group/description">
          <summary className="cursor-pointer text-muted-foreground select-none">
            What the tool says it does
          </summary>
          <ToolDescription
            text={description}
            className="mt-1 max-h-60 overflow-y-auto rounded-md bg-muted/50 p-2"
          />
        </details>
      )}
      <div className="grid min-w-0 gap-1">
        <span className="text-muted-foreground">Arguments</span>
        <CodeBlock
          text={JSON.stringify(p.arguments ?? {}, null, 2)}
          className="max-h-60 overflow-y-auto break-all whitespace-pre-wrap"
        />
      </div>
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
              disabled={pending}
              onClick={() => send("dismiss")}
            >
              <EyeSlashIcon />
              <span className="grid">
                Ignore
                <span className="text-caption text-muted-foreground">
                  The agent hears the call wasn't allowed
                </span>
              </span>
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
        <Popover>
          <PopoverTrigger
            render={
              <Button
                variant="outline"
                size="sm"
                className="ml-auto"
                disabled={pending}
              />
            }
          >
            {busy("deny") && <Spinner />}
            Deny…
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
              disabled={pending}
              onClick={() => send("deny", { note: note.trim() || undefined })}
            >
              Deny the call
            </Button>
          </PopoverContent>
        </Popover>
        <Button
          variant="outline"
          size="sm"
          title={`Agents call ${p.tool} without asking from now on`}
          disabled={pending}
          onClick={() => send("allow", { remember: true })}
        >
          {busy("allow", true) && <Spinner />}
          Always allow this tool
        </Button>
        <Button size="sm" disabled={pending} onClick={() => send("allow")}>
          {busy("allow") && <Spinner />}
          Allow once
        </Button>
      </div>
    </div>
  )
}

type ToolChange = NonNullable<
  NonNullable<Approval["mcpTools"]>["added"]
>[number]

/**
 * Answers an mcp.tools card: a server lists new tools, changed ones or fewer. New and changed
 * tools are already listed at review; a changed one shows its definition before and after.
 * Each tool's switch sets what agents may do with it, Done takes note of the change, and Turn
 * all off turns the new and changed ones off.
 */
export function McpToolsDecision({ approval }: { approval: Approval }) {
  const p = approval.mcpTools
  const env = approval.environmentId
  const decide = useDecideApproval()
  const tools = $api.useQuery(
    "get",
    "/api/environments/{env}/mcp/{id}/tools",
    { params: { path: { env, id: p?.mcpId ?? "" } } },
    { enabled: !!p }
  )
  const setPolicy = useSetToolPolicy()
  if (!p) return null
  const added = p.added ?? []
  const changed = p.changed ?? []
  const removed = p.removed ?? []
  const policies = new Map((tools.data ?? []).map((t) => [t.name, t.policy]))
  const send = (action: "allow" | "deny" | "dismiss") =>
    decide.mutate({
      params: { path: { env, id: approval.id } },
      body: { action, scope: "environment" },
    })
  const busy = (action: string) =>
    decide.isPending && decide.variables.body.action === action
  const row = (t: ToolChange, kind: "new" | "changed") => {
    const pending =
      setPolicy.isPending && setPolicy.variables.params.path.name === t.name
    const policy = pending
      ? setPolicy.variables.body.policy
      : (policies.get(t.name) ?? "review")
    return (
      <li
        key={t.name}
        aria-label={t.name}
        className="grid min-w-0 gap-1.5 py-2"
      >
        <div className="flex min-w-0 flex-wrap items-center gap-1.5">
          <span className="font-mono font-medium break-all">{t.name}</span>
          <Badge variant="outline" className="border-(--st-waiting)">
            {kind === "new" ? "New" : "Changed"}
          </Badge>
          {t.readOnly && <ReadOnlyBadge />}
          <ToolPolicySwitch
            tool={t.name}
            value={policy}
            disabled={pending}
            className="ml-auto"
            onChange={(next) =>
              setPolicy.mutate({
                params: { path: { env, id: p.mcpId, name: t.name } },
                body: { policy: next },
              })
            }
          />
        </div>
        {kind === "new" ? (
          <ToolDescription text={toolDescription(t.after)} />
        ) : (
          <UnifiedDiff diff={definitionDiff(t.name, t.before, t.after)} />
        )}
      </li>
    )
  }
  return (
    <div className="grid min-w-0 gap-2 text-xs">
      <p className="text-muted-foreground">
        New and changed tools wait at review until you allow them, so a call to
        one asks you first. Read what each says it does.
      </p>
      <ul className="grid min-w-0 divide-y">
        {added.map((t) => row(t, "new"))}
        {changed.map((t) => row(t, "changed"))}
        {removed.map((t) => (
          <li
            key={t.name}
            aria-label={t.name}
            className="grid min-w-0 gap-1 py-2 opacity-70"
          >
            <div className="flex flex-wrap items-center gap-1.5">
              <span className="font-mono font-medium break-all">{t.name}</span>
              <Badge variant="outline">No longer listed</Badge>
            </div>
            <ToolDescription text={toolDescription(t.before)} />
          </li>
        ))}
      </ul>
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
                  Close it; the tools stay as they are
                </span>
              </span>
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
        <Button
          variant="ghost"
          size="sm"
          className="ml-auto"
          render={
            <Link to="/e/$env/settings/mcp/$id" params={{ env, id: p.mcpId }} />
          }
        >
          All its tools
        </Button>
        {added.length + changed.length > 0 && (
          <Button
            variant="outline"
            size="sm"
            title="Agents no longer see the new and changed tools"
            disabled={decide.isPending}
            onClick={() => send("deny")}
          >
            {busy("deny") && <Spinner />}
            Turn them off
          </Button>
        )}
        <Button
          size="sm"
          title="Take note: each tool keeps what you chose"
          disabled={decide.isPending}
          onClick={() => send("allow")}
        >
          {busy("allow") && <Spinner />}
          Done
        </Button>
      </div>
    </div>
  )
}
