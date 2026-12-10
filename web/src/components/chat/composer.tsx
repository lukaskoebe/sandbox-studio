import {
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type ClipboardEvent,
  type KeyboardEvent,
  type ReactNode,
} from "react"
import { ArrowUpIcon, PaperclipIcon, StopIcon } from "@phosphor-icons/react"
import { AttachmentList, useFilePictures } from "@/components/chat/attachments"
import {
  MentionBackdrop,
  MentionPicker,
  useMentionChats,
  useMentionIndex,
  usePicks,
} from "@/components/chat/mention-picker"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import { Textarea } from "@/components/ui/textarea"
import type { components } from "@/lib/api/schema.gen"
import { maxAttachmentBytes, readBase64 } from "@/lib/chats"
import { pastedFiles } from "@/lib/clipboard"
import {
  loadDraft,
  recallList,
  rememberSent,
  saveDraft,
  sentHistory,
} from "@/lib/drafts"
import { isComposing } from "@/lib/keys"
import {
  activeQuery,
  chatMention,
  keptMentions,
  listenForMentions,
  mentionText,
  rankChats,
  type Candidate,
  type ChatCandidate,
  type Mention,
} from "@/lib/mentions"
import { cn, formatBytes } from "@/lib/utils"

export type Prompt = components["schemas"]["PromptRequest"]

/** At most this many files per message. */
const maxFiles = 20

/**
 * Where the person writes to the agent: Enter sends, Shift+Enter starts a new line.
 * Files come from the paperclip or a paste; together they stay under the 10 MiB the server
 * takes. While the agent works, Stop joins the send button, and what is sent goes into the
 * running turn; with Alt it waits for the turn to end (onSend's after). With a sandbox to
 * mention files of, @ opens a picker over its workspace, and Files can mention a file here
 * too.
 */
export function Composer({
  onSend,
  onStop,
  running = false,
  disabled,
  placeholder = "Ask for something…",
  autoFocus,
  error,
  errorAction,
  toolbar,
  hint,
  attachments: canAttach = true,
  insert,
  mentionsIn,
  draft,
  history,
  onInput,
  sendLabel,
  className,
}: {
  /**
   * Sends the prompt; resolves true when it went through, so the draft clears. While running,
   * after asks for it to wait for the turn to end rather than go into it.
   */
  onSend: (p: Prompt, opts: { after: boolean }) => Promise<boolean>
  onStop?: () => void
  running?: boolean
  /** Why nothing can be sent right now, shown instead of the box. */
  disabled?: string
  placeholder?: string
  autoFocus?: boolean
  error?: string
  /** What fixes error, such as a sign-in link, shown after it. */
  errorAction?: ReactNode
  /** A row above the text, inside the box: the teammate page's modes and sandbox. */
  toolbar?: ReactNode
  /** A short note beside the buttons. */
  hint?: ReactNode
  /** Whether files can be attached; without, the paperclip is gone and pasted files ignored. */
  attachments?: boolean
  /** Text to put in the draft, such as a queued message taken back to edit; once per id. */
  insert?: { id: string; text: string }
  /**
   * The sandbox whose workspace files @ mentions; the environment's other chats can be
   * mentioned too, all but chat, the one the composer is for.
   */
  mentionsIn?: { env: string; sandbox: string; chat?: string }
  /**
   * Where the unsent text, files and mentions are kept while the composer is away, such as
   * a chat's ID: navigating back brings them back.
   */
  draft?: string
  /**
   * The user's earlier messages here, oldest first, such as a chat's: Up in an empty box
   * brings the last one back and walks on from there, as a shell's history does. What this
   * tab sent from the composer joins them.
   */
  history?: string[]
  /** Called as the user types, such as to start the computer the message is for. */
  onInput?: () => void
  /** What sending does, in words on the button, such as "Add task"; without, an arrow. */
  sendLabel?: string
  className?: string
}) {
  const [text, setText] = useState(() => loadDraft(draft).text)
  const [inserted, setInserted] = useState<string>()
  if (insert && insert.id !== inserted) {
    setInserted(insert.id)
    setText((t) => (t.trim() ? `${t}\n\n${insert.text}` : insert.text))
  }
  const [files, setFiles] = useState<File[]>(() => loadDraft(draft).files)
  const pictures = useFilePictures(files)
  const [problem, setProblem] = useState<string>()
  const [sending, setSending] = useState(false)
  const [stopping, setStopping] = useState(false)
  const input = useRef<HTMLInputElement>(null)
  const area = useRef<HTMLTextAreaElement>(null)
  const boxRef = useRef<HTMLDivElement>(null)
  const backdrop = useRef<HTMLDivElement>(null)
  const size = files.reduce((n, f) => n + f.size, 0)

  // Mentions: what the picker added, kept while the text still has them.
  const [mentions, setMentions] = useState<Mention[]>(
    () => loadDraft(draft).mentions
  )
  // Recall: which earlier message Up brought into the empty box, counted from the newest.
  const [recall, setRecall] = useState<number>()
  // Another draft key, as when one composer moves to another chat, swaps the drafts.
  const [draftKey, setDraftKey] = useState(draft)
  if (draft !== draftKey) {
    const d = loadDraft(draft)
    setDraftKey(draft)
    setRecall(undefined)
    setText(d.text)
    setFiles(d.files)
    setMentions(d.mentions)
  }
  useEffect(() => {
    saveDraft(draftKey, { text, files, mentions })
  }, [draftKey, text, files, mentions])
  const recallable = () => recallList(history ?? [], sentHistory(draftKey))
  // Moves through the earlier messages: older with Up, newer with Down. False when there is
  // nowhere to go, so the key does what it does in any text box.
  const recallBy = (older: boolean) => {
    const list = recallable()
    const at = (recall ?? -1) + (older ? 1 : -1)
    if (at >= list.length || at < -1) return false
    setRecall(at === -1 ? undefined : at)
    // Down past the newest empties the box again.
    setText(at === -1 ? "" : list[list.length - 1 - at])
    return true
  }
  const [caret, setCaret] = useState(0)
  // The @ that Esc closed the picker at, so it stays closed until another.
  const [dismissed, setDismissed] = useState<number>()
  const [active, setActive] = useState(0)
  const pickerId = useId()
  const at = mentionsIn ? activeQuery(text, caret) : undefined
  const picking = !!at && at.at !== dismissed
  const { index, all } = useMentionIndex(
    mentionsIn?.env ?? "",
    mentionsIn?.sandbox ?? "",
    picking
  )
  const picks = usePicks(all, at?.query ?? "")
  const mentionChats = useMentionChats(mentionsIn?.env ?? "", picking)
  const chatPicks = useMemo(
    () =>
      picking ? rankChats(mentionChats.chats, at.query, mentionsIn?.chat) : [],
    [picking, mentionChats.chats, at?.query, mentionsIn?.chat]
  )
  const options = picks.shown.length + chatPicks.length
  const [shownQuery, setShownQuery] = useState<string>()
  if (picking && at.query !== shownQuery) {
    setShownQuery(at.query)
    setActive(0)
  }

  /** Replaces the text from..to and puts the caret after the replacement. */
  const splice = (from: number, to: number, with_: string) => {
    const next = text.slice(0, from) + with_ + text.slice(to)
    const pos = from + with_.length
    setText(next)
    setCaret(pos)
    requestAnimationFrame(() => {
      area.current?.focus()
      area.current?.setSelectionRange(pos, pos)
    })
  }
  const pick = (c: Candidate) => {
    if (!at) return
    const end = at.at + 1 + at.query.length
    // A folder narrows the picker to what is in it.
    if (c.folder) return splice(at.at, end, `@${c.path}`)
    const m: Mention = { path: c.path }
    if (picks.lines.start) m.start = picks.lines.start
    if (picks.lines.end) m.end = picks.lines.end
    setMentions((list) => [...list, m])
    const after = text[end] === " " ? "" : " "
    splice(at.at, end, mentionText(m) + after)
  }
  const pickChat = (c: ChatCandidate) => {
    if (!at) return
    const end = at.at + 1 + at.query.length
    const m = chatMention(c, keptMentions(text, mentions))
    setMentions((list) => [...list, m])
    const after = text[end] === " " ? "" : " "
    splice(at.at, end, mentionText(m) + after)
  }
  const pickAt = (i: number) => {
    const fileOptions = picks.shown.length
    if (i < fileOptions) pick(picks.shown[i])
    else pickChat(chatPicks[i - fileOptions])
  }

  // Files mentions a file here: at the caret, with a space before it.
  const latest = useRef({ text, caret })
  latest.current = { text, caret }
  const sandbox = mentionsIn?.sandbox
  useEffect(() => {
    if (!sandbox) return
    return listenForMentions(sandbox, (m) => {
      const { text: t, caret: c } = latest.current
      const before = c > 0 && !/\s/.test(t[c - 1]) ? " " : ""
      const added = `${before}${mentionText(m)} `
      const next = t.slice(0, c) + added + t.slice(c)
      const pos = c + added.length
      setMentions((list) => [...list, m])
      setText(next)
      setCaret(pos)
      requestAnimationFrame(() => {
        area.current?.focus()
        area.current?.setSelectionRange(pos, pos)
      })
    })
  }, [sandbox])

  const add = (list: File[]) => {
    if (list.length === 0) return
    const next = [...files, ...list]
    if (next.length > maxFiles) {
      setProblem(`You can attach up to ${maxFiles} files to one message.`)
      return
    }
    const total = next.reduce((n, f) => n + f.size, 0)
    if (total > maxAttachmentBytes) {
      setProblem(
        `Attachments can add up to ${formatBytes(maxAttachmentBytes)} per message; these would be ${formatBytes(total)}.`
      )
      return
    }
    setProblem(undefined)
    setFiles(next)
  }

  const send = async (after = false) => {
    if (sending || disabled) return
    if (!text.trim() && files.length === 0) return
    setSending(true)
    const sentDraft = { text, files, mentions }
    // The message leaves the box at once, and comes back if it didn't go, ahead of anything
    // typed meanwhile.
    const restore = () => {
      setText((t) => (t.trim() ? `${sentDraft.text}\n\n${t}` : sentDraft.text))
      setFiles((f) => [...sentDraft.files, ...f])
      setMentions((m) => [...sentDraft.mentions, ...m])
    }
    const sent = keptMentions(text, mentions)
    rememberSent(draftKey, text.trim())
    setRecall(undefined)
    // It leaves before its files are read, so what is typed meanwhile stays.
    setText("")
    setFiles([])
    setMentions([])
    setProblem(undefined)
    try {
      const attachments = await Promise.all(
        files.map(async (f) => ({
          name: f.name,
          mimeType: f.type || undefined,
          data: await readBase64(f),
        }))
      )
      const ok = await onSend(
        {
          text: text.trim() || undefined,
          attachments: attachments.length > 0 ? attachments : undefined,
          mentions: sent.length > 0 ? sent : undefined,
        },
        { after: running && after }
      )
      if (!ok) restore()
    } catch (err) {
      restore()
      setProblem(err instanceof Error ? err.message : String(err))
    } finally {
      setSending(false)
    }
  }

  const stop = () => {
    if (!onStop) return
    setStopping(true)
    onStop()
    // The stream reports when the turn ends; stop showing progress after a moment either way.
    setTimeout(() => setStopping(false), 3000)
  }

  const onKeyDown = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if (picking && !isComposing(e)) {
      const n = options
      const key = e.key
      if ((key === "ArrowDown" || key === "ArrowUp") && n > 0) {
        e.preventDefault()
        setActive((i) => (i + (key === "ArrowDown" ? 1 : n - 1)) % n)
        return
      }
      if ((key === "Enter" || key === "Tab") && !e.shiftKey && n > 0) {
        e.preventDefault()
        pickAt(Math.min(active, n - 1))
        return
      }
      if (key === "Escape") {
        e.preventDefault()
        e.stopPropagation()
        setDismissed(at.at)
        return
      }
    }
    // Up in an empty box, or while walking the earlier messages with the caret on the first
    // line, brings an older one; Down on the last line a newer one, and at last the empty box.
    if (
      (e.key === "ArrowUp" || e.key === "ArrowDown") &&
      !e.shiftKey &&
      !e.altKey &&
      !e.ctrlKey &&
      !e.metaKey &&
      !isComposing(e)
    ) {
      const el = e.currentTarget
      const collapsed = el.selectionStart === el.selectionEnd
      const up = e.key === "ArrowUp"
      const edge = up
        ? !text.slice(0, el.selectionStart).includes("\n")
        : !text.slice(el.selectionEnd).includes("\n")
      const walking = recall !== undefined
      if (collapsed && edge && (walking || (up && !text)) && recallBy(up)) {
        e.preventDefault()
        // The caret goes to the end, where typing continues the message.
        requestAnimationFrame(() => {
          const end = el.value.length
          el.setSelectionRange(end, end)
        })
        return
      }
    }
    if (e.key === "Enter" && !e.shiftKey && !isComposing(e)) {
      e.preventDefault()
      void send(e.altKey)
    }
  }
  // A paste in the Linux app reads its pictures a moment later; they join what is there then.
  const addLater = useRef(add)
  addLater.current = add
  const onPaste = (e: ClipboardEvent<HTMLTextAreaElement>) => {
    if (!canAttach) return
    const pasted = pastedFiles(e.nativeEvent)
    if (!pasted) return
    e.preventDefault()
    if (Array.isArray(pasted)) add(pasted)
    else void pasted.then((f) => addLater.current(f))
  }

  if (disabled) {
    return (
      <p className="rounded-lg border border-dashed px-3 py-2.5 text-center text-xs text-muted-foreground">
        {disabled}
      </p>
    )
  }

  const shown = problem ?? error
  return (
    <div className="grid grid-cols-1 gap-1.5">
      <div
        ref={boxRef}
        className={cn(
          "grid grid-cols-1 gap-2 rounded-lg border bg-background p-2 shadow-xs focus-within:border-ring focus-within:ring-2 focus-within:ring-ring/30",
          shown && "border-destructive/60",
          className
        )}
      >
        {toolbar}
        {files.length > 0 && (
          <AttachmentList
            files={files.map((f, i) => ({
              name: f.name,
              mimeType: f.type,
              size: f.size,
              picture: pictures[i],
            }))}
            onRemove={(i) => {
              setFiles(files.filter((_, j) => j !== i))
              setProblem(undefined)
            }}
          />
        )}
        {picking && (
          <MentionPicker
            anchor={boxRef}
            id={pickerId}
            query={at.query}
            picks={picks.shown}
            chats={chatPicks}
            names={mentionChats.names}
            active={active}
            total={index.data?.paths?.length ?? 0}
            loading={index.isPending}
            error={index.error}
            onPick={pick}
            onPickChat={pickChat}
            onHover={setActive}
          />
        )}
        <div className="relative grid">
          <MentionBackdrop
            ref={backdrop}
            text={text}
            mentions={mentions}
            className="p-1 text-sm md:text-xs/relaxed"
          />
          <Textarea
            ref={area}
            value={text}
            onChange={(e) => {
              setText(e.target.value)
              // An edit makes the recalled message the user's own draft.
              setRecall(undefined)
              setCaret(e.target.selectionStart)
              if (e.target.value.trim()) onInput?.()
            }}
            onSelect={(e) => setCaret(e.currentTarget.selectionStart)}
            onScroll={(e) => {
              if (backdrop.current)
                backdrop.current.scrollTop = e.currentTarget.scrollTop
            }}
            onBlur={() => setDismissed(at?.at)}
            onFocus={() => setDismissed(undefined)}
            onKeyDown={onKeyDown}
            onPaste={onPaste}
            placeholder={placeholder}
            autoFocus={autoFocus}
            aria-label="Message"
            aria-controls={picking ? pickerId : undefined}
            aria-activedescendant={
              picking && options > 0
                ? `${pickerId}-${Math.min(active, options - 1)}`
                : undefined
            }
            aria-autocomplete={mentionsIn ? "list" : undefined}
            className="relative max-h-60 min-h-12 resize-none border-0 bg-transparent p-1 shadow-none focus-visible:ring-0 dark:bg-transparent"
          />
        </div>
        <div className="flex items-center gap-1.5">
          <input
            ref={input}
            type="file"
            multiple
            hidden
            onChange={(e) => {
              add([...(e.target.files ?? [])])
              e.target.value = ""
            }}
          />
          {canAttach && (
            <Button
              variant="ghost"
              size="icon-sm"
              aria-label="Attach files"
              title="Attach files"
              onClick={() => input.current?.click()}
            >
              <PaperclipIcon />
            </Button>
          )}
          {hint && (
            <span className="min-w-0 truncate px-1 text-xs text-muted-foreground">
              {hint}
            </span>
          )}
          {size > 0 && (
            <span className="text-xs text-muted-foreground tabular-nums">
              {formatBytes(size)} of {formatBytes(maxAttachmentBytes)}
            </span>
          )}
          {running && (
            <Button
              size="sm"
              variant="outline"
              className="ml-auto"
              disabled={stopping}
              onClick={stop}
            >
              {stopping ? <Spinner /> : <StopIcon weight="fill" />}
              Stop
            </Button>
          )}
          <Button
            size={sendLabel && !running ? "sm" : "icon-sm"}
            className={cn("shrink-0", !running && "ml-auto")}
            aria-label={running ? "Send now" : (sendLabel ?? "Send")}
            title={
              running
                ? "Send now (Enter): it goes into this turn. With Alt, it waits for the turn to end"
                : `${sendLabel ?? "Send"} (Enter)`
            }
            disabled={sending || (!text.trim() && files.length === 0)}
            onClick={(e) => void send(e.altKey)}
          >
            {sending ? <Spinner /> : <ArrowUpIcon />}
            {sendLabel && !running && sendLabel}
          </Button>
        </div>
      </div>
      {shown && (
        <p role="alert" className="px-1 text-xs text-destructive">
          {shown}
          {shown === error && errorAction && <> · {errorAction}</>}
        </p>
      )}
    </div>
  )
}
