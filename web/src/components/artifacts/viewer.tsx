import { useMemo, useRef, useState, type ReactNode } from "react"
import {
  CaretRightIcon,
  ShieldCheckIcon,
  WarningIcon,
  XIcon,
} from "@phosphor-icons/react"
import {
  Markdown,
  Pictures,
  PreviewSandbox,
  RelativeLinks,
} from "@/components/chat/markdown"
import { CodeView } from "@/components/code-view"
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
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover"
import { Spinner } from "@/components/ui/spinner"
import { SandboxFrame } from "@/components/artifacts/frame"
import { $api, errorMessage } from "@/lib/api/client"
import {
  fileKind,
  framed,
  joinPath,
  linkOut,
  parseCSV,
  type ArtifactFile,
  type ArtifactKind,
} from "@/lib/artifacts"
import { findText, useFindView } from "@/lib/find"
import { cn, formatBytes } from "@/lib/utils"

/** Opens a file of the same version: a relative link clicked in an artifact. */
type OpenFile = (path: string) => void

/** The artifact endpoint's answer for a file at a ref: its address for the frame, its links. */
export function useArtifactFile(
  env: string,
  teammate: string,
  path: string,
  gitRef: string | undefined,
  enabled = true
) {
  return $api.useQuery(
    "get",
    "/api/environments/{env}/teammates/{id}/artifact",
    {
      params: {
        path: { env, id: teammate },
        query: { path, ref: gitRef ?? "" },
      },
    },
    { enabled: enabled && !!fileKind(path), staleTime: Infinity }
  )
}

/** A file's text at a ref, for markdown, tables, JSON and every source view. */
export function useRepoText(
  env: string,
  teammate: string,
  path: string,
  gitRef: string | undefined,
  enabled = true
) {
  return $api.useQuery(
    "get",
    "/api/environments/{env}/teammates/{id}/repository/file",
    {
      params: {
        path: { env, id: teammate },
        query: { path, ref: gitRef ?? "" },
      },
    },
    {
      enabled,
      staleTime: gitRef && /^[0-9a-f]{40}$/.test(gitRef) ? Infinity : 0,
    }
  )
}

/** The files of the version, to tell a link that resolves from one that doesn't. */
function useVersionFiles(env: string, teammate: string, commit?: string) {
  const tree = $api.useQuery(
    "get",
    "/api/environments/{env}/teammates/{id}/repository",
    { params: { path: { env, id: teammate }, query: { ref: commit ?? "" } } },
    { enabled: !!commit, staleTime: Infinity }
  )
  return useMemo(
    () => new Set((tree.data?.files ?? []).map((f) => f.path)),
    [tree.data]
  )
}

/**
 * An artifact rendered: a page or SVG in a sandboxed frame on an opaque origin, markdown,
 * a table, a JSON tree or a picture, with what its version says under it. source shows its
 * text instead. A relative link opens the file it names in onOpenFile; one that isn't in the
 * version says so.
 */
export function ArtifactView({
  env,
  teammate,
  path,
  gitRef,
  source,
  onOpenFile,
  className,
  bare,
}: {
  env: string
  teammate: string
  path: string
  /** A branch or commit; main when empty. */
  gitRef?: string
  source?: boolean
  onOpenFile: OpenFile
  className?: string
  /** No footer: the caller says what the version is. */
  bare?: boolean
}) {
  const kind = fileKind(path)
  const view = useRef<HTMLDivElement>(null)
  useFindView(view, { ...findText("Find in this file"), fills: true })
  const file = useArtifactFile(env, teammate, path, gitRef)
  const needsText =
    source || (kind !== undefined && !framed(kind) && kind !== "image")
  const text = useRepoText(env, teammate, path, gitRef, needsText)
  const known = useVersionFiles(env, teammate, file.data?.commit)
  const [missing, setMissing] = useState<string>()
  const open = (p: string) => {
    if (known.size && !known.has(p)) setMissing(p)
    else {
      setMissing(undefined)
      onOpenFile(p)
    }
  }
  if (!kind) return null
  if (file.isPending)
    return (
      <p className="flex items-center gap-2 p-3 text-xs text-muted-foreground">
        <Spinner /> Opening…
      </p>
    )
  if (file.isError)
    return (
      <p className="p-3 text-xs text-destructive">
        Can't open it: {errorMessage(file.error)}
      </p>
    )
  const f = file.data
  let body: ReactNode
  if (source || needsText) {
    if (text.isPending)
      body = (
        <p className="flex items-center gap-2 p-3 text-xs text-muted-foreground">
          <Spinner /> Reading…
        </p>
      )
    else if (text.isError)
      body = (
        <p className="p-3 text-xs text-destructive">
          Can't read it: {errorMessage(text.error)}
        </p>
      )
    else if (text.data.tooLarge || text.data.binary)
      body = (
        <p className="p-3 text-xs text-muted-foreground">
          {text.data.tooLarge
            ? `${formatBytes(text.data.size)}, too large to show here.`
            : "Not text, so it isn't shown here."}{" "}
          Download it to open it.
        </p>
      )
    else if (source) body = <CodeView path={path} text={text.data.text ?? ""} />
    else
      body = (
        <Rendered
          kind={kind}
          file={f}
          text={text.data.text ?? ""}
          known={known}
          onOpenFile={open}
        />
      )
  } else
    body = <Rendered kind={kind} file={f} known={known} onOpenFile={open} />

  return (
    <div ref={view} className={cn("flex min-h-0 min-w-0 flex-col", className)}>
      {missing && (
        <p
          role="status"
          className="flex shrink-0 items-center gap-2 border-b bg-(--st-waiting)/10 px-3 py-1.5 text-xs"
        >
          <WarningIcon className="size-3.5 shrink-0 text-(--st-waiting-fg)" />
          <span className="min-w-0 flex-1">
            <span className="font-mono">{missing}</span> isn't in this version.
          </span>
          <Button
            variant="ghost"
            size="icon-xs"
            aria-label="Dismiss"
            onClick={() => setMissing(undefined)}
          >
            <XIcon />
          </Button>
        </p>
      )}
      <div
        className={cn(
          "min-h-0 flex-1",
          framed(kind) && !source ? "flex flex-col" : "overflow-auto"
        )}
      >
        {body}
      </div>
      {!bare && <VersionFooter file={f} sandboxed={framed(kind) && !source} />}
    </div>
  )
}

/** The line under an artifact: sandboxed, its commit, and its links that don't resolve. */
export function VersionFooter({
  file,
  sandboxed,
}: {
  file: ArtifactFile
  sandboxed: boolean
}) {
  const errors = file.links.filter((l) => l.severity === "error")
  return (
    <div className="flex h-7 shrink-0 items-center gap-2 overflow-hidden border-t px-3 font-mono text-meta whitespace-nowrap text-muted-foreground">
      {sandboxed && (
        <span
          className="flex shrink-0 items-center gap-1"
          title="Runs on an origin of its own: no cookies or storage, and it can't reach Studio or load anything from the internet. Links out ask you first. A page that moves its frame to another address is stopped or replaced with a notice."
        >
          <ShieldCheckIcon className="size-3 text-(--st-running)" />
          sandboxed<span className="max-sm:hidden"> · can't reach Studio</span>
        </span>
      )}
      <span className="shrink-0" title={file.commit}>
        {sandboxed && "· "}
        {file.commit.slice(0, 7)}
      </span>
      {file.links.length > 0 && (
        <Popover>
          <PopoverTrigger
            render={
              <button
                type="button"
                className="ml-auto flex min-w-0 items-center gap-1 text-(--st-waiting-fg) hover:underline"
              />
            }
          >
            <WarningIcon className="size-3 shrink-0" />
            {(errors.length || file.links.length) === 1
              ? "1 link doesn't resolve"
              : `${errors.length || file.links.length} links don't resolve`}
          </PopoverTrigger>
          <PopoverContent className="w-80 text-xs">
            <ul className="grid gap-1.5">
              {file.links.map((l, i) => (
                <li key={i} className="grid gap-0.5">
                  <span className="font-mono text-meta text-muted-foreground">
                    line {l.line}
                  </span>
                  {l.message}
                </li>
              ))}
            </ul>
          </PopoverContent>
        </Popover>
      )}
    </div>
  )
}

function Rendered({
  kind,
  file,
  text,
  known,
  onOpenFile,
}: {
  kind: ArtifactKind
  file: ArtifactFile
  text?: string
  known: Set<string>
  onOpenFile: OpenFile
}) {
  switch (kind) {
    case "html":
    case "svg":
      return (
        <ArtifactFrame
          src={file.src}
          base={file.base}
          html={kind === "html"}
          title={file.title}
          onOpenFile={onOpenFile}
          className="min-h-0 flex-1"
        />
      )
    case "image":
      return (
        <div className="grid place-items-center p-3">
          <img
            src={file.src}
            alt={file.title}
            className="max-h-[70vh] max-w-full rounded-md border"
          />
        </div>
      )
    case "markdown":
      return (
        <MarkdownArtifact
          file={file}
          text={text ?? ""}
          known={known}
          onOpenFile={onOpenFile}
        />
      )
    case "table":
      return (
        <CsvTable
          text={text ?? ""}
          tab={file.path.toLowerCase().endsWith(".tsv")}
        />
      )
    case "json":
      return <JsonView text={text ?? ""} />
  }
}

function MarkdownArtifact({
  file,
  text,
  known,
  onOpenFile,
}: {
  file: ArtifactFile
  text: string
  known: Set<string>
  onOpenFile: OpenFile
}) {
  const links = useMemo(
    () => (href: string, label: ReactNode, title?: string) => {
      if (/^[a-z][a-z0-9+.-]*:/i.test(href) || href.startsWith("#")) return null
      const target = joinPath(file.path, href.replace(/[?#].*$/, ""))
      if (!target) return null
      if (!known.size || known.has(target))
        return (
          <button
            type="button"
            title={title ? `${target}\n${title}` : target}
            onClick={() => onOpenFile(target)}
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
          title={title ?? `${target} isn't in this version`}
          className="text-muted-foreground line-through decoration-muted-foreground/60"
        >
          {label}
        </span>
      )
    },
    [file.path, known, onOpenFile]
  )
  const pictures = useMemo(
    () => (src: string, alt: string) => {
      if (/^[a-z][a-z0-9+.-]*:/i.test(src)) return null
      const target = joinPath(file.path, src)
      if (!target || (known.size && !known.has(target))) return null
      return (
        <img
          src={file.base + target.split("/").map(encodeURIComponent).join("/")}
          alt={alt}
          className="max-h-96 max-w-full rounded-md border"
        />
      )
    },
    [file.path, file.base, known]
  )
  return (
    <PreviewSandbox.Provider value={null}>
      <RelativeLinks.Provider value={links}>
        <Pictures.Provider value={pictures}>
          <article
            aria-label={file.path.split("/").at(-1)}
            className="px-4 py-3 text-sm"
          >
            <Markdown file text={text} className="text-sm/relaxed" />
          </article>
        </Pictures.Provider>
      </RelativeLinks.Provider>
    </PreviewSandbox.Provider>
  )
}

/**
 * A page or an SVG in a sandboxed frame (SandboxFrame). What it asks for after a click in it
 * comes here: a link to one of its files opens it, a web or mail link out is asked about, its
 * address fixed while asked, and anything else is ignored.
 */
export function ArtifactFrame({
  src,
  base,
  title,
  html,
  onOpenFile,
  className,
}: {
  src: string
  base: string
  title: string
  /** A page rather than an SVG: it has Studio's frame script. */
  html: boolean
  onOpenFile?: OpenFile
  className?: string
}) {
  const [ask, setAsk] = useState<string>()
  const asking = useRef(false)
  // A page can't ask again right after the user answered; its frame needs a click first anyway,
  // as the focus doesn't go back to it.
  const closed = useRef(0)
  return (
    <>
      <SandboxFrame
        src={src}
        base={base}
        title={title}
        watch={html}
        className={className}
        blocked={() => asking.current}
        onAsk={(a) => {
          if (a.type === "file") {
            onOpenFile?.(a.path)
            return
          }
          const url = linkOut(a.url)
          if (!url || Date.now() - closed.current < 500) return
          asking.current = true
          setAsk(url)
        }}
      />
      <LinkConfirm
        url={ask}
        onClose={() => {
          asking.current = false
          closed.current = Date.now()
          setAsk(undefined)
        }}
      />
    </>
  )
}

/** Asks before a link out of an artifact opens, showing where it goes. */
export function LinkConfirm({
  url,
  onClose,
}: {
  url?: string
  onClose: () => void
}) {
  let host = ""
  try {
    host = url ? new URL(url).host : ""
  } catch {
    // Shown as it is.
  }
  return (
    <AlertDialog open={!!url} onOpenChange={(o) => !o && onClose()}>
      {/* The focus doesn't go back to the frame: the page needs another click to ask again. */}
      <AlertDialogContent finalFocus={false}>
        <AlertDialogHeader>
          <AlertDialogTitle>Open this link?</AlertDialogTitle>
          <AlertDialogDescription>
            The artifact links to {host ? <b>{host}</b> : "an address"}. It
            opens in a new tab, outside Studio.
          </AlertDialogDescription>
        </AlertDialogHeader>
        <p className="rounded-md border bg-muted px-3 py-2 font-mono text-xs break-all">
          {url}
        </p>
        <AlertDialogFooter>
          <AlertDialogCancel>Cancel</AlertDialogCancel>
          <AlertDialogAction
            onClick={() => {
              if (url) window.open(url, "_blank", "noopener,noreferrer")
              onClose()
            }}
          >
            Open in a new tab
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}

const maxTableRows = 2000

/** A CSV or TSV file as a table: its first row the header, numbers to the right. */
export function CsvTable({ text, tab }: { text: string; tab?: boolean }) {
  const rows = useMemo(() => parseCSV(text, tab), [text, tab])
  if (!rows.length)
    return <p className="p-3 text-xs text-muted-foreground">An empty table.</p>
  const [head, ...body] = rows
  const numeric = head.map((_, i) =>
    body.slice(0, 50).every((r) => {
      const c = r.at(i)
      return !c || isNumber(c)
    })
  )
  return (
    <div className="min-w-0 overflow-auto">
      <table className="w-full border-collapse text-xs tabular-nums">
        <thead className="sticky top-0 bg-background">
          <tr>
            {head.map((h, i) => (
              <th
                key={i}
                className={cn(
                  "border-b px-3 py-1.5 text-left font-medium text-muted-foreground",
                  numeric[i] && "text-right"
                )}
              >
                {h}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {body.slice(0, maxTableRows).map((r, i) => (
            <tr key={i} className="hover:bg-muted/50">
              {head.map((_, j) => (
                <td
                  key={j}
                  className={cn(
                    "border-b px-3 py-1 align-top",
                    numeric[j] && "text-right"
                  )}
                >
                  {r[j]}
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
      {body.length > maxTableRows && (
        <p className="p-3 text-xs text-muted-foreground">
          The first {maxTableRows.toLocaleString()} of{" "}
          {body.length.toLocaleString()} rows.
        </p>
      )}
    </div>
  )
}

export const isNumber = (s: string) =>
  /^[-+]?(\d[\d,_]*)?(\.\d+)?(e[-+]?\d+)?%?$/i.test(s.trim()) && /\d/.test(s)

/** A JSON file as a tree that folds; text that isn't JSON shows as it is. */
export function JsonView({ text }: { text: string }) {
  const parsed = useMemo(() => {
    try {
      return { ok: true as const, value: JSON.parse(text) as unknown }
    } catch (e) {
      return { ok: false as const, error: String(e) }
    }
  }, [text])
  if (!parsed.ok)
    return (
      <div className="grid gap-2 p-3">
        <p className="text-xs text-destructive">
          Not valid JSON: {parsed.error}
        </p>
        <CodeView path="file.json" text={text} />
      </div>
    )
  return (
    <div className="p-3 font-mono text-xs leading-relaxed">
      <JsonNode value={parsed.value} depth={0} />
    </div>
  )
}

function JsonNode({
  name,
  value,
  depth,
}: {
  name?: string
  value: unknown
  depth: number
}) {
  const [open, setOpen] = useState(depth < 2)
  const label = name !== undefined && (
    <span className="text-(--code-variable)">{JSON.stringify(name)}: </span>
  )
  if (value === null || typeof value !== "object")
    return (
      <div>
        {label}
        <span
          className={cn(
            typeof value === "string" && "text-(--code-string)",
            typeof value === "number" && "text-(--code-keyword)",
            (typeof value === "boolean" || value === null) &&
              "text-(--code-meta)"
          )}
        >
          {JSON.stringify(value)}
        </span>
      </div>
    )
  const entries = Array.isArray(value)
    ? value.map((v, i) => [String(i), v] as const)
    : Object.entries(value as Record<string, unknown>)
  const [l, r] = Array.isArray(value) ? ["[", "]"] : ["{", "}"]
  return (
    <div>
      <button
        type="button"
        aria-expanded={open}
        onClick={() => setOpen(!open)}
        className="inline-flex items-center gap-0.5 hover:text-primary"
      >
        <CaretRightIcon
          weight="bold"
          className={cn("size-3 transition-transform", open && "rotate-90")}
        />
        {label}
        {l}
        {!open && (
          <span className="text-muted-foreground">
            {" "}
            {entries.length} {entries.length === 1 ? "item" : "items"} {r}
          </span>
        )}
      </button>
      {open && (
        <>
          <div className="border-l border-border/60 pl-4">
            {entries.slice(0, 1000).map(([k, v]) => (
              <JsonNode
                key={k}
                name={Array.isArray(value) ? undefined : k}
                value={v}
                depth={depth + 1}
              />
            ))}
            {entries.length > 1000 && (
              <div className="text-muted-foreground">
                … {entries.length - 1000} more
              </div>
            )}
          </div>
          <div>{r}</div>
        </>
      )}
    </div>
  )
}
