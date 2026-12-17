import { useState } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { Link } from "@tanstack/react-router"
import { toast } from "sonner"
import { CodeIcon, GaugeIcon } from "@phosphor-icons/react"
import { useDecideApproval } from "@/components/approval-decision"
import { refreshMcp } from "@/components/mcp/tools"
import { textareaClass } from "@/components/memory-dialogs"
import { SectionHeader } from "@/components/section-header"
import { Button } from "@/components/ui/button"
import { Field, FieldDescription, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Spinner } from "@/components/ui/spinner"
import { Switch } from "@/components/ui/switch"
import { $api, errorMessage, type Approval } from "@/lib/api/client"
import { plural } from "@/lib/approval-kinds"
import { thousands, type McpLimits, type McpServer } from "@/lib/mcp"

type Action = "allow" | "deny" | "dismiss"

/** Answers a card once, for the computer that asked: scripting and limit cards have no scope. */
function useAnswer(approval: Approval) {
  const decide = useDecideApproval()
  const send = (action: Action, note?: string) =>
    decide.mutate({
      params: { path: { env: approval.environmentId, id: approval.id } },
      body: { action, scope: "environment", ...(note ? { note } : {}) },
    })
  const busy = (action: Action) =>
    decide.isPending && decide.variables.body.action === action
  return { send, busy, pending: decide.isPending }
}

/** Who asked, as the cards name them: the teammate and its computer. */
function who(p: { computer: string; teammate?: string }) {
  return p.teammate ? `${p.teammate} on ${p.computer}` : p.computer
}

function ServerLink({
  env,
  id,
  title,
  slug,
}: {
  env: string
  id: string
  title: string
  slug: string
}) {
  return (
    <Link
      to="/e/$env/settings/mcp/$id"
      params={{ env, id }}
      className="underline-offset-4 hover:underline"
    >
      {title} <span className="font-mono text-muted-foreground">{slug}</span>
    </Link>
  )
}

/** The words of a daily-limit card's buttons. */
function limitWords(max: number) {
  return { allow: `Allow ${thousands(max)} more today`, deny: "Not today" }
}

/**
 * The list's buttons for the scripting and daily-limit cards, folded: Not now / Allow
 * CLI usage, and Not today / Allow more, which the opened card says in full. Both answer for
 * the computer that asked.
 */
export function McpScriptActions({ approval }: { approval: Approval }) {
  const { send, busy, pending } = useAnswer(approval)
  const words =
    approval.kind === "mcp.limit"
      ? { allow: "Allow more", deny: "Not today" }
      : { allow: "Allow CLI usage", deny: "Not now" }
  return (
    <>
      <Button
        size="sm"
        variant="outline"
        disabled={pending}
        onClick={() => send("deny")}
      >
        {busy("deny") && <Spinner />}
        {words.deny}
      </Button>
      <Button size="sm" disabled={pending} onClick={() => send("allow")}>
        {busy("allow") && <Spinner />}
        {words.allow}
      </Button>
    </>
  )
}

/** What Allow does to the limits: "30 → 120 reads a minute, 5 → 20 writes, …". */
function limitsChange(now: McpLimits, on: McpLimits) {
  const step = (a: number, b: number) =>
    a === b ? thousands(b) : `${thousands(a)} → ${thousands(b)}`
  const noun = (n: number, word: string) => (n === 1 ? word : `${word}s`)
  return [
    `${step(now.reads, on.reads)} ${noun(on.reads, "read")} a minute`,
    `${step(now.writes, on.writes)} ${noun(on.writes, "write")}`,
    `${step(now.day, on.day)} ${noun(on.day, "call")} a day`,
  ].join(", ")
}

/**
 * Answers an mcp.scripting card: an agent ran a `studio mcp` command or a watch for a server
 * whose Scripting is off. Allow turns Scripting on for the server, for every computer it has,
 * with its higher limits, which the card names; Not now refuses, with an optional note the
 * agent reads, and the computer doesn't ask again for an hour.
 */
export function McpScriptingDecision({ approval }: { approval: Approval }) {
  const p = approval.mcpScripting
  const { send, busy, pending } = useAnswer(approval)
  const [note, setNote] = useState("")
  if (!p) return null
  return (
    <div className="grid min-w-0 gap-2 text-xs">
      <p className="text-muted-foreground">
        <span className="text-foreground">{who(p)}</span>{" "}
        {p.what === "watch" ? "wants to watch" : "wants to call"}{" "}
        {p.tool ? (
          <>
            <span className="font-mono text-foreground">{p.tool}</span> of{" "}
          </>
        ) : null}
        <ServerLink
          env={approval.environmentId}
          id={p.mcpId}
          title={p.title}
          slug={p.mcp}
        />{" "}
        as a <span className="font-mono">studio mcp</span> command. Allowing CLI
        usage lets the agents of every computer that has this server call its
        tools in commands and scripts, and watch them
        {p.limitsNow && p.limitsOn
          ? `, and raises its limits for each: ${limitsChange(p.limitsNow, p.limitsOn)}`
          : ", with higher limits"}
        . Each tool&apos;s Allow, Review or Off still holds.
      </p>
      <textarea
        aria-label="Note for the agent"
        placeholder="Note for the agent (optional), sent with Not now"
        rows={2}
        value={note}
        onChange={(e) => setNote(e.target.value)}
        className={textareaClass}
      />
      <div className="flex flex-wrap items-center justify-end gap-1.5">
        <Button
          size="sm"
          variant="outline"
          disabled={pending}
          onClick={() => send("deny", note.trim())}
        >
          {busy("deny") && <Spinner />}
          Not now
        </Button>
        <Button size="sm" disabled={pending} onClick={() => send("allow")}>
          {busy("allow") && <Spinner />}
          Allow CLI usage
        </Button>
      </div>
    </div>
  )
}

/**
 * Answers an mcp.limit card: a computer made its daily number of calls to a server. While it
 * waits, the computer's calls to that server wait too. Allow gives as many again today; Not
 * today refuses its calls to the server until Studio's next day.
 */
export function McpLimitDecision({ approval }: { approval: Approval }) {
  const p = approval.mcpLimit
  const { send, busy, pending } = useAnswer(approval)
  if (!p) return null
  const words = limitWords(p.max)
  return (
    <div className="grid min-w-0 gap-2 text-xs">
      <p className="text-muted-foreground">
        <span className="text-foreground">{who(p)}</span> made{" "}
        {plural(p.calls ?? p.max, "call")} to{" "}
        <ServerLink
          env={approval.environmentId}
          id={p.mcpId}
          title={p.title}
          slug={p.mcp}
        />{" "}
        today, Studio's daily limit for it. Its calls to the server wait for
        your answer; the other computers' calls go on. The limit is on the
        server's page.
      </p>
      <div className="flex flex-wrap items-center justify-end gap-1.5">
        <Button
          size="sm"
          variant="outline"
          disabled={pending}
          onClick={() => send("deny")}
        >
          {busy("deny") && <Spinner />}
          {words.deny}
        </Button>
        <Button size="sm" disabled={pending} onClick={() => send("allow")}>
          {busy("allow") && <Spinner />}
          {words.allow}
        </Button>
      </div>
    </div>
  )
}

/** A per-minute limit's record, in Activity. */
export function McpLimitedRecord({ approval }: { approval: Approval }) {
  const p = approval.mcpLimit
  if (!p) return null
  return (
    <p className="text-xs text-muted-foreground">
      <span className="text-foreground">{who(p)}</span> went past{" "}
      {plural(p.max, p.limit === "writes" ? "write" : "read")} a minute to{" "}
      <ServerLink
        env={approval.environmentId}
        id={p.mcpId}
        title={p.title}
        slug={p.mcp}
      />
      : Studio refused its calls until the bucket refilled.
    </p>
  )
}

/** A limit as typed: empty or 0 is the default, else a whole number up to max. */
function parseLimit(v: string, max: number): number | undefined {
  const t = v.trim()
  if (t === "") return 0
  const n = Number(t)
  return Number.isInteger(n) && n >= 0 && n <= max ? n : undefined
}

function useSaveServer(server: McpServer) {
  const queryClient = useQueryClient()
  return $api.useMutation("patch", "/api/environments/{env}/mcp/{id}", {
    onSettled: () => refreshMcp(queryClient),
    onError: (err) =>
      toast.error(`Could not change ${server.title}`, {
        description: errorMessage(err),
      }),
  })
}

/**
 * The server's Scripting switch. On, its agents may call its tools as `studio mcp` commands
 * and watch them, with higher limits; off, a command or watch asks the user first. The
 * endpoint itself stays reachable either way, held by the limits.
 */
export function ScriptingSection({
  env,
  server: m,
}: {
  env: string
  server: McpServer
}) {
  const save = useSaveServer(m)
  const on =
    save.isPending && save.variables.body.scripting !== undefined
      ? save.variables.body.scripting
      : m.scripting
  const d = m.scriptingDefaults
  return (
    <section aria-label="CLI usage" className="grid gap-2">
      <SectionHeader title="CLI usage" icon={CodeIcon} />
      <div className="grid gap-2 rounded-(--radius) border bg-card px-4 py-3 text-xs">
        <label className="flex items-center gap-2">
          <Switch
            aria-label="Allow CLI usage"
            checked={on}
            disabled={save.isPending}
            onCheckedChange={(next) =>
              save.mutate({
                params: { path: { env, id: m.id } },
                body: { scripting: next },
              })
            }
          />
          Allow CLI usage
        </label>
        <p className="text-caption text-muted-foreground">
          Its agents can call its tools as{" "}
          <span className="font-mono">studio mcp {m.slug} &lt;tool&gt;</span>{" "}
          commands, also in scripts, and have Studio watch a read tool and wake
          them when its answer changes, with higher limits: {thousands(d.reads)}{" "}
          reads and {thousands(d.writes)} writes a minute, {thousands(d.day)}{" "}
          calls a day. Each tool's Allow, Review or Off still holds. Off, a
          command or watch asks you first, and turning it off ends the server's
          watches. The switch gates the commands and watches only: a program in
          a computer that calls the server's address directly is held by the
          limits, not by this switch.
        </p>
      </div>
    </section>
  )
}

/**
 * The server's own rate limits, per computer: reads and writes a minute and calls a day. An
 * empty field is the default of its Scripting state, which its placeholder shows.
 */
export function LimitsSection({
  env,
  server: m,
}: {
  env: string
  server: McpServer
}) {
  return (
    <section aria-label="Limits" className="grid gap-2">
      <SectionHeader title="Limits" icon={GaugeIcon} />
      <LimitsForm key={JSON.stringify(m.limits)} env={env} server={m} />
    </section>
  )
}

const limitFields = [
  { key: "reads", label: "Reads a minute", max: 10000 },
  { key: "writes", label: "Writes a minute", max: 10000 },
  { key: "day", label: "Calls a day", max: 1000000 },
] as const

type LimitKey = (typeof limitFields)[number]["key"]

function LimitsForm({ env, server: m }: { env: string; server: McpServer }) {
  const save = useSaveServer(m)
  const [draft, setDraft] = useState<Record<LimitKey, string>>(() => ({
    reads: m.limits.reads ? String(m.limits.reads) : "",
    writes: m.limits.writes ? String(m.limits.writes) : "",
    day: m.limits.day ? String(m.limits.day) : "",
  }))
  const parsed = Object.fromEntries(
    limitFields.map((f) => [f.key, parseLimit(draft[f.key], f.max)])
  ) as Record<LimitKey, number | undefined>
  const { reads, writes, day } = parsed
  const valid = reads !== undefined && writes !== undefined && day !== undefined
  const dirty =
    reads !== m.limits.reads ||
    writes !== m.limits.writes ||
    day !== m.limits.day
  const e = m.effectiveLimits
  return (
    <form
      className="grid gap-3 rounded-(--radius) border bg-card px-4 py-3 text-xs"
      onSubmit={(ev) => {
        ev.preventDefault()
        if (!valid || !dirty) return
        save.mutate({
          params: { path: { env, id: m.id } },
          body: { limits: { reads, writes, day } },
        })
      }}
    >
      <div className="grid gap-3 sm:grid-cols-3">
        {limitFields.map((f) => (
          <Field key={f.key}>
            <FieldLabel htmlFor={`mcp-limit-${f.key}`}>{f.label}</FieldLabel>
            <Input
              id={`mcp-limit-${f.key}`}
              inputMode="numeric"
              autoComplete="off"
              placeholder={String(m.limitDefaults[f.key])}
              aria-invalid={parsed[f.key] === undefined || undefined}
              aria-describedby={`mcp-limit-${f.key}-default`}
              value={draft[f.key]}
              onChange={(ev) =>
                setDraft((cur) => ({ ...cur, [f.key]: ev.target.value }))
              }
            />
            <FieldDescription id={`mcp-limit-${f.key}-default`}>
              {draft[f.key].trim() === "" || draft[f.key].trim() === "0"
                ? `Empty: the default, ${thousands(m.limitDefaults[f.key])}`
                : `Default ${thousands(m.limitDefaults[f.key])}`}
            </FieldDescription>
          </Field>
        ))}
      </div>
      <p className="text-caption text-muted-foreground">
        For each computer, now: {thousands(e.reads)} reads a minute (bursts of{" "}
        {e.readBurst}), {thousands(e.writes)} writes a minute (bursts of{" "}
        {e.writeBurst}) and {thousands(e.day)} calls a day. A read is a call of
        a tool that says it only reads; every other call is a write. Past a
        minute's limit a call fails at once and says when to try again; at the
        day's, Studio asks you for more. An empty field takes the default
        {m.scripting ? " with CLI usage on" : " with CLI usage off"}.
      </p>
      {!valid && (
        <p className="text-destructive" role="alert">
          A limit is a whole number: up to 10,000 a minute, 1,000,000 a day.
        </p>
      )}
      <div className="flex justify-end">
        <Button
          type="submit"
          size="sm"
          disabled={!valid || !dirty || save.isPending}
        >
          {save.isPending && <Spinner />}
          Save limits
        </Button>
      </div>
    </form>
  )
}
