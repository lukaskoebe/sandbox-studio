import { useState } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { Link } from "@tanstack/react-router"
import { toast } from "sonner"
import {
  ClockIcon,
  DotsThreeIcon,
  EyeSlashIcon,
  PencilSimpleIcon,
} from "@phosphor-icons/react"
import {
  refreshDecisions,
  useDecideApproval,
} from "@/components/approval-decision"
import { CodeBlock } from "@/components/chat/markdown"
import { SchemaForm } from "@/components/schema-form"
import {
  CallSentence,
  OtherDetails,
  useCallView,
} from "@/components/mcp/call-view"
import { RuleDialog } from "@/components/mcp/rules"
import {
  ReadOnlyBadge,
  refreshMcp,
  ToolDescription,
  ToolPolicySwitch,
  useSetToolPolicy,
} from "@/components/mcp/tools"
import { textareaClass } from "@/components/memory-dialogs"
import { UnifiedDiff } from "@/components/review-feedback"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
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
import {
  $api,
  errorMessage,
  errorStatus,
  fetchClient,
  type Approval,
} from "@/lib/api/client"
import { checkValue, diffPatch, isRecord, type PatchOp } from "@/lib/json-patch"
import {
  definitionDiff,
  oneLine,
  type CallPayload,
  resultFailed,
  resultText,
  toolDescription,
} from "@/lib/mcp"
import { suggestConditions, type McpCondition } from "@/lib/mcp-rules"
import { formatBytes } from "@/lib/utils"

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

/**
 * Decides an mcp.call card, and follows an allowed call to its end. sendEdited allows it with
 * the user's changes, as a patch; the server checks them, and says what it refused in
 * editError.
 */
function useDecideCall(approval: Approval) {
  const decide = useDecideApproval()
  const queryClient = useQueryClient()
  const allowEdited = $api.useMutation(
    "post",
    "/api/environments/{env}/approvals/{id}/allow-edited",
    { onSettled: () => refreshDecisions(queryClient) }
  )
  const p = approval.mcpCall
  const path = { env: approval.environmentId, id: approval.id }
  const follow = () => {
    if (p) void followCall(approval.environmentId, approval.id, p.tool)
  }
  const send = (
    action: "allow" | "deny" | "dismiss",
    more: {
      lifetime?: "always" | "1h"
      note?: string
      options?: { keepNote: true } | { rule: McpCondition[] }
    } = {}
  ) =>
    // mutateAsync rather than mutate's onSuccess: the card leaves the list, and unmounts, as
    // soon as the approvals event comes, which can be before the answer does.
    decide
      .mutateAsync({
        params: { path },
        body: { action, scope: "environment", ...more },
      })
      .then(
        () => {
          if (action === "allow") follow()
          if (more.options && "rule" in more.options) {
            toast.success(`Calls of ${p?.tool} like this one run from now on`)
            refreshMcp(queryClient)
          }
        },
        // useDecideApproval says what went wrong.
        () => undefined
      )
  const sendEdited = (patch: PatchOp[], note: string) =>
    allowEdited
      .mutateAsync({
        params: { path },
        body: { patch, note: note.trim() || undefined },
      })
      .then(follow, () => undefined)
  const busy = (action: string, remember = false) =>
    decide.isPending &&
    decide.variables.body.action === action &&
    !!decide.variables.body.lifetime === remember
  // 409: decided meanwhile, which the refetch shows.
  const editError =
    allowEdited.error && errorStatus(allowEdited.error) !== 409
      ? errorMessage(allowEdited.error)
      : undefined
  return {
    send,
    sendEdited,
    busy,
    sendingEdited: allowEdited.isPending,
    editError,
    pending: decide.isPending || allowEdited.isPending,
  }
}

/**
 * The files of the computer a call hands its server (studio mcp put), each opening the copy
 * that the server gets: the one on the computer may have changed since.
 */
function CallFiles({ approval }: { approval: Approval }) {
  const files = approval.mcpCall?.files ?? []
  if (files.length === 0) return null
  const base = `/api/environments/${encodeURIComponent(approval.environmentId)}/approvals/${encodeURIComponent(approval.id)}/files`
  return (
    <section aria-label="Files" className="grid min-w-0 gap-1">
      <span className="text-muted-foreground">Files</span>
      <ul className="grid min-w-0 gap-0.5">
        {files.map((f, i) => (
          <li key={f.path} className="flex min-w-0 items-baseline gap-1.5">
            <a
              href={`${base}/${i}`}
              target="_blank"
              rel="noreferrer"
              className="min-w-0 truncate font-medium underline underline-offset-2"
              title="Open the copy the server gets"
            >
              {f.name}
            </a>
            <span className="shrink-0 text-muted-foreground">
              {formatBytes(f.size)}
            </span>
            <span className="min-w-0 truncate text-muted-foreground">
              from {f.source}
            </span>
          </li>
        ))}
      </ul>
    </section>
  )
}

/**
 * Deny and Allow on an mcp.call row, folded: each answers this call only. A draft waits for
 * the user to fill it in: Open shows its form.
 */
export function McpCallActions({
  approval,
  onOpen,
}: {
  approval: Approval
  onOpen?: () => void
}) {
  const { send, busy, pending } = useDecideCall(approval)
  if (approval.mcpCall?.draft)
    return (
      <>
        <Button
          size="sm"
          variant="outline"
          title="Decline the draft: it doesn't run"
          disabled={pending}
          onClick={() => send("deny")}
        >
          {busy("deny") && <Spinner />}
          Decline
        </Button>
        <Button size="sm" onClick={onOpen}>
          Open
        </Button>
      </>
    )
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

/** The server's hints of what a tool does that a call's card names, each as a chip. */
function HintBadges({ p }: { p: CallPayload }) {
  return (
    <>
      {p.readOnly && <ReadOnlyBadge />}
      {p.destructive && (
        <Badge
          variant="outline"
          className="border-destructive/50 text-destructive"
          title="The server marks this tool destructive: it may delete or overwrite data. It's the server's word: Studio can't check it."
        >
          Destructive
        </Badge>
      )}
      {p.openWorld && (
        <Badge
          variant="outline"
          title="The server marks this tool as reaching outside its own data, such as the web or other people. It's the server's word: Studio can't check it."
        >
          Open world
        </Badge>
      )}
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
        <HintBadges p={p} />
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
 * Answers an mcp.call card: an agent calls a tool that is at review, or drafted a call for the
 * user (studio mcp --draft). It shows the tool, its server and the computer, the tool's
 * description, and the arguments as a form made from the tool's schema, with Raw for them
 * exactly as Allow sends them. Always allow this tool sets it to Allow from now on.
 *
 * When the tool has a view (docs/mcp.md#a-sentence-per-call), a sentence with the call's
 * values says what it does above the arguments it leaves out, Other details; All arguments
 * shows the whole form again, as Edit does, with the sentence following the edit.
 *
 * Edit turns the form editable; Allow with changes sends only what changed, which the server
 * checks against the schema before the call runs, once. A draft opens editable, with Send and
 * Decline. The agent hears what changed, with the note.
 */
export function McpCallDecision({ approval }: { approval: Approval }) {
  const p = approval.mcpCall
  const { send, sendEdited, busy, sendingEdited, editError, pending } =
    useDecideCall(approval)
  const [note, setNote] = useState("")
  const [keepNote, setKeepNote] = useState(false)
  const [editing, setEditing] = useState(!!p?.draft)
  const [edited, setEdited] = useState<unknown>(() => p?.arguments ?? {})
  const [editNote, setEditNote] = useState("")
  const [raw, setRaw] = useState(false)
  const [all, setAll] = useState(false)
  const [ruling, setRuling] = useState(false)
  const env = approval.environmentId
  const tv = useCallView(env, p)
  if (!p) return null
  const draft = !!p.draft
  const who = p.teammate || p.computer
  const description = p.description ?? ""
  const asked = p.arguments ?? {}
  const schema = isRecord(p.schema) ? p.schema : undefined
  const shown = editing ? edited : asked
  const patch = editing ? diffPatch(asked, edited) : []
  const problems = editing ? checkValue(schema, edited) : []
  const changed = patch.length > 0
  const deny = draft ? "Decline" : "Deny"
  const view = tv?.view
  const secretNote = (
    <>
      Not editable here: it looks like a secret. Secrets go in{" "}
      <Link
        to="/e/$env/secrets"
        params={{ env }}
        className="underline underline-offset-2"
      >
        Secrets
      </Link>
      , where the server&rsquo;s settings use them.
    </>
  )
  const whole = !view || editing || all
  const suggested = suggestConditions(asked, schema)
  // A rule that asks wins over what these would set.
  const keeps = !editing && !draft && !p.askedByRule
  return (
    <div className="grid min-w-0 gap-2 text-xs">
      {draft && (
        <div
          role="note"
          className="grid gap-0.5 rounded-md border border-(--st-waiting) bg-muted/40 px-2 py-1.5"
        >
          <p className="font-medium">{who}&rsquo;s draft</p>
          <p className="text-muted-foreground">
            {who} drafted this call for you to fill in or change. Send runs it
            as you leave it; {who} sees your edits and your note.
          </p>
        </div>
      )}
      <CallFacts p={p} />
      {p.askedByRule && (
        <p className="text-muted-foreground">
          One of your rules asks about calls like this one. It&rsquo;s under{" "}
          <Link
            to="/e/$env/settings/mcp/$id"
            params={{ env, id: p.mcpId }}
            className="underline underline-offset-2"
          >
            {p.title}&rsquo;s tools
          </Link>
          .
        </p>
      )}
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
      <CallFiles approval={approval} />
      <section aria-label="Arguments" className="grid min-w-0 gap-1">
        <div className="flex items-center gap-2">
          <span className="text-muted-foreground">Arguments</span>
          {view && !editing && !raw && (
            <Button
              variant="ghost"
              size="xs"
              aria-pressed={all}
              title={
                all
                  ? "Show the ones the sentence leaves out"
                  : "Show every argument in the form"
              }
              onClick={() => setAll(!all)}
            >
              All arguments
            </Button>
          )}
          <Button
            variant="ghost"
            size="xs"
            aria-pressed={raw}
            title={raw ? "Show them as a form" : "Show them as JSON"}
            onClick={() => setRaw(!raw)}
          >
            Raw
          </Button>
        </div>
        {tv?.view && !raw && (
          <CallSentence
            tv={tv}
            view={tv.view}
            tool={p.tool}
            args={shown}
            schema={schema}
            details={
              whole
                ? undefined
                : (rest) => (
                    <OtherDetails
                      rest={rest}
                      tool={p.tool}
                      source={p.title}
                      secretNote={secretNote}
                    />
                  )
            }
          />
        )}
        {raw ? (
          <CodeBlock
            text={JSON.stringify(shown, null, 2)}
            className="max-h-60 overflow-y-auto break-all whitespace-pre-wrap"
          />
        ) : (
          whole && (
            <SchemaForm
              label={`Arguments of ${p.tool}`}
              schema={schema}
              value={shown}
              base={asked}
              onChange={editing ? setEdited : undefined}
              problems={problems}
              source={p.title}
              secretNote={secretNote}
            />
          )
        )}
      </section>
      {editing && changed && (
        <textarea
          aria-label="Note for the agent"
          placeholder={
            draft
              ? "A note with your edits (optional)"
              : "Why you changed it (optional)"
          }
          rows={2}
          maxLength={4000}
          value={editNote}
          onChange={(e) => setEditNote(e.target.value)}
          className={textareaClass}
        />
      )}
      {editing && !draft && (
        <p className="text-muted-foreground">
          The agent hears what you changed. An edited call runs once: the
          tool&rsquo;s policy stays as it is.
        </p>
      )}
      {editError && (
        <p role="alert" className="text-destructive">
          {editError}
        </p>
      )}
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
            {keeps && (
              <DropdownMenuItem
                disabled={pending}
                onClick={() => send("allow", { lifetime: "1h" })}
              >
                <ClockIcon />
                <span className="grid">
                  Allow this tool for 1 hour
                  <span className="text-caption text-muted-foreground">
                    Agents call it without asking until then
                  </span>
                </span>
              </DropdownMenuItem>
            )}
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
            {deny}…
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
            {note.trim() && (
              <label className="flex items-start gap-2 text-xs">
                <Checkbox
                  checked={keepNote && note.trim().length <= 300}
                  disabled={note.trim().length > 300}
                  onCheckedChange={setKeepNote}
                  className="mt-0.5"
                />
                <span className="grid">
                  Keep as a note for this tool
                  <span className="text-caption text-muted-foreground">
                    {note.trim().length > 300
                      ? "A tool's note is at most 300 characters."
                      : `Every agent reads it with ${p.tool}'s description from now on.`}
                  </span>
                </span>
              </label>
            )}
            <Button
              size="sm"
              variant="destructive"
              className="justify-self-end"
              disabled={pending}
              onClick={() => {
                const text = note.trim()
                send("deny", {
                  note: text || undefined,
                  options:
                    keepNote && text && text.length <= 300
                      ? { keepNote: true }
                      : undefined,
                })
              }}
            >
              {draft ? "Decline the draft" : "Deny the call"}
            </Button>
          </PopoverContent>
        </Popover>
        {editing && !draft && (
          <Button
            variant="ghost"
            size="sm"
            disabled={pending}
            onClick={() => {
              setEditing(false)
              setEdited(asked)
            }}
          >
            Cancel
          </Button>
        )}
        {!editing && (
          <Button
            variant="outline"
            size="sm"
            title="Change the arguments before the call runs"
            disabled={pending}
            onClick={() => setEditing(true)}
          >
            <PencilSimpleIcon />
            Edit
          </Button>
        )}
        {keeps && suggested.length > 0 && (
          <Button
            variant="outline"
            size="sm"
            title="Run this call, and let those with arguments like its own through from now on"
            disabled={pending}
            onClick={() => setRuling(true)}
          >
            Always allow calls like this…
          </Button>
        )}
        {!editing && !p.askedByRule && (
          <Button
            variant="outline"
            size="sm"
            title={`Agents call ${p.tool} without asking from now on`}
            disabled={pending}
            onClick={() => send("allow", { lifetime: "always" })}
          >
            {busy("allow", true) && <Spinner />}
            Always allow this tool
          </Button>
        )}
        {!editing && (
          <Button size="sm" disabled={pending} onClick={() => send("allow")}>
            {busy("allow") && <Spinner />}
            Allow once
          </Button>
        )}
        {editing && (
          <Button
            size="sm"
            title={
              problems.length > 0
                ? "Fix the fields marked first"
                : draft
                  ? `Run the call${changed ? " with your changes" : ""}`
                  : changed
                    ? "Run the call once, with your changes"
                    : "Nothing changed yet"
            }
            disabled={pending || problems.length > 0 || (!draft && !changed)}
            onClick={() =>
              changed ? sendEdited(patch, editNote) : send("allow")
            }
          >
            {(sendingEdited || busy("allow")) && <Spinner />}
            {draft ? "Send" : "Allow with changes"}
          </Button>
        )}
      </div>
      {ruling && (
        <RuleDialog
          tool={p.tool}
          schema={schema}
          start={{ effect: "allow", conditions: suggested }}
          fixedEffect
          title={`Always allow calls of ${p.tool} like this`}
          description="Runs this call now, and every later one that fits, without asking you. Check what each argument may be."
          save="Allow and save the rule"
          pending={pending}
          onSave={(_, conditions) =>
            void send("allow", { options: { rule: conditions } })
          }
          onClose={() => setRuling(false)}
        />
      )}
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
    const policy =
      (pending ? setPolicy.variables.body.policy : undefined) ??
      policies.get(t.name) ??
      "review"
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
