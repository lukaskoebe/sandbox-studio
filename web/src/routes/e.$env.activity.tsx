import { Link, createFileRoute } from "@tanstack/react-router"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import { DownloadSimpleIcon, ListBulletsIcon } from "@phosphor-icons/react"
import { ForgeReviewOutcome } from "@/components/forge-review"
import { ForgeCommentOutcome } from "@/components/forge-comment"
import { ForgeMergeOutcome } from "@/components/forge-merge"
import { ForgeResolveOutcome } from "@/components/forge-resolve"
import { GitOutcome } from "@/components/git-review"
import { Ident } from "@/components/ident"
import { KindChip } from "@/components/kind-chip"
import { WatchDetails } from "@/components/mcp/watches"
import {
  ReminderDetails,
  ReminderRecordActions,
  useReminders,
} from "@/components/reminders"
import { ColumnPage } from "@/components/column-page"
import { EmptyState } from "@/components/empty-state"
import { Button } from "@/components/ui/button"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import { Spinner } from "@/components/ui/spinner"
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table"
import type { Area } from "@/lib/accents"
import { ProposedChip } from "@/components/proposal"
import { $api, errorMessage, type Approval } from "@/lib/api/client"
import {
  approvalDecision,
  approvalKind,
  approvalSource,
  gitSummary,
} from "@/lib/approval-kinds"
import { callOutcome } from "@/lib/mcp"
import { cn, formatAge, hostPort } from "@/lib/utils"

const chips: { kind?: Area; label: string }[] = [
  { label: "All" },
  { kind: "network", label: "Network" },
  { kind: "git", label: "Git" },
  { kind: "chat", label: "Chats" },
  { kind: "browser", label: "Browser" },
  { kind: "memory", label: "Memory" },
]

export const Route = createFileRoute("/e/$env/activity")({
  validateSearch: (s: Record<string, unknown>): { kind?: Area } => ({
    kind: chips.find((c) => c.kind && c.kind === s.kind)?.kind,
  }),
  component: ActivitySettings,
})

/** At most this many decisions are listed. */
const shownMax = 200

/**
 * Every decision in the environment, newest first: yours, the security level's and the
 * reviewer's, on network requests, pushes, tool permissions, browser actions and memory.
 */
function ActivitySettings() {
  const { env } = Route.useParams()
  const { kind } = Route.useSearch()
  const queryClient = useQueryClient()
  const approvals = $api.useQuery(
    "get",
    "/api/environments/{env}/approvals",
    { params: { path: { env }, query: { status: "all" } } },
    { refetchInterval: 5000 }
  )
  // A network decision that made a rule shows the rule's note: why it was allowed.
  const rules = $api.useQuery("get", "/api/environments/{env}/rules", {
    params: { path: { env } },
  })
  const notes = new Map((rules.data ?? []).map((r) => [r.id, r.note]))
  // A reminder's "set" row has Cancel while the reminder is still to come.
  const reminders = useReminders(env, { live: true })
  const revert = $api.useMutation(
    "post",
    "/api/environments/{env}/approvals/{id}/revert",
    {
      onSuccess: () =>
        queryClient.invalidateQueries({
          queryKey: ["get", "/api/environments/{env}/approvals"],
        }),
      onError: (err) =>
        toast.error("Could not revert the decision", {
          description: errorMessage(err),
        }),
    }
  )
  const decided = (approvals.data ?? [])
    .filter(
      (a) => a.status !== "pending" && (!kind || approvalKind(a).area === kind)
    )
    .sort((a, b) => b.updatedAt.localeCompare(a.updatedAt))
    .slice(0, shownMax)

  return (
    <ColumnPage
      title="Activity"
      actions={<ActivityDownload env={env} />}
      intro={
        <>
          Every decision in this environment: yours, the security level's and
          the reviewer's. Requests still waiting are on Home. A teammate with a
          Studio repository keeps its own in activity/&lt;month&gt;.csv:
          Download CSV gives you a month of it.
        </>
      }
    >
      <div
        role="group"
        aria-label="Kind"
        className="flex flex-wrap items-center gap-1.5"
      >
        {chips.map((c) => (
          <Link
            key={c.label}
            from={Route.fullPath}
            search={{ kind: c.kind }}
            replace
            aria-pressed={kind === c.kind}
            className={cn(
              "rounded-full border px-2.5 py-0.5 text-xs text-muted-foreground hover:text-foreground",
              kind === c.kind &&
                "border-foreground/30 bg-foreground/8 font-medium text-foreground"
            )}
          >
            {c.label}
          </Link>
        ))}
      </div>
      {approvals.isPending ? (
        <Spinner className="mx-auto block" />
      ) : decided.length === 0 ? (
        <EmptyState
          icon={ListBulletsIcon}
          title={kind ? "None of this kind yet" : "No decisions yet"}
        >
          What you, the security level or the reviewer decide lands here, newest
          first.
        </EmptyState>
      ) : (
        <div className="rounded-lg ring-1 ring-foreground/10">
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>Decided</TableHead>
                <TableHead>What</TableHead>
                <TableHead>From</TableHead>
                <TableHead>Decision</TableHead>
                <TableHead>Details</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {decided.map((a) => (
                <TableRow key={a.id}>
                  <TableCell className="text-muted-foreground">
                    <time
                      dateTime={a.updatedAt}
                      title={new Date(a.updatedAt).toLocaleString()}
                    >
                      {formatAge(a.updatedAt)}
                    </time>
                  </TableCell>
                  <TableCell>
                    <What approval={a} />
                  </TableCell>
                  <TableCell className="text-muted-foreground">
                    {approvalSource(a)}
                  </TableCell>
                  <TableCell>
                    <span className="inline-flex flex-wrap items-center gap-2">
                      {approvalDecision(a)}
                      {a.network?.decided === "reviewer" && !a.reverted && (
                        <Button
                          variant="outline"
                          size="xs"
                          disabled={revert.isPending}
                          onClick={() =>
                            revert.mutate({
                              params: { path: { env, id: a.id } },
                            })
                          }
                        >
                          Revert
                        </Button>
                      )}
                      {a.chatReminder && (
                        <ReminderRecordActions
                          env={env}
                          approval={a}
                          pending={reminders.data ?? []}
                        />
                      )}
                    </span>
                  </TableCell>
                  <TableCell className="max-w-72 text-muted-foreground">
                    {a.forgeReview ? (
                      <div className="whitespace-normal">
                        <ForgeReviewOutcome review={a.forgeReview.review} />
                      </div>
                    ) : a.forgeComment ? (
                      <div className="whitespace-normal">
                        <ForgeCommentOutcome draft={a.forgeComment} />
                      </div>
                    ) : a.forgeResolve ? (
                      <div className="whitespace-normal">
                        <ForgeResolveOutcome draft={a.forgeResolve} />
                      </div>
                    ) : a.forgeMerge ? (
                      <div className="whitespace-normal">
                        <ForgeMergeOutcome draft={a.forgeMerge} />
                      </div>
                    ) : a.git ? (
                      <div className="whitespace-normal">
                        <GitOutcome git={a.git} />
                      </div>
                    ) : a.mcpWatch ? (
                      <WatchDetails approval={a} />
                    ) : a.chatReminder ? (
                      <ReminderDetails approval={a} />
                    ) : (
                      <Details
                        text={
                          a.network?.reason ||
                          soulDetails(a) ||
                          callOutcome(a.mcpCall) ||
                          (a.ruleId ? notes.get(a.ruleId) : undefined) ||
                          proposalDetails(a)
                        }
                      />
                    )}
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </div>
      )}
    </ColumnPage>
  )
}

/** A soul proposal's details: the user's note on declining it, or the teammate's reason. */
function soulDetails(a: Approval) {
  const c = a.soulChange
  if (!c) return undefined
  return c.note ? `Note: ${c.note}` : c.reason
}

/** A proposal's details: what it changed in the environment file, or would have. */
function proposalDetails(a: Approval) {
  const p = a.proposed
  if (!p?.path) return undefined
  const verb = { adds: "Adds to", changes: "Changes", removes: "Removes from" }
  return `${verb[p.verb]} ${p.path}`
}

/** One line of details, in full on hover. */
function Details({ text }: { text?: string }) {
  return (
    <span className="block truncate" title={text}>
      {text}
    </span>
  )
}

/** The kind of a decision and what it was about; a push links to its review. */
function What({ approval: a }: { approval: Approval }) {
  const kind = approvalKind(a)
  const what =
    a.git ||
    a.forgeReview ||
    a.forgeComment ||
    a.forgeResolve ||
    a.forgeMerge ? (
      <Link
        to="/e/$env/git/reviews/$id"
        params={{ env: a.environmentId, id: a.id }}
        className="block max-w-96 truncate underline-offset-4 hover:underline"
      >
        {gitSummary(a)}
      </Link>
    ) : a.network ? (
      <Ident>{hostPort(a.network.host, a.network.port)}</Ident>
    ) : (
      <span className="block max-w-96 truncate">{kind.summary(a)}</span>
    )
  return (
    <div className="flex items-center gap-2">
      <KindChip area={kind.area} icon={kind.icon}>
        {kind.title}
      </KindChip>
      {a.proposed && <ProposedChip />}
      {what}
    </div>
  )
}

/** A month as yyyy-mm and in words, the given number of months before this one. */
function monthAgo(ago: number) {
  const d = new Date()
  d.setDate(1)
  d.setMonth(d.getMonth() - ago)
  const key = `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}`
  const words = d.toLocaleDateString(undefined, {
    month: "long",
    year: "numeric",
  })
  return { key, words }
}

/**
 * The activity log of a teammate with a Studio repository, a month as CSV: what its
 * activity/<yyyy-mm>.csv has, with the decisions Studio commits at the end of the day.
 */
function ActivityDownload({ env }: { env: string }) {
  const teammates = $api.useQuery("get", "/api/environments/{env}/teammates", {
    params: { path: { env } },
  })
  const withLog = (teammates.data ?? []).filter((t) => t.studioRepo)
  if (withLog.length === 0) return null
  const months = [monthAgo(0), monthAgo(1)]
  return (
    <DropdownMenu>
      <DropdownMenuTrigger render={<Button variant="outline" size="sm" />}>
        <DownloadSimpleIcon /> Download CSV
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="w-64">
        {withLog.map((t) => (
          <DropdownMenuGroup key={t.id}>
            <DropdownMenuLabel className="font-medium">
              {t.name}
            </DropdownMenuLabel>
            {months.map((m) => (
              <DropdownMenuItem
                key={m.key}
                render={
                  <a
                    href={`/api/environments/${encodeURIComponent(env)}/teammates/${encodeURIComponent(t.id)}/activity?month=${m.key}`}
                    download={`${t.name}-activity-${m.key}.csv`}
                  />
                }
              >
                {m.words}
              </DropdownMenuItem>
            ))}
          </DropdownMenuGroup>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  )
}
