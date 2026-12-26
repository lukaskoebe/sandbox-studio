import type { ReactNode } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import {
  ArrowClockwiseIcon,
  PlugsConnectedIcon,
  WarningCircleIcon,
} from "@phosphor-icons/react"
import { companionTrouble } from "@/components/mcp/companions"
import { ReinstallButton } from "@/components/mcp/package"
import { SignInButton } from "@/components/mcp/sign-in"
import { refreshMcp } from "@/components/mcp/tools"
import type { Status } from "@/components/status-dot"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import { $api, errorMessage } from "@/lib/api/client"
import { plural } from "@/lib/approval-kinds"
import type { McpServer } from "@/lib/mcp"
import { dated } from "@/lib/time"

/** The tabs of a server's page, as ?tab= names them. */
export type ServerTab = "tools" | "access" | "runtime" | "calls"

/** Test: connects to the server and lists its tools, and says how it went in a toast. */
export function useTestServer(server: McpServer) {
  const queryClient = useQueryClient()
  return $api.useMutation("post", "/api/environments/{env}/mcp/{id}/test", {
    onSettled: () => refreshMcp(queryClient),
    onSuccess: (r) => {
      if (!r.ok) {
        toast.error(`Could not reach ${server.title}`, {
          description: r.error,
        })
        return
      }
      toast.success(
        `${server.title} answered in ${r.ms} ms and lists ${plural(r.tools?.length ?? 0, "tool")}`,
        {
          description: r.changed
            ? "The list changed: a card on Home shows how."
            : undefined,
        }
      )
    },
    onError: (err) =>
      toast.error(`Could not test ${server.title}`, {
        description: errorMessage(err),
      }),
  })
}

/** Restart: a package server's processes end, and the next call starts them again. */
function RestartButton({ env, server }: { env: string; server: McpServer }) {
  const queryClient = useQueryClient()
  const restart = $api.useMutation(
    "post",
    "/api/environments/{env}/mcp/{id}/restart",
    {
      onSettled: () => refreshMcp(queryClient),
      onSuccess: () =>
        toast.success(`Restarted ${server.title}`, {
          description: "Its next call starts it again.",
        }),
      onError: (err) =>
        toast.error(`Could not restart ${server.title}`, {
          description: errorMessage(err),
        }),
    }
  )
  return (
    <Button
      size="sm"
      variant="outline"
      disabled={restart.isPending || server.installing}
      title="End its processes: the next call starts them again"
      onClick={() =>
        restart.mutate({ params: { path: { env, id: server.id } } })
      }
    >
      {restart.isPending ? <Spinner /> : <ArrowClockwiseIcon />}
      Restart
    </Button>
  )
}

/** Test again, for a remote server that failed. */
function RetryButton({ env, server }: { env: string; server: McpServer }) {
  const test = useTestServer(server)
  return (
    <Button
      size="sm"
      variant="outline"
      disabled={test.isPending}
      title="Connect again and list its tools"
      onClick={() => test.mutate({ params: { path: { env, id: server.id } } })}
    >
      {test.isPending ? <Spinner /> : <PlugsConnectedIcon />}
      Test again
    </Button>
  )
}

type Problem = {
  key: string
  status: Status
  title: string
  detail?: string
  actions: ReactNode
}

/**
 * What is wrong with a server, worst first, from what the API reports: its install, the failed
 * calls Studio counted (failing), its status and note, its sign-ins and its companions.
 */
function problemsOf(
  env: string,
  m: McpServer,
  go: (tab: ServerTab) => void,
  shown: ServerTab
): Problem[] {
  const out: Problem[] = []
  const pkg = !!m.install
  const f = m.failing
  // A button to the tab on screen, or one its sections already have there, isn't repeated.
  const goButton = (tab: ServerTab, label: string) =>
    tab !== shown && (
      <Button size="sm" variant="ghost" onClick={() => go(tab)}>
        {label}
      </Button>
    )
  // A failed update leaves the server the version it had, or Studio installs that one again.
  const kept =
    !f &&
    /^The (install|update to .+?) failed, and the server /.test(
      m.statusNote ?? ""
    )
  const updated = !f && /^The update to /.test(m.statusNote ?? "")
  if (m.status === "failed" && pkg && (!m.install?.at || kept || updated)) {
    out.push({
      key: "install",
      status: "failed",
      title: updated ? "The update failed" : "The install failed",
      // Its note starts with the same words.
      detail:
        m.statusNote
          ?.replace(/^The install failed(, and\s+|[:.]?\s*)/i, "")
          .replace(/^the server still/, "The server still") || undefined,
      actions: (
        <>
          {shown !== "runtime" && <ReinstallButton env={env} server={m} />}
          {goButton("runtime", "Logs")}
        </>
      ),
    })
  } else if (f) {
    // Studio counted the server's failed calls and acted (docs/mcp.md#a-failing-server).
    const restarted = f.restartedAt
      ? ` Studio restarted it once at ${dated(f.restartedAt)}.`
      : ""
    out.push({
      key: "failing",
      status: f.state === "failing" ? "failed" : "waiting",
      title:
        f.state === "failing"
          ? `${m.title} fails: ${f.lastError}`
          : `${plural(f.calls, "call")} failed since ${dated(f.since)}`,
      detail:
        f.state === "failing"
          ? `${plural(f.calls, "failed call")} since ${dated(f.since)}.${restarted}`
          : `The last: ${f.lastError}.${restarted}`,
      actions: (
        <>
          {f.restartable && <RestartButton env={env} server={m} />}
          {pkg ? (
            goButton("runtime", "Logs")
          ) : (
            <RetryButton env={env} server={m} />
          )}
        </>
      ),
    })
  } else if (m.status === "failed") {
    out.push({
      key: "failed",
      status: "failed",
      title: `Studio can't reach ${m.title}`,
      detail: m.statusNote,
      actions: pkg ? (
        <>
          <RestartButton env={env} server={m} />
          {goButton("runtime", "Logs")}
        </>
      ) : (
        <>
          <RetryButton env={env} server={m} />
          {goButton("runtime", "Setup")}
        </>
      ),
    })
  }
  if (m.status === "needs-login" && m.auth === "oauth") {
    out.push({
      key: "login",
      status: "waiting",
      title: `Sign in to ${m.title}`,
      detail:
        m.statusNote ||
        "Agents' calls fail until Studio has a sign-in for the server.",
      actions: shown !== "access" && (
        <SignInButton env={env} server={m} again={!!m.login?.signedInAt} />
      ),
    })
  } else if (m.status === "needs-login") {
    out.push({
      key: "login",
      status: "failed",
      title: `${m.title} refused Studio's credentials`,
      detail: m.statusNote,
      actions: goButton("runtime", "Setup"),
    })
  }
  const asked = m.brokerLogin?.waiting
  if (asked) {
    out.push({
      key: "broker-login",
      status: "waiting",
      title: `${m.title} asks you to sign in`,
      detail: `Its program waits for a sign-in at ${asked.host}.`,
      actions: goButton("access", "Sign in"),
    })
  }
  const trouble = companionTrouble(m)
  if (trouble) {
    out.push({
      key: "companion",
      status: "waiting",
      title: trouble,
      actions: goButton("runtime", "Companions"),
    })
  }
  return out
}

/**
 * The server's problems in one banner above the tabs, each saying what is wrong with the
 * buttons that fix it. Nothing shows while all is well.
 */
export function ServerProblems({
  env,
  server,
  tab,
  onTab,
}: {
  env: string
  server: McpServer
  /** The tab on screen. */
  tab: ServerTab
  onTab: (tab: ServerTab) => void
}) {
  const list = problemsOf(env, server, onTab, tab)
  if (list.length === 0) return null
  const worst = list.some((p) => p.status === "failed") ? "failed" : "waiting"
  return (
    <section
      aria-label="Problems"
      data-status={worst}
      className="divide-y rounded-(--radius) border border-l-2 bg-card data-[status=failed]:border-l-(--st-failed) data-[status=waiting]:border-l-(--st-waiting)"
    >
      {list.map((p) => (
        <div
          key={p.key}
          role="alert"
          className="flex min-w-0 flex-wrap items-center gap-x-4 gap-y-2 px-3 py-2.5"
        >
          <div className="flex min-w-0 flex-1 basis-60 items-start gap-2">
            <WarningCircleIcon
              aria-hidden="true"
              className="mt-0.5 size-4 shrink-0 text-muted-foreground"
            />
            <div className="grid min-w-0 gap-0.5 text-xs">
              <p className="font-medium break-words">{p.title}</p>
              {p.detail && (
                <p
                  className="line-clamp-3 break-words text-muted-foreground"
                  title={p.detail}
                >
                  {p.detail}
                </p>
              )}
            </div>
          </div>
          <div className="flex shrink-0 flex-wrap items-center gap-1.5">
            {p.actions}
          </div>
        </div>
      ))}
    </section>
  )
}
