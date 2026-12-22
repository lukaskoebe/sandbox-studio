import { useMemo, useState, type KeyboardEvent, type ReactNode } from "react"
import {
  ArrowLeftIcon,
  CaretRightIcon,
  ChatCircleIcon,
  ClockCounterClockwiseIcon,
  CodeIcon,
  DownloadSimpleIcon,
  FileIcon,
  FolderIcon,
  FolderOpenIcon,
  GitBranchIcon,
  LinkSimpleIcon,
  NotePencilIcon,
  PencilSimpleIcon,
} from "@phosphor-icons/react"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import {
  Markdown,
  Pictures,
  PreviewSandbox,
  RelativeLinks,
} from "@/components/chat/markdown"
import { ArtifactView } from "@/components/artifacts/viewer"
import { CodeView } from "@/components/code-view"
import { invalidateMemory } from "@/components/memory-dialogs"
import { Button, buttonVariants } from "@/components/ui/button"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { Spinner } from "@/components/ui/spinner"
import { Textarea } from "@/components/ui/textarea"
import { $api, errorMessage } from "@/lib/api/client"
import type { components } from "@/lib/api/schema.gen"
import { fileKind, framed } from "@/lib/artifacts"
import { ago } from "@/lib/time"
import { cn, formatBytes } from "@/lib/utils"

type RepoFileEntry = components["schemas"]["RepoFileEntry"]
type RepoCommit = components["schemas"]["RepoCommit"]
type BranchEntry = components["schemas"]["BranchEntry"]

/**
 * A teammate's Studio repository, read-only, at main or one of its wip/<chat> branches: the
 * tree, a file (a report rendered, its relative links and pictures working), and the history
 * of the repository or of the file, with who made each commit and the chat it came from.
 */
export function TeammateRepositoryFiles({
  env,
  id,
  path,
  onPath,
  onChat,
}: {
  env: string
  id: string
  /** The file shown; "" for the repository's history. */
  path: string
  onPath: (path: string) => void
  /** Opens the chat a commit or branch came from. */
  onChat: (chat: string) => void
}) {
  const [ref, setRef] = useState("")
  const tree = $api.useQuery(
    "get",
    "/api/environments/{env}/teammates/{id}/repository",
    { params: { path: { env, id }, query: { ref } } }
  )
  const files = useMemo(() => tree.data?.files ?? [], [tree.data])
  const known = useMemo(() => new Set(files.map((f) => f.path)), [files])
  const branches = tree.data?.branches ?? []
  const branch = branches.find((b) => b.name === (ref || "main"))

  if (tree.isPending)
    return (
      <p className="flex items-center gap-2 text-xs text-muted-foreground">
        <Spinner /> Reading the repository…
      </p>
    )
  if (tree.isError)
    return (
      <p className="text-xs text-destructive">
        {"status" in tree.error && tree.error.status === 404
          ? "This teammate keeps no Studio repository yet: turn it on in its settings."
          : `Can't read the repository: ${errorMessage(tree.error)}`}
      </p>
    )

  const file = path && known.has(path) ? path : ""
  const gone = path && !file
  return (
    <div className="grid min-h-0 min-w-0 gap-4 sm:grid-cols-[15rem_minmax(0,1fr)]">
      <div
        className={cn(
          "grid min-w-0 content-start gap-2",
          path && "hidden sm:grid"
        )}
      >
        {branches.length > 1 && (
          <BranchPicker
            branches={branches}
            value={ref || "main"}
            onChange={(b) => setRef(b === "main" ? "" : b)}
          />
        )}
        {branch && ref.startsWith("wip/") && (
          <p className="text-caption text-muted-foreground">
            Saved at the end of a turn{" "}
            {branch.chat ? (
              <>
                from{" "}
                <button
                  type="button"
                  className="underline underline-offset-3 hover:text-foreground"
                  onClick={() => onChat(branch.chat ?? "")}
                >
                  its chat
                </button>
              </>
            ) : (
              "of a session started by hand"
            )}
            , {branch.ahead} {branch.ahead === 1 ? "commit" : "commits"} past
            main. It never goes to main by itself.
          </p>
        )}
        <FileTree files={files} place={file} onOpen={onPath} />
        {tree.data.truncated && (
          <p className="text-caption text-muted-foreground">
            Only the first 10,000 files are listed.
          </p>
        )}
      </div>
      <div className="grid min-w-0 content-start gap-3">
        {path && (
          <Button
            variant="ghost"
            size="sm"
            className="-ml-2 justify-self-start sm:hidden"
            onClick={() => onPath("")}
          >
            <ArrowLeftIcon /> All files
          </Button>
        )}
        {file ? (
          <FileView
            env={env}
            id={id}
            gitRef={ref}
            path={file}
            known={known}
            onPath={onPath}
            onChat={onChat}
          />
        ) : (
          <>
            {gone && (
              <p className="text-xs text-muted-foreground">
                <span className="font-mono">{path}</span> isn't in the
                repository {ref ? `on ${ref}` : "at main"}.
              </p>
            )}
            <History env={env} id={id} gitRef={ref} onChat={onChat} />
          </>
        )}
      </div>
    </div>
  )
}

function BranchPicker({
  branches,
  value,
  onChange,
}: {
  branches: BranchEntry[]
  value: string
  onChange: (branch: string) => void
}) {
  const items = Object.fromEntries(branches.map((b) => [b.name, b.name]))
  return (
    <Select value={value} onValueChange={(v) => v && onChange(v)} items={items}>
      <SelectTrigger
        aria-label="Branch"
        size="sm"
        className="w-full font-mono text-xs"
      >
        <GitBranchIcon className="text-muted-foreground" />
        <SelectValue />
      </SelectTrigger>
      <SelectContent>
        {branches.map((b) => (
          <SelectItem key={b.name} value={b.name} className="font-mono">
            {b.name}
            {b.name !== "main" && (
              <span className="ml-auto pl-3 font-sans text-meta text-muted-foreground">
                {ago(b.tip.when)}
              </span>
            )}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  )
}

type Node = { name: string; path: string; file?: RepoFileEntry; kids: Node[] }

/** The flat list of the repository's files as folders and files, folders first. */
function nest(files: RepoFileEntry[]): Node[] {
  const root: Node = { name: "", path: "", kids: [] }
  const dirs = new Map<string, Node>([["", root]])
  for (const f of files) {
    const parts = f.path.split("/")
    let parent = root
    for (let i = 0; i < parts.length - 1; i++) {
      const p = parts.slice(0, i + 1).join("/")
      let d = dirs.get(p)
      if (!d) {
        d = { name: parts[i], path: p, kids: [] }
        dirs.set(p, d)
        parent.kids.push(d)
      }
      parent = d
    }
    parent.kids.push({
      name: parts.at(-1) ?? "",
      path: f.path,
      file: f,
      kids: [],
    })
  }
  const sort = (n: Node) => {
    n.kids.sort(
      (a, b) =>
        Number(!!a.file) - Number(!!b.file) || a.name.localeCompare(b.name)
    )
    n.kids.forEach(sort)
  }
  sort(root)
  return root.kids
}

/** The folders above a path, as "a", "a/b". */
function folders(path: string) {
  const parts = path.split("/").slice(0, -1)
  return parts.map((_, i) => parts.slice(0, i + 1).join("/"))
}

/** The repository as a tree, drawn as the computer's Files draws its own. */
function FileTree({
  files,
  place,
  onOpen,
}: {
  files: RepoFileEntry[]
  place: string
  onOpen: (path: string) => void
}) {
  const nodes = useMemo(() => nest(files), [files])
  const [open, setOpen] = useState<Set<string>>(() => new Set(folders(place)))
  // A file opened by a link opens the folders above it.
  const [shown, setShown] = useState(place)
  if (shown !== place) {
    setShown(place)
    const need = folders(place).filter((f) => !open.has(f))
    if (need.length) setOpen(new Set([...open, ...need]))
  }
  const toggle = (p: string) => {
    const next = new Set(open)
    if (next.has(p)) next.delete(p)
    else next.add(p)
    setOpen(next)
  }
  const onKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    const rows = Array.from(
      e.currentTarget.querySelectorAll<HTMLElement>('[role="treeitem"]')
    )
    const row = (e.target as HTMLElement).closest<HTMLElement>(
      '[role="treeitem"]'
    )
    const i = row ? rows.indexOf(row) : -1
    if (!row || i < 0) return
    const p = row.dataset.path ?? ""
    const expanded = row.getAttribute("aria-expanded")
    const focus = (r?: HTMLElement) => {
      e.preventDefault()
      r?.focus()
    }
    if (e.key === "ArrowDown") focus(rows[i + 1])
    else if (e.key === "ArrowUp") focus(rows[i - 1])
    else if (e.key === "Home") focus(rows[0])
    else if (e.key === "End") focus(rows.at(-1))
    else if (e.key === "ArrowRight" && expanded === "false") {
      e.preventDefault()
      toggle(p)
    } else if (e.key === "ArrowLeft" && expanded === "true") {
      e.preventDefault()
      toggle(p)
    } else if (e.key === "ArrowLeft") {
      const parent = p.split("/").slice(0, -1).join("/")
      focus(rows.find((r) => r.dataset.path === parent))
    } else if (e.key === "Enter" || e.key === " ") {
      e.preventDefault()
      row.click()
    }
  }
  if (!nodes.length)
    return <p className="text-xs text-muted-foreground">No files yet.</p>
  const first =
    place && files.some((f) => f.path === place) ? place : nodes[0].path
  const rows = (list: Node[], level: number): ReactNode =>
    list.map((n) => {
      const folder = !n.file
      const isOpen = folder && open.has(n.path)
      const selected = n.path === place
      const Icon = folder
        ? isOpen
          ? FolderOpenIcon
          : FolderIcon
        : n.file?.kind === "link"
          ? LinkSimpleIcon
          : FileIcon
      return (
        <div key={n.path} role="none" className="grid min-w-0">
          <div
            role="treeitem"
            data-path={n.path}
            aria-level={level}
            aria-expanded={folder ? isOpen : undefined}
            aria-selected={selected}
            tabIndex={n.path === first ? 0 : -1}
            onClick={() => (folder ? toggle(n.path) : onOpen(n.path))}
            style={{ paddingLeft: 8 + (level - 1) * 14 }}
            className={cn(
              "flex h-6 min-w-0 cursor-default items-center gap-1.5 pr-2 font-mono text-xs whitespace-nowrap outline-none hover:bg-muted/60 focus-visible:ring-2 focus-visible:ring-ring/30 focus-visible:ring-inset",
              selected && "bg-muted shadow-[inset_2px_0_0_var(--primary)]"
            )}
          >
            {folder ? (
              <CaretRightIcon
                aria-hidden
                weight="bold"
                className={cn(
                  "size-3.5 shrink-0 p-0.5 text-muted-foreground transition-transform",
                  isOpen && "rotate-90"
                )}
              />
            ) : (
              <span className="size-3.5 shrink-0" />
            )}
            <Icon
              className={cn(
                "size-3.5 shrink-0",
                folder
                  ? "text-sky-600 dark:text-sky-400"
                  : "text-muted-foreground"
              )}
            />
            <span className="min-w-0 flex-1 truncate">{n.name}</span>
            {n.file && (
              <span className="shrink-0 text-meta text-muted-foreground tabular-nums">
                {formatBytes(n.file.size)}
              </span>
            )}
          </div>
          {isOpen && (
            <div role="group" className="grid min-w-0">
              {rows(n.kids, level + 1)}
            </div>
          )}
        </div>
      )
    })
  return (
    <div
      role="tree"
      aria-label="Studio repository"
      onKeyDown={onKeyDown}
      className="grid min-w-0 rounded-md border py-1"
    >
      {rows(nodes, 1)}
    </div>
  )
}

/** The repository's raw-file address: pictures show from it, other files download. */
function rawURL(env: string, id: string, ref: string, path: string) {
  const q = new URLSearchParams({ path })
  if (ref) q.set("ref", ref)
  return `/api/environments/${encodeURIComponent(env)}/teammates/${encodeURIComponent(id)}/repository/raw?${q}`
}

const pictureExt = /\.(png|jpe?g|gif|webp)$/i
const markdownExt = /\.(md|markdown)$/i

/**
 * A link's target as a path of the repository, relative to the folder of the file it is in,
 * or to the top when it starts with /. A web address, an anchor or a path above the top is
 * none.
 */
export function repoTarget(from: string, href: string): string | undefined {
  if (!href || /^[a-z][a-z0-9+.-]*:/i.test(href) || href.startsWith("#"))
    return undefined
  let target = href.replace(/[?#].*$/, "")
  try {
    target = decodeURI(target)
  } catch {
    // As written.
  }
  const parts = target.startsWith("/") ? [] : from.split("/").slice(0, -1)
  for (const p of target.split("/")) {
    if (p === "" || p === ".") continue
    if (p === "..") {
      if (!parts.length) return undefined
      parts.pop()
    } else parts.push(p)
  }
  return parts.join("/") || undefined
}

function FileView({
  env,
  id,
  gitRef,
  path,
  known,
  onPath,
  onChat,
}: {
  env: string
  id: string
  gitRef: string
  path: string
  known: Set<string>
  onPath: (path: string) => void
  onChat: (chat: string) => void
}) {
  const [mode, setMode] = useState<"shown" | "source" | "history" | "edit">(
    "shown"
  )
  const [lastPath, setLastPath] = useState(path)
  if (lastPath !== path) {
    setLastPath(path)
    setMode("shown")
  }
  // A memory page or the inbox: read as memory, and editable on main as a commit by you.
  const memoryFile = memoryFilePath.test(path)
  const editable = memoryFile && gitRef === ""
  const picture = pictureExt.test(path)
  // Pages, SVG, tables and JSON show as the artifact viewer shows them, the page sandboxed.
  const kind = fileKind(path)
  const viewed = kind && kind !== "markdown" && kind !== "image"
  const read = $api.useQuery(
    "get",
    "/api/environments/{env}/teammates/{id}/repository/file",
    { params: { path: { env, id }, query: { ref: gitRef, path } } },
    { enabled: !picture && !(viewed && mode === "shown") }
  )
  const markdown = markdownExt.test(path)
  const links = useMemo(
    () => (href: string, label: ReactNode, title?: string) => {
      const target = repoTarget(path, href)
      if (!target) return null
      if (known.has(target))
        return (
          <button
            type="button"
            title={title ? `${target}\n${title}` : target}
            onClick={() => onPath(target)}
            className={cn(
              "text-primary underline underline-offset-3 hover:no-underline",
              title?.startsWith("stale since") &&
                "text-muted-foreground decoration-dashed"
            )}
          >
            {label}
          </button>
        )
      return (
        <span
          title={
            title ??
            `${target} isn't in the repository ${gitRef ? `on ${gitRef}` : "at main"}`
          }
          className="text-muted-foreground line-through decoration-muted-foreground/60"
        >
          {label}
        </span>
      )
    },
    [path, known, onPath, gitRef]
  )
  const pictures = useMemo(
    () => (src: string, alt: string) => {
      const target = repoTarget(path, src)
      if (!target || !known.has(target) || !pictureExt.test(target)) return null
      return (
        <img
          src={rawURL(env, id, gitRef, target)}
          alt={alt}
          className="max-h-96 max-w-full rounded-md border"
        />
      )
    },
    [path, known, env, id, gitRef]
  )

  const name = path.split("/").at(-1)
  const data = read.data
  let body: ReactNode
  if (mode === "history")
    body = (
      <History env={env} id={id} gitRef={gitRef} path={path} onChat={onChat} />
    )
  else if (mode === "edit" && data)
    body = (
      <FileEditor
        env={env}
        id={id}
        path={path}
        text={data.text ?? ""}
        base={data.blob}
        onDone={() => setMode("shown")}
      />
    )
  else if (viewed && mode === "shown")
    body = (
      <ArtifactView
        env={env}
        teammate={id}
        path={path}
        gitRef={gitRef}
        onOpenFile={onPath}
        className={cn(
          "overflow-hidden rounded-md border",
          framed(kind) && "h-[65vh]"
        )}
      />
    )
  else if (picture)
    body = (
      <img
        src={rawURL(env, id, gitRef, path)}
        alt={name}
        className="max-h-[60vh] max-w-full justify-self-start rounded-md border"
      />
    )
  else if (read.isPending)
    body = (
      <p className="flex items-center gap-2 text-xs text-muted-foreground">
        <Spinner /> Reading…
      </p>
    )
  else if (read.isError)
    body = (
      <p className="text-xs text-destructive">
        Can't read it: {errorMessage(read.error)}
      </p>
    )
  else if (data?.binary || data?.tooLarge)
    body = (
      <p className="text-xs text-muted-foreground">
        {data.tooLarge
          ? `${formatBytes(data.size)}, too large to show here.`
          : "Not text, so it isn't shown here."}{" "}
        Download it to open it.
      </p>
    )
  else if (memoryFile && mode === "shown")
    body = (
      <PreviewSandbox.Provider value={null}>
        <RelativeLinks.Provider value={links}>
          <MemoryFileView path={path} text={data?.text ?? ""} />
        </RelativeLinks.Provider>
      </PreviewSandbox.Provider>
    )
  else if (markdown && mode === "shown")
    body = (
      // A report's links lead within the repository, never to a computer's files.
      <PreviewSandbox.Provider value={null}>
        <RelativeLinks.Provider value={links}>
          <Pictures.Provider value={pictures}>
            <article
              aria-label={name}
              className="rounded-md border px-4 py-3 text-sm"
            >
              <Markdown
                file
                text={data?.text ?? ""}
                className="text-sm/relaxed"
              />
            </article>
          </Pictures.Provider>
        </RelativeLinks.Provider>
      </PreviewSandbox.Provider>
    )
  else
    body = (
      <div className="overflow-hidden rounded-md border">
        <CodeView path={path} text={data?.text ?? ""} />
      </div>
    )

  return (
    <section aria-label={path} className="grid min-w-0 gap-2">
      <header className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
        <h3 className="min-w-0 basis-full truncate font-mono text-xs font-medium sm:flex-1 sm:basis-0">
          {path}
        </h3>
        <div className="flex shrink-0 items-center gap-1">
          {editable && data?.text !== undefined && (
            <Button
              variant={mode === "edit" ? "secondary" : "ghost"}
              size="xs"
              aria-pressed={mode === "edit"}
              onClick={() => setMode(mode === "edit" ? "shown" : "edit")}
            >
              <PencilSimpleIcon /> Edit
            </Button>
          )}
          {(markdown || viewed) && (
            <Button
              variant={mode === "source" ? "secondary" : "ghost"}
              size="xs"
              aria-pressed={mode === "source"}
              onClick={() => setMode(mode === "source" ? "shown" : "source")}
            >
              <CodeIcon /> Source
            </Button>
          )}
          <Button
            variant={mode === "history" ? "secondary" : "ghost"}
            size="xs"
            aria-pressed={mode === "history"}
            onClick={() => setMode(mode === "history" ? "shown" : "history")}
          >
            <ClockCounterClockwiseIcon /> History
          </Button>
          <a
            className={buttonVariants({ variant: "ghost", size: "xs" })}
            href={`${rawURL(env, id, gitRef, path)}&download=1`}
            download={name}
          >
            <DownloadSimpleIcon /> Download
          </a>
        </div>
      </header>
      {body}
    </section>
  )
}

// memory/<slug>.md and memory/inbox.md, but for the shared copy and the README.
const memoryFilePath =
  /^memory\/(?!shared\/)(?!README\.md$)[a-z0-9][a-z0-9._/-]*\.md$/

const frontMatter = /^---\n([\s\S]*?)\n---\n?/
const markAtEnd = /\s*<!--\s*([a-z][a-z-]*=[^\n]*?)\s*-->\s*$/gm

/** A mark's fields: kind=procedure source=verified context="the lab". */
function markFields(mark: string) {
  const out: Partial<Record<string, string>> = {}
  for (const m of mark.matchAll(/([a-z][a-z-]*)=("(?:[^"\\]|\\.)*"|\S+)/g))
    out[m[1]] = m[2].startsWith('"')
      ? m[2].slice(1, -1).replace(/\\(.)/g, "$1")
      : m[2]
  return out
}

/**
 * A memory file read as memory: its front matter as the page's title and tags, and each fact's
 * mark as its kind and where it came from, after the fact; Source shows the file as it is.
 */
function MemoryFileView({ path, text }: { path: string; text: string }) {
  const fm = frontMatter.exec(text)
  const fields: Record<string, string> = {}
  for (const line of (fm?.[1] ?? "").split("\n")) {
    const m = /^([a-z]+):\s*(.*?)\s*(?:#.*)?$/.exec(line)
    if (m) fields[m[1]] = m[2].replace(/^["']|["']$/g, "")
  }
  const body = (fm ? text.slice(fm[0].length) : text).replace(
    markAtEnd,
    (_, mark: string) => {
      const f = markFields(mark)
      const said = [
        f.kind ?? "fact",
        f.source,
        f.context && `in ${f.context}`,
        f["valid-until"] && `until ${f["valid-until"]}`,
      ].filter(Boolean)
      return ` *(${said.join(", ")})*`
    }
  )
  const inbox = path === "memory/inbox.md"
  return (
    <article
      aria-label={path.split("/").at(-1)}
      className="grid gap-2 rounded-md border px-4 py-3 text-sm"
    >
      {!inbox && (
        <header className="flex flex-wrap items-center gap-1.5">
          <h4 className="mr-1 text-sm font-medium">
            {fields.title || path.slice("memory/".length, -3)}
          </h4>
          {fields.kind && <MemoryTag>{fields.kind}</MemoryTag>}
          {fields.core === "true" && <MemoryTag>always in prompts</MemoryTag>}
          {fields.source && <MemoryTag>{fields.source}</MemoryTag>}
        </header>
      )}
      <Markdown file text={body} className="text-sm/relaxed" />
    </article>
  )
}

function MemoryTag({ children }: { children: ReactNode }) {
  return (
    <span className="rounded-sm bg-muted px-1 font-control text-meta text-muted-foreground">
      {children}
    </span>
  )
}

/**
 * Edits a memory file on main: saving commits it as you, through the checks a push gets, and
 * memory reads it at once. The checks' findings say what to fix.
 */
function FileEditor({
  env,
  id,
  path,
  text,
  base,
  onDone,
}: {
  env: string
  id: string
  path: string
  text: string
  base: string
  onDone: () => void
}) {
  const queryClient = useQueryClient()
  const [draft, setDraft] = useState(text)
  const save = $api.useMutation(
    "put",
    "/api/environments/{env}/teammates/{id}/repository/file",
    {
      onSuccess: async (d) => {
        toast.success(d.commit ? "Committed" : "Nothing changed")
        await Promise.all([
          queryClient.invalidateQueries({
            queryKey: [
              "get",
              "/api/environments/{env}/teammates/{id}/repository",
            ],
          }),
          queryClient.invalidateQueries({
            queryKey: [
              "get",
              "/api/environments/{env}/teammates/{id}/repository/file",
            ],
          }),
          queryClient.invalidateQueries({
            queryKey: [
              "get",
              "/api/environments/{env}/teammates/{id}/repository/log",
            ],
          }),
          invalidateMemory(queryClient),
        ])
        onDone()
      },
    }
  )
  return (
    <form
      className="grid gap-2"
      onSubmit={(e) => {
        e.preventDefault()
        save.mutate({
          params: { path: { env, id } },
          body: { path, text: draft, base },
        })
      }}
    >
      <Textarea
        aria-label={`The text of ${path}`}
        value={draft}
        onChange={(e) => setDraft(e.target.value)}
        spellCheck={false}
        className="min-h-80 font-mono text-xs"
      />
      {save.error && (
        <p
          role="alert"
          className="text-caption whitespace-pre-wrap text-destructive"
        >
          {errorMessage(save.error).replaceAll("; ", "\n")}
        </p>
      )}
      <div className="flex flex-wrap items-center gap-2">
        <Button
          type="submit"
          size="sm"
          disabled={save.isPending || draft === text}
        >
          {save.isPending && <Spinner />}
          Commit
        </Button>
        <Button type="button" size="sm" variant="ghost" onClick={onDone}>
          Cancel
        </Button>
        <span className="text-caption text-muted-foreground">
          A commit on main, by you. A fact is a list item, marked{" "}
          <span className="font-mono">{"<!-- kind=… -->"}</span> on a page;
          memory/README.md has the format.
        </span>
      </div>
    </form>
  )
}

const byLabels: Record<RepoCommit["by"], string> = {
  teammate: "Teammate",
  studio: "Studio",
  memory: "Studio Memory",
  you: "You",
  other: "Other",
}

/** The commits of the repository, or of one file, newest first, fifty at a time. */
function History({
  env,
  id,
  gitRef,
  path,
  onChat,
}: {
  env: string
  id: string
  gitRef: string
  path?: string
  onChat: (chat: string) => void
}) {
  const [pages, setPages] = useState(1)
  return (
    <section
      aria-label={path ? `History of ${path}` : "History"}
      className="grid min-w-0 gap-2"
    >
      {!path && (
        <h3 className="text-xs font-medium text-muted-foreground">
          History {gitRef ? `of ${gitRef}` : "of main"}
        </h3>
      )}
      <ol className="grid min-w-0 divide-y rounded-md border">
        {Array.from({ length: pages }, (_, i) => (
          <HistoryPage
            key={i}
            env={env}
            id={id}
            gitRef={gitRef}
            path={path}
            skip={i * historyPage}
            last={i === pages - 1}
            onMore={() => setPages(pages + 1)}
            onChat={onChat}
          />
        ))}
      </ol>
    </section>
  )
}

const historyPage = 50

function HistoryPage({
  env,
  id,
  gitRef,
  path,
  skip,
  last,
  onMore,
  onChat,
}: {
  env: string
  id: string
  gitRef: string
  path?: string
  skip: number
  last: boolean
  onMore: () => void
  onChat: (chat: string) => void
}) {
  const log = $api.useQuery(
    "get",
    "/api/environments/{env}/teammates/{id}/repository/log",
    {
      params: {
        path: { env, id },
        query: { ref: gitRef, path: path ?? "", skip, limit: historyPage },
      },
    }
  )
  if (log.isPending)
    return (
      <li className="flex items-center gap-2 px-3 py-2 text-xs text-muted-foreground">
        <Spinner /> Reading the history…
      </li>
    )
  if (log.isError)
    return (
      <li className="px-3 py-2 text-xs text-destructive">
        Can't read the history: {errorMessage(log.error)}
      </li>
    )
  const commits = log.data.commits ?? []
  return (
    <>
      {commits.map((c) => (
        <CommitRow key={c.hash} c={c} onChat={onChat} />
      ))}
      {skip === 0 && commits.length === 0 && (
        <li className="px-3 py-2 text-xs text-muted-foreground">
          No commits {path ? "change this file" : "yet"}.
        </li>
      )}
      {last && log.data.more && (
        <li className="px-3 py-2">
          <Button variant="outline" size="sm" onClick={onMore}>
            Older commits
          </Button>
        </li>
      )}
    </>
  )
}

function CommitRow({
  c,
  onChat,
}: {
  c: RepoCommit
  onChat: (chat: string) => void
}) {
  return (
    <li className="grid min-w-0 gap-1 px-3 py-2">
      <div className="flex min-w-0 items-baseline gap-2">
        <span className="min-w-0 flex-1 truncate text-xs font-medium">
          {c.subject}
        </span>
        <span className="shrink-0 font-mono text-meta text-muted-foreground">
          {c.hash.slice(0, 7)}
        </span>
      </div>
      <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-0.5 text-caption text-muted-foreground">
        <span
          className={cn(
            "rounded-sm px-1 font-control text-meta",
            c.by === "studio" || c.by === "memory"
              ? "bg-primary/10 text-primary"
              : c.by === "you"
                ? "bg-sky-500/10 text-sky-700 dark:text-sky-300"
                : c.by === "other"
                  ? "bg-amber-500/10 text-amber-700 dark:text-amber-300"
                  : "bg-muted text-foreground"
          )}
          title={`${c.authorName} <${c.authorEmail}>`}
        >
          {c.by === "teammate" ? c.authorName : byLabels[c.by]}
        </span>
        <span title={new Date(c.when).toLocaleString()}>{ago(c.when)}</span>
        {c.parents > 1 && <span>merge</span>}
        {c.chat && (
          <button
            type="button"
            className="inline-flex items-center gap-1 underline-offset-3 hover:text-foreground hover:underline"
            onClick={() => onChat(c.chat ?? "")}
          >
            <ChatCircleIcon className="size-3" /> From a chat
          </button>
        )}
      </div>
      {c.note && (
        <p className="flex items-start gap-1.5 text-caption whitespace-pre-wrap text-amber-700 dark:text-amber-300">
          <NotePencilIcon className="mt-0.5 size-3 shrink-0" />
          {c.note}
        </p>
      )}
    </li>
  )
}
