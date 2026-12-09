import { ClockIcon, DotsThreeIcon } from "@phosphor-icons/react"
import { useDecideApproval } from "@/components/approval-decision"
import { Button } from "@/components/ui/button"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import { Spinner } from "@/components/ui/spinner"
import type { Approval } from "@/lib/api/client"

/** A Go duration such as 1h0m0s, as a short word: 1h, 15m. */
function short(d: string) {
  return d.replace(/0s$/, "").replace(/h0m$/, "h") || d
}

/**
 * Answers a credential.issue card: a tool in a sandbox asks, through its credential helper, for
 * credentials made from a secret with a kind. Allow lets the sandbox have them until it stops;
 * Always lets every sandbox of the teammate (or this sandbox, if no teammate owns it) have them
 * from now on, and "for 1 hour" does for that long. The secret itself never reaches the
 * sandbox either way.
 */
export function CredentialIssueDecision({ approval }: { approval: Approval }) {
  const p = approval.credentialIssue
  const decide = useDecideApproval()
  const env = approval.environmentId
  const send = (action: "allow" | "deny", lifetime?: "always" | "1h") =>
    decide.mutate({
      params: { path: { env, id: approval.id } },
      body: { action, scope: "environment", ...(lifetime ? { lifetime } : {}) },
    })
  const whose = p?.teammateName
    ? `Every computer of ${p.teammateName} gets them without asking`
    : "This computer gets them without asking"
  return (
    <div className="grid gap-2">
      {p && (
        <p className="text-xs text-muted-foreground">
          A tool in <span className="text-foreground">{p.sandboxName}</span>{" "}
          asks for credentials made from the {p.kindTitle}{" "}
          <span className="font-mono text-foreground">{p.name}</span>. Each
          lasts {short(p.lifetime)}; the key itself stays in Studio.
        </p>
      )}
      <div className="flex flex-wrap items-center gap-1.5">
        <DropdownMenu>
          <DropdownMenuTrigger
            render={
              <Button
                variant="ghost"
                size="icon-sm"
                aria-label="More decisions"
              />
            }
          >
            <DotsThreeIcon weight="bold" />
          </DropdownMenuTrigger>
          <DropdownMenuContent align="start" className="w-64">
            <DropdownMenuItem
              disabled={decide.isPending || !p}
              onClick={() => send("allow", "1h")}
            >
              <ClockIcon />
              <span className="grid">
                Allow for 1 hour
                <span className="text-caption text-muted-foreground">
                  {whose} until then
                </span>
              </span>
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
        <Button
          variant="ghost"
          size="xs"
          disabled={decide.isPending}
          onClick={() => send("deny")}
        >
          Deny once
        </Button>
        <Button
          variant="outline"
          size="sm"
          className="ml-auto"
          disabled={decide.isPending || !p}
          title={whose}
          onClick={() => send("allow", "always")}
        >
          {p?.teammateName
            ? `Always allow for ${p.teammateName}`
            : "Always allow"}
        </Button>
        <Button
          size="sm"
          disabled={decide.isPending || !p}
          onClick={() => send("allow")}
        >
          {decide.isPending && <Spinner />}
          Allow until it stops
        </Button>
      </div>
    </div>
  )
}
