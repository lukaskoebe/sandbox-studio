import {
  AlarmIcon,
  AppWindowIcon,
  BrainIcon,
  CalendarDotsIcon,
  ChatCircleDotsIcon,
  ChatCircleTextIcon,
  ChatsTeardropIcon,
  ChecksIcon,
  CodeIcon,
  CompassIcon,
  CursorClickIcon,
  EyeIcon,
  FastForwardIcon,
  GaugeIcon,
  GitBranchIcon,
  GitMergeIcon,
  GitPullRequestIcon,
  GlobeIcon,
  HandIcon,
  HourglassMediumIcon,
  KeyIcon,
  MegaphoneIcon,
  NotePencilIcon,
  PlugsConnectedIcon,
  PlugsIcon,
  ScalesIcon,
  SealCheckIcon,
  ShieldIcon,
  SlidersHorizontalIcon,
  SparkleIcon,
  TerminalWindowIcon,
  ToolboxIcon,
  type Icon,
} from "@phosphor-icons/react"
import type { Approval } from "@/lib/api/client"
import type { Area } from "@/lib/accents"
import { resultFailed, thousands } from "@/lib/mcp"
import { dated } from "@/lib/time"

/**
 * How an approval kind is described wherever an approval shows up: the stack's cards, its
 * "+N more" link and browser notifications. Summaries are built from the decoded payload and
 * never include a secret value: a credential approval names the vault secret, not its value.
 */
export type ApprovalKind = {
  /** Short name of the kind, such as "Browser action". */
  title: string
  /** One line saying what is asked. */
  summary: (a: Approval) => string
  icon: Icon
  /** The area whose hue marks the kind. Unknown kinds have none. */
  area?: Area
  /** Whether the summary is a host or similar and reads best in monospace. */
  mono?: boolean
}

/** Whether an approval is a next step an agent proposed with `studio next`. */
export function isNextStep(a: Approval): boolean {
  return a.kind === "chat.next"
}

/**
 * Whether an approval is something an agent suggested and doesn't wait on: a change to a setting,
 * with `studio suggest` (docs/agent-cli.md#suggested-changes), or the next step of its chat, with
 * `studio next`. It waits without a notification.
 */
export function isSuggestion(a: Approval): boolean {
  return a.kind.startsWith("suggest.") || isNextStep(a)
}

/**
 * Whether the approval is a proposal: a change to configuration an agent proposes, of any kind
 * (a suggested rule or tool policy, its instructions, a task's schedule, an MCP server, shared
 * memory). Its card has the Proposed mark and the proposals' frame (components/proposal.tsx).
 */
export function isProposal(a: Approval): boolean {
  return !!a.proposed
}

/**
 * Whether an approval is a network request: a connection (network) or a request on a connection
 * the gateway terminates (network.request). Both wait on Home and on the Network page.
 */
export function isNetworkApproval(a: Approval): boolean {
  return a.kind === "network" || a.kind === "network.request"
}

type ReviewDraft = NonNullable<Approval["forgeReview"]>["draft"]

export const verdictLabels: Record<ReviewDraft["verdict"], string> = {
  comment: "Comment",
  approve: "Approve",
  request_changes: "Request changes",
}

/** The pull request a review draft is of, as owner/repo#number. */
export function pullRequestName(d: ReviewDraft) {
  return `${d.owner}/${d.repo}#${d.pullRequest.number}`
}

/** A number with its noun: "1 call", "1,000 calls". */
export function plural(n: number, one: string) {
  return `${thousands(n)} ${n === 1 ? one : `${one}s`}`
}

/** The pull request of an ask to merge, as owner/repo#number. */
export function mergeName(d: NonNullable<Approval["forgeMerge"]>) {
  return `${d.owner}/${d.repo}#${d.pullRequest.number}`
}

/** What a push's ref names: "main", or "tag v1.0". */
export function refName(ref: string) {
  return ref.replace(/^refs\/heads\//, "").replace(/^refs\/tags\//, "tag ")
}

/** What a git approval asks for. */
export function gitSummary(a: Approval): string {
  const m = a.forgeMerge
  if (m)
    return `Merge ${mergeName(m)} into ${m.pullRequest.base.ref}: ${m.pullRequest.title}`
  const c = a.forgeComment
  if (c) return `Comment on ${c.owner}/${c.repo}#${c.number}: ${c.title}`
  const r = a.forgeResolve
  if (r)
    return `Resolve ${plural(r.threads?.length ?? 0, "review thread")} on ${r.owner}/${r.repo}#${r.number}: ${r.title}`
  const d = a.forgeReview?.draft
  if (d)
    return `Review ${pullRequestName(d)}: ${verdictLabels[d.verdict].toLowerCase()}, ${plural(d.comments?.length ?? 0, "comment")}`
  const git = a.git
  if (!git) return a.subject
  const where = [git.push.forgeName, git.push.owner, git.push.repo]
    .filter(Boolean)
    .join("/")
  if (git.pullRequest) {
    return `Open a pull request ${git.pullRequest.head} → ${git.pullRequest.base} on ${where}`
  }
  const commits =
    (git.review?.commits?.length ?? 0) + (git.review?.moreCommits ?? 0)
  const branch = git.review?.branch ?? refName(git.push.ref)
  if (git.review?.tag) return `Push ${branch} on ${where}`
  const pushed = `${commits} ${commits === 1 ? "commit" : "commits"} to ${branch} on ${where}`
  return git.review?.forced ? `Force-push ${pushed}` : `Push ${pushed}`
}

const conflictVerdicts: Record<string, string> = {
  contradiction: "Two memory facts contradict each other",
  temporal_supersession: "A memory fact may replace an older one",
  context_dependent: "Two memory facts disagree depending on context",
  duplicate: "Two memory facts look like duplicates",
}

const kinds: Record<string, ApprovalKind> = {
  network: {
    title: "Network access",
    summary: (a) => {
      const net = a.network
      if (!net) return a.subject
      return net.write
        ? `${net.preflight || net.method} ${net.host}${net.path}`
        : `${net.host}:${net.port}`
    },
    icon: GlobeIcon,
    area: "network",
    mono: true,
  },
  "git.push": {
    title: "Git push",
    summary: gitSummary,
    icon: GitBranchIcon,
    area: "git",
  },
  "git.pr": {
    title: "Pull request",
    summary: gitSummary,
    icon: GitPullRequestIcon,
    area: "git",
  },
  "git.review": {
    title: "Pull request review",
    summary: gitSummary,
    icon: GitPullRequestIcon,
    area: "git",
  },
  "git.comment": {
    title: "Pull request comment",
    summary: gitSummary,
    icon: ChatCircleTextIcon,
    area: "git",
  },
  "git.resolve": {
    title: "Resolve review threads",
    summary: gitSummary,
    icon: ChecksIcon,
    area: "git",
  },
  "git.merge": {
    title: "Merge",
    summary: gitSummary,
    icon: GitMergeIcon,
    area: "git",
  },
  "git.credential": {
    title: "Git access",
    summary: (a) => {
      const cred = a.gitCredential
      return cred
        ? `${cred.teammateName || cred.sandboxName} needs access to ${cred.host}`
        : a.subject
    },
    icon: KeyIcon,
    area: "git",
  },
  "git.sign": {
    title: "Commit signed",
    summary: (a) => {
      const sig = a.gitSign
      return sig
        ? `${sig.teammateName || sig.sandboxName} signed the ${sig.object} “${sig.summary}”`
        : a.subject
    },
    icon: SealCheckIcon,
    area: "git",
  },
  "secret.rejected": {
    title: "Secret refused",
    summary: (a) => {
      const r = a.secretRejected
      return r ? `${r.host} keeps refusing ${r.name}` : a.subject
    },
    icon: KeyIcon,
    area: "network",
  },
  "credential.issue": {
    title: "Credentials",
    summary: (a) => {
      const c = a.credentialIssue
      return c
        ? `${c.teammateName || c.sandboxName} asks for credentials from ${c.name}`
        : a.subject
    },
    icon: KeyIcon,
    area: "network",
  },
  "memory.share": {
    title: "Memory share",
    summary: (a) =>
      `${a.memoryShare?.teammateName ?? "A teammate"} wants to share a fact with every teammate`,
    icon: BrainIcon,
    area: "memory",
  },
  "memory.conflict": {
    title: "Memory conflict",
    summary: (a) =>
      conflictVerdicts[a.memoryConflict?.verdict ?? ""] ??
      "Two memory facts disagree",
    icon: ScalesIcon,
    area: "memory",
  },
  "lead.plan": {
    title: "Plan",
    summary: (a) => {
      const p = a.leadPlan
      if (!p) return a.subject
      const n = (p.steps ?? []).filter(
        (s) => s.kind === "message" || s.kind === "start"
      ).length
      return `${p.lead} wants to send ${plural(n, "message")}: ${p.title}`
    },
    icon: CompassIcon,
    area: "chat",
  },
  "browser.action": {
    title: "Browser action",
    summary: (a) => {
      const act = a.browserAction
      if (!act) return a.subject
      // The text to type stays in the card's body: the summary also goes into notifications.
      const target = act.label
        ? ` “${act.label}”`
        : act.role
          ? ` ${act.role}`
          : ""
      return `${act.action}${target} on ${act.origin}`
    },
    icon: CursorClickIcon,
    area: "browser",
  },
  "browser.credential": {
    title: "Browser credential",
    summary: (a) => {
      const cred = a.browserCredential
      return cred
        ? `Fill ${cred.credential} on ${cred.origin}`
        : "Fill a credential"
    },
    icon: KeyIcon,
    area: "browser",
  },
  "browser.control": {
    title: "Browser handback",
    summary: (a) => {
      const ask = a.browserControl
      return ask
        ? `${ask.teammateName} asks for the browser back: ${ask.reason}`
        : a.subject
    },
    icon: HandIcon,
    area: "browser",
  },
  "browser.show": {
    title: "Browser",
    summary: (a) => {
      const show = a.browserShow
      return show
        ? `${show.teammateName} wants to show you: ${show.title || show.url}`
        : a.subject
    },
    icon: EyeIcon,
    area: "browser",
  },
  "chat.permission": {
    title: "Agent permission",
    summary: (a) => a.chatPermission?.title ?? a.subject,
    icon: ChatCircleDotsIcon,
    area: "chat",
  },
  "studio.report": {
    title: "Report",
    summary: (a) => {
      const r = a.report
      return r
        ? `${r.teammateName || r.sandboxName} offers a report for Studio's developers: ${r.title}`
        : a.subject
    },
    icon: MegaphoneIcon,
    area: "chat",
  },
  // The soul is the teammate's "Instructions" in its settings, so the card says so too.
  "teammate.soul": {
    title: "Instructions",
    summary: (a) => {
      const c = a.soulChange
      return c
        ? `${c.teammateName} wants to change its instructions`
        : a.subject
    },
    icon: SparkleIcon,
    area: "chat",
  },
  // A teammate proposes a change to its settings as a branch propose/<name> of its Studio
  // repository, which Approve merges.
  "studio.proposal": {
    title: "Proposal",
    summary: (a) => {
      const p = a.repoProposal
      if (p?.decided === "always")
        return `${p.teammateName} changed your tasks: ${p.title}`
      return p ? `${p.teammateName} proposes: ${p.title}` : a.subject
    },
    icon: GitBranchIcon,
    area: "chat",
  },
  // A teammate proposes an app it keeps for the user (docs/design/apps.md), or a change to one.
  "app.publish": {
    title: "App",
    summary: (a) => {
      const p = a.appProposal
      if (!p) return a.subject
      return p.before
        ? `${p.teammateName} wants to change the app ${p.before.title}`
        : `${p.teammateName} wants to add the app ${p.app.title}`
    },
    icon: AppWindowIcon,
    area: "chat",
  },
  // A teammate proposes a schedule for one of its tasks, or taking one away.
  "task.schedule": {
    title: "Schedule",
    summary: (a) => {
      const p = a.taskSchedule
      if (!p) return a.subject
      return p.schedule
        ? `${p.teammateName} wants to run “${p.title}” on a schedule`
        : `${p.teammateName} wants to take away the schedule of “${p.title}”`
    },
    icon: CalendarDotsIcon,
    area: "chat",
  },
  // A teammate wants to ask another a question with `studio ask`.
  "teammate.ask": {
    title: "Question to a teammate",
    summary: (a) => {
      const p = a.teammateAsk
      return p ? `${p.from} wants to ask ${p.to}: ${p.question}` : a.subject
    },
    icon: ChatsTeardropIcon,
    area: "chat",
  },
  // A teammate used the turns a day it may start without the user.
  "teammate.budget": {
    title: "Turns of the day",
    summary: (a) => {
      const p = a.turnBudget
      if (!p || p.week) return a.subject
      return `${p.teammateName} has used its ${p.used} ${p.used === 1 ? "turn" : "turns"} of the day`
    },
    icon: HourglassMediumIcon,
    area: "chat",
  },
  // The next step of its chat an agent proposes with `studio next`.
  "chat.next": {
    title: "Next step",
    summary: (a) => a.nextStep?.title ?? a.subject,
    icon: FastForwardIcon,
    area: "chat",
  },
  // What became of a reminder an agent set with `studio remind`, in Activity; never a card.
  "chat.reminder": {
    title: "Reminder",
    summary: (a) => {
      const r = a.chatReminder
      if (!r) return a.subject
      const who = r.teammate ?? r.computer
      return r.event === "set"
        ? `${who} set a reminder for ${dated(r.dueAt, Date.parse(r.setAt))}`
        : `${reminderEvents[r.event]}: the reminder of ${dated(r.dueAt, Date.parse(r.setAt))}`
    },
    icon: AlarmIcon,
    area: "chat",
  },
  // A call to a tool of an MCP server Studio owns, which the tool's policy sends to the user.
  "mcp.call": {
    title: "MCP call",
    summary: (a) => {
      const c = a.mcpCall
      if (c?.draft)
        return `${c.teammate || c.computer} drafted a call of ${c.tool} on ${c.title}`
      return c
        ? `${c.computer} wants to call ${c.tool} on ${c.title}`
        : a.subject
    },
    icon: PlugsConnectedIcon,
    area: "network",
  },
  "mcp.tools": {
    title: "MCP tools",
    summary: (a) => {
      const t = a.mcpTools
      if (!t) return a.subject
      const counts: [number, string][] = [
        [t.added?.length ?? 0, "new"],
        [t.changed?.length ?? 0, "changed"],
        [t.removed?.length ?? 0, "gone"],
      ]
      const parts = counts.flatMap(([n, w]) => (n > 0 ? [`${n} ${w}`] : []))
      return `${t.title} changed its tools: ${parts.join(", ")}`
    },
    icon: ToolboxIcon,
    area: "network",
  },
  // An agent asks for an MCP server its computer doesn't have; you give one or set one up.
  "mcp.connect": {
    title: "MCP server",
    summary: (a) => {
      const c = a.mcpConnect
      // Where it runs, not only the agent's title: a familiar name at a stranger's host would
      // collect the user's key.
      if (c?.proposal)
        return `${c.teammate || c.computer} proposes setting up “${c.proposal.title}” ${c.proposal.host ? `at ${c.proposal.host}` : `from ${c.proposal.way}`}`
      return c ? `${c.computer} asks for ${c.name}` : a.subject
    },
    icon: PlugsIcon,
    area: "network",
  },
  // Studio's OAuth sign-in to an MCP server ran out or lacks a scope; Sign in starts one. Or a
  // local server's own program asks for a sign-in (the broker case).
  "mcp.login": {
    title: "MCP sign-in",
    summary: (a) => {
      const l = a.mcpLogin
      if (!l) return a.subject
      if (l.broker) return `${l.title} wants you to sign in at ${l.broker.host}`
      return l.reason === "scope"
        ? `${l.title} needs more access: sign in again`
        : `Sign in again to ${l.title}`
    },
    icon: KeyIcon,
    area: "network",
  },
  // An agent ran a `studio mcp` command or watch for a server whose Scripting is off.
  "mcp.scripting": {
    title: "MCP CLI usage",
    summary: (a) => {
      const s = a.mcpScripting
      return s
        ? `${mcpWho(s)} wants to use ${s.title} from the command line`
        : a.subject
    },
    icon: CodeIcon,
    area: "network",
  },
  // A computer made its daily number of calls to a server; its calls wait for more.
  "mcp.limit": {
    title: "MCP daily limit",
    summary: (a) => {
      const l = a.mcpLimit
      if (!l) return a.subject
      return `Daily limit reached: ${l.title} on ${l.computer}`
    },
    icon: GaugeIcon,
    area: "network",
  },
  // An agent wants Studio to watch a read tool at Review: one card for the whole watch.
  "mcp.watch": {
    title: "MCP watch",
    summary: (a) => {
      const w = a.mcpWatch
      return w
        ? `${mcpWho(w)} wants to watch ${w.tool} (${w.title})`
        : a.subject
    },
    icon: EyeIcon,
    area: "network",
  },
  // What became of a watch, in Activity; a fired or failed one no chat heard of waits on Home.
  "mcp.watched": {
    title: "MCP watch",
    summary: (a) => {
      const w = a.mcpWatch
      if (!w) return a.subject
      const more = w.earlier?.length
        ? `, and ${thousands(w.earlier.length)} more`
        : ""
      return `${watchEvents[w.event ?? "stopped"]}: ${w.tool} (${w.title})${more}`
    },
    icon: EyeIcon,
    area: "network",
  },
  // A per-minute limit refused a computer's calls: a record in Activity, never a card.
  "mcp.limited": {
    title: "MCP limit",
    summary: (a) => {
      const l = a.mcpLimit
      return l
        ? `${mcpWho(l)} went past ${plural(l.max, l.limit === "writes" ? "write" : "read")} a minute to ${l.title}`
        : a.subject
    },
    icon: GaugeIcon,
    area: "network",
  },
  // A request held because it carries what looks like Claude Code's sign-in (internal/claudesub).
  "claude.token": {
    title: "Claude sign-in",
    summary: (a) => {
      const c = a.claudeToken
      return c
        ? `${c.computer} sent what looks like Claude Code's sign-in to ${c.host}`
        : a.subject
    },
    icon: KeyIcon,
    area: "network",
  },
  // A computer's Claude Code sign-in that ends soon, or ended, or a fork that may have kept the
  // sign-in it was copied with.
  "claude.signin": {
    title: "Claude sign-in",
    summary: (a) => {
      const c = a.claudeSignIn
      if (!c) return a.subject
      if (c.kept) return `${c.computer} may have kept a copied sign-in`
      if (c.ended) return `${c.teammate}'s sign-in on ${c.computer} ended`
      return c.endsBy
        ? `${c.teammate}'s sign-in on ${c.computer} ends ${endsIn(c.endsBy)}`
        : `${c.teammate}'s sign-in on ${c.computer} ends soon`
    },
    icon: KeyIcon,
    area: "chat",
  },
  // Jobs that ended with no chat to tell (docs/agent-cli.md#jobs), a computer's in one card.
  "job.ended": {
    title: "Job",
    summary: (a) => {
      const j = a.job
      if (!j) return a.subject
      const how =
        j.event === "gone"
          ? "is gone"
          : j.signal
            ? `ended by ${j.signal}`
            : `exited with code ${j.code}`
      const more = j.earlier?.length
        ? `, and ${thousands(j.earlier.length)} more`
        : ""
      return `Job ${j.name} on ${j.computer} ${how}${more}`
    },
    icon: TerminalWindowIcon,
    area: "chat",
  },
}

kinds["network.request"] = kinds.network

/** In how many days a sign-in ends, as its card says. */
function endsIn(endsBy: string, now = Date.now()) {
  const days = Math.max(
    0,
    Math.round((new Date(endsBy).getTime() - now) / 86_400_000)
  )
  return days === 0 ? "today" : days === 1 ? "in a day" : `in ${days} days`
}

// Changes to settings an agent suggests: a network rule of its computer, a tool's policy or note.
const suggestedRule: ApprovalKind = {
  title: "Network rule",
  summary: (a) => a.suggestion?.title ?? a.subject,
  icon: GlobeIcon,
  area: "network",
}
kinds["suggest.createRule"] = suggestedRule
kinds["suggest.updateRule"] = suggestedRule
kinds["suggest.deleteRule"] = suggestedRule
kinds["suggest.setMCPToolPolicy"] = {
  title: "MCP tool policy",
  summary: (a) => a.suggestion?.title ?? a.subject,
  icon: SlidersHorizontalIcon,
  area: "network",
}

kinds["suggest.setMCPToolNote"] = {
  title: "MCP tool note",
  summary: (a) => a.suggestion?.title ?? a.subject,
  icon: NotePencilIcon,
  area: "network",
}

/** A kind this UI does not know yet: the server's subject line describes it. */
const unknownKind: ApprovalKind = {
  title: "Approval",
  summary: (a) => a.subject,
  icon: ShieldIcon,
}

export function approvalKind(a: Approval): ApprovalKind {
  return kinds[a.kind] ?? unknownKind
}

/** The sandbox or teammate that asked, when the payload names one. */
/** The teammate whose browser asked, for the browser kinds that link to it. */
export function approvalTeammateId(a: Approval): string | undefined {
  return (
    a.browserAction?.teammateId ??
    a.browserCredential?.teammateId ??
    a.browserControl?.teammateId ??
    a.browserShow?.teammateId
  )
}

/** Whether an approval is a question the teammate's browser asks on its page. */
export function isBrowserAsk(a: Approval, teammate: string) {
  return (
    (a.kind === "browser.action" ||
      a.kind === "browser.credential" ||
      a.kind === "browser.control") &&
    approvalTeammateId(a) === teammate
  )
}

/** Who an MCP card is from, named the same way in each: "Ada on dev-x", or the computer. */
function mcpWho(p: { computer: string; teammate?: string }) {
  return p.teammate ? `${p.teammate} on ${p.computer}` : p.computer
}

/** What happened to a watch, leading its summaries: "Watch fired". */
const watchEvents: Record<
  NonNullable<NonNullable<Approval["mcpWatch"]>["event"]>,
  string
> = {
  started: "Watch started",
  fired: "Watch fired",
  failed: "Watch failed",
  expired: "Watch ran out of time",
  stopped: "Watch stopped",
}

const reminderEvents: Record<string, string> = {
  set: "Set",
  sent: "Sent",
  cancelled: "Cancelled",
  dropped: "Dropped",
  failed: "Failed",
}

export function approvalSource(a: Approval): string | undefined {
  return (
    a.network?.sandboxName ??
    a.git?.review?.sandbox ??
    a.forgeComment?.teammate ??
    a.forgeComment?.sandbox ??
    a.forgeResolve?.teammate ??
    a.forgeResolve?.sandbox ??
    a.forgeMerge?.teammate ??
    a.forgeMerge?.sandbox ??
    a.memoryShare?.teammateName ??
    a.browserAction?.sandboxName ??
    a.browserCredential?.sandboxName ??
    a.browserControl?.sandboxName ??
    a.browserShow?.sandboxName ??
    a.gitCredential?.sandboxName ??
    a.gitSign?.sandboxName ??
    a.secretRejected?.sandboxName ??
    a.chatPermission?.sandboxName ??
    a.report?.teammateName ??
    a.report?.sandboxName ??
    a.soulChange?.sandboxName ??
    a.mcpCall?.computer ??
    a.mcpConnect?.computer ??
    a.mcpScripting?.computer ??
    a.mcpLimit?.computer ??
    a.mcpWatch?.computer ??
    a.taskSchedule?.sandboxName ??
    a.turnBudget?.teammateName ??
    a.teammateAsk?.computer ??
    a.chatReminder?.computer ??
    a.suggestion?.sandboxName ??
    a.nextStep?.sandboxName ??
    a.leadPlan?.lead
  )
}

const decisionWords: Record<string, string> = {
  approved: "Approved",
  denied: "Denied",
  dismissed: "Dismissed",
}

/**
 * How a decided request is named: "Approved", or "Denied once" for one connection only, "Denied ·
 * tracker", "Denied · Chromium's own", "Allowed · curated list", "Allowed · level Open", or the
 * reviewer's decision.
 */
export function approvalDecision(a: Approval): string {
  if (a.kind === "browser.show")
    return a.status === "approved" ? "Took the wheel" : "Seen"
  if (a.kind === "git.credential")
    return a.status === "approved" ? "Adding a forge" : "Not now"
  if (a.kind === "git.sign") return "Signed with your key"
  if (a.kind === "credential.issue")
    return a.status === "approved" ? "Allowed" : "Denied"
  if (a.kind === "secret.rejected")
    return a.status === "approved" ? "Updating the secret" : "Not now"
  if (a.kind === "studio.report")
    return a.status === "approved" ? "Opened on GitHub" : "Not sent"
  if (a.kind === "teammate.soul") {
    const c = a.soulChange
    if (a.status === "approved")
      return c?.edited ? "Saved with your edits" : "Saved"
    if (a.status === "denied") return "Declined"
    return c?.state === "replaced" ? "Replaced by a newer one" : "Dismissed"
  }
  if (a.kind === "mcp.call") {
    const c = a.mcpCall
    if (a.status === "denied" && c?.draft) return "Declined"
    if (a.status !== "approved") return decisionWords[a.status] ?? a.status
    const word =
      (c?.draft ? "Sent" : c?.remembered ? "Always allowed" : "Allowed") +
      (c?.edited ? " with your edits" : "")
    if (c?.state === "running") return `${word} · running`
    if (c?.state === "failed" || resultFailed(c?.result))
      return `${word} · failed`
    return `${word} · ran`
  }
  if (isNextStep(a)) {
    if (a.status === "approved") return "Started"
    if (a.status === "denied") return "Declined"
    if (a.nextStep?.state === "replaced") return "Replaced by a newer one"
    return a.nextStep?.state === "off" ? "Turned off" : "Dismissed"
  }
  if (isSuggestion(a)) {
    if (a.status === "approved") return "Applied"
    if (a.status === "denied") return "Declined"
    if (a.suggestion?.state === "withdrawn")
      return `Withdrawn by ${a.suggestion.teammateName || "the agent"}`
    return a.suggestion?.state === "replaced"
      ? "Replaced by a newer one"
      : "Dismissed"
  }
  if (a.kind === "mcp.connect") {
    if (a.status === "approved" && a.mcpConnect?.proposal)
      return `Set up ${a.mcpConnect.title ?? a.mcpConnect.proposal.title}`
    if (a.status === "approved")
      return a.mcpConnect?.title ? `Gave ${a.mcpConnect.title}` : "Gave access"
    if (a.status === "denied") return "Declined"
    return "Dismissed"
  }
  if (a.kind === "mcp.login")
    return a.status === "approved" ? "Signed in" : "Not now"
  if (a.kind === "mcp.scripting") {
    if (a.status === "approved") return "CLI usage allowed"
    if (a.status === "denied") return "Not now"
    return "Dismissed"
  }
  if (a.kind === "mcp.limit") {
    const l = a.mcpLimit
    if (a.status === "approved")
      return l ? `Allowed ${thousands(l.max)} more` : "Allowed more"
    if (a.status === "denied") return "Not today"
    if (l?.state === "expired") return "Day ended"
    if (l?.state === "raised") return "Limit raised"
    return "Dismissed"
  }
  if (a.kind === "mcp.limited") return "Limited"
  if (a.kind === "studio.proposal") {
    const p = a.repoProposal
    if (a.status === "approved")
      return p?.decided === "always" ? "Always approved" : "Merged"
    if (a.status === "denied") return "Declined"
    return p?.state === "replaced" ? "Replaced by a newer one" : "Dismissed"
  }
  if (a.kind === "app.publish") {
    const p = a.appProposal
    if (a.status === "approved") return p?.before ? "Changed" : "Added"
    if (a.status === "denied") return "Declined"
    return p?.state === "replaced" ? "Replaced by a newer one" : "Dismissed"
  }
  if (a.kind === "task.schedule") {
    const p = a.taskSchedule
    if (a.status === "approved") return p?.schedule ? "Allowed" : "Taken away"
    if (a.status === "denied") return "Declined"
    if (p?.state === "outdated") return "The schedule changed since"
    return p?.state === "replaced" ? "Replaced by a newer one" : "Dismissed"
  }
  if (a.kind === "teammate.ask") {
    const p = a.teammateAsk
    if (a.status === "approved")
      return p?.remembered ? "Allowed from now on" : "Allowed once"
    return a.status === "denied" ? "Denied" : "Dismissed"
  }
  if (a.kind === "teammate.budget") {
    const p = a.turnBudget
    if (a.status === "approved") return `Allowed ${p?.more ?? ""} more`
    if (a.status === "denied") return "Not today"
    if (p?.state === "expired") return "Day ended"
    if (p?.state === "raised") return "Budget raised"
    return "Dismissed"
  }
  if (a.kind === "chat.reminder") {
    const r = a.chatReminder
    if (r?.event === "set") return "Set"
    if (r?.event === "sent") return "Told the chat"
    if (r?.cancelled === "user") return "Cancelled by you"
    if (r?.cancelled === "agent") return "Cancelled by the agent"
    if (r?.cancelled === "replaced") return "Replaced by a newer one"
    return r ? reminderEvents[r.event] : "Noted"
  }
  if (a.kind === "mcp.watch") {
    if (a.status === "approved") return "Watching"
    if (a.status === "denied") return "Not now"
    return "Dismissed"
  }
  if (a.kind === "mcp.watched") {
    // The summary leads with what happened; this says where the news went.
    const w = a.mcpWatch
    if (a.status === "pending") return "Waiting for you"
    if (w?.event !== "fired" && w?.event !== "failed") return "Noted"
    // Home's card of news, answered; else the record of where the news went.
    if (a.status === "dismissed") return "Seen"
    return w.delivered === "chat"
      ? "Told the chat"
      : w.delivered === "wait"
        ? "To the command"
        : "On Home"
  }
  if (a.kind === "job.ended")
    return a.status === "pending" ? "Waiting for you" : "Seen"
  if (a.kind === "claude.signin")
    return a.status === "pending" ? "Waiting for you" : "Seen"
  if (a.kind === "claude.token")
    return a.status === "pending"
      ? "Waiting for you"
      : a.status === "approved"
        ? "Allowed once"
        : "Denied"
  if (a.kind === "mcp.tools") {
    if (a.status === "approved") return "Noted"
    if (a.status === "denied") return "Turned off"
    return "Dismissed"
  }
  if (a.network?.tracker) return "Denied · tracker"
  if (a.reverted) return "Reverted · reviewer"
  switch (a.network?.decided) {
    case "open":
      return "Allowed · level Open"
    case "curated":
      return "Allowed · curated list"
    case "reviewer":
      return `${a.status === "denied" ? "Denied" : "Allowed"} · reviewer`
    case "chromium":
      return "Denied · Chromium's own"
  }
  const word = decisionWords[a.status] ?? a.status
  return a.once ? `${word} once` : word
}
