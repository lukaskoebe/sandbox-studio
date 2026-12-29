import { useEffect, useRef, useState } from "react"
import type { KeyboardEvent } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import {
  CaretDownIcon,
  PlusIcon,
  RobotIcon,
  TerminalIcon,
  XIcon,
} from "@phosphor-icons/react"
import { Terminal } from "@/components/terminal"
import { PictureDialog } from "@/components/terminal-pictures"
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog"
import { Button } from "@/components/ui/button"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuShortcut,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import { Spinner } from "@/components/ui/spinner"
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip"
import {
  $api,
  errorMessage,
  type Sandbox,
  type Terminal as Session,
} from "@/lib/api/client"
import {
  runsProgram,
  sessionKeys,
  sortTerminals,
  terminalCommand,
  terminalURL,
} from "@/lib/terminals"
import {
  pictureOf,
  useTerminalPictures,
  type OpenPicture,
} from "@/lib/terminal-pictures"
import { useTerminalTheme } from "@/lib/theme"
import { cn } from "@/lib/utils"
import { takeForTerminal } from "@/lib/shared"
import { pasteFile } from "@/lib/workspace-upload"
import { usePreviewSetting } from "@/lib/preview-setting"
import { openPreviewTab, parseSandboxLocalLink } from "@/lib/previews"

const terminalsPath = "/api/environments/{env}/sandboxes/{id}/terminals"

/**
 * The Terminal tab: the guest's tmux sessions as a strip of tabs over the one in view. Sessions
 * outlive the browser, and those an agent starts show up too. Each one opened here stays
 * mounted while hidden, so switching keeps its scrollback and connection.
 */
export function Terminals({
  env,
  sandbox: sb,
  term,
  visible,
  suspended,
  roomy,
  newSession,
  onPicture,
  onTerm,
}: {
  env: string
  sandbox: Sandbox
  /** The session the URL names; the first visit opens "main". */
  term?: string
  /** Whether the Terminal tab is the one in view. */
  visible: boolean
  suspended: boolean
  /** The terminals are the page: their tabs are a row of it, tall enough to read and to tap. */
  roomy?: boolean
  /** Starts the agent in a terminal of its own, offered beside a new shell. */
  newSession?: { start: () => void; disabled: boolean }
  /** Shows a picture the terminal names; without it, it opens over the page. */
  onPicture?: (picture: OpenPicture) => void
  onTerm: (name: string | undefined) => void
}) {
  const queryClient = useQueryClient()
  const path = { env, id: sb.id }
  const previews = usePreviewSetting()
  // localhost in the sandbox's terminal is the sandbox, not the user's machine.
  const openLocalLink = (uri: string) => {
    const local = parseSandboxLocalLink(uri)
    if (!local) return false
    if (previews.enabled)
      void openPreviewTab(env, sb.id, local.port, false, local.path)
    else
      toast.info(`Port ${local.port} is on the computer`, {
        description: "Turn on previews in Settings → General to open it.",
      })
    return true
  }
  const sessions = $api.useQuery(
    "get",
    terminalsPath,
    { params: { path } },
    { refetchInterval: 5000, enabled: !suspended }
  )
  const refetch = () =>
    queryClient.invalidateQueries({ queryKey: ["get", terminalsPath] })
  const close = $api.useMutation(
    "delete",
    "/api/environments/{env}/sandboxes/{id}/terminals/{name}",
    { onSettled: refetch }
  )
  const rename = $api.useMutation(
    "put",
    "/api/environments/{env}/sandboxes/{id}/terminals/{name}/title",
    { onSettled: refetch }
  )
  // Sessions being closed leave the list until the guest no longer reports them.
  const [closing, setClosing] = useState<ReadonlySet<string>>(new Set())
  const listed = sortTerminals(sessions.data ?? []).filter(
    (s) => !closing.has(s.name)
  )
  const names = listed.map((s) => s.name)
  // Closing the last session leaves none open until a new one is asked for.
  const [none, setNone] = useState(false)
  const current =
    term ??
    (none
      ? undefined
      : ((names.includes("main") ? "main" : names.at(0)) ??
        (sessions.data ? "main" : undefined)))
  const [mounted, setMounted] = useState<string[]>([])
  useEffect(() => {
    if (!current) return
    setMounted((prev) => (prev.includes(current) ? prev : [...prev, current]))
  }, [current])
  useEffect(() => {
    if (!sessions.data) return
    const live = new Set(sessions.data.map((s) => s.name))
    setClosing((prev) => {
      const still = new Set([...prev].filter((n) => live.has(n)))
      return still.size === prev.size ? prev : still
    })
  }, [sessions.data])
  const pictures = useTerminalPictures(env, sb.id, current, visible)
  const [picture, setPicture] = useState<OpenPicture>()
  // A session that closes while asking first, after the user said yes.
  const [confirm, setConfirm] = useState<Session>()

  const drop = (name: string) => {
    setClosing((prev) => new Set(prev).add(name))
    setMounted((prev) => prev.filter((n) => n !== name))
    if (name !== current) return
    const next = names.find((n) => n !== name)
    if (!next) setNone(true)
    onTerm(next)
  }
  const end = (name: string) => {
    drop(name)
    close.mutate({ params: { path: { ...path, name } } })
  }
  const ask = (name: string) => {
    const s = listed.find((x) => x.name === name)
    if (s && runsProgram(s)) setConfirm(s)
    else end(name)
  }
  const open = (name: string) => {
    setNone(false)
    onTerm(name)
  }
  const fresh = () => {
    if (!names.includes("main") && !mounted.includes("main")) return "main"
    let n = 2
    while (names.includes(String(n)) || mounted.includes(String(n))) n++
    return String(n)
  }
  const openFresh = () => {
    open(fresh())
    // The guest names the new shell once tmux has started it.
    setTimeout(refetch, 800)
  }
  const dark = useTerminalTheme() === "dark"

  if (!current) {
    if (!visible) return null
    if (!none) return <Spinner className="m-auto" />
    return (
      <div
        className={cn(
          "m-auto grid justify-items-center gap-3 text-center text-xs",
          dark ? "text-(--wb-term-fg)/70" : "text-muted-foreground"
        )}
      >
        No terminal open
        <span className="flex gap-2">
          {newSession && (
            <Button
              size="sm"
              disabled={newSession.disabled}
              onClick={newSession.start}
            >
              <RobotIcon />
              New session
            </Button>
          )}
          <Button size="sm" variant="secondary" onClick={openFresh}>
            <PlusIcon />
            New shell
          </Button>
        </span>
      </div>
    )
  }

  const all = [...new Set([...names, ...mounted])]
  const byName = new Map(listed.map((s) => [s.name, s]))
  const step = (by: number) => {
    const i = all.indexOf(current)
    open(all[(i + by + all.length) % all.length])
  }
  // Captured before xterm sees the keys, which would send them to the shell.
  const onKeyDownCapture = (e: KeyboardEvent) => {
    if (!e.altKey || !e.shiftKey || e.ctrlKey || e.metaKey) return
    const act = {
      KeyT: openFresh,
      KeyW: () => ask(current),
      BracketLeft: () => step(-1),
      BracketRight: () => step(1),
    }[e.code]
    if (!act) return
    e.preventDefault()
    e.stopPropagation()
    act()
  }

  return (
    <div
      className={cn("flex min-h-0 flex-1 flex-col", !visible && "hidden")}
      onKeyDownCapture={onKeyDownCapture}
    >
      <div
        role="tablist"
        aria-label="Terminal sessions"
        className={cn(
          "flex shrink-0 [scrollbar-width:none] items-stretch overflow-x-auto border-b",
          roomy ? "h-8 max-md:h-11" : "h-6",
          dark
            ? "border-white/8 bg-black/25 text-(--wb-term-fg)/65"
            : "bg-foreground/[0.035] text-muted-foreground"
        )}
      >
        {all.map((name, i) => (
          <SessionTab
            key={name}
            name={name}
            session={byName.get(name)}
            active={name === current}
            dark={dark}
            roomy={roomy}
            last={i === all.length - 1}
            onOpen={() => open(name)}
            onClose={() => ask(name)}
            onRename={(title, failed) =>
              rename.mutate(
                { params: { path: { ...path, name } }, body: { title } },
                {
                  onError: (e) => {
                    failed()
                    toast.error(errorMessage(e))
                  },
                }
              )
            }
          />
        ))}
        {newSession ? (
          <DropdownMenu>
            <DropdownMenuTrigger
              aria-label="New session"
              className={cn(
                "flex shrink-0 items-center gap-1.5 px-3 font-mono text-xs whitespace-nowrap outline-none focus-visible:ring-1 focus-visible:ring-ring focus-visible:ring-inset",
                dark ? "hover:text-(--wb-term-fg)" : "hover:text-foreground"
              )}
            >
              <PlusIcon className="size-3" />
              <span className="max-md:hidden">New session</span>
              <CaretDownIcon className="size-2.5 opacity-70 max-md:hidden" />
            </DropdownMenuTrigger>
            <DropdownMenuContent align="start">
              <DropdownMenuItem
                disabled={newSession.disabled}
                title="Start Claude Code again beside the sessions that run, with a fresh context"
                onClick={newSession.start}
              >
                <RobotIcon />
                Claude Code
              </DropdownMenuItem>
              <DropdownMenuItem onClick={openFresh}>
                <TerminalIcon />
                Shell
                <DropdownMenuShortcut>{sessionKeys.open}</DropdownMenuShortcut>
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        ) : (
          <Tooltip>
            <TooltipTrigger
              delay={400}
              render={
                <button
                  type="button"
                  aria-label="New shell"
                  onClick={openFresh}
                  className={cn(
                    "flex shrink-0 items-center px-2 outline-none focus-visible:ring-1 focus-visible:ring-ring focus-visible:ring-inset",
                    dark ? "hover:text-(--wb-term-fg)" : "hover:text-foreground"
                  )}
                />
              }
            >
              <PlusIcon className="size-3" />
            </TooltipTrigger>
            <TooltipContent side="bottom">
              New shell · {sessionKeys.open}
            </TooltipContent>
          </Tooltip>
        )}
      </div>
      <div className="relative flex min-h-0 flex-1">
        {mounted.map((name) => (
          <Terminal
            key={name}
            url={terminalURL(env, sb.id, name)}
            active={visible && name === current}
            suspended={suspended}
            onExit={() => drop(name)}
            onPasteFile={(file) => pasteFile(env, sb.id, file, name)}
            takeShared={() => takeForTerminal(sb.id)}
            onLink={openLocalLink}
            // Only the one in view takes clicks, and pictures are its.
            pictureOf={(ref) =>
              pictureOf(ref, pictures, byName.get(name)?.path)
            }
            onPicture={onPicture ?? setPicture}
          />
        ))}
      </div>
      <PictureDialog
        env={env}
        sandboxId={sb.id}
        picture={picture}
        onClose={() => setPicture(undefined)}
      />
      <AlertDialog
        open={!!confirm}
        onOpenChange={(o) => !o && setConfirm(undefined)}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Close {confirm?.label}?</AlertDialogTitle>
            <AlertDialogDescription>
              {confirm?.program} runs in it, and ends with it.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              onClick={() => {
                if (confirm) end(confirm.name)
                setConfirm(undefined)
              }}
            >
              Close
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  )
}

/**
 * One session in the strip: its icon, label and what it does, with × on hover. Double-click
 * renames it; the tooltip says what runs, where, and the keys.
 */
function SessionTab({
  name,
  session: s,
  active,
  dark,
  roomy,
  last,
  onOpen,
  onClose,
  onRename,
}: {
  name: string
  /** What the guest last said of it; a session just opened has no report yet. */
  session?: Session
  active: boolean
  dark: boolean
  roomy?: boolean
  last: boolean
  onOpen: () => void
  onClose: () => void
  onRename: (title: string, failed: () => void) => void
}) {
  const [editing, setEditing] = useState(false)
  // A new name shows until the guest reports it.
  const [renamed, setRenamed] = useState<string>()
  useEffect(() => setRenamed(undefined), [s?.label])
  const label = renamed ?? s?.label ?? name
  const input = useRef<HTMLInputElement>(null)
  useEffect(() => {
    if (editing) input.current?.select()
  }, [editing])
  // A title of Claude Code's may be longer than a name can be.
  const before = s?.title ?? label.slice(0, 40).trim()
  const save = () => {
    const title = input.current?.value.trim() ?? ""
    setEditing(false)
    // Left as it was, the tab keeps following the conversation.
    if (title === input.current?.defaultValue) return
    setRenamed(title || undefined)
    onRename(title, () => setRenamed(undefined))
  }
  const Icon = s?.harness || s?.state === "working" ? RobotIcon : TerminalIcon
  return (
    <div
      className={cn(
        "group/tab flex shrink-0 items-stretch border-t-2 border-r border-t-transparent",
        dark ? "border-r-white/8" : "border-r-border",
        last && "border-r-0",
        active &&
          (dark
            ? "border-t-primary bg-(--wb-term-bg) text-(--wb-term-fg)"
            : "border-t-primary bg-[#fbfcfc] text-foreground")
      )}
    >
      <Tooltip>
        <TooltipTrigger
          delay={600}
          render={
            <button
              type="button"
              role="tab"
              aria-selected={active}
              onClick={onOpen}
              onDoubleClick={() => setEditing(true)}
              className={cn(
                "flex max-w-56 items-center gap-1.5 font-mono whitespace-nowrap outline-none focus-visible:ring-1 focus-visible:ring-ring focus-visible:ring-inset",
                roomy ? "pr-1.5 pl-3 text-xs" : "pr-1 pl-2 text-caption",
                !active &&
                  (dark ? "hover:text-(--wb-term-fg)" : "hover:text-foreground")
              )}
            />
          }
        >
          <Icon className="size-3 shrink-0" />
          {editing ? (
            <input
              ref={input}
              aria-label={`Name of ${label}`}
              defaultValue={before}
              maxLength={40}
              onClick={(e) => e.stopPropagation()}
              onKeyDown={(e) => {
                e.stopPropagation()
                if (e.key === "Enter") save()
                if (e.key === "Escape") setEditing(false)
              }}
              onBlur={save}
              className="w-28 bg-transparent font-mono outline-none"
            />
          ) : (
            <span className="min-w-0 truncate">{label}</span>
          )}
          {s?.state === "working" && (
            <span
              aria-label="working"
              className="size-1.5 shrink-0 animate-pulse rounded-full bg-(--st-running)"
            />
          )}
          {s?.state === "busy" && (
            <span
              aria-label="a program runs"
              className="size-1.5 shrink-0 rounded-full ring-1 ring-current ring-inset"
            />
          )}
        </TooltipTrigger>
        <TooltipContent
          side="bottom"
          align="start"
          className="grid max-w-md justify-items-start gap-0.5 font-mono text-caption"
        >
          <span>{s ? terminalCommand(s) : name}</span>
          {s?.path && <span className="opacity-75">in {s.path}</span>}
          <span className="opacity-60">
            Double-click to rename · {sessionKeys.next} next
          </span>
        </TooltipContent>
      </Tooltip>
      <button
        type="button"
        aria-label={`Close ${label}`}
        title={`Close · ${sessionKeys.close}`}
        onClick={onClose}
        className={cn(
          "flex items-center pr-1.5 pl-0.5 opacity-0 outline-none group-hover/tab:opacity-70 hover:opacity-100! focus-visible:opacity-100",
          active && "opacity-50"
        )}
      >
        <XIcon className="size-2.5" />
      </button>
    </div>
  )
}
