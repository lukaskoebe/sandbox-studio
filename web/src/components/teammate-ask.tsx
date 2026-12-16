import { useState } from "react"
import { Link } from "@tanstack/react-router"
import { ChatsTeardropIcon } from "@phosphor-icons/react"
import { Markdown } from "@/components/chat/markdown"
import { useAnswer } from "@/components/schedule-proposal"
import { securityLevels } from "@/components/security-level"
import { Button } from "@/components/ui/button"
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover"
import { Spinner } from "@/components/ui/spinner"
import { textareaClass } from "@/components/memory-dialogs"
import type { Approval } from "@/lib/api/client"
import type { ChatItem } from "@/lib/chats"

const levelLabel = (level?: string) =>
  securityLevels.find((l) => l.value === level)?.label ?? level

/** What Allow does: lets the teammate ask from now on, or this question through. */
const allowWords = (each?: boolean) => (each ? "Allow this one" : "Allow")

/** The list's buttons for a question to another teammate. */
export function TeammateAskActions({ approval }: { approval: Approval }) {
  const { send, busy, pending } = useAnswer(approval)
  return (
    <>
      <Button
        size="sm"
        variant="outline"
        disabled={pending}
        onClick={() => send("deny")}
      >
        {busy("deny") && <Spinner />}
        Deny
      </Button>
      <Button size="sm" disabled={pending} onClick={() => send("allow")}>
        {busy("allow") && <Spinner />}
        {allowWords(approval.teammateAsk?.each)}
      </Button>
    </>
  )
}

/**
 * Answers a teammate.ask card: a teammate wants to ask another a question with `studio ask`
 * (docs/teammates.md#questions-between-teammates). Allow lets it ask that teammate from now on;
 * when the other's security level is more open, only this question through.
 */
export function TeammateAskDecision({ approval }: { approval: Approval }) {
  const p = approval.teammateAsk
  const { send, busy, pending } = useAnswer(approval)
  const [note, setNote] = useState("")
  if (!p) return null
  return (
    <div className="grid min-w-0 gap-2 text-xs">
      <div
        className="max-h-60 min-w-0 overflow-y-auto rounded-(--radius) border bg-muted/30 px-3 py-2"
        aria-label="The question"
      >
        <Markdown text={p.question} />
      </div>
      <p className="text-muted-foreground">
        {p.to}
        {p.toRole ? ` (${p.toRole})` : ""} answers with its own computer, MCP
        servers and secrets, and what it knows can be in the answer, which goes
        into {p.from}'s chat.
      </p>
      <p className={p.each ? "text-foreground" : "text-muted-foreground"}>
        {p.each
          ? `${p.to}'s security level is ${levelLabel(p.toLevel)}, more open than ${p.from}'s ${levelLabel(p.fromLevel)}: it can reach what ${p.from} may not. So each question asks you.`
          : `Allow lets ${p.from} ask ${p.to} from now on, until you revoke it in Standing answers.`}
      </p>
      <Link
        to="/e/$env/chats/$chat"
        params={{ env: approval.environmentId, chat: p.chatId }}
        className="justify-self-start text-muted-foreground underline-offset-2 hover:underline"
      >
        In {p.from}'s chat “{p.chat}”
      </Link>
      {approval.status === "pending" && (
        <div className="flex flex-wrap items-center justify-end gap-1.5">
          <Popover>
            <PopoverTrigger
              render={<Button variant="outline" size="sm" disabled={pending} />}
            >
              {busy("deny") && <Spinner />}
              Deny…
            </PopoverTrigger>
            <PopoverContent
              align="end"
              className="grid w-80 max-w-[90vw] gap-2"
            >
              <textarea
                aria-label={`Note for ${p.from}`}
                placeholder={`Why, for ${p.from} (optional)`}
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
                onClick={() => send("deny", note.trim())}
              >
                Deny
              </Button>
            </PopoverContent>
          </Popover>
          <Button size="sm" disabled={pending} onClick={() => send("allow")}>
            {busy("allow") && <Spinner />}
            {allowWords(p.each)}
          </Button>
        </div>
      )}
    </div>
  )
}

/**
 * Who sent a question or an answer between teammates: the other teammate, with a link to its
 * chat. The agent is told that it isn't the user's word.
 */
export function FromPeer({
  env,
  peer,
}: {
  env: string
  peer: NonNullable<NonNullable<ChatItem["user"]>["peer"]>
}) {
  return (
    <span className="flex items-center gap-1 text-meta text-muted-foreground">
      <ChatsTeardropIcon className="size-3" aria-hidden />
      <span>
        {peer.event === "question"
          ? `${peer.teammate} asks`
          : peer.event === "answer"
            ? `${peer.teammate} answered`
            : `Studio, no answer from ${peer.teammate}`}
        {peer.chatId && (
          <>
            {" · "}
            <Link
              to="/e/$env/chats/$chat"
              params={{ env, chat: peer.chatId }}
              className="underline-offset-2 hover:text-foreground hover:underline"
            >
              Its chat
            </Link>
          </>
        )}
      </span>
    </span>
  )
}
