import { useEffect, useRef, useState, type ReactNode } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import {
  ArrowsClockwiseIcon,
  ArrowSquareOutIcon,
  DotsThreeIcon,
  EyeSlashIcon,
} from "@phosphor-icons/react"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { Spinner } from "@/components/ui/spinner"
import { DiffStyleSwitch } from "@/components/diff-style-switch"
import type { DiffViewHandle } from "@/components/diff-view"
import { GitCautions, KeepItems, type Kept } from "@/components/git-keep"
import { Ident } from "@/components/ident"
import { textareaClass } from "@/components/memory-dialogs"
import {
  DecisionRow,
  ReviewKeys,
  ReviewScroll,
  UnifiedDiff,
  ViewedCount,
  reviewPaneClass,
  type ViewedProgress,
} from "@/components/review-feedback"
import { StatusDot, type Status } from "@/components/status-dot"
import { $api, errorMessage, type Approval } from "@/lib/api/client"
import { mergeName, plural } from "@/lib/approval-kinds"
import { useStepUpBlock } from "@/lib/remote"
import { formatAge } from "@/lib/utils"
import { viewedScope } from "@/lib/viewed-files"

type Draft = NonNullable<Approval["forgeMerge"]>
type Method = Draft["method"]

const methodLabels: Record<Method, { title: string; description: string }> = {
  merge: { title: "Merge commit", description: "Keeps every commit" },
  squash: { title: "Squash", description: "Makes one commit of all" },
  rebase: {
    title: "Rebase",
    description: "Puts the commits on top, without a merge commit",
  },
}

const methodOf = (m: string): Method =>
  m === "squash" || m === "rebase" ? m : "merge"

/** What reviewing a git.merge approval decides, under its title. */
export function forgeMergeDescription(a: Approval) {
  const d = a.forgeMerge
  const who = d?.teammate || "The agent"
  const where = d && !d.teammate ? ` in ${d.sandbox}` : ""
  return `${who}${where} wants to merge a pull request. Studio merges only the commit shown here, as you: if anything is pushed to it first, you are asked again.`
}

/** What became of a decided merge. */
export function ForgeMergeOutcome({ draft }: { draft: Draft }) {
  switch (draft.state) {
    case "merged":
      return (
        <span className="text-xs">
          {draft.result === "it was merged already"
            ? "Merged already"
            : `Merged (${methodLabels[draft.method].title.toLowerCase()})`}
          {draft.mergedSha && (
            <>
              {" "}
              as <Ident>{draft.mergedSha.slice(0, 10)}</Ident>
            </>
          )}
        </span>
      )
    case "failed":
      return (
        <span className="flex min-w-0 items-center gap-1.5 text-xs">
          <StatusDot status="failed" />
          <span className="min-w-0 wrap-anywhere text-muted-foreground">
            {draft.result || "Merging failed"}
          </span>
        </span>
      )
    case "discarded":
      return (
        <span className="text-xs wrap-anywhere text-muted-foreground">
          Not merged{draft.note ? ` · Note: ${draft.note}` : ""}
        </span>
      )
    default:
      return <span className="text-xs text-muted-foreground">Merging…</span>
  }
}

/** The checks in a few words. */
function checksWords(d: Draft) {
  const n = d.checks.length
  const of = (state: string) => d.checks.filter((c) => c.state === state).length
  switch (d.checkState) {
    case "success":
      return `${plural(of("success"), "check")} passed`
    case "failure":
      return `${of("failure")} of ${plural(n, "check")} failed`
    case "pending":
      return `${of("pending")} of ${plural(n, "check")} still running`
  }
  return d.checksNote ? "The checks couldn't be read" : "No checks"
}

const checkDots: Record<string, Status> = {
  success: "running",
  failure: "failed",
  pending: "waiting",
}

/** A compact card body for the approval stack: its checks, and a button to review it. */
export function ForgeMergeSummary({
  approval,
  onReview,
}: {
  approval: Approval
  onReview: () => void
}) {
  const d = approval.forgeMerge
  return (
    <div className="flex items-center gap-2 text-xs">
      {d && (
        <span className="min-w-0 truncate text-muted-foreground">
          {checksWords(d)}
          {d.conflicts && " · conflicts"}
        </span>
      )}
      <Button size="sm" className="ml-auto" onClick={onReview}>
        Review
      </Button>
    </div>
  )
}

/** How often a card whose checks still run reads them again. */
const again = 30_000

/** Reads the pull request again as the card opens, and while its checks run. */
function useFreshMerge(approval: Approval) {
  const queryClient = useQueryClient()
  const refresh = $api.useMutation(
    "post",
    "/api/environments/{env}/approvals/{id}/refresh-merge",
    {
      onSuccess: () => {
        for (const path of [
          "/api/approvals",
          "/api/environments/{env}/approvals",
          "/api/environments/{env}/approvals/{id}",
        ])
          void queryClient.invalidateQueries({ queryKey: ["get", path] })
      },
    }
  )
  const { mutate } = refresh
  const { id, environmentId: env } = approval
  const waits = approval.status === "pending"
  const d = approval.forgeMerge
  const unsettled = d?.checkState === "pending" || d?.ready === "unknown"
  useEffect(() => {
    if (waits) mutate({ params: { path: { env, id } } })
  }, [mutate, env, id, waits])
  useEffect(() => {
    if (!waits || !unsettled) return
    const t = setInterval(() => {
      if (!document.hidden) mutate({ params: { path: { env, id } } })
    }, again)
    return () => clearInterval(t)
  }, [mutate, env, id, waits, unsettled])
  return {
    reading: refresh.isPending,
    problem: refresh.isError ? errorMessage(refresh.error) : "",
    read: () => mutate({ params: { path: { env, id } } }),
  }
}

/** The checks, in a line that opens for each of them. */
function Checks({ draft: d }: { draft: Draft }) {
  const head = (
    <span className="inline-flex min-w-0 items-center gap-1.5">
      <StatusDot status={checkDots[d.checkState] ?? "stopped"} label="" />
      <span className="min-w-0 wrap-anywhere">{checksWords(d)}</span>
    </span>
  )
  if (!d.checks.length)
    return (
      <div className="grid gap-0.5">
        {head}
        {d.checksNote && (
          <p className="wrap-anywhere text-muted-foreground">{d.checksNote}</p>
        )}
      </div>
    )
  return (
    <details open={d.checkState === "failure"}>
      <summary className="cursor-pointer">{head}</summary>
      <ul className="mt-1 grid max-h-40 gap-1 overflow-y-auto pl-4">
        {d.checks.map((c, i) => (
          <li
            key={`${c.name}:${i}`}
            className="flex min-w-0 items-baseline gap-2"
          >
            <span className="min-w-0 wrap-anywhere">
              {c.url?.startsWith("http") ? (
                <a
                  href={c.url}
                  target="_blank"
                  rel="noreferrer"
                  className="underline underline-offset-4"
                >
                  {c.name}
                </a>
              ) : (
                c.name
              )}
            </span>
            <span className="shrink-0 text-muted-foreground">{c.state}</span>
          </li>
        ))}
      </ul>
      {d.checksNote && (
        <p className="mt-1 wrap-anywhere text-muted-foreground">
          {d.checksNote}
        </p>
      )}
    </details>
  )
}

/** The full ask: the pull request with its checks and changes, and how to merge it. */
export function ForgeMerge({
  approval,
  head,
}: {
  approval: Approval
  head: ReactNode
}) {
  const draft = approval.forgeMerge
  const pending = approval.status === "pending"
  const who = draft ? draft.teammate || draft.sandbox : ""
  const [picked, setPicked] = useState<Method>()
  const [note, setNote] = useState("")
  const [progress, setProgress] = useState<ViewedProgress>()
  const diffView = useRef<DiffViewHandle>(null)
  const blocked = useStepUpBlock()
  const fresh = useFreshMerge(approval)
  const queryClient = useQueryClient()
  const decide = $api.useMutation(
    "post",
    "/api/environments/{env}/approvals/{id}/decide",
    {
      onSettled: () => {
        for (const path of [
          "/api/approvals",
          "/api/environments/{env}/approvals",
          "/api/environments/{env}/approvals/{id}",
        ])
          void queryClient.invalidateQueries({ queryKey: ["get", path] })
      },
      onSuccess: (a, vars) => {
        const d = a.forgeMerge
        if (vars.body.action !== "allow" || !d) return
        if (d.state === "merged") toast.success(`Merged ${mergeName(d)}`)
        else if (d.state === "failed")
          toast.error(`${mergeName(d)} wasn't merged`, {
            id: `merge-failed-${a.id}`,
            description: d.result,
            // The card is gone once decided, so this stays until it is read.
            duration: Infinity,
            closeButton: true,
          })
      },
      // Also the one that says the pull request moved: the card then shows it as it is.
      onError: (err) =>
        toast.error("Not merged", { description: errorMessage(err) }),
    }
  )
  if (!draft) return <ReviewScroll>{head}</ReviewScroll>
  const pr = draft.pullRequest
  const methods = draft.methods.map(methodOf)
  const method =
    picked && methods.includes(picked) ? picked : methodOf(draft.method)
  const params = {
    params: { path: { env: approval.environmentId, id: approval.id } },
  }
  const busy = (action: string) =>
    decide.isPending && decide.variables.body.action === action
  const merge = (lifetime?: Kept) =>
    decide.mutate({
      ...params,
      body: {
        action: "allow",
        scope: "sandbox",
        lifetime,
        // The commit read here is the one merged, or none.
        options: { method, head: pr.head.sha },
      },
    })
  const decline = (action: "deny" | "dismiss") =>
    decide.mutate({
      ...params,
      body: { action, scope: "sandbox", note: note.trim() || undefined },
    })
  const additions = pr.files.reduce((n, f) => n + f.additions, 0)
  const deletions = pr.files.reduce((n, f) => n + f.deletions, 0)

  const facts = (
    <>
      {head}
      <header className="grid gap-1">
        <div className="flex min-w-0 flex-wrap items-baseline gap-x-2 gap-y-1">
          <Ident>{mergeName(draft)}</Ident>
          <span className="min-w-0 font-medium wrap-anywhere">{pr.title}</span>
          {pr.url?.startsWith("http") && (
            <Button
              variant="ghost"
              size="xs"
              className="ml-auto"
              render={<a href={pr.url} target="_blank" rel="noreferrer" />}
            >
              <ArrowSquareOutIcon />
              Open on the forge
            </Button>
          )}
        </div>
        <p className="text-xs wrap-anywhere text-muted-foreground">
          By {pr.author} · <Ident>{`${pr.head.ref} → ${pr.base.ref}`}</Ident> ·{" "}
          {plural(pr.commits.length, "commit")}
          {pr.moreCommits && "+"} · {plural(pr.files.length, "file")}
          {pr.moreFiles && "+"}{" "}
          <span className="text-emerald-600 dark:text-emerald-400">
            +{additions}
          </span>{" "}
          <span className="text-destructive">−{deletions}</span>
        </p>
      </header>

      {!pending && (
        <dl className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-1 text-xs">
          <dt className="text-muted-foreground">Outcome</dt>
          <dd className="min-w-0">
            <ForgeMergeOutcome draft={draft} />
          </dd>
        </dl>
      )}

      <section
        aria-label="Ready to merge"
        className="grid gap-2 rounded-md border px-3 py-2 text-xs"
      >
        <Checks draft={draft} />
        {(draft.ready !== "yes" || draft.why) && draft.state !== "merged" && (
          <p className="flex items-start gap-1.5">
            <StatusDot
              status={draft.ready === "no" ? "failed" : "waiting"}
              label=""
              className="mt-1"
            />
            <span className="min-w-0 wrap-anywhere">
              {draft.why || "The forge doesn't say whether it can be merged."}
            </span>
          </p>
        )}
        <GitCautions
          ciFiles={draft.ciFiles}
          asks={pending ? draft.asks : undefined}
          what="this merge"
        />
        <p className="flex flex-wrap items-center gap-x-2 text-muted-foreground">
          {fresh.problem
            ? `Couldn't read it again: ${fresh.problem}`
            : `Read ${formatAge(draft.readAt)}, at `}
          {!fresh.problem && (
            <Ident copy value={pr.head.sha}>
              {pr.head.sha.slice(0, 10)}
            </Ident>
          )}
          {pending && (
            <Button
              variant="ghost"
              size="xs"
              disabled={fresh.reading}
              onClick={fresh.read}
            >
              {fresh.reading ? (
                <Spinner className="size-3" />
              ) : (
                <ArrowsClockwiseIcon />
              )}
              Read again
            </Button>
          )}
        </p>
      </section>

      {pr.body && (
        <details className="text-xs">
          <summary className="cursor-pointer text-muted-foreground">
            Description
          </summary>
          <pre className="mt-1 max-h-60 overflow-auto rounded-md bg-muted/50 p-2 whitespace-pre-wrap">
            {pr.body}
          </pre>
        </details>
      )}
      <details className="text-xs">
        <summary className="cursor-pointer text-muted-foreground">
          {plural(pr.commits.length, "commit")}
          {pr.moreCommits && ", and more"}
        </summary>
        <ul className="mt-1 grid max-h-60 gap-1 overflow-y-auto">
          {pr.commits.map((c) => (
            <li key={c.sha} className="flex min-w-0 items-baseline gap-2">
              <Ident className="shrink-0 text-muted-foreground">
                {c.sha.slice(0, 10)}
              </Ident>
              <span className="min-w-0 wrap-anywhere">{c.subject}</span>
            </li>
          ))}
        </ul>
      </details>
    </>
  )

  return (
    <div className={reviewPaneClass}>
      <div className="flex min-w-0 flex-wrap items-center justify-end gap-2">
        {draft.diffTruncated && <Badge variant="outline">diff truncated</Badge>}
        <ViewedCount
          progress={progress}
          onNext={() => diffView.current?.nextUnviewed()}
        />
        <DiffStyleSwitch />
      </div>
      <section
        aria-label="Changes"
        className="flex min-h-0 min-w-0 flex-1 flex-col"
      >
        <UnifiedDiff
          diff={draft.diff}
          fill
          header={facts}
          viewed={viewedScope(
            draft.forge,
            draft.owner,
            draft.repo,
            pr.head.ref
          )}
          onViewed={setProgress}
          keys
          ref={diffView}
        />
      </section>
      {pending && (
        <DecisionRow className="flex flex-wrap items-center gap-1.5 rounded-lg border bg-background/95 p-2">
          <p className="min-w-0 flex-1 basis-56 text-xs text-muted-foreground">
            Merges as <Ident>{draft.account || "you"}</Ident> on{" "}
            {draft.forgeHost}
          </p>
          <div className="ml-auto flex min-w-0 flex-wrap items-center justify-end gap-1.5">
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
              <DropdownMenuContent align="end" className="w-72">
                <KeepItems
                  approval={approval}
                  disabled={!!blocked || decide.isPending}
                  onKeep={merge}
                />
                <DropdownMenuItem
                  disabled={decide.isPending}
                  onClick={() => decline("dismiss")}
                >
                  <EyeSlashIcon />
                  <span className="grid">
                    Ignore
                    <span className="text-caption text-muted-foreground">
                      Close it without a note
                    </span>
                  </span>
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
            <Popover>
              <PopoverTrigger
                render={
                  <Button
                    variant="outline"
                    size="sm"
                    disabled={decide.isPending}
                  />
                }
              >
                {busy("deny") && <Spinner />}
                Don&rsquo;t merge…
              </PopoverTrigger>
              <PopoverContent align="end" className="grid w-80 gap-2">
                <textarea
                  aria-label={`Note for ${who}`}
                  placeholder={`Why, for ${who} (optional)`}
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
                  disabled={decide.isPending}
                  onClick={() => decline("deny")}
                >
                  Don&rsquo;t merge it
                </Button>
              </PopoverContent>
            </Popover>
            {methods.length > 1 && (
              <Select
                value={method}
                items={Object.fromEntries(
                  methods.map((m) => [m, methodLabels[m].title])
                )}
                onValueChange={(v) => setPicked(methodOf(v ?? ""))}
              >
                <SelectTrigger size="sm" aria-label="How to merge">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent alignItemWithTrigger={false} align="end">
                  {methods.map((m) => (
                    <SelectItem key={m} value={m}>
                      <span className="grid">
                        {methodLabels[m].title}
                        <span className="text-caption text-muted-foreground">
                          {methodLabels[m].description}
                        </span>
                      </span>
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            )}
            <Button
              size="sm"
              disabled={!!blocked || decide.isPending || draft.conflicts}
              title={
                blocked ||
                (draft.conflicts ? "It has to be free of conflicts" : undefined)
              }
              onClick={() => merge()}
            >
              {busy("allow") && <Spinner />}
              Merge
            </Button>
          </div>
        </DecisionRow>
      )}
      <ReviewKeys onHelp={() => diffView.current?.showKeys()} />
    </div>
  )
}
