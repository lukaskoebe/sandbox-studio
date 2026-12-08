import { useState, type ReactNode } from "react"
import {
  BellSlashIcon,
  CaretDownIcon,
  CaretRightIcon,
  CheckIcon,
  CubeIcon,
  LightbulbIcon,
  ProhibitIcon,
} from "@phosphor-icons/react"
import { toast } from "sonner"
import { useDecideApproval } from "@/components/approval-decision"
import { textareaClass } from "@/components/memory-dialogs"
import { TeammateAvatar } from "@/components/teammate-avatar"
import { Button } from "@/components/ui/button"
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
  type Approval,
} from "@/lib/api/client"
import type { components } from "@/lib/api/schema.gen"
import { approvalKind } from "@/lib/approval-kinds"
import { cn, formatAge } from "@/lib/utils"

/**
 * Suggested changes (docs/design/agent-work-and-review.md#7-suggested-changes): a change to a
 * setting an agent offers with `studio suggest`. Its card is marked Suggested with a dashed
 * outline, shows the setting before and after and the agent's reason in its words, and applies
 * with the settings page's own step. The agent doesn't wait on it, and it doesn't notify.
 */

type Suggestion = components["schemas"]["SuggestedChange"]
type SuggestedRule = components["schemas"]["SuggestedRule"]

/** The mark of a suggested change: a dashed chip in the primary colour. */
export function SuggestedChip({ className }: { className?: string }) {
  return (
    <span
      data-slot="suggested-chip"
      className={cn(
        "inline-flex h-4.5 shrink-0 items-center gap-1 rounded-sm border border-dashed border-primary bg-primary/8 px-1.5 text-meta font-medium text-primary",
        className
      )}
    >
      <LightbulbIcon weight="bold" className="size-2.5" aria-hidden />
      Suggested
    </span>
  )
}

/** Who suggested it, as the card names it: the teammate, else the agent. */
function suggester(s: Suggestion) {
  return s.teammateName || "The agent"
}

/** The scope of a rule in words: the computer, the teammate's computers, the environment. */
function scopeName(r: SuggestedRule, s: Suggestion) {
  if (r.scope === "computer") return s.sandboxName
  if (r.scope === "teammate") return `${s.teammateName ?? "Its"}'s computers`
  return "Environment"
}

/** A rule's ports: "443", "80, 443", or "any". */
function portsText(r: SuggestedRule) {
  return r.ports?.length ? r.ports.join(", ") : "any"
}

function RuleFacts({ rule, s }: { rule: SuggestedRule; s: Suggestion }) {
  const deny = rule.action === "deny"
  const facts: [string, ReactNode, boolean?][] = [
    ["Host", rule.host, true],
    ["Ports", portsText(rule), true],
    [
      "Action",
      <span className="inline-flex items-center gap-1">
        {deny ? (
          <ProhibitIcon className="size-3 text-destructive" aria-hidden />
        ) : (
          <CheckIcon
            weight="bold"
            className="size-3 text-muted-foreground"
            aria-hidden
          />
        )}
        {deny ? "Deny" : rule.action === "allow" ? "Allow" : rule.action}
      </span>,
    ],
    [
      "Scope",
      <span className="inline-flex items-center gap-1">
        {rule.scope === "computer" && (
          <CubeIcon className="size-3 text-muted-foreground" aria-hidden />
        )}
        {scopeName(rule, s)}
      </span>,
    ],
  ]
  if (rule.method) facts.push(["Method", rule.method, true])
  if (rule.pathPrefix) facts.push(["Path", rule.pathPrefix, true])
  if (rule.note) facts.push(["Note", rule.note])
  return (
    <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-0.5">
      {facts.map(([k, v, mono]) => (
        <div key={k} className="contents">
          <dt className="text-muted-foreground">{k}</dt>
          <dd className={cn("min-w-0 break-words", mono && "font-mono")}>
            {v}
          </dd>
        </div>
      ))}
    </dl>
  )
}

const levelNames: Record<string, string> = {
  locked: "Locked",
  guarded: "Guarded",
  assisted: "Assisted",
  open: "Open",
}

/** What happens to a host no rule covers, at the computer's level. */
function NoRule({ host, level }: { host: string; level?: string }) {
  const h = <span className="font-mono">{host}</span>
  if (!level) return <span>No rule for {h}.</span>
  const name = <b className="font-medium">{levelNames[level] ?? level}</b>
  if (level === "open")
    return (
      <span>
        No rule. At the {name} level each connection to {h} is allowed.
      </span>
    )
  if (level === "assisted")
    return (
      <span>
        No rule. At the {name} level the AI reviewer decides each connection to{" "}
        {h}.
      </span>
    )
  return (
    <span>
      No rule. At the {name} level each connection to {h} asks you.
    </span>
  )
}

const policyWords: Record<string, string> = {
  allow: "Allow: its calls run without asking you.",
  review: "Review: each call waits for you.",
  off: "Off: the agent can't call it.",
}

function Side({
  label,
  after,
  children,
}: {
  label: string
  after?: boolean
  children: ReactNode
}) {
  return (
    <div
      aria-label={label}
      className={cn(
        "grid min-w-0 content-start gap-1.5 rounded-sm border p-2.5",
        after && "border-primary/50 bg-primary/5"
      )}
    >
      <span className="section-label text-muted-foreground">{label}</span>
      {children}
    </div>
  )
}

/** The setting before and after the change, as it is now while the suggestion waits. */
function BeforeAfter({ a, s }: { a: Approval; s: Suggestion }) {
  const now = s.now
  let before: ReactNode
  let after: ReactNode
  if (s.tool) {
    before = policyWords[now?.policy ?? s.tool.before]
    after = policyWords[s.tool.policy]
  } else {
    const host = s.rule?.host ?? s.before?.host ?? ""
    const current = now?.rules ?? []
    const others = current.filter((r) => r.id !== s.before?.id)
    before = s.before ? (
      <RuleFacts rule={s.before} s={s} />
    ) : current.length > 0 ? (
      <div className="grid gap-2 divide-y">
        {current.map((r, i) => (
          <RuleFacts key={r.id ?? i} rule={r} s={s} />
        ))}
      </div>
    ) : (
      <NoRule host={host} level={now?.level} />
    )
    after = s.rule ? (
      <RuleFacts rule={s.rule} s={s} />
    ) : others.length > 0 ? (
      <span>
        The rule is gone; {others.length === 1 ? "another rule" : "other rules"}{" "}
        for <span className="font-mono">{host}</span> still apply.
      </span>
    ) : (
      <NoRule host={host} level={now?.level} />
    )
  }
  return (
    <div className="grid gap-2 sm:grid-cols-2" data-kind={a.kind}>
      <Side label="Before">{before}</Side>
      <Side label="After" after>
        {after}
      </Side>
    </div>
  )
}

/** The agent's reason, in its words, under its avatar. */
function Reason({ env, s }: { env: string; s: Suggestion }) {
  const teammates = $api.useQuery(
    "get",
    "/api/environments/{env}/teammates",
    { params: { path: { env } } },
    { enabled: !!s.teammateId }
  )
  const t = teammates.data?.find((x) => x.id === s.teammateId)
  return (
    <div className="grid gap-1">
      <span className="flex items-center gap-1.5 text-caption text-muted-foreground">
        {s.teammateName && (
          <TeammateAvatar
            name={s.teammateName}
            avatar={t?.avatar}
            className="size-4"
          />
        )}
        {s.teammateName
          ? `${s.teammateName}'s reason, in its words`
          : "The agent's reason, in its words"}
      </span>
      <blockquote className="border-l-2 pl-2 break-words whitespace-pre-wrap text-muted-foreground">
        {s.reason}
      </blockquote>
    </div>
  )
}

/** Applies or declines a suggestion, saying why when Studio refuses. */
function useSuggestionDecision(a: Approval) {
  const decide = useDecideApproval()
  const params = { path: { env: a.environmentId, id: a.id } }
  const busy = (action: string) =>
    decide.isPending && decide.variables.body.action === action
  const send = (action: "allow" | "deny", note?: string) =>
    decide
      .mutateAsync({
        params,
        body: { action, scope: "environment", note: note || undefined },
      })
      .then(
        () => {
          if (action === "allow")
            toast.success(`Applied: ${a.suggestion?.title ?? a.subject}`)
          return true
        },
        (err: unknown) => {
          // Other errors toast in useDecideApproval; a conflict is a base that moved, or a
          // suggestion decided or replaced meanwhile.
          if (errorStatus(err) === 409)
            toast.error(action === "allow" ? "Not applied" : "Not declined", {
              description: errorMessage(err),
            })
          return false
        }
      )
  return { pending: decide.isPending, busy, send }
}

/** Decline… with a note the agent reads in the chat it suggested the change in. */
function Decline({
  s,
  decision,
}: {
  s: Suggestion
  decision: ReturnType<typeof useSuggestionDecision>
}) {
  const [note, setNote] = useState("")
  const [open, setOpen] = useState(false)
  const who = suggester(s)
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger
        render={
          <Button variant="outline" size="sm" disabled={decision.pending} />
        }
      >
        {decision.busy("deny") && <Spinner />}
        Decline…
      </PopoverTrigger>
      <PopoverContent align="end" className="grid w-80 max-w-[90vw] gap-2">
        <span className="text-xs font-medium">Decline the suggestion</span>
        <textarea
          aria-label={`Note for ${who}`}
          placeholder={`Why, for ${who} (optional)`}
          rows={3}
          maxLength={4000}
          value={note}
          onChange={(e) => setNote(e.target.value)}
          className={textareaClass}
        />
        <span className="text-caption text-muted-foreground">
          {s.chatTitle
            ? `${who} reads this in “${s.chatTitle}”.`
            : s.chatId
              ? `${who} reads this in the chat it suggested it in.`
              : `${who} suggested it outside a chat; it reads this when it asks.`}
        </span>
        <Button
          size="sm"
          variant="destructive"
          className="justify-self-end"
          disabled={decision.pending}
          onClick={() =>
            void decision.send("deny", note.trim()).then((ok) => {
              if (ok) setOpen(false)
            })
          }
        >
          Decline
        </Button>
      </PopoverContent>
    </Popover>
  )
}

function Apply({
  s,
  decision,
}: {
  s: Suggestion
  decision: ReturnType<typeof useSuggestionDecision>
}) {
  const stale = s.now?.stale
  return (
    <Button
      size="sm"
      disabled={decision.pending || !!stale}
      title={
        stale
          ? `Can't apply it. ${stale}`
          : "Makes the change, as its settings page would"
      }
      onClick={() => void decision.send("allow")}
    >
      {decision.busy("allow") && <Spinner />}
      Apply
    </Button>
  )
}

/** A Needs you row's answers to a suggestion: Details opens it, Decline… and Apply. */
export function SuggestionActions({
  approval: a,
  onOpen,
}: {
  approval: Approval
  onOpen: () => void
}) {
  const decision = useSuggestionDecision(a)
  const s = a.suggestion
  if (!s) return null
  return (
    <>
      <Button size="sm" variant="ghost" onClick={onOpen}>
        Details
      </Button>
      <Decline s={s} decision={decision} />
      <Apply s={s} decision={decision} />
    </>
  )
}

/**
 * An opened suggestion: before and after, the reason, why it can't apply when its base moved,
 * and its answers.
 */
export function SuggestionDecision({ approval: a }: { approval: Approval }) {
  const decision = useSuggestionDecision(a)
  const s = a.suggestion
  if (!s) return null
  return (
    <div className="grid min-w-0 gap-2.5 text-xs" data-testid="suggestion">
      <BeforeAfter a={a} s={s} />
      <Reason env={a.environmentId} s={s} />
      {s.now?.stale && (
        <p role="alert" className="text-destructive">
          Can't apply it. {s.now.stale} Decline it, and {suggester(s)} can
          suggest it again.
        </p>
      )}
      {a.status === "pending" && (
        <div className="flex flex-wrap items-center gap-1.5 border-t pt-2">
          <span className="inline-flex items-center gap-1 text-caption text-muted-foreground">
            <BellSlashIcon className="size-3" aria-hidden />
            {suggester(s)} doesn't wait on this
          </span>
          <span className="ml-auto" />
          <Decline s={s} decision={decision} />
          <Apply s={s} decision={decision} />
        </div>
      )}
    </div>
  )
}

/** A suggestion as a card of its own, for a settings page's banner. */
function SuggestionCard({ approval: a }: { approval: Approval }) {
  const kind = approvalKind(a)
  const s = a.suggestion
  if (!s) return null
  return (
    <article
      aria-label={s.title}
      data-testid="suggestion-card"
      className="grid gap-1.5 rounded-(--radius) border border-dashed border-primary bg-card px-3 py-2.5"
    >
      <div className="flex min-w-0 items-center gap-1.5 text-caption text-muted-foreground">
        <SuggestedChip />
        <span className="inline-flex shrink-0 items-center gap-1 section-label">
          <kind.icon weight="bold" className="size-3 shrink-0" aria-hidden />
          {kind.title}
        </span>
        <span className="min-w-0 truncate">
          {[
            s.chatTitle ? `in “${s.chatTitle}”` : s.sandboxName,
            formatAge(a.createdAt),
          ].join(" · ")}
        </span>
      </div>
      <p className="text-xs font-medium [overflow-wrap:anywhere]">{s.title}</p>
      <SuggestionDecision approval={a} />
    </article>
  )
}

/**
 * A settings page's banner of the suggestions about it: "2 suggested changes · from Atlas, 3 min
 * ago", which opens them as cards in place. It shows nothing while none waits.
 */
export function SuggestionBanner({
  approvals,
  className,
}: {
  approvals: Approval[]
  className?: string
}) {
  const [open, setOpen] = useState(false)
  if (approvals.length === 0) return null
  const latest = approvals.reduce((x, y) => (y.createdAt > x.createdAt ? y : x))
  const names = [
    ...new Set(
      approvals.map(
        (a) => a.suggestion?.teammateName || a.suggestion?.sandboxName
      )
    ),
  ].filter(Boolean)
  const n = approvals.length
  const Caret = open ? CaretDownIcon : CaretRightIcon
  return (
    <section
      aria-label="Suggested changes"
      data-testid="suggestion-banner"
      className={cn(
        "rounded-(--radius) border border-dashed border-primary bg-primary/6",
        className
      )}
    >
      <button
        type="button"
        aria-expanded={open}
        onClick={() => setOpen(!open)}
        className="flex w-full min-w-0 cursor-pointer items-center gap-2 rounded-(--radius) px-2.5 py-1.5 text-left text-xs outline-none focus-visible:ring-2 focus-visible:ring-ring"
      >
        <LightbulbIcon
          weight="bold"
          className="size-3.5 shrink-0 text-primary"
          aria-hidden
        />
        <span className="shrink-0 font-medium">
          {n} suggested {n === 1 ? "change" : "changes"}
        </span>
        <span className="min-w-0 truncate text-muted-foreground">
          · from {names.join(", ")}, {formatAge(latest.createdAt)}
        </span>
        <span className="ml-auto inline-flex shrink-0 items-center gap-1 text-meta text-muted-foreground">
          <Caret className="size-2.5" aria-hidden />
          {open ? "Hide" : "Show"}
        </span>
      </button>
      {open && (
        <div className="grid gap-2 border-t border-dashed border-primary/50 p-2.5">
          {approvals.map((a) => (
            <SuggestionCard key={a.id} approval={a} />
          ))}
        </div>
      )}
    </section>
  )
}
