import { Link } from "@tanstack/react-router"
import { useDecideApproval } from "@/components/approval-decision"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import type { Approval } from "@/lib/api/client"

/*
 * The cards of a Claude subscription that signs in on the computer (internal/claudesub): a
 * request held because it carries what looks like Claude Code's sign-in to a host that isn't
 * Anthropic's, a sign-in that ends soon or ended, and a fork that may have kept a copied one.
 */

/** Deny, or Allow once: the same request, sent again within a minute, goes. */
export function ClaudeTokenActions({ approval }: { approval: Approval }) {
  const decide = useDecideApproval()
  const busy = (action: string) =>
    decide.isPending && decide.variables.body.action === action
  const send = (action: "allow" | "deny") =>
    decide.mutate({
      params: { path: { env: approval.environmentId, id: approval.id } },
      body: { action, scope: "sandbox" },
    })
  return (
    <>
      <Button
        size="sm"
        variant="outline"
        disabled={decide.isPending}
        onClick={() => send("deny")}
      >
        {busy("deny") && <Spinner />}
        Deny
      </Button>
      <Button
        size="sm"
        title="Let this request go if it is sent again within a minute"
        disabled={decide.isPending}
        onClick={() => send("allow")}
      >
        {busy("allow") && <Spinner />}
        Allow once
      </Button>
    </>
  )
}

export function ClaudeTokenRecord({ approval }: { approval: Approval }) {
  const c = approval.claudeToken
  if (!c) return null
  return (
    <div className="grid min-w-0 gap-2 text-xs/relaxed">
      <p>
        A request from <span className="font-medium">{c.computer}</span> to{" "}
        <span className="font-mono">{c.host}</span> carries what looks like
        Claude Code&apos;s sign-in in its {c.where}. That sign-in only goes to
        Anthropic, so Studio held the request; the agent was told why.
      </p>
      {c.method && (
        <p className="truncate font-mono text-muted-foreground">
          {c.method} {c.path}
        </p>
      )}
      <p className="text-muted-foreground">
        Allow once only if you meant it to leave the computer: this request,
        sent again within a minute, goes. Studio never shows or keeps the
        sign-in.
      </p>
      {approval.status === "pending" && (
        <div className="flex justify-end gap-2">
          <ClaudeTokenActions approval={approval} />
        </div>
      )}
    </div>
  )
}

/** Open the computer's terminal, where Claude Code signs in again, and Seen. */
export function ClaudeSignInActions({ approval }: { approval: Approval }) {
  const decide = useDecideApproval()
  const c = approval.claudeSignIn
  return (
    <>
      <Button
        size="sm"
        variant="outline"
        disabled={decide.isPending}
        onClick={() =>
          decide.mutate({
            params: { path: { env: approval.environmentId, id: approval.id } },
            body: { action: "dismiss", scope: "environment" },
          })
        }
      >
        {decide.isPending && <Spinner />}
        Seen
      </Button>
      {c?.teammateId && (
        <Button
          size="sm"
          render={
            <Link
              to="/e/$env/teammates/$id"
              params={{ env: approval.environmentId, id: c.teammateId }}
              search={{ computer: approval.sandboxId, tab: "terminal" }}
            />
          }
        >
          Open terminal
        </Button>
      )}
    </>
  )
}

export function ClaudeSignInRecord({ approval }: { approval: Approval }) {
  const c = approval.claudeSignIn
  if (!c) return null
  return (
    <div className="grid min-w-0 gap-2 text-xs/relaxed">
      <p>
        {c.kept
          ? `Studio couldn't make sure the fork ${c.computer} starts signed out of Claude Code. If it has the sign-in of the computer it was made from, the two invalidate each other: run claude auth logout in its terminal, then sign in again there.`
          : c.ended
            ? `Claude Code on ${c.computer} is signed out, so ${c.teammate} can't work there until you sign in again in its terminal.`
            : `Claude Code's sign-in on ${c.computer} ends soon. Sign in again in its terminal with /login to keep ${c.teammate} working.`}
      </p>
      {c.kept && c.problem && (
        <p className="text-muted-foreground">{c.problem}</p>
      )}
      {approval.status === "pending" && (
        <div className="flex justify-end gap-2">
          <ClaudeSignInActions approval={approval} />
        </div>
      )}
    </div>
  )
}
