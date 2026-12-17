import { type ReactNode } from "react"
import {
  ArrowDownIcon,
  ArrowUpIcon,
  CaretRightIcon,
  FolderOpenIcon,
  GitBranchIcon,
} from "@phosphor-icons/react"
import { UnifiedDiff, type LoadFileVersion } from "@/components/review-feedback"
import { Button } from "@/components/ui/button"
import { ScrollArea } from "@/components/ui/scroll-area"
import { Spinner } from "@/components/ui/spinner"
import { $api, errorMessage, fetchClient } from "@/lib/api/client"
import type { components } from "@/lib/api/schema.gen"
import { cn } from "@/lib/utils"

export type GitRepo = components["schemas"]["GitRepo"]
type GitChange = components["schemas"]["GitChange"]

/** How often the Changes tab asks git again while it shows, and the screen while it doesn't. */
export const gitShownInterval = 10_000
export const gitHiddenInterval = 30_000

/** The query of a computer's repositories as git sees them; the screen counts their changes. */
export function useGitStatus(
  env: string,
  sandboxId: string,
  { enabled, shown }: { enabled: boolean; shown: boolean }
) {
  return $api.useQuery(
    "get",
    "/api/environments/{env}/sandboxes/{id}/git",
    { params: { path: { env, id: sandboxId } } },
    {
      enabled,
      refetchInterval: shown ? gitShownInterval : gitHiddenInterval,
      refetchOnWindowFocus: shown,
      retry: false,
    }
  )
}

/** The files git reports changed, relative to /workspace, each once. */
export function gitChangedPaths(repos?: GitRepo[] | null): string[] {
  const paths = new Set<string>()
  for (const r of repos ?? [])
    for (const c of r.changes ?? [])
      if (c.status !== "deleted")
        paths.add(r.path ? `${r.path}/${c.path}` : c.path)
  return [...paths]
}

/** The changes git reports, each file once: the count on the Changes tab. */
export function gitChangeCount(repos?: GitRepo[] | null): number {
  let n = 0
  for (const r of repos ?? [])
    n += new Set((r.changes ?? []).map((c) => c.path)).size
  return n
}

const areas: { area: GitChange["area"]; label: string }[] = [
  { area: "staged", label: "Staged" },
  { area: "unstaged", label: "Not staged" },
  { area: "untracked", label: "Untracked" },
]

const statuses: Record<GitChange["status"], { letter: string; cls: string }> = {
  added: { letter: "A", cls: "text-emerald-700 dark:text-emerald-400" },
  modified: { letter: "M", cls: "text-sky-700 dark:text-sky-400" },
  deleted: { letter: "D", cls: "text-destructive" },
  renamed: { letter: "R", cls: "text-violet-700 dark:text-violet-400" },
  conflicted: { letter: "U", cls: "text-(--st-waiting)" },
}

/** A change's key in the URL (`?change=`): its area and its path relative to /workspace. */
export function changeKey(repo: string, c: GitChange) {
  return `${c.area}:${repo ? `${repo}/${c.path}` : c.path}`
}

/** The change a key names, with its repository, while git still reports it. */
export function findChange(repos: GitRepo[] | null | undefined, key: string) {
  for (const r of repos ?? [])
    for (const c of r.changes ?? [])
      if (changeKey(r.path, c) === key) return { repo: r.path, change: c }
  return undefined
}

/** The first change git reports, which the tab shows while nothing is picked. */
export function firstChange(repos: GitRepo[] | null | undefined) {
  for (const { branches } of repoGroups(repos ?? []))
    for (const r of branches)
      for (const { area } of areas) {
        const c = (r.changes ?? []).find((x) => x.area === area)
        if (c) return changeKey(r.path, c)
      }
  return undefined
}

/** A row of the Changes tab's rail, which shows its item beside the rail. */
export function RailRow({
  current,
  idle,
  onClick,
  className,
  children,
  ...props
}: {
  current: boolean
  /** Shown only because nothing is picked: on a narrow screen, where it isn't beside the rail, it isn't marked. */
  idle?: boolean
  onClick: () => void
  className?: string
  children: ReactNode
  "aria-label"?: string
}) {
  return (
    <button
      type="button"
      aria-current={current || undefined}
      onClick={onClick}
      className={cn(
        "flex min-h-7 w-full min-w-0 items-center gap-2 px-3 py-0.5 text-left outline-none hover:bg-muted/60 focus-visible:ring-2 focus-visible:ring-ring/30 aria-[current=true]:bg-muted",
        idle && "@max-2xl:aria-[current=true]:bg-transparent",
        className
      )}
      {...props}
    >
      {children}
    </button>
  )
}

/** A part of a repository in the rail, such as Staged, with a count at its end. */
export function RailLabel({
  children,
  count,
}: {
  children: ReactNode
  count?: number
}) {
  return (
    <h6 className="flex items-center gap-2 px-3 pt-1.5 pb-0.5 pl-11 text-caption font-medium text-muted-foreground">
      {children}
      {count !== undefined && (
        <span className="ml-auto font-mono text-meta">{count}</span>
      )}
    </h6>
  )
}

/** A repository of /workspace: its own checkout and its worktrees, each on a branch of its own. */
type RepoGroup = { key: string; name: string; branches: GitRepo[] }

const changed = (r: GitRepo) => !!r.error || (r.changes ?? []).length > 0
const fileCount = (repos: GitRepo[]) =>
  repos.reduce((n, r) => n + (r.changes?.length ?? 0), 0)

/** The checkouts git reports, by repository; a worktree joins its repository, listed or not. */
function repoGroups(repos: GitRepo[]): RepoGroup[] {
  const groups = new Map<string, RepoGroup>()
  for (const r of repos) {
    const key = r.worktreeOf ?? r.path
    const group = groups.get(key) ?? {
      key,
      name: key.startsWith("/")
        ? key.slice(key.lastIndexOf("/") + 1)
        : key || "workspace",
      branches: [],
    }
    group.branches.push(r)
    groups.set(key, group)
  }
  // What there is to look at comes first, in each repository and among them.
  const order = (list: GitRepo[]) => [
    ...list.filter(changed),
    ...list.filter((r) => !changed(r)),
  ]
  const all = [...groups.values()].map((g) => ({
    ...g,
    branches: order(g.branches),
  }))
  return [
    ...all.filter((g) => g.branches.some(changed)),
    ...all.filter((g) => !g.branches.some(changed)),
  ]
}

/**
 * The repositories of /workspace as git sees them, read-only, as the rail lists them: each with
 * its branches, the main checkout's like a worktree's, and under a branch its staged, unstaged
 * and untracked files, each showing its diff beside the rail. A repository without changes is
 * one line until unfolded. Committing stays the agent's, and pushing goes through review.
 */
export function GitRail({
  status,
  open,
  idle,
  onOpen,
  unfolded,
  onUnfoldedChange,
}: {
  status: ReturnType<typeof useGitStatus>
  /** The change shown, by its changeKey. */
  open?: string
  /** The change shown is only the first, as nothing is picked. */
  idle?: boolean
  onOpen: (key: string) => void
  /** Whether a repository or a branch, by its key, is unfolded; byDefault while nobody said. */
  unfolded: (key: string, byDefault: boolean) => boolean
  onUnfoldedChange: (key: string, open: boolean) => void
}) {
  const note = (text: string) => (
    <p className="px-3 py-2 text-muted-foreground">{text}</p>
  )
  if (status.isPending) return <Spinner className="mx-3 my-3" />
  if (status.isError)
    return note(`Can't read git's changes: ${errorMessage(status.error)}`)
  const groups = repoGroups(status.data.repos ?? [])
  // What holds the change you picked stays unfolded; the first change, shown only because
  // nothing is picked, holds nothing open.
  const holds = (r: GitRepo) =>
    !idle && (r.changes ?? []).some((c) => changeKey(r.path, c) === open)
  if (groups.length === 0)
    return note("There's no git repository in /workspace.")
  return (
    <>
      {groups.map((g, i) => {
        const repoKey = `repo:${g.key}`
        const dirty = g.branches.some(changed)
        const isOpen =
          g.branches.some(holds) ||
          unfolded(
            repoKey,
            (dirty && i === 0) || g.branches.some((r) => r.error)
          )
        return (
          <section
            key={g.key}
            aria-label={`Repository ${g.name}`}
            className="min-w-0"
          >
            <h4>
              <RepoHeader
                group={g}
                open={isOpen}
                onOpenChange={(o) => onUnfoldedChange(repoKey, o)}
              />
            </h4>
            {isOpen && (
              <div className="min-w-0 pb-1.5">
                {g.branches.map((r, j) => {
                  const key = `branch:${r.path}`
                  return (
                    <Branch
                      key={r.path}
                      repo={r}
                      open={open}
                      idle={idle}
                      onOpen={onOpen}
                      unfolded={holds(r) || unfolded(key, j === 0)}
                      onUnfoldedChange={(o) => onUnfoldedChange(key, o)}
                    />
                  )
                })}
              </div>
            )}
          </section>
        )
      })}
      {status.data.truncated &&
        note("And more repositories, too many to list here.")}
    </>
  )
}

const rowButton =
  "flex min-h-7 w-full min-w-0 items-center gap-2 py-0.5 pr-3 text-left outline-none hover:bg-muted/60 focus-visible:ring-2 focus-visible:ring-ring/30 focus-visible:ring-inset"

/** A repository's line: its name, how many branches it has checked out, and what changed. */
function RepoHeader({
  group: g,
  open,
  onOpenChange,
}: {
  group: RepoGroup
  open: boolean
  onOpenChange: (open: boolean) => void
}) {
  const files = fileCount(g.branches)
  const ahead = g.branches.reduce((n, r) => n + r.ahead, 0)
  const n = g.branches.length
  const unread = g.branches.some((r) => r.error)
  return (
    <button
      type="button"
      aria-expanded={open}
      onClick={() => onOpenChange(!open)}
      className={cn(rowButton, "pl-3")}
    >
      <FoldCaret open={open} />
      <span
        className={cn(
          "min-w-0 truncate font-mono font-medium",
          files === 0 && "text-muted-foreground"
        )}
        title={g.key.startsWith("/") ? g.key : undefined}
      >
        {g.name}
      </span>
      <span className="ml-auto flex shrink-0 items-center gap-2 font-mono text-meta text-muted-foreground">
        {n > 1 && <span>{n} branches</span>}
        {!open && ahead > 0 && (
          <span
            className="inline-flex items-center"
            title={`${ahead} ${ahead === 1 ? "commit" : "commits"} not pushed`}
          >
            <ArrowUpIcon className="size-3" />
            {ahead}
          </span>
        )}
        <span>
          {files === 0
            ? unread
              ? "can't be read"
              : "no changes"
            : `${files} ${files === 1 ? "file" : "files"}`}
        </span>
      </span>
    </button>
  )
}

function FoldCaret({ open }: { open: boolean }) {
  return (
    <CaretRightIcon
      className={cn(
        "size-3 shrink-0 text-muted-foreground transition-transform",
        open && "rotate-90"
      )}
    />
  )
}

/** A branch checked out in a repository, in its main folder or in a worktree, with its files. */
function Branch({
  repo: r,
  open,
  idle,
  onOpen,
  unfolded,
  onUnfoldedChange,
}: {
  repo: GitRepo
  open?: string
  idle?: boolean
  onOpen: (key: string) => void
  unfolded: boolean
  onUnfoldedChange: (unfolded: boolean) => void
}) {
  const changes = r.changes ?? []
  const name =
    r.branch || (r.head ? `detached at ${r.head.slice(0, 7)}` : "no branch")
  const folds = changes.length > 0 && !r.error
  const listed = folds && unfolded
  const where = r.path ? `/workspace/${r.path}` : "/workspace"
  const head = (
    <>
      {folds ? (
        <FoldCaret open={unfolded} />
      ) : (
        <span className="w-3 shrink-0" />
      )}
      <span
        className={cn(
          "inline-flex min-w-0 items-center gap-1.5",
          changed(r) ? "text-(--acc-git)" : "text-muted-foreground"
        )}
        title={`Checked out in ${where}`}
      >
        <GitBranchIcon className="size-3.5 shrink-0" />
        <span className="truncate font-mono">{name}</span>
      </span>
      <span className="ml-auto flex shrink-0 items-center gap-2 font-mono text-meta text-muted-foreground">
        {r.ahead > 0 && (
          <span
            className="inline-flex items-center"
            title={`${r.ahead} ${r.ahead === 1 ? "commit" : "commits"} ${r.upstream ?? "its upstream"} doesn't have`}
          >
            <ArrowUpIcon className="size-3" />
            {r.ahead}
          </span>
        )}
        {r.behind > 0 && (
          <span
            className="inline-flex items-center"
            title={`${r.behind} ${r.behind === 1 ? "commit" : "commits"} behind ${r.upstream ?? "its upstream"}`}
          >
            <ArrowDownIcon className="size-3" />
            {r.behind}
          </span>
        )}
        {folds && !unfolded && (
          <span>
            {changes.length} {changes.length === 1 ? "file" : "files"}
          </span>
        )}
      </span>
    </>
  )
  return (
    <section aria-label={`Branch ${name}`} className="min-w-0">
      <h5>
        {folds ? (
          <button
            type="button"
            aria-expanded={unfolded}
            onClick={() => onUnfoldedChange(!unfolded)}
            className={cn(rowButton, "pl-6")}
          >
            {head}
          </button>
        ) : (
          <span className="flex min-h-7 min-w-0 items-center gap-2 py-0.5 pr-3 pl-6">
            {head}
          </span>
        )}
      </h5>
      {r.error && (
        <p className="py-1 pr-3 pl-11 text-muted-foreground">
          Can't read it: {r.error}
        </p>
      )}
      {listed &&
        areas.map(({ area, label }) => {
          const shown = changes.filter((c) => c.area === area)
          if (shown.length === 0) return null
          return (
            <div key={area} className="min-w-0">
              <RailLabel count={shown.length}>{label}</RailLabel>
              <ul aria-label={label} className="min-w-0">
                {shown.map((c) => {
                  const key = changeKey(r.path, c)
                  return (
                    <li key={c.path} className="min-w-0">
                      <RailRow
                        current={open === key}
                        idle={idle}
                        onClick={() => onOpen(key)}
                        className="pl-11"
                      >
                        <ChangeLine change={c} />
                      </RailRow>
                    </li>
                  )
                })}
              </ul>
            </div>
          )
        })}
      {listed && r.truncated && (
        <p className="py-1 pr-3 pl-11 text-muted-foreground">
          And more changes, too many to list here.
        </p>
      )}
    </section>
  )
}

/** A change as a line: its status letter, its path with the folder dimmed, its counts. */
function ChangeLine({ change: c }: { change: GitChange }) {
  const status = statuses[c.status]
  const slash = c.path.lastIndexOf("/")
  return (
    <>
      <span
        className={cn("w-3 shrink-0 font-mono text-caption", status.cls)}
        title={c.status}
      >
        {status.letter}
      </span>
      {/* The folder gives way first, so the file's name stays. */}
      <span
        className="flex min-w-0 flex-1 font-mono text-caption"
        title={c.from ? `${c.from} → ${c.path}` : c.path}
      >
        <span className="min-w-0 shrink-[9999] truncate text-muted-foreground">
          {c.path.slice(0, slash + 1)}
        </span>
        <span className="min-w-0 truncate">{c.path.slice(slash + 1)}</span>
      </span>
      {!c.binary && (c.added > 0 || c.removed > 0) && (
        <span className="shrink-0 font-mono text-caption">
          {c.added > 0 && (
            <span className="text-emerald-600 dark:text-emerald-400">
              +{c.added}
            </span>
          )}{" "}
          {c.removed > 0 && (
            <span className="text-destructive">−{c.removed}</span>
          )}
        </span>
      )}
    </>
  )
}

/**
 * A change beside the rail: its status, path and area, Open in Files, and its diff. A change
 * git no longer reports, as once it is committed, says so.
 */
export function ChangeView({
  env,
  sandboxId,
  status,
  open,
  onOpenFile,
}: {
  env: string
  sandboxId: string
  status: ReturnType<typeof useGitStatus>
  open: string
  /** Shows a file in the Files tab, relative to /workspace. */
  onOpenFile: (path: string) => void
}) {
  const found = findChange(status.data?.repos, open)
  if (!found) {
    if (status.isPending) return <Spinner className="m-4" />
    return (
      <p className="p-4 text-xs text-muted-foreground">
        Git doesn't report this change any more: it may be committed or undone.
      </p>
    )
  }
  const { repo, change: c } = found
  const s = statuses[c.status]
  const full = repo ? `${repo}/${c.path}` : c.path
  const area = areas.find((a) => a.area === c.area)!.label.toLowerCase()
  return (
    <section
      aria-label={`The change to ${full}`}
      className="flex min-h-0 min-w-0 flex-1 flex-col text-xs"
    >
      <header className="flex min-w-0 flex-none flex-wrap items-center gap-x-2 gap-y-1 border-b px-3 py-2">
        <span className={cn("font-mono text-caption", s.cls)} title={c.status}>
          {s.letter}
        </span>
        <h3
          className="min-w-0 truncate font-mono font-medium"
          title={c.from ? `${c.from} → ${full}` : full}
        >
          {full}
        </h3>
        <span className="text-muted-foreground">{area}</span>
        {c.status !== "deleted" && (
          <Button
            variant="outline"
            size="xs"
            className="ml-auto"
            onClick={() => onOpenFile(full)}
          >
            <FolderOpenIcon />
            Open in Files
          </Button>
        )}
      </header>
      <ScrollArea className="min-h-0 flex-1" viewportClassName="p-3">
        <ChangeDiff
          key={open}
          env={env}
          sandboxId={sandboxId}
          repo={repo}
          change={c}
        />
      </ScrollArea>
    </section>
  )
}

function ChangeDiff({
  env,
  sandboxId,
  repo,
  change: c,
}: {
  env: string
  sandboxId: string
  repo: string
  change: GitChange
}) {
  const diff = $api.useQuery(
    "get",
    "/api/environments/{env}/sandboxes/{id}/git/diff",
    {
      params: {
        path: { env, id: sandboxId },
        query: {
          path: c.path,
          area: c.area,
          ...(repo && { repo }),
          ...(c.from && { from: c.from }),
        },
      },
    },
    // The file may change while it is open, as git status is asked again.
    { retry: false, refetchInterval: gitShownInterval }
  )
  // The lines between hunks come from the versions the diff names: git keeps the committed and
  // staged ones, and the guest reads the working tree's from the file while it is unchanged.
  const loadFile: LoadFileVersion = async (oid, side) => {
    const { data, error } = await fetchClient.GET(
      "/api/environments/{env}/sandboxes/{id}/git/blob",
      {
        params: {
          path: { env, id: sandboxId },
          query: {
            oid,
            ...(repo && { repo }),
            ...(side === "new" && { path: c.path }),
          },
        },
      }
    )
    if (error) throw new Error(errorMessage(error))
    return data.content
  }
  const note = (text: string) => <p className="text-muted-foreground">{text}</p>
  if (diff.isPending) return <Spinner />
  if (diff.isError)
    return note(`Can't load the diff: ${errorMessage(diff.error)}`)
  if (c.binary) return note("This isn't a text file.")
  if (!diff.data.diff.trim()) return note("No lines changed.")
  return (
    <div className="grid min-w-0 gap-1.5">
      <UnifiedDiff
        diff={diff.data.diff}
        layouts
        loadFile={diff.data.truncated ? undefined : loadFile}
      />
      {diff.data.truncated &&
        note("The rest of this diff is too long to show.")}
    </div>
  )
}
