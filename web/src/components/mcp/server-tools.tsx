import { useState } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import { CaretRightIcon, PlayIcon } from "@phosphor-icons/react"
import { ToolViewLine } from "@/components/mcp/call-view"
import { ToolRules } from "@/components/mcp/rules"
import {
  ReadOnlyBadge,
  refreshMcp,
  ToolPolicySwitch,
  TreatAsReadSwitch,
  useSetToolPolicy,
} from "@/components/mcp/tools"
import { TryToolDialog } from "@/components/mcp/try-tool"
import { SuggestionBanner } from "@/components/suggestion"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Spinner } from "@/components/ui/spinner"
import { usePendingSuggestions } from "@/hooks/use-pending-approvals"
import { $api, errorMessage } from "@/lib/api/client"
import {
  callStatusLabels,
  toolDescription,
  toolDestructive,
  toolReadOnly,
  type McpCall,
  type McpServer,
  type McpTool,
} from "@/lib/mcp"
import type { McpRule } from "@/lib/mcp-rules"
import { dated } from "@/lib/time"
import { cn, formatAge } from "@/lib/utils"

const stateOrder: Record<McpTool["state"], number> = {
  changed: 0,
  seen: 1,
  removed: 2,
}

/** The server's tools, sorted as the page lists them: changed first, then by name. */
export function useServerTools(env: string, mcpId: string) {
  const tools = $api.useQuery("get", "/api/environments/{env}/mcp/{id}/tools", {
    params: { path: { env, id: mcpId } },
  })
  const list = [...(tools.data ?? [])].sort(
    (a, b) =>
      stateOrder[a.state] - stateOrder[b.state] || a.name.localeCompare(b.name)
  )
  return {
    tools,
    list,
    listed: list.filter((t) => t.state !== "removed").length,
  }
}

/**
 * The Tools tab of a server's page: each tool as a row with what agents may do with it, its
 * marks, the start of its description, its note and last call, and Try. Details opens the rest:
 * the description in full, Treat as read and the sentence its cards show.
 */
export function ServerTools({
  env,
  server: m,
  calls,
}: {
  env: string
  server: McpServer
  calls: McpCall[] | undefined
}) {
  const { tools, list } = useServerTools(env, m.id)
  const views = $api.useQuery("get", "/api/environments/{env}/mcp/{id}/views", {
    params: { path: { env, id: m.id } },
  })
  const rules = $api.useQuery("get", "/api/environments/{env}/mcp/{id}/rules", {
    params: { path: { env, id: m.id } },
  })
  const setPolicy = useSetToolPolicy()
  const [trying, setTrying] = useState<McpTool>()
  // Policies teammates suggested for this server's tools, in a banner over them.
  const suggestions = usePendingSuggestions()
  const suggested = (suggestions.data ?? []).filter(
    (a) =>
      a.environmentId === env &&
      (a.suggestion?.tool?.mcpId === m.id ||
        a.suggestion?.toolNote?.mcpId === m.id)
  )
  // Each tool's newest call among those loaded.
  const last = new Map<string, McpCall>()
  for (const c of calls ?? []) if (!last.has(c.tool)) last.set(c.tool, c)
  const busy = m.status === "off" || m.installing
  return (
    <section aria-label="Tools" className="grid gap-2">
      <SuggestionBanner approvals={suggested} />
      {tools.isPending ? (
        <Spinner className="mx-auto block" />
      ) : list.length === 0 ? (
        <p className="text-xs text-muted-foreground">
          The server lists no tools.
        </p>
      ) : (
        <ul className="divide-y rounded-(--radius) border bg-card">
          {list.map((t) => {
            const pending =
              setPolicy.isPending &&
              setPolicy.variables.params.path.name === t.name
            return (
              <ToolRow
                key={t.name}
                env={env}
                server={m}
                tool={t}
                policy={
                  (pending ? setPolicy.variables.body.policy : undefined) ??
                  t.policy
                }
                treated={
                  (pending
                    ? setPolicy.variables.body.treatAsRead
                    : undefined) ?? t.treatAsRead
                }
                pending={pending}
                last={last.get(t.name)}
                rules={(rules.data ?? []).filter((r) => r.tool === t.name)}
                view={views.data?.find(
                  (v) => v.tool === t.name && v.hash === t.hash
                )}
                tryDisabled={
                  busy
                    ? m.status === "off"
                      ? "Turn the server on to try its tools"
                      : "It installs now"
                    : undefined
                }
                onPolicy={(body) =>
                  setPolicy.mutate({
                    params: { path: { env, id: m.id, name: t.name } },
                    body,
                  })
                }
                onTry={() => setTrying(t)}
              />
            )
          })}
        </ul>
      )}
      {trying && (
        <TryToolDialog
          key={trying.name}
          env={env}
          mcpId={m.id}
          server={m.title}
          tool={trying}
          open
          onOpenChange={(open) => !open && setTrying(undefined)}
        />
      )}
    </section>
  )
}

const noteSources: Record<NonNullable<McpTool["noteSource"]>, string> = {
  manual: "you wrote it here",
  denial: "kept from a denied call",
  suggestion: "an agent's suggestion you applied",
}

/**
 * A tool's note for agents (docs/mcp.md#notes-on-tools): Studio adds it to the tool's
 * description wherever an agent lists the server's tools. Save sets it; an empty one clears it.
 */
function NoteField({
  env,
  mcpId,
  tool: t,
}: {
  env: string
  mcpId: string
  tool: McpTool
}) {
  const queryClient = useQueryClient()
  const [text, setText] = useState(t.note ?? "")
  const save = $api.useMutation(
    "put",
    "/api/environments/{env}/mcp/{id}/tools/{name}/note",
    {
      onSuccess: (saved) => {
        setText(saved.note ?? "")
        toast.success(
          saved.note
            ? `Saved the note on ${t.name}`
            : `Cleared the note on ${t.name}`
        )
      },
      onSettled: () => refreshMcp(queryClient),
    }
  )
  const id = `tool-note-${t.name}`
  const changed = text.trim() !== (t.note ?? "")
  return (
    <form
      className="grid min-w-0 gap-1.5"
      onSubmit={(e) => {
        e.preventDefault()
        save.mutate({
          params: { path: { env, id: mcpId, name: t.name } },
          body: { note: text.trim() },
        })
      }}
    >
      <label htmlFor={id} className="text-xs font-medium">
        Note for agents
      </label>
      <div className="flex min-w-0 flex-wrap items-center gap-1.5">
        <Input
          id={id}
          className="min-w-0 flex-1 basis-56"
          maxLength={300}
          autoComplete="off"
          placeholder="Such as: always write tickets in English"
          value={text}
          onChange={(e) => setText(e.target.value)}
        />
        <Button
          type="submit"
          size="sm"
          variant="outline"
          disabled={!changed || save.isPending}
        >
          {save.isPending && <Spinner />}
          {text.trim() || !t.note ? "Save" : "Clear"}
        </Button>
      </div>
      {save.isError && (
        <p role="alert" className="text-xs text-destructive">
          {errorMessage(save.error)}
        </p>
      )}
      <p className="text-caption text-muted-foreground">
        Studio adds it to the tool&rsquo;s description for every agent, at most
        300 characters.
        {t.note &&
          t.noteSource &&
          ` This one: ${noteSources[t.noteSource]}${t.noteAt ? `, ${formatAge(t.noteAt)}` : ""}.`}
      </p>
    </form>
  )
}

/** Who made a call, in a few words. */
function caller(c: McpCall) {
  if (c.decidedBy === "you") return "by you"
  if (c.decidedBy === "notify") return "by Studio's notifications"
  return c.sandboxId ? "by a computer" : ""
}

function ToolRow({
  env,
  server: m,
  tool: t,
  policy,
  treated,
  pending,
  last,
  rules,
  view,
  tryDisabled,
  onPolicy,
  onTry,
}: {
  env: string
  server: McpServer
  tool: McpTool
  policy: McpTool["policy"]
  treated: boolean
  pending: boolean
  last?: McpCall
  rules: McpRule[]
  view: Parameters<typeof ToolViewLine>[0]["tv"]
  tryDisabled?: string
  onPolicy: (body: {
    policy?: McpTool["policy"]
    treatAsRead?: boolean
  }) => void
  onTry: () => void
}) {
  const [open, setOpen] = useState(false)
  const removed = t.state === "removed"
  const readOnly = toolReadOnly(t.def)
  const description = toolDescription(t.def)
  const detailsId = `tool-details-${t.name}`
  const lastWho = last ? caller(last) : ""
  return (
    <li
      aria-label={t.name}
      className={cn("grid min-w-0 gap-1.5 px-4 py-3", removed && "opacity-60")}
    >
      <div className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-2">
        <div className="flex min-w-0 flex-1 basis-48 flex-wrap items-center gap-1.5">
          <span className="font-mono text-xs font-medium break-all">
            {t.name}
          </span>
          {readOnly && <ReadOnlyBadge />}
          {toolDestructive(t.def) && (
            <Badge
              variant="outline"
              className="border-destructive/50"
              title="The server marks this tool destructive: it may delete or overwrite data. It's the server's word: Studio can't check it."
            >
              Destructive
            </Badge>
          )}
          {t.state === "changed" && (
            <Badge
              variant="outline"
              className="border-(--st-waiting)"
              title="Its card on Home shows what changed"
            >
              {t.prevDef ? "Changed" : "New"}
            </Badge>
          )}
          {removed && <Badge variant="outline">No longer listed</Badge>}
          {policy === "allow" && t.policyUntil && (
            <Badge
              variant="outline"
              title="Allowed for a time from a call's card; after it, calls are reviewed again"
            >
              Until {dated(t.policyUntil)}
            </Badge>
          )}
          {rules.length > 0 && !removed && (
            <Badge
              variant="outline"
              className={cn(
                rules.some((r) => r.stale) && "border-(--st-waiting)"
              )}
              title={
                rules.some((r) => r.stale)
                  ? "The tool's definition changed since you made them: check them in Details"
                  : "They decide some of its calls by their arguments: see Details"
              }
            >
              {rules.length === 1 ? "1 rule" : `${rules.length} rules`}
            </Badge>
          )}
        </div>
        {!removed && (
          <div className="flex shrink-0 items-center gap-1.5">
            <ToolPolicySwitch
              tool={t.name}
              value={policy}
              disabled={pending}
              onChange={(p) => onPolicy({ policy: p })}
            />
            <Button
              size="sm"
              variant="outline"
              aria-label={`Try ${t.name}`}
              disabled={!!tryDisabled}
              title={tryDisabled ?? "Run it yourself, once"}
              onClick={onTry}
            >
              <PlayIcon />
              Try
            </Button>
          </div>
        )}
      </div>
      <p
        className={cn(
          "text-xs/relaxed break-words whitespace-pre-wrap text-muted-foreground",
          !open && "line-clamp-2"
        )}
      >
        {description || "No description."}
      </p>
      {t.note && !open && (
        <p className="text-xs break-words" data-testid="tool-note">
          <span className="text-muted-foreground">Note for agents: </span>
          {t.note}
        </p>
      )}
      <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 text-caption text-muted-foreground">
        <span>
          {last
            ? `Last call ${formatAge(last.at)}${lastWho ? ` ${lastWho}` : ""}: ${callStatusLabels[last.status]}`
            : "No recent calls"}
        </span>
        <Button
          variant="ghost"
          size="xs"
          aria-expanded={open}
          aria-controls={detailsId}
          onClick={() => setOpen(!open)}
          className="-my-1"
        >
          <CaretRightIcon
            className={cn("transition-transform", open && "rotate-90")}
          />
          Details
        </Button>
      </div>
      {open && (
        <div id={detailsId} className="grid min-w-0 gap-3 pt-1">
          {!removed && (
            <NoteField key={t.note ?? ""} env={env} mcpId={m.id} tool={t} />
          )}
          {!removed && (
            <ToolRules env={env} mcpId={m.id} tool={t} rules={rules} />
          )}
          {!removed && !readOnly && (
            <TreatAsReadSwitch
              tool={t.name}
              checked={treated}
              disabled={pending}
              onChange={(next) => onPolicy({ treatAsRead: next })}
            />
          )}
          <ToolViewLine env={env} mcpId={m.id} tv={view} />
          {(readOnly || removed) && !view && (
            <p className="text-caption text-muted-foreground">
              {removed
                ? "The server no longer lists it: agents can't call it."
                : "The server marks it read-only, so agents may watch it."}
            </p>
          )}
        </div>
      )}
    </li>
  )
}
