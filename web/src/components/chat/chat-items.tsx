import {
  AlarmIcon,
  FastForwardIcon,
  ArrowCounterClockwiseIcon,
  ArrowsInSimpleIcon,
  ArrowsLeftRightIcon,
  CaretRightIcon,
  CheckCircleIcon,
  ClockClockwiseIcon,
  CompassIcon,
  EyeIcon,
  GitBranchIcon,
  GlobeSimpleIcon,
  InfoIcon,
  LightbulbIcon,
  RobotIcon,
  StopCircleIcon,
  TerminalWindowIcon,
  WarningIcon,
  XCircleIcon,
  type Icon,
} from "@phosphor-icons/react"
import { useCallback } from "react"
import { Link } from "@tanstack/react-router"
import {
  AttachmentList,
  pictureTypes,
  type ShownFile,
} from "@/components/chat/attachments"
import type { Prompt } from "@/components/chat/composer"
import {
  ChatPicture,
  chatPictureURL,
  isComputerPicture,
} from "@/components/chat/chat-picture"
import { Markdown, Pictures } from "@/components/chat/markdown"
import { MentionedText } from "@/components/chat/mention-picker"
import { PermissionCard } from "@/components/chat/permission-card"
import { PlanCard } from "@/components/chat/plan-card"
import { QuestionCard } from "@/components/chat/question-card"
import { OfflineOff } from "@/components/offline"
import { StudioLinks } from "@/components/chat/studio-link"
import { ToolCallCard, toolPicture } from "@/components/chat/tool-call-card"
import { JobLogButton } from "@/components/jobs"
import { Bubble, BubbleContent } from "@/components/ui/bubble"
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/components/ui/collapsible"
import { Marker, MarkerContent, MarkerIcon } from "@/components/ui/marker"
import { Message, MessageContent } from "@/components/ui/message"
import type { components } from "@/lib/api/schema.gen"
import { FromPeer } from "@/components/teammate-ask"
import type { ChatItem, ChatTurn } from "@/lib/chats"
import { clock } from "@/lib/time"
import { cn } from "@/lib/utils"

type MarkerKind = components["schemas"]["MarkerBody"]["kind"]

const markers: Record<MarkerKind, { icon: Icon; text: string }> = {
  stopped: { icon: StopCircleIcon, text: "Stopped" },
  interrupted: { icon: WarningIcon, text: "Interrupted" },
  error: { icon: WarningIcon, text: "Something went wrong" },
  limit: { icon: WarningIcon, text: "Hit a limit" },
  notice: { icon: InfoIcon, text: "Notice" },
  compaction: { icon: ArrowsInSimpleIcon, text: "Context compacted" },
  terminal: { icon: TerminalWindowIcon, text: "Continued in the terminal" },
  undo: { icon: ArrowCounterClockwiseIcon, text: "Changes undone" },
  job: { icon: TerminalWindowIcon, text: "A job ended" },
  fallback: { icon: ArrowsLeftRightIcon, text: "Went on with the fallback" },
  retry: { icon: ClockClockwiseIcon, text: "Tried again later" },
}

export type ItemContext = {
  env: string
  chatId: string
  teammateName: string
  /** Whether this item is still being written: the last one of a running turn. */
  live: boolean
}

/** One chat item, rendered by its kind (docs/design/chat-mode.md §2). */
export function ChatItemView({
  item,
  ctx,
}: {
  item: ChatItem
  ctx: ItemContext
}) {
  switch (item.kind) {
    case "user":
      return <UserMessage item={item} ctx={ctx} />
    case "agent":
      return item.text ? (
        <Message>
          <MessageContent>
            <Bubble variant="ghost" className="w-full">
              <BubbleContent>
                <AgentText item={item} text={item.text.text} ctx={ctx} />
                {item.text.truncated && <Truncated />}
              </BubbleContent>
            </Bubble>
          </MessageContent>
        </Message>
      ) : null
    case "thought":
      return item.text ? (
        <Thought text={item.text.text} live={ctx.live} />
      ) : null
    case "tool":
      return item.tool ? (
        <ToolCallCard
          tool={item.tool}
          picture={toolPicture(item.tool, ctx.env, ctx.chatId, item.id)}
        />
      ) : null
    case "plan":
      return item.plan ? (
        <PlanCard entries={item.plan.entries ?? []} live={ctx.live} />
      ) : null
    case "permission":
      return (
        <OfflineOff>
          <PermissionCard
            env={ctx.env}
            item={item}
            teammateName={ctx.teammateName}
          />
        </OfflineOff>
      )
    case "question":
      return (
        <OfflineOff>
          <QuestionCard
            env={ctx.env}
            chatId={ctx.chatId}
            item={item}
            teammateName={ctx.teammateName}
          />
        </OfflineOff>
      )
    case "marker": {
      const m = item.marker
      if (!m) return null
      const kind = markers[m.kind]
      if (m.kind === "job" && m.job)
        return <JobEnded env={ctx.env} text={m.text} job={m.job} />
      return (
        <Marker
          variant="separator"
          className={cn(
            (m.kind === "error" || m.kind === "interrupted") &&
              "text-destructive"
          )}
        >
          <MarkerIcon>
            <kind.icon />
          </MarkerIcon>
          <MarkerContent>{m.text || kind.text}</MarkerContent>
        </Marker>
      )
    }
    default:
      return null
  }
}

/** An agent's message, with the pictures it shows from its computer. */
function AgentText({
  item,
  text,
  ctx,
}: {
  item: ChatItem
  text: string
  ctx: ItemContext
}) {
  const { env, chatId, live } = ctx
  const pictures = useCallback(
    (src: string, alt: string) =>
      isComputerPicture(src) ? (
        <ChatPicture
          url={chatPictureURL(env, chatId, item.id, src)}
          src={src}
          alt={alt}
          writing={live}
        />
      ) : null,
    [env, chatId, item.id, live]
  )
  return (
    <StudioLinks.Provider value={env}>
      <Pictures.Provider value={pictures}>
        <Markdown text={text} />
      </Pictures.Provider>
    </StudioLinks.Provider>
  )
}

function UserMessage({ item, ctx }: { item: ChatItem; ctx: ItemContext }) {
  if (!item.user) return null
  const { lead, watch, job, reminder, suggestion, scan, peer, review, next } =
    item.user
  const files = sentFiles(item, ctx)
  // The user's note declining a suggestion is theirs: their bubble, with what it answers.
  if (suggestion)
    return (
      <div className="grid justify-items-end gap-1">
        <UserBubble u={item.user} files={files} />
        <FromSuggestion {...suggestion} />
      </div>
    )
  if (
    !lead &&
    !watch &&
    !job &&
    !reminder &&
    !scan &&
    !peer &&
    !review &&
    !next
  )
    return <UserBubble u={item.user} files={files} />
  return (
    <div className="grid justify-items-end gap-1">
      <SentBubble text={item.user.text} files={files} />
      {lead && <FromLead env={ctx.env} lead={lead} />}
      {watch && <FromWatch watch={watch} />}
      {job && <FromJob env={ctx.env} job={job} />}
      {reminder && <FromReminder />}
      {next && <FromNext applied={next.applied} />}
      {scan && <FromScan what={scan.what} />}
      {peer && <FromPeer env={ctx.env} peer={peer} />}
      {review && <FromReview env={ctx.env} review={review} />}
    </div>
  )
}

/**
 * The line a job's end leaves in its chat (docs/agent-cli.md#jobs), and a harness's
 * background task's: what ended, how and after how long, with the job's Logs.
 */
function JobEnded({
  env,
  text,
  job,
}: {
  env: string
  text: string
  job: NonNullable<NonNullable<ChatItem["marker"]>["job"]>
}) {
  const I = job.harness ? RobotIcon : TerminalWindowIcon
  return (
    <Marker variant="separator" data-testid="job-ended">
      <MarkerIcon>
        <I />
      </MarkerIcon>
      <MarkerContent>
        {text}
        {job.id && !job.harness && (
          <>
            {" · "}
            <JobLogButton
              env={env}
              job={{ id: job.id, name: job.name }}
              className="h-auto px-0.5 py-0 align-baseline text-xs underline underline-offset-3"
            />
          </>
        )}
      </MarkerContent>
    </Marker>
  )
}

/**
 * Who sent a job's news: Studio, for the job the chat's agent started with `studio job start`,
 * when it exited or its computer's agent no longer knew it (docs/agent-cli.md#jobs).
 */
function FromJob({
  env,
  job,
}: {
  env: string
  job: NonNullable<NonNullable<ChatItem["user"]>["job"]>
}) {
  return (
    <span className="flex items-center gap-1 text-meta text-muted-foreground">
      <TerminalWindowIcon className="size-3" aria-hidden />
      <span>
        Studio, from the agent's job{" "}
        <span className="font-mono wrap-anywhere">{job.name}</span>
        {job.event === "computer"
          ? ", ended with its computer, which runs again"
          : job.event === "gone"
            ? ", which its computer no longer knew"
            : job.code === 0
              ? ", which exited"
              : job.code === -1
                ? ", which a signal ended"
                : `, which exited with code ${job.code}`}
      </span>
      {job.event !== "computer" && (
        <JobLogButton
          env={env}
          job={{ id: job.id, name: job.name }}
          className="h-auto px-0.5 py-0"
        />
      )}
    </span>
  )
}

const reviewed = {
  approved: { icon: CheckCircleIcon, className: "text-(--st-running)" },
  rejected: { icon: XCircleIcon, className: "text-destructive" },
  failed: { icon: WarningIcon, className: "text-(--st-failed)" },
  replaced: { icon: GitBranchIcon, className: "" },
  waiting: { icon: GitBranchIcon, className: "" },
} as const

/** What a review came to, as Studio tells the agent: "You rejected the push to fix-login". */
function FromReview({
  env,
  review: r,
}: {
  env: string
  review: NonNullable<NonNullable<ChatItem["user"]>["review"]>
}) {
  const what = {
    push: "push to",
    pull_request: "pull request from",
    review: "review of",
  }[r.kind]
  const { icon: I, className } = reviewed[r.outcome]
  const words = {
    approved: `You approved the ${what}`,
    rejected: `You rejected the ${what}`,
    failed: `You approved, but it failed: the ${what}`,
    replaced: `A newer one replaced the ${what}`,
    waiting: `Your comments on the ${what}`,
  }[r.outcome]
  return (
    <span
      data-testid="from-review"
      className="flex items-center gap-1 text-meta text-muted-foreground"
    >
      <I className={cn("size-3 shrink-0", className)} aria-hidden />
      <span>
        Studio · {words}{" "}
        <Link
          to="/e/$env/git/reviews/$id"
          params={{ env, id: r.id }}
          className="font-mono underline-offset-2 hover:text-foreground hover:underline"
        >
          {r.subject}
        </Link>
      </span>
    </span>
  )
}

/**
 * Who sent a reminder: Studio, for the note the chat's agent left for itself with `studio
 * remind` (docs/agent-cli.md#reminders). The agent is told the same.
 */
function FromReminder() {
  return (
    <span className="flex items-center gap-1 text-meta text-muted-foreground">
      <AlarmIcon className="size-3" aria-hidden />
      <span>Studio, from the agent's reminder</span>
    </span>
  )
}

/**
 * Who started a next step the chat's agent set with `studio next` (docs/teammates.md#on-its-own):
 * Studio for the agent, or the user, who applied it. The words are the agent's either way.
 */
function FromNext({ applied }: { applied?: boolean }) {
  return (
    <span className="flex items-center gap-1 text-meta text-muted-foreground">
      <FastForwardIcon className="size-3" aria-hidden />
      <span>
        {applied ? "Next step you applied" : "Next step it set itself"}
      </span>
    </span>
  )
}

/**
 * Who sent a scan's word: Studio, which refused connections of the computer as a network scan
 * and shows the user the scan as one request (docs/network.md#scans). The agent is told the same.
 */
function FromScan({ what }: { what: string }) {
  return (
    <span className="flex items-center gap-1 text-meta text-muted-foreground">
      <GlobeSimpleIcon className="size-3" aria-hidden />
      <span>
        Studio, about a network scan of{" "}
        <span className="font-mono">{what}</span>
      </span>
    </span>
  )
}

/**
 * What a note of the user's answers: a suggested change of the agent's they declined
 * (docs/agent-cli.md#suggested-changes). The agent is told the same.
 */
function FromSuggestion({
  title,
  call,
  next,
}: {
  title: string
  call?: boolean
  next?: boolean
}) {
  return (
    <span className="flex items-center gap-1 text-meta text-muted-foreground">
      <LightbulbIcon className="size-3" aria-hidden />
      <span>
        {call
          ? "You denied the call"
          : next
            ? "You declined the next step"
            : "You declined the suggestion"}
        : <span className="italic">{title}</span>
      </span>
    </span>
  )
}

/**
 * A message Studio or Lead wrote into the chat for the user: on the user's side, as it is the
 * agent's next prompt, but outlined rather than filled, and its Markdown rendered, so a
 * watch's result shows as a code block. The line under it says who sent it.
 */
function SentBubble({ text, files }: { text: string; files: ShownFile[] }) {
  return (
    <Message align="end">
      <MessageContent>
        {files.length > 0 && (
          <AttachmentList files={files} className="max-w-full" />
        )}
        {text && (
          <Bubble align="end" variant="outline" data-testid="sent-message">
            <BubbleContent className="min-w-0">
              <Markdown text={text} />
            </BubbleContent>
          </Bubble>
        )}
      </MessageContent>
    </Message>
  )
}

/**
 * Who sent a watch's news: Studio, for the watch the chat's agent started with `studio mcp
 * watch`, when it fired or failed (docs/agent-cli.md#watches). The agent is told the same.
 */
function FromWatch({
  watch,
}: {
  watch: NonNullable<NonNullable<ChatItem["user"]>["watch"]>
}) {
  return (
    <span className="flex items-center gap-1 text-meta text-muted-foreground">
      <EyeIcon className="size-3" aria-hidden />
      <span>
        Studio, from the agent's watch of{" "}
        <span className="font-mono">
          {watch.server} {watch.tool}
        </span>
        {watch.event === "failed" ? ", which failed" : ""}
      </span>
    </span>
  )
}

/**
 * Who sent a message Lead wrote: Lead, for the plan the user approved, with a link to the plan
 * (docs/lead.md#plans), or a follow-up it sent without asking, as its settings allow. The agent
 * is told the same before the message.
 */
function FromLead({
  env,
  lead,
}: {
  env: string
  lead: NonNullable<NonNullable<ChatItem["user"]>["lead"]>
}) {
  const at = clock(lead.approvedAt)
  return (
    <span className="flex items-center gap-1 text-meta text-muted-foreground">
      <CompassIcon className="size-3" aria-hidden />
      <span>
        {lead.auto
          ? `${lead.name}, follow-up without asking`
          : `${lead.name}, approved by you at ${at}`}{" "}
        ·{" "}
        <Link
          to="/e/$env/lead/plans/$plan"
          params={{ env, plan: lead.planId }}
          className="underline-offset-2 hover:text-foreground hover:underline"
        >
          {lead.plan || "the plan"}
        </Link>
      </span>
    </span>
  )
}

/**
 * A message the user just sent, shown until the chat's log has it, so it leaves the composer
 * at once even while the agent takes a moment to start.
 */
export function SendingMessage({ prompt }: { prompt: Prompt }) {
  const files = (prompt.attachments ?? []).map((a) => ({
    name: a.name,
    mimeType: a.mimeType ?? "",
    size: Math.floor((a.data.length * 3) / 4), // base64
    picture: pictureTypes.includes(a.mimeType ?? "")
      ? `data:${a.mimeType};base64,${a.data}`
      : undefined,
  }))
  return (
    <div className="grid justify-items-end gap-1">
      <UserBubble
        u={{ text: prompt.text ?? "", mentions: prompt.mentions }}
        files={files}
      />
      <span className="shimmer text-meta text-muted-foreground">Sending…</span>
    </div>
  )
}

/** The files of a user's message, each picture Studio kept with its thumbnail. */
function sentFiles(
  item: ChatItem,
  ctx: Pick<ItemContext, "env" | "chatId">
): ShownFile[] {
  return (item.user?.attachments ?? []).map((a, i) => ({
    ...a,
    picture: a.picture
      ? chatPictureURL(ctx.env, ctx.chatId, item.id, `attachment:${i}`)
      : undefined,
  }))
}

function UserBubble({
  u,
  files,
}: {
  u: Pick<NonNullable<ChatItem["user"]>, "text" | "mentions">
  files: ShownFile[]
}) {
  return (
    <Message align="end">
      <MessageContent>
        {files.length > 0 && (
          // Held to the message's width, where it scrolls: aligned to the end, the row would
          // otherwise take its files' width and run off the thread's start.
          <AttachmentList files={files} className="max-w-full" />
        )}
        {u.text && (
          <Bubble align="end" variant="secondary">
            <BubbleContent className="whitespace-pre-wrap">
              <MentionedText text={u.text} mentions={u.mentions ?? undefined} />
            </BubbleContent>
          </Bubble>
        )}
      </MessageContent>
    </Message>
  )
}

function Thought({ text, live }: { text: string; live: boolean }) {
  return (
    <Collapsible className="group/thought min-w-0 text-xs text-muted-foreground">
      <CollapsibleTrigger className="flex items-center gap-1 outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring/30">
        <CaretRightIcon className="size-3 transition-transform group-data-[open]/thought:rotate-90" />
        <span className={cn(live && "shimmer")}>
          {live ? "Thinking…" : "Thought it through"}
        </span>
      </CollapsibleTrigger>
      <CollapsibleContent className="mt-1.5 border-l-2 pl-3">
        <Markdown text={text} />
      </CollapsibleContent>
    </Collapsible>
  )
}

function Truncated() {
  return (
    <p className="mt-1 text-muted-foreground">
      The rest of this message was too long to keep.
    </p>
  )
}

/** Usage the agent reported for a turn, as one muted line; empty if it reported none. */
export function turnUsage(t: ChatTurn): string {
  const u = t.usage
  if (!u) return ""
  const parts: string[] = []
  const tokens = u.tokens as
    | { totalTokens?: number; inputTokens?: number; outputTokens?: number }
    | undefined
  const total =
    tokens?.totalTokens ??
    (tokens?.inputTokens !== undefined || tokens?.outputTokens !== undefined
      ? (tokens.inputTokens ?? 0) + (tokens.outputTokens ?? 0)
      : undefined)
  if (total !== undefined) parts.push(`${total.toLocaleString()} tokens`)
  const cost = u.cost as { amount?: number; currency?: string } | undefined
  if (typeof cost?.amount === "number") {
    parts.push(
      `${cost.amount.toLocaleString(undefined, {
        style: "currency",
        currency: cost.currency || "USD",
        maximumFractionDigits: 4,
      })} so far`
    )
  }
  // How full the context is shows beside the composer instead (context-meter.tsx).
  return parts.join(" · ")
}
