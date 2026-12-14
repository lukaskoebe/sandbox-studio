import { useState } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import { ChatCircleDotsIcon } from "@phosphor-icons/react"
import { Ident } from "@/components/ident"
import { Markdown } from "@/components/chat/markdown"
import { invalidateMemory } from "@/components/memory-dialogs"
import { SectionHeader } from "@/components/section-header"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import {
  Empty,
  EmptyDescription,
  EmptyHeader,
  EmptyTitle,
} from "@/components/ui/empty"
import { ScrollArea, ScrollBar } from "@/components/ui/scroll-area"
import { Spinner } from "@/components/ui/spinner"
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table"
import type { components } from "@/lib/api/schema.gen"
import {
  $api,
  errorMessage,
  errorStatus,
  type Approval,
} from "@/lib/api/client"
import { cn, formatAge } from "@/lib/utils"

type SessionView = components["schemas"]["SessionView"]
type LogEntry = components["schemas"]["LogEntry"]

const kindVariant: Record<
  LogEntry["kind"],
  "default" | "secondary" | "outline"
> = {
  context: "secondary",
  recall: "secondary",
  write: "default",
  extraction: "outline",
  tool: "outline",
}

/**
 * Today's extraction spending against the daily budget and, for shared memory, whose
 * utility model consolidates it.
 */
export function MemoryUsage({ env, shared }: { env: string; shared: boolean }) {
  const usage = $api.useQuery("get", "/api/environments/{env}/memory/usage", {
    params: { path: { env } },
  })
  if (!usage.data) return null
  const { today, budget, models, sharedJudge } = usage.data
  const dollars = (micros: number) => `$${(micros / 1e6).toFixed(2)}`
  const extracting = (models ?? []).filter((m) => m.model)
  return (
    <>
      <p className="text-xs text-muted-foreground">
        Extraction today: {today.calls} calls, {dollars(today.costMicros)} of{" "}
        {dollars(budget.maxCostMicros)}
        {today.skipped > 0 && `, ${today.skipped} skipped`}
        {extracting.length > 0
          ? ` · ${extracting.map((m) => `${m.provider}: ${m.model}`).join(", ")}`
          : " · no provider can extract (a subscription needs its sign-in first)"}
        {extracting.some((m) => !m.priced) &&
          ` · unpriced models: at most ${budget.maxCalls} calls a day`}
      </p>
      {shared && (
        <p className="text-xs text-muted-foreground">
          {sharedJudge
            ? sharedJudge.teammateName
              ? `Consolidated with ${sharedJudge.teammateName}'s model (${sharedJudge.model}), Studio's own model.`
              : `Consolidated with ${sharedJudge.model}, Studio's own model.`
            : "Studio's own model is off, so consolidation only merges duplicates and compiles pages. Settings → AI providers sets one."}
        </p>
      )}
    </>
  )
}

/** Harness sessions and, for the selected one, what memory gave it and wrote from it. */
export function MemorySessionsTab({
  env,
  teammate,
  names,
}: {
  env: string
  teammate?: string
  names: Map<string, string>
}) {
  const [selected, setSelected] = useState<string>()
  const sessions = $api.useQuery(
    "get",
    "/api/environments/{env}/memory/sessions",
    { params: { path: { env }, query: { teammate } } }
  )
  const list = sessions.data ?? []
  return (
    <div className="space-y-3">
      <SectionHeader
        title="Sessions"
        icon={ChatCircleDotsIcon}
        area="memory"
        count={sessions.data ? list.length : undefined}
      />
      {sessions.isPending ? (
        <Spinner className="mx-auto block" />
      ) : sessions.error ? (
        <p className="text-destructive">{errorMessage(sessions.error)}</p>
      ) : list.length === 0 ? (
        <Empty>
          <EmptyHeader>
            <EmptyTitle>No sessions yet</EmptyTitle>
            <EmptyDescription>
              Agent sessions and chats show up here once memory is used in them,
              with a summary and everything memory injected and wrote and why.
            </EmptyDescription>
          </EmptyHeader>
        </Empty>
      ) : (
        <>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>Teammate</TableHead>
                <TableHead>Computer</TableHead>
                <TableHead>Session</TableHead>
                <TableHead>Repository</TableHead>
                <TableHead className="text-right">Injected</TableHead>
                <TableHead className="text-right">Writes</TableHead>
                <TableHead>Last activity</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {list.map((s: SessionView) => (
                <TableRow
                  key={s.id}
                  className={cn(
                    "cursor-pointer",
                    selected === s.id && "bg-muted/50"
                  )}
                  onClick={() =>
                    setSelected(selected === s.id ? undefined : s.id)
                  }
                >
                  <TableCell>
                    {names.get(s.teammateId) ?? s.teammateId}
                  </TableCell>
                  <TableCell>{s.sandboxName}</TableCell>
                  <TableCell className="max-w-96 text-meta whitespace-normal">
                    {s.harness} · <Ident>{s.sessionRef.slice(0, 12)}</Ident>
                    {s.summary && (
                      <p
                        className="mt-0.5 line-clamp-2 text-xs text-muted-foreground"
                        title={s.summary}
                      >
                        {s.summary}
                      </p>
                    )}
                  </TableCell>
                  <TableCell className="text-meta">
                    {s.gitRemote && <Ident>{s.gitRemote}</Ident>}
                  </TableCell>
                  <TableCell className="text-right">{s.injections}</TableCell>
                  <TableCell className="text-right">{s.writes}</TableCell>
                  <TableCell>{formatAge(s.lastEventAt)}</TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
          {selected && <SessionLog env={env} id={selected} />}
        </>
      )}
    </div>
  )
}

function SessionLog({ env, id }: { env: string; id: string }) {
  const log = $api.useQuery(
    "get",
    "/api/environments/{env}/memory/sessions/{id}/log",
    { params: { path: { env, id } } }
  )
  if (log.isPending) return <Spinner className="mx-auto block" />
  if (log.error)
    return <p className="text-destructive">{errorMessage(log.error)}</p>
  if (!log.data?.length)
    return <p className="text-muted-foreground">Nothing logged.</p>
  return (
    <ol className="space-y-1.5">
      {log.data.map((e) => (
        <li key={e.id} className="rounded-md p-2 ring-1 ring-foreground/10">
          <div className="flex flex-wrap items-center gap-1.5">
            <Badge variant={kindVariant[e.kind]}>{e.kind}</Badge>
            <span className="min-w-0 flex-1 break-words">{e.summary}</span>
            {e.score != null && (
              <span className="font-mono text-muted-foreground">
                {e.score.toFixed(4)}
              </span>
            )}
            <span className="text-muted-foreground">{formatAge(e.at)}</span>
          </div>
          {e.why != null && (
            <details className="mt-1">
              <summary className="cursor-pointer text-muted-foreground">
                Why
              </summary>
              <ScrollArea className="mt-1 rounded bg-muted/50">
                <pre className="p-2 font-mono text-meta">
                  {JSON.stringify(e.why, null, 2)}
                </pre>
                <ScrollBar orientation="horizontal" />
              </ScrollArea>
            </details>
          )}
        </li>
      ))}
    </ol>
  )
}

/** Approves or declines a teammate's proposal for shared memory. */
export function MemoryShareDecision({ approval }: { approval: Approval }) {
  const queryClient = useQueryClient()
  const decide = $api.useMutation(
    "post",
    "/api/environments/{env}/approvals/{id}/decide",
    {
      onSettled: () => {
        queryClient.invalidateQueries({ queryKey: ["get", "/api/approvals"] })
        invalidateMemory(queryClient)
      },
      onError: (err) => {
        if (errorStatus(err) === 409) return
        toast.error("Could not decide the share", {
          description: errorMessage(err),
        })
      },
    }
  )
  const act = (action: "allow" | "deny" | "dismiss") =>
    decide.mutate({
      params: { path: { env: approval.environmentId, id: approval.id } },
      body: { action, scope: "environment" },
    })
  const busy = (action: "allow" | "deny" | "dismiss") =>
    decide.isPending && decide.variables.body.action === action
  const share = approval.memoryShare
  const page = share?.page
  return (
    <div className="grid gap-2">
      {page ? (
        <PageProposal page={page} />
      ) : (
        <p className="whitespace-pre-wrap">{share?.text ?? approval.subject}</p>
      )}
      <div className="flex items-center gap-1.5">
        <span className="text-xs text-muted-foreground">
          {page
            ? `${page.kind} page · ${page.scope === "shared" ? "shared" : "yours"}`
            : share
              ? `${share.kind} · ${share.tier}`
              : ""}
        </span>
        <Button
          variant="ghost"
          size="xs"
          disabled={decide.isPending}
          onClick={() => act("dismiss")}
        >
          {busy("dismiss") && <Spinner className="size-3" />}
          Ignore
        </Button>
        <Button
          variant="outline"
          size="sm"
          className="ml-auto"
          disabled={decide.isPending}
          onClick={() => act("deny")}
        >
          {busy("deny") && <Spinner />}
          Decline
        </Button>
        <Button
          size="sm"
          disabled={decide.isPending}
          onClick={() => act("allow")}
        >
          {busy("allow") && <Spinner />}
          {page ? "Write page" : "Share"}
        </Button>
      </div>
    </div>
  )
}

/** A page a teammate proposes: the new compiled truth, what it replaces, and its entry. */
function PageProposal({
  page,
}: {
  page: components["schemas"]["PageProposal"]
}) {
  const changed = page.previous !== undefined && page.previous !== page.compiled
  return (
    <div className="grid gap-1.5">
      <p>
        {page.pageId ? (changed ? "Rewrite" : "Add to") : "New page"}{" "}
        <span className="font-medium">{page.title}</span>{" "}
        <Ident>{page.slug}</Ident>
      </p>
      {(!page.pageId || changed) && page.compiled && (
        <div className="max-h-48 overflow-y-auto rounded-md bg-muted/50 p-2">
          <Markdown text={page.compiled} />
        </div>
      )}
      {changed && page.previous && (
        <details className="text-xs text-muted-foreground">
          <summary className="cursor-pointer">What it replaces</summary>
          <div className="mt-1 max-h-48 overflow-y-auto rounded-md bg-muted/30 p-2">
            <Markdown text={page.previous} />
          </div>
        </details>
      )}
      {page.timeline && (
        <p className="text-xs">
          <span className="text-muted-foreground">Timeline entry: </span>
          {page.timeline}
        </p>
      )}
    </div>
  )
}
