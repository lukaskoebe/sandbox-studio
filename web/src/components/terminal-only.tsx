import { useCallback, useEffect, useRef, useState, type ReactNode } from "react"
import { Link } from "@tanstack/react-router"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import {
  CaretRightIcon,
  ChatsIcon,
  GitBranchIcon,
  GlobeIcon,
  KeyIcon,
  PlugsIcon,
  BrainIcon,
  TerminalWindowIcon,
} from "@phosphor-icons/react"
import { Notice } from "@/components/notice"
import {
  PictureDetail,
  PictureDialog,
  PictureList,
} from "@/components/terminal-pictures"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/components/ui/collapsible"
import { Spinner } from "@/components/ui/spinner"
import {
  $api,
  errorMessage,
  fetchClient,
  type Provider,
  type Sandbox,
  type Teammate,
} from "@/lib/api/client"
import type { OpenPicture, TerminalPicture } from "@/lib/terminal-pictures"
import { isTerminalOnly } from "@/lib/teammates"
import { cn } from "@/lib/utils"

/*
 * Terminal only (docs/harnesses.md, terminal only): a teammate on a Claude subscription runs
 * Claude Code in its computer's terminal and signs in there, in Claude Code itself. Studio
 * holds no sign-in, so it starts no chats, check-ins or scheduled runs for it; the teammate's
 * page is its terminal, with a panel beside it, closed at first, of the pictures in its
 * conversation, the sign-in and what Studio still does.
 */

/** The teammate's provider, and whether it makes the teammate terminal only. */
export function useTerminalOnly(env: string, teammate?: Teammate) {
  const providers = $api.useQuery("get", "/api/environments/{env}/providers", {
    params: { path: { env } },
  })
  const provider = (providers.data ?? []).find(
    (p) => p.id === teammate?.providerId
  )
  return { provider, terminalOnly: isTerminalOnly(provider?.kind) }
}

/** What choosing a Claude subscription means, said before the choice. */
export function TerminalOnlyNote({ className }: { className?: string }) {
  return (
    <div className={cn("grid gap-2 text-xs/relaxed", className)}>
      <ul className="grid gap-1 text-muted-foreground">
        <li>
          Runs Claude Code in the computer&apos;s terminal. You sign in there,
          in Claude Code itself; nothing to paste here.
        </li>
        <li>
          The sign-in stays on that computer. Studio doesn&apos;t keep it.
        </li>
        <li>
          The teammate is terminal only: no chats, check-ins or schedules. An
          Anthropic API key gives it those.
        </li>
      </ul>
      <TerminalOnlyChips />
      <ExceptionNote />
    </div>
  )
}

export function TerminalOnlyChips() {
  return (
    <div className="flex flex-wrap gap-1.5">
      <TerminalOnlyBadge />
      <span className="rounded-full border px-1.5 py-0.5 font-control text-caption font-medium">
        No chats or check-ins
      </span>
      <span className="rounded-full bg-(--st-waiting)/15 px-1.5 py-0.5 font-control text-caption font-medium text-(--st-waiting-fg) dark:text-(--st-waiting)">
        Sign-in lives on the computer
      </span>
    </div>
  )
}

/** The one exception to "secrets never enter a computer", in a line or three. */
export function ExceptionNote() {
  return (
    <aside
      aria-label="The one exception"
      className="rounded-(--radius) border border-l-3 border-l-(--st-waiting) bg-(--st-waiting)/5 px-3 py-2 text-xs/relaxed"
    >
      <p className="font-heading font-semibold">
        The one exception to &quot;secrets never enter a computer&quot;
      </p>
      <p className="text-muted-foreground">
        Claude Code keeps its own sign-in on the computer&apos;s disk, where the
        agent can read it. Studio never reads, copies or sends it. Your keys,
        forge credentials and other secrets still never enter a computer.{" "}
        <a
          className="text-foreground underline underline-offset-2"
          href="https://lukaskoebe.github.io/sandbox-studio/secrets/#the-one-exception"
          target="_blank"
          rel="noreferrer"
        >
          What this means
        </a>
      </p>
    </aside>
  )
}

/** The mark of a terminal-only teammate, beside its name. */
export function TerminalOnlyBadge({ className }: { className?: string }) {
  return (
    <span
      className={cn(
        "inline-flex shrink-0 items-center gap-1 rounded-full border px-1.5 py-0.5 font-control text-caption font-medium whitespace-nowrap",
        className
      )}
    >
      <TerminalWindowIcon className="size-3" aria-hidden />
      Terminal only
    </span>
  )
}

/**
 * Claude Code's sign-in in a running computer, as Studio asks Claude Code for it: every 15
 * seconds while it isn't signed in, so the strip finds the sign-in page and goes once it is,
 * every five minutes after; only while the page is in view, and again when it comes back.
 */
export function useClaudeSignIn(env: string, sandbox?: Sandbox) {
  const running = sandbox?.status === "running"
  return $api.useQuery(
    "get",
    "/api/environments/{env}/sandboxes/{id}/claude-sign-in",
    { params: { path: { env, id: sandbox?.id ?? "" } } },
    {
      enabled: !!sandbox && running,
      retry: false,
      refetchInterval: (q) => (q.state.data?.signedIn ? 300_000 : 15_000),
      refetchIntervalInBackground: false,
      refetchOnWindowFocus: true,
    }
  )
}

/**
 * Starts Claude Code in the computer's terminal when no agent session runs there, once per
 * page: the teammate's page opens on it. Returns the session's terminal, and why it didn't
 * start.
 */
export function useClaudeSession(env: string, sandbox?: Sandbox) {
  const running = sandbox?.status === "running"
  const sessions = $api.useQuery(
    "get",
    "/api/environments/{env}/sandboxes/{id}/sessions",
    { params: { path: { env, id: sandbox?.id ?? "" } } },
    { enabled: !!sandbox && running, refetchOnMount: "always" }
  )
  // What another page left in the cache may have ended since, and connecting to a session that
  // ended opens a plain shell under its name.
  const list = sessions.isFetchedAfterMount ? sessions.data : undefined
  const queryClient = useQueryClient()
  const started = useRef<string>(undefined)
  // A start under way is the answer to whoever asks for one meanwhile.
  const underWay = useRef<{ id: string; term: Promise<string | undefined> }>(
    undefined
  )
  const [error, setError] = useState<string>()
  const [starting, setStarting] = useState(false)
  const id = sandbox?.id
  const post = useCallback(async () => {
    if (!id) return
    setStarting(true)
    const r = await fetchClient
      .POST("/api/environments/{env}/sandboxes/{id}/sessions", {
        params: { path: { env, id } },
      })
      .finally(() => {
        underWay.current = undefined
        setStarting(false)
      })
    setError(r.error && errorMessage(r.error))
    void queryClient.invalidateQueries({
      queryKey: ["get", "/api/environments/{env}/sandboxes/{id}/terminals"],
    })
    void queryClient.invalidateQueries({
      queryKey: ["get", "/api/environments/{env}/sandboxes/{id}/sessions"],
    })
    return r.data?.name
  }, [env, id, queryClient])
  const start = useCallback(() => {
    if (!id) return Promise.resolve(undefined)
    if (underWay.current?.id !== id) underWay.current = { id, term: post() }
    return underWay.current.term
  }, [id, post])
  const none = list?.length === 0
  useEffect(() => {
    if (!id || !running || !none || started.current === id) return
    started.current = id
    void start()
  }, [id, running, none, start])
  return {
    error,
    term: list?.at(0)?.name,
    /** How many run; undefined until the computer has said. */
    count: running ? list?.length : undefined,
    starting,
    start,
  }
}

/**
 * The strip above the terminal while Claude Code isn't signed in: the three steps of its own
 * sign-in. Studio finds the page's address in the terminal; the code goes into the terminal.
 */
export function SignInStrip({ url }: { url?: string }) {
  return (
    <section
      aria-label="Sign in to Claude"
      className="flex flex-wrap items-start gap-x-6 gap-y-2 border-b bg-muted/40 px-3 py-2 text-xs"
    >
      <div className="grid gap-1.5">
        <p className="font-heading font-semibold">
          Sign in to Claude here, in Claude Code itself
        </p>
        <ol className="flex flex-wrap items-center gap-x-4 gap-y-1.5">
          <Step n={1}>
            {url ? (
              <a
                href={url}
                target="_blank"
                rel="noreferrer"
                className="underline underline-offset-2"
              >
                Open sign-in page
              </a>
            ) : (
              <span className="text-muted-foreground">
                Open the sign-in page Claude Code shows
              </span>
            )}
          </Step>
          <Step n={2}>Sign in, choose Authorize</Step>
          <Step n={3}>Paste the code into the terminal</Step>
        </ol>
      </div>
      <p className="ml-auto self-center text-muted-foreground">
        Studio doesn&apos;t see or keep the sign-in.
      </p>
    </section>
  )
}

function Step({ n, children }: { n: number; children: ReactNode }) {
  return (
    <li className="flex items-center gap-2">
      <span className="grid size-5 shrink-0 place-items-center rounded-sm border bg-card font-control text-caption">
        {n}
      </span>
      {children}
    </li>
  )
}

/** When a sign-in ends, short: "ends 12 Feb", or Claude Code's own words. */
export function signInEnds(endsBy?: string | null, ends?: string) {
  if (endsBy)
    return `ends ${new Date(endsBy).toLocaleDateString(undefined, { day: "numeric", month: "short" })}`
  return ends ? `ends ${ends}` : ""
}

/**
 * What is beside a terminal-only teammate's terminal, in a panel or on a small screen in a
 * sheet: what needs you, the pictures of the terminal's conversation, the sign-in on this
 * computer, and what Studio still does for the teammate. An open picture takes its place.
 */
export function TerminalPanel({
  env,
  teammate,
  computer,
  needsYou,
  learning,
  pictures,
  picture,
  onPicture,
  onFiles,
  onSettings,
}: {
  env: string
  teammate: Teammate
  computer?: Sandbox
  /** Whether Studio's own model is set, which memory's learning needs. */
  learning?: boolean
  /** The teammate's Needs you rows, drawn by the caller. */
  needsYou?: ReactNode
  pictures: TerminalPicture[]
  picture?: OpenPicture
  onPicture: (picture: OpenPicture | undefined) => void
  onFiles: (file: string) => void
  onSettings: (section?: string) => void
}) {
  const [large, setLarge] = useState(false)
  if (computer && picture)
    return (
      <>
        <PictureDetail
          env={env}
          sandboxId={computer.id}
          picture={picture}
          onList={() => onPicture(undefined)}
          onLarge={() => setLarge(true)}
          onFiles={onFiles}
        />
        <PictureDialog
          env={env}
          sandboxId={computer.id}
          picture={large ? picture : undefined}
          onClose={() => setLarge(false)}
        />
      </>
    )
  return (
    <div className="grid content-start gap-5">
      {needsYou}
      {computer?.status === "running" && (
        <section aria-label="Pictures in this session" className="grid gap-1.5">
          <h2 className="section-label text-muted-foreground">
            Pictures in this session
          </h2>
          <PictureList
            env={env}
            sandboxId={computer.id}
            pictures={pictures}
            onOpen={onPicture}
          />
        </section>
      )}
      <SignInSection env={env} computer={computer} />
      <Collapsible className="grid gap-2">
        <CollapsibleTrigger className="group/works flex items-center gap-1.5 justify-self-start rounded-sm text-muted-foreground outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring/50 max-md:h-11">
          <CaretRightIcon className="size-3 transition-transform group-data-panel-open/works:rotate-90" />
          What works with a Claude subscription
        </CollapsibleTrigger>
        <CollapsibleContent className="grid gap-1.5">
          <ul className="grid gap-1.5">
            <OnOff icon={<GlobeIcon />} state="on">
              Network rules and approvals
            </OnOff>
            <OnOff icon={<GitBranchIcon />} state="on">
              Git review
            </OnOff>
            <OnOff icon={<PlugsIcon />} state="on">
              Browser, MCP servers, secrets
            </OnOff>
            <OnOff icon={<BrainIcon />} state={learning ? "on" : "part"}>
              Memory
              <span className="text-muted-foreground">
                {learning ? (
                  " · recall and learning"
                ) : (
                  <>
                    {" · recall; learning needs a "}
                    <Link
                      to="/e/$env/settings/providers"
                      params={{ env }}
                      hash="studio-model"
                      className="underline underline-offset-2"
                    >
                      model for Studio
                    </Link>
                  </>
                )}
              </span>
            </OnOff>
            <OnOff icon={<ChatsIcon />} state="off">
              Chats, check-ins, schedules
            </OnOff>
          </ul>
          <p className="text-muted-foreground">
            Want chats too?{" "}
            <button
              type="button"
              className="text-foreground underline underline-offset-2"
              onClick={() => onSettings("agent")}
            >
              Use an API key for {teammate.name}
            </button>
          </p>
        </CollapsibleContent>
      </Collapsible>
    </div>
  )
}

/** Claude Code's sign-in on the computer, with the way out. */
function SignInSection({ env, computer }: { env: string; computer?: Sandbox }) {
  const signIn = useClaudeSignIn(env, computer)
  const queryClient = useQueryClient()
  const [signingOut, setSigningOut] = useState(false)
  const signOut = async () => {
    if (!computer) return
    setSigningOut(true)
    const r = await fetchClient.POST(
      "/api/environments/{env}/sandboxes/{id}/claude-sign-in/sign-out",
      { params: { path: { env, id: computer.id } } }
    )
    setSigningOut(false)
    if (r.error)
      toast.error("Could not sign out", { description: errorMessage(r.error) })
    queryClient.invalidateQueries({
      queryKey: [
        "get",
        "/api/environments/{env}/sandboxes/{id}/claude-sign-in",
      ],
    })
  }
  const s = signIn.data
  const ends = signInEnds(s?.endsBy, s?.ends)
  return (
    <section aria-label="Claude sign-in" className="grid gap-1.5">
      <h2 className="section-label text-muted-foreground">Claude sign-in</h2>
      {!computer ? (
        <p className="text-muted-foreground">No computer yet.</p>
      ) : computer.status !== "running" ? (
        <p className="text-muted-foreground">
          {computer.name} isn&apos;t running. Its sign-in, if it has one, stays
          on it.
        </p>
      ) : signIn.isError ? (
        <p className="text-muted-foreground">{errorMessage(signIn.error)}</p>
      ) : !s ? (
        <p className="flex items-center gap-2 text-muted-foreground">
          <Spinner /> Asking Claude Code…
        </p>
      ) : (
        <>
          <p className="flex items-center gap-2">
            <span
              aria-hidden
              className={cn(
                "size-2 shrink-0",
                s.signedIn ? "bg-(--st-running)" : "bg-(--st-waiting)"
              )}
            />
            <span>
              {s.signedIn ? "Signed in" : "Not signed in"} on {computer.name}
            </span>
            {s.signedIn && (
              <button
                type="button"
                className="ml-auto underline underline-offset-2 disabled:opacity-50"
                disabled={signingOut}
                onClick={signOut}
              >
                Sign out
              </button>
            )}
          </p>
          <p className="text-muted-foreground">
            {s.signedIn
              ? `${ends && `${ends.replace(/^e/, "E")}. `}Kept on this computer, not by Studio. Limits: /usage`
              : "It stays on this computer. Studio doesn't see or keep it."}
          </p>
        </>
      )}
    </section>
  )
}

function OnOff({
  icon,
  state,
  children,
}: {
  icon: ReactNode
  state: "on" | "off" | "part"
  children: ReactNode
}) {
  return (
    <li className="flex items-center gap-2">
      <span aria-hidden className="text-muted-foreground [&>svg]:size-3.5">
        {icon}
      </span>
      <span className="min-w-0 flex-1">{children}</span>
      <span
        className={cn(
          "rounded-full px-1.5 py-0.5 font-control text-caption font-medium",
          state === "on"
            ? "bg-(--st-running)/15 text-(--st-running-fg) dark:text-(--st-running)"
            : "border"
        )}
      >
        {state}
      </span>
    </li>
  )
}

/**
 * The teammate's settings row for a terminal-only provider: its sign-in on each computer, Sign
 * out on its computers, and the way to chats.
 */
export function TerminalOnlyModel({
  env,
  teammate,
  computers,
  onUseKey,
}: {
  env: string
  teammate: Teammate
  computers: Sandbox[]
  onUseKey?: () => void
}) {
  const queryClient = useQueryClient()
  const [busy, setBusy] = useState(false)
  const signOutAll = async () => {
    setBusy(true)
    const r = await fetchClient.POST(
      "/api/environments/{env}/teammates/{id}/sign-out",
      { params: { path: { env, id: teammate.id } } }
    )
    setBusy(false)
    if (r.error) {
      toast.error("Could not sign out", { description: errorMessage(r.error) })
      return
    }
    const signedOut = r.data.signedOut ?? []
    const skipped = r.data.skipped ?? []
    toast.success(
      signedOut.length
        ? `Signed out on ${signedOut.join(", ")}`
        : "No running computer to sign out on",
      skipped.length
        ? { description: `Not running: ${skipped.join(", ")}` }
        : undefined
    )
    queryClient.invalidateQueries({
      queryKey: [
        "get",
        "/api/environments/{env}/sandboxes/{id}/claude-sign-in",
      ],
    })
  }
  return (
    <div className="grid gap-2 text-xs">
      <div className="flex flex-wrap items-center gap-2">
        <span className="w-20 text-muted-foreground">Works in</span>
        <TerminalOnlyBadge />
        <span className="text-muted-foreground">
          Claude Code in its terminal
        </span>
      </div>
      <div className="flex flex-wrap items-start gap-2">
        <span className="w-20 text-muted-foreground">Sign-in</span>
        <ul
          aria-label="Sign-in by computer"
          className="grid min-w-0 flex-1 gap-1"
        >
          {computers.length === 0 && (
            <li className="text-muted-foreground">No computer yet.</li>
          )}
          {computers.map((c) => (
            <ComputerSignIn
              key={c.id}
              env={env}
              computer={c}
              teammate={teammate}
            />
          ))}
        </ul>
      </div>
      <div>
        <Button
          type="button"
          size="sm"
          variant="outline"
          disabled={busy || computers.length === 0}
          onClick={signOutAll}
        >
          {busy && <Spinner />}
          Sign out on its computers
        </Button>
      </div>
      <aside className="grid gap-1.5 rounded-(--radius) border border-l-3 border-l-primary bg-muted/40 px-3 py-2">
        <p className="font-heading font-semibold">
          Want chats, check-ins and schedules for {teammate.name}?
        </p>
        <p className="text-muted-foreground">
          They need a provider Studio can call: an Anthropic API key or another
          agent. The sign-in on its computers stays until you sign out.
        </p>
        {onUseKey && (
          <div>
            <Button type="button" size="sm" onClick={onUseKey}>
              <KeyIcon />
              Use an API key…
            </Button>
          </div>
        )}
      </aside>
    </div>
  )
}

function ComputerSignIn({
  env,
  computer,
  teammate,
}: {
  env: string
  computer: Sandbox
  teammate: Teammate
}) {
  const s = useClaudeSignIn(env, computer)
  const running = computer.status === "running"
  const signedIn = !!s.data?.signedIn
  return (
    <li className="flex min-w-0 items-center gap-2">
      <span
        aria-hidden
        className={cn(
          "size-2 shrink-0",
          !running
            ? "bg-muted-foreground/40"
            : signedIn
              ? "bg-(--st-running)"
              : "bg-(--st-waiting)"
        )}
      />
      <span className="font-medium">{computer.name}</span>
      <span className="min-w-0 truncate text-muted-foreground">
        {!running
          ? "not running"
          : !s.data
            ? "…"
            : signedIn
              ? ["signed in", signInEnds(s.data.endsBy, s.data.ends)]
                  .filter(Boolean)
                  .join(" · ")
              : "not signed in"}
      </span>
      <Link
        to="/e/$env/teammates/$id"
        params={{ env, id: teammate.id }}
        search={{ computer: computer.id, tab: "terminal" }}
        className="ml-auto shrink-0 underline underline-offset-2"
      >
        {running && !signedIn ? "Sign in" : "Terminal"}
      </Link>
    </li>
  )
}

/**
 * A Claude subscription whose sign-in Studio holds, the way before terminal only: it keeps
 * working, and Switch moves its sign-in onto the computers. Removed before 1.0.
 */
export function LegacyClaudeNotice({
  env,
  provider,
}: {
  env: string
  provider: Provider
}) {
  const queryClient = useQueryClient()
  const [confirming, setConfirming] = useState(false)
  const [busy, setBusy] = useState(false)
  const run = async () => {
    setBusy(true)
    const r = await fetchClient.POST(
      "/api/environments/{env}/providers/{id}/switch-to-terminal",
      { params: { path: { env, id: provider.id } } }
    )
    setBusy(false)
    setConfirming(false)
    if (r.error) {
      toast.error("Could not switch", { description: errorMessage(r.error) })
      return
    }
    toast.success(`${provider.name} signs in on the computers now`)
    void queryClient.invalidateQueries({ queryKey: ["get"] })
  }
  return (
    <Notice
      tone="waiting"
      icon={<TerminalWindowIcon />}
      aria-label={`${provider.name} is held by Studio`}
      actions={
        confirming ? (
          <>
            <Button
              size="sm"
              variant="outline"
              disabled={busy}
              onClick={() => setConfirming(false)}
            >
              Cancel
            </Button>
            <Button size="sm" disabled={busy} onClick={run}>
              {busy && <Spinner />}
              Switch {provider.name}
            </Button>
          </>
        ) : (
          <Button size="sm" onClick={() => setConfirming(true)}>
            Switch…
          </Button>
        )
      }
    >
      {confirming ? (
        <>
          Studio deletes the sign-in it holds for {provider.name}, and its
          teammates become terminal only: no chats, check-ins or schedules. Each
          computer then signs in once, in Claude Code itself.
        </>
      ) : (
        <>
          <span className="font-heading font-semibold text-foreground">
            Claude subscriptions now sign in on the computer.
          </span>{" "}
          Studio holds {provider.name}&apos;s sign-in, the old way, which goes
          before 1.0. It keeps working until you switch.
        </>
      )}
    </Notice>
  )
}

/**
 * The consent a new terminal-only teammate's form asks for: rules that let its computers reach
 * Anthropic's API and claude.ai, through a tunnel Studio can't look inside. They are ordinary
 * rules, on the Rules page to remove.
 */
export function AllowClaudeHosts({
  checked,
  onChange,
}: {
  checked: boolean
  onChange: (checked: boolean) => void
}) {
  return (
    <label className="flex items-start gap-2 text-xs/relaxed">
      <Checkbox
        className="mt-0.5"
        checked={checked}
        onCheckedChange={(c) => onChange(c === true)}
      />
      <span>
        Let its computers reach api.anthropic.com and claude.ai
        <span className="block text-muted-foreground">
          Claude Code talks to Anthropic directly; Studio can&apos;t look inside
          these connections. Two network rules, which you can remove.
        </span>
      </span>
    </label>
  )
}
