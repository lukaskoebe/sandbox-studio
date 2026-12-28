import {
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  useSyncExternalStore,
  type RefObject,
} from "react"
import {
  ArrowClockwiseIcon,
  ArrowLeftIcon,
  AtIcon,
  CaretDownIcon,
  DownloadSimpleIcon,
  FileIcon,
  MagnifyingGlassIcon,
  SidebarSimpleIcon,
  TextAlignLeftIcon,
  TextboxIcon,
  UploadSimpleIcon,
  XIcon,
} from "@phosphor-icons/react"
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
import { PictureMenu } from "@/components/chat/chat-picture"
import { CodeView, type Find } from "@/components/code-view"
import { FindBar } from "@/components/find-bar"
import {
  absolutePath,
  ancestors,
  filesQuery,
  FilesTree,
  GoToFile,
  inTmp,
  outside,
  parentOf,
  placeOf,
  rawFileURL,
  tmpRoot,
} from "@/components/chat/files-tree"
import {
  ResizeHandle,
  railSplit,
  useElementWidth,
  useStoredSize,
} from "@/components/resize-handle"
import { Button } from "@/components/ui/button"
import { useIsMobile } from "@/hooks/use-mobile"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import { Progress } from "@/components/ui/progress"
import { ScrollArea } from "@/components/ui/scroll-area"
import { Spinner } from "@/components/ui/spinner"
import { toast } from "sonner"
import { $api, errorMessage, fetchClient } from "@/lib/api/client"
import type { components } from "@/lib/api/schema.gen"
import { announceDownload } from "@/lib/downloads"
import { useFindView } from "@/lib/find"
import { around } from "@/lib/find-text"
import { languageName } from "@/lib/highlight"
import {
  olderGuestUploadBytes,
  UploadCancelled,
  uploadWorkspaceFile,
  workspaceSpace,
  type UploadConflict,
} from "@/lib/workspace-upload"
import {
  canMentionIn,
  mentionInChat,
  watchMentionTargets,
  type Mention,
} from "@/lib/mentions"
import { modKey } from "@/lib/keys"
import { cn, formatBytes } from "@/lib/utils"

type FileEntry = components["schemas"]["FileEntry"]
type FileContent = components["schemas"]["FileContent"]

/**
 * A browser of the sandbox's /workspace, or of any folder of its computer, as mock K draws it: the tree beside the file
 * shown, the path above them, and Go to file. Below 36rem the tree opens over the file
 * and closes once one is picked; with no file open it starts open, as nothing is under it. Folders opened in the tree stay open while Files moves about.
 * With no file open, the view beside the tree is empty and takes uploads into the folder
 * shown; files the selected request changed are marked. A phone shows one thing at a time: the
 * tree over the whole width, or the file, with Back to the tree.
 */
export function FilesPanel({
  env,
  sandboxId,
  dir,
  file,
  onOpen,
  changed,
  className,
}: {
  env: string
  sandboxId: string
  /** The folder shown, relative to /workspace ("" for /workspace), or absolute outside it. */
  dir: string
  /** The file shown, if any. */
  file?: string
  onOpen: (dir: string, file?: string) => void
  /** Paths the selected request changed. */
  changed: Set<string>
  className?: string
}) {
  const root = useRef<HTMLDivElement>(null)
  const find = useRef<HTMLInputElement>(null)
  const phone = useIsMobile()
  const narrow = useNarrow(root)
  const [rail, setRail] = useStoredSize(railSplit.key, railSplit.default)
  const [panel, panelWidth] = useElementWidth<HTMLDivElement>()
  const railMax = Math.max(
    railSplit.min,
    Math.min(railSplit.max, panelWidth - railSplit.contentMin)
  )
  const railWidth = Math.min(Math.max(rail, railSplit.min), railMax)
  const [hidden, setHidden] = useState(treeHidden)
  const [over, setOver] = useState(!file)
  // A file opened covers the tree that was over the empty view.
  const [overFile, setOverFile] = useState(file)
  if (overFile !== file) {
    setOverFile(file)
    if (file) setOver(false)
  }
  const tree = narrow ? over : !hidden
  const place = file ?? dir

  // The tree opens to the place shown, and keeps what else was opened.
  const [expanded, setExpanded] = useState(() => new Set(ancestors(dir)))
  const [shown, setShown] = useState(dir)
  if (shown !== dir) {
    setShown(dir)
    setExpanded((prev) => new Set([...prev, ...ancestors(dir)]))
  }
  const toggle = (d: string, open: boolean) =>
    setExpanded((prev) => {
      const next = new Set(prev)
      if (open) next.add(d)
      else next.delete(d)
      return next
    })
  // A place in /workspace is written relative to it, also when reached from /.
  const open = (d: string, f?: string) => {
    if (f && narrow) setOver(false)
    onOpen(placeOf(d), f === undefined ? undefined : placeOf(f))
  }
  // A typed path is a folder, or else a file in one.
  const go = async (p: string) => {
    const { error } = await fetchClient.GET(
      "/api/environments/{env}/sandboxes/{id}/files",
      { params: { path: { env, id: sandboxId }, query: filesQuery(p) } }
    )
    if (!error) return open(p)
    const why = errorMessage(error)
    if (why.includes("not a directory")) return open(parentOf(p), p)
    toast.error(`Can't open ${absolutePath(p)}`, { description: why })
  }

  // / goes to Go to file from anywhere in the panel, also where a click focuses nothing, as
  // WebKit's buttons don't.
  useEffect(() => {
    const onKey = (e: globalThis.KeyboardEvent) => {
      const node = root.current
      const t = e.target as HTMLElement | null
      if (e.key !== "/" || e.defaultPrevented || !node || !t) return
      if (e.metaKey || e.ctrlKey || e.altKey) return
      if (t.closest("input, textarea, select, [contenteditable]")) return
      const inside = node.contains(t)
      if (!inside && (t !== document.body || node.offsetParent === null)) return
      e.preventDefault()
      find.current?.focus()
    }
    document.addEventListener("keydown", onKey)
    return () => document.removeEventListener("keydown", onKey)
  }, [])
  const showTree = (show: boolean) => {
    if (narrow) return setOver(show)
    setHidden(!show)
    try {
      localStorage.setItem(treeKey, show ? "shown" : "hidden")
    } catch {
      // The choice lasts until the page closes.
    }
  }

  return (
    <div
      ref={root}
      data-files-panel
      className={cn("flex min-h-0 min-w-0 flex-1 flex-col gap-2", className)}
      onKeyDown={(e) => {
        if (e.key === "Escape" && narrow && over) setOver(false)
      }}
    >
      <div className="flex min-w-0 items-center gap-1">
        {phone ? (
          file && (
            <Button
              variant="ghost"
              size="icon"
              className="pointer-coarse:size-10"
              aria-label="Back to the files"
              onClick={() => open(dir)}
            >
              <ArrowLeftIcon />
            </Button>
          )
        ) : (
          <Button
            variant="ghost"
            size="icon-xs"
            aria-pressed={tree}
            className="aria-pressed:bg-muted"
            aria-label={tree ? "Hide the tree" : "Show the tree"}
            title={tree ? "Hide the tree" : "Show the tree"}
            onClick={() => showTree(!tree)}
          >
            <SidebarSimpleIcon />
          </Button>
        )}
        <PathCrumbs
          dir={dir}
          file={file}
          short={narrow}
          changed={changed}
          onOpen={open}
          onGo={(p) => void go(p)}
        />
        <GoToFile
          ref={find}
          env={env}
          sandboxId={sandboxId}
          onOpen={open}
          className={
            phone ? (file ? "hidden" : "flex-1") : narrow ? "w-32" : "w-56"
          }
        />
      </div>
      <div
        ref={panel}
        className="relative flex min-h-0 flex-1 overflow-hidden rounded-md ring-1 ring-foreground/10"
      >
        {phone && !file && (
          <div className="flex min-w-0 flex-1 flex-col">
            <ScrollArea className="min-h-0 flex-1" viewportClassName="py-1">
              <FilesTree
                env={env}
                sandboxId={sandboxId}
                place={place}
                expanded={expanded}
                onToggle={toggle}
                onOpen={open}
                changed={changed}
              />
            </ScrollArea>
            <NoFile
              env={env}
              sandboxId={sandboxId}
              dir={dir}
              tree
              onShowTree={() => {}}
              bar
            />
          </div>
        )}
        {!phone && tree && (
          <>
            {narrow && (
              <button
                type="button"
                aria-label="Close the tree"
                tabIndex={-1}
                className="absolute inset-0 z-10 bg-background/50"
                onClick={() => setOver(false)}
              />
            )}
            <ScrollArea
              className={cn(
                "border-r bg-background",
                narrow
                  ? "absolute inset-y-0 left-0 z-20 w-[min(250px,85%)] shadow-md"
                  : "shrink-0"
              )}
              style={narrow ? undefined : { width: railWidth }}
              viewportClassName="py-1"
            >
              <FilesTree
                env={env}
                sandboxId={sandboxId}
                place={place}
                expanded={expanded}
                onToggle={toggle}
                onOpen={open}
                changed={changed}
              />
            </ScrollArea>
            {!narrow && (
              <ResizeHandle
                label="the file tree"
                side="left"
                size={railWidth}
                min={railSplit.min}
                max={railMax}
                defaultSize={railSplit.default}
                onResize={setRail}
                className="-mx-1"
              />
            )}
          </>
        )}
        {file ? (
          // The file takes the panel's height: its code scrolls on its own once it reaches the
          // bottom, with the name above staying in place.
          <div className="flex min-h-0 min-w-0 flex-1 flex-col p-2.5">
            <FileView
              env={env}
              sandboxId={sandboxId}
              path={file}
              changed={changed.has(file)}
              phone={phone}
            />
          </div>
        ) : phone ? null : (
          <NoFile
            env={env}
            sandboxId={sandboxId}
            dir={dir}
            tree={tree}
            onShowTree={() => showTree(true)}
          />
        )}
      </div>
    </div>
  )
}

const treeKey = "studio.files.tree"
/** The buttons over a file, large enough for a finger. */
const fingerSize =
  "pointer-coarse:size-10 pointer-coarse:[&_svg:not([class*='size-'])]:size-4"

function treeHidden() {
  try {
    return localStorage.getItem(treeKey) === "hidden"
  } catch {
    return false
  }
}

/** Whether the element is narrower than 36rem, as the tree then opens over the file. */
function useNarrow(el: RefObject<HTMLElement | null>) {
  const [narrow, setNarrow] = useState(false)
  useLayoutEffect(() => {
    const node = el.current
    if (!node) return
    const measure = () => setNarrow(node.clientWidth < 576)
    measure()
    const seen = new ResizeObserver(measure)
    seen.observe(node)
    return () => seen.disconnect()
  }, [el])
  return narrow
}

/**
 * The path of the place shown, each folder a link to it and the place itself in bold. When
 * narrow, a folder after the root, or a file alone. Its root switches between /workspace, /tmp and the whole computer,
 * and Go to a path takes any path typed.
 */
function PathCrumbs({
  dir,
  file,
  short,
  changed,
  onOpen,
  onGo,
}: {
  dir: string
  file?: string
  short: boolean
  changed: Set<string>
  onOpen: (dir: string) => void
  /** Shows the place a typed path names, a folder or a file. */
  onGo: (place: string) => void
}) {
  const [typing, setTyping] = useState(false)
  const place = file ?? dir
  const abs = outside(place)
  const rest = abs ? place.slice(1) : place
  const parts = [abs ? "/" : "workspace", ...(rest ? rest.split("/") : [])]
  const last = parts.length - 1
  const to = (i: number) => {
    const sub = parts.slice(1, i + 1).join("/")
    return abs ? `/${sub}` : sub
  }
  const mark = file !== undefined && changed.has(file)
  if (typing)
    return (
      <PathField
        start={absolutePath(place)}
        onGo={(typed) => {
          setTyping(false)
          onGo(placeOf(typed))
        }}
        onCancel={() => setTyping(false)}
      />
    )
  return (
    <nav
      aria-label="Path"
      title={absolutePath(place)}
      className="flex min-w-0 flex-1 items-center gap-0.5 overflow-hidden font-mono text-caption whitespace-nowrap"
    >
      {(!short || !file || last === 0) && (
        <DropdownMenu>
          <DropdownMenuTrigger
            aria-label={`Root: ${abs ? "/" : "/workspace"}`}
            title="Browse /workspace, /tmp, the whole computer or any path"
            className={cn(
              "flex shrink-0 items-center gap-0.5 rounded px-1 hover:bg-muted hover:text-foreground",
              last === 0 ? "font-semibold" : "text-muted-foreground"
            )}
          >
            {parts[0]}
            <CaretDownIcon className="size-2.5" aria-hidden />
          </DropdownMenuTrigger>
          <DropdownMenuContent align="start" className="w-48">
            <DropdownMenuRadioGroup
              value={abs ? (inTmp(place) ? tmpRoot : "/") : ""}
              onValueChange={(v: string) => onOpen(v)}
            >
              <DropdownMenuRadioItem value="" closeOnClick>
                /workspace
              </DropdownMenuRadioItem>
              <DropdownMenuRadioItem value={tmpRoot} closeOnClick>
                /tmp
              </DropdownMenuRadioItem>
              <DropdownMenuRadioItem value="/" closeOnClick>
                / <span className="text-muted-foreground">the computer</span>
              </DropdownMenuRadioItem>
            </DropdownMenuRadioGroup>
            <DropdownMenuSeparator />
            <DropdownMenuItem onClick={() => setTyping(true)}>
              <TextboxIcon />
              Go to a path…
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      )}
      {parts.map((p, i) => {
        if (i === 0 || (short && i < last)) return null
        const sep = i > 1 || (i === 1 && !abs)
        const slash = short
          ? !file && (
              <span className="text-muted-foreground">
                {last > 1 ? "/…/" : sep && "/"}
              </span>
            )
          : sep && <span className="text-muted-foreground">/</span>
        if (i === last)
          return (
            <span key={i} className="flex min-w-0 items-center gap-0.5">
              {slash}
              <span
                aria-current="page"
                className="min-w-0 truncate px-1 font-semibold"
              >
                {p}
              </span>
              {mark && (
                <span
                  className="size-1.5 shrink-0 rounded-full bg-amber-500"
                  aria-label="changed"
                />
              )}
            </span>
          )
        return (
          <span key={i} className="flex min-w-0 shrink items-center gap-0.5">
            {slash}
            <button
              type="button"
              className="max-w-[16ch] truncate rounded px-1 text-muted-foreground hover:bg-muted hover:text-foreground"
              onClick={() => onOpen(to(i))}
            >
              {p}
            </button>
          </span>
        )
      })}
      <button
        type="button"
        aria-label="Go to a path"
        title="Go to a path"
        className="h-5 min-w-4 flex-1 cursor-text self-stretch"
        onClick={() => setTyping(true)}
      />
    </nav>
  )
}

/** The path typed in place of the crumbs: Enter goes there, Escape or leaving puts them back. */
function PathField({
  start,
  onGo,
  onCancel,
}: {
  start: string
  onGo: (typed: string) => void
  onCancel: () => void
}) {
  const [value, setValue] = useState(start)
  return (
    <form
      className="flex min-w-0 flex-1"
      onSubmit={(e) => {
        e.preventDefault()
        if (value.trim()) onGo(value)
      }}
    >
      <input
        autoFocus
        aria-label="Path to go to"
        spellCheck={false}
        autoCapitalize="off"
        autoCorrect="off"
        value={value}
        onChange={(e) => setValue(e.target.value)}
        onFocus={(e) => e.target.select()}
        onBlur={onCancel}
        onKeyDown={(e) => {
          if (e.key === "Escape") {
            e.preventDefault()
            e.stopPropagation()
            onCancel()
          }
        }}
        className="h-6 min-w-0 flex-1 rounded-md bg-background px-1.5 font-mono text-caption ring-1 ring-ring/40 outline-none focus-visible:ring-ring"
      />
    </form>
  )
}

/** One file of an upload, from waiting to done or failed. */
type UploadItem = {
  id: number
  name: string
  state: "waiting" | "uploading" | "done" | "failed" | "cancelled"
  /** Bytes sent, of size. */
  sent: number
  size: number
  error?: string
}

/** A file to upload into the folder, and the policy for its name if it is taken there. */
type Planned = { file: File; conflict: UploadConflict }

function hasFiles(dt: DataTransfer) {
  return Array.from(dt.types).includes("Files")
}

/** The files of a drop, and the names of the folders in it: folders are not uploaded. */
function droppedFiles(dt: DataTransfer) {
  const files: File[] = []
  const folders: string[] = []
  for (const item of Array.from(dt.items)) {
    if (item.kind !== "file") continue
    const entry = item.webkitGetAsEntry()
    if (entry?.isDirectory) folders.push(entry.name)
    else {
      const file = item.getAsFile()
      if (file) files.push(file)
    }
  }
  return { files, folders }
}

/**
 * The uploads into one folder. Files go one at a time, each with its progress and a Cancel. A
 * name the folder already has is asked about first: replace it, or keep both. Before they go,
 * the folder's disk is asked for its free space, and the files past it are refused.
 */
function useFolderUploads({
  env,
  sandboxId,
  dir,
  entries,
  onDone,
}: {
  env: string
  sandboxId: string
  dir: string
  entries: FileEntry[]
  onDone: () => void
}) {
  const [items, setItems] = useState<UploadItem[]>([])
  const [clash, setClash] = useState<{ files: File[]; taken: string[] } | null>(
    null
  )
  const nextId = useRef(0)
  // The uploads not yet done, by item: aborting one cancels it, or skips it while it waits.
  const running = useRef(new Map<number, AbortController>())

  const addItems = (list: Omit<UploadItem, "id">[]) => {
    const first = nextId.current
    nextId.current += list.length
    setItems((prev) => [
      ...prev,
      ...list.map((item, i) => ({ ...item, id: first + i })),
    ])
    return list.map((_, i) => first + i)
  }
  const update = (id: number, change: Partial<UploadItem>) =>
    setItems((prev) =>
      prev.map((item) => (item.id === id ? { ...item, ...change } : item))
    )

  const run = async (plan: Planned[]) => {
    const ids = addItems(
      plan.map(({ file }) => ({
        name: file.name,
        state: "waiting",
        sent: 0,
        size: file.size,
      }))
    )
    for (const id of ids) running.current.set(id, new AbortController())
    for (const [i, { file, conflict }] of plan.entries()) {
      const id = ids[i]
      const abort = running.current.get(id)
      if (!abort || abort.signal.aborted) continue
      update(id, { state: "uploading" })
      try {
        const saved = await uploadWorkspaceFile(
          env,
          sandboxId,
          dir,
          file,
          conflict,
          (sent) => update(id, { sent }),
          abort.signal
        )
        // Keep both saves the file under another name, which the list then shows.
        update(id, { state: "done", sent: file.size, name: saved.name })
      } catch (err) {
        if (err instanceof UploadCancelled) update(id, { state: "cancelled" })
        else update(id, { state: "failed", error: errorMessage(err) })
      } finally {
        running.current.delete(id)
      }
    }
    onDone()
  }

  const cancel = (id: number) => {
    running.current.get(id)?.abort()
    running.current.delete(id)
    // A waiting one is skipped; an uploading one says so once its request ends.
    setItems((prev) =>
      prev.map((item) =>
        item.id === id && item.state === "waiting"
          ? { ...item, state: "cancelled" }
          : item
      )
    )
  }
  const cancelAll = () => {
    for (const id of [...running.current.keys()]) cancel(id)
  }

  /** Queues the files of a drop, a picker or the menu for the folder. */
  const start = async (files: File[], folders: string[] = []) => {
    let free: number | null
    try {
      free = await workspaceSpace(env, sandboxId, dir)
    } catch (err) {
      free = Infinity // the upload itself says what is wrong
      console.warn("space check", err)
    }
    // The files go one after another, so each takes what the ones before it leave.
    let left = free ?? Infinity
    const accepted: File[] = []
    const refused = folders.map((name) => ({
      name,
      size: 0,
      error: "Folders aren't uploaded: drop the files in them instead",
    }))
    for (const f of files) {
      if (free === null && f.size > olderGuestUploadBytes)
        refused.push({
          name: f.name,
          size: f.size,
          error: `Its agent is from an older Studio, which takes up to ${olderGuestUploadBytes >> 20} MiB: restart the computer to upload larger files`,
        })
      else if (f.size > left)
        refused.push({
          name: f.name,
          size: f.size,
          error: `${formatBytes(f.size)}, and the disk has ${formatBytes(Math.max(left, 0))} free: make room, or give the workspace a larger disk`,
        })
      else {
        accepted.push(f)
        left -= f.size
      }
    }
    if (refused.length > 0) {
      addItems(refused.map((item) => ({ ...item, state: "failed", sent: 0 })))
    }
    if (accepted.length === 0) return
    const taken = accepted
      .map((f) => f.name)
      .filter((name) => entries.some((e) => e.name === name))
    if (taken.length > 0) setClash({ files: accepted, taken })
    else void run(accepted.map((file) => ({ file, conflict: "fail" })))
  }

  const decide = (choice: "replace" | "keep") => {
    if (!clash) return
    const plan = clash.files.map((file) => ({
      file,
      conflict: clash.taken.includes(file.name) ? choice : ("fail" as const),
    }))
    setClash(null)
    void run(plan)
  }

  return {
    items,
    clear: () =>
      setItems((prev) =>
        prev.filter((i) => i.state === "waiting" || i.state === "uploading")
      ),
    start: (files: File[], folders?: string[]) => void start(files, folders),
    cancel,
    cancelAll,
    clash,
    cancelClash: () => setClash(null),
    decide,
  }
}

const uploadStates = {
  waiting: "Waiting",
  uploading: "Uploading",
  done: "Uploaded",
  failed: "Failed",
  cancelled: "Cancelled",
} as const

/** An upload's progress: "1.2 of 3.4 GB" for a large file, a percentage for a small one. */
function uploadProgress(item: UploadItem) {
  const percent = item.size > 0 ? Math.round((item.sent / item.size) * 100) : 0
  if (item.size < 10 << 20) return `${percent}%`
  return `${formatBytes(item.sent)} of ${formatBytes(item.size)} · ${percent}%`
}

function UploadList({
  items,
  onClear,
  onCancel,
  onCancelAll,
}: {
  items: UploadItem[]
  onClear: () => void
  onCancel: (id: number) => void
  onCancelAll: () => void
}) {
  const active = (i: UploadItem) =>
    i.state === "waiting" || i.state === "uploading"
  const busy = items.filter(active).length
  const finished = items.length - busy
  return (
    <div className="grid gap-2 rounded-md bg-muted/40 p-2 ring-1 ring-foreground/10">
      <ul className="grid gap-1.5">
        {items.map((item) => (
          <li key={item.id} className="grid min-w-0 gap-1 text-xs">
            <div className="flex min-w-0 items-center gap-2">
              <span className="min-w-0 flex-1 truncate" title={item.name}>
                {item.name}
              </span>
              <span
                className={cn(
                  "shrink-0 tabular-nums",
                  item.state === "failed"
                    ? "text-destructive"
                    : "text-muted-foreground"
                )}
              >
                {item.state === "uploading"
                  ? uploadProgress(item)
                  : uploadStates[item.state]}
              </span>
              {active(item) && (
                <Button
                  variant="ghost"
                  size="icon-xs"
                  className="-my-1 shrink-0"
                  aria-label={`Cancel the upload of ${item.name}`}
                  title="Cancel"
                  onClick={() => onCancel(item.id)}
                >
                  <XIcon />
                </Button>
              )}
            </div>
            {item.state === "uploading" && (
              <Progress
                value={item.size > 0 ? (item.sent / item.size) * 100 : 0}
              />
            )}
            {item.error && <p className="text-destructive">{item.error}</p>}
          </li>
        ))}
      </ul>
      {(busy > 1 || finished > 0) && (
        <div className="flex justify-end gap-1">
          {busy > 1 && (
            <Button variant="ghost" size="xs" onClick={onCancelAll}>
              Cancel all
            </Button>
          )}
          {finished > 0 && (
            <Button variant="ghost" size="xs" onClick={onClear}>
              Clear
            </Button>
          )}
        </div>
      )}
    </div>
  )
}

/**
 * What Files shows with no file open: an empty view that points to the tree, which lists the
 * folder, and takes uploads into the folder, dropped on it or picked.
 */
function NoFile({
  env,
  sandboxId,
  dir,
  tree,
  onShowTree,
  bar,
}: {
  env: string
  sandboxId: string
  dir: string
  /** Whether the tree is shown beside it. */
  tree: boolean
  onShowTree: () => void
  /** A row under a phone's tree, with the upload alone. */
  bar?: boolean
}) {
  const list = $api.useQuery(
    "get",
    "/api/environments/{env}/sandboxes/{id}/files",
    { params: { path: { env, id: sandboxId }, query: filesQuery(dir) } }
  )
  const { refetch } = list
  // Uploads go into the workspace only.
  const canUpload = !outside(dir)
  const uploads = useFolderUploads({
    env,
    sandboxId,
    dir,
    entries: list.data?.entries ?? [],
    onDone: () => void refetch(),
  })
  const input = useRef<HTMLInputElement>(null)
  const [dragging, setDragging] = useState(false)
  const folder = dir || "the workspace"
  // Nothing to say under the tree outside the workspace, where nothing goes in.
  if (bar && !canUpload) return null

  return (
    <div
      aria-label="No file open"
      className={cn(
        "relative flex min-w-0 flex-col items-center justify-center text-center text-xs text-muted-foreground",
        bar ? "max-h-1/2 shrink-0 gap-2 border-t p-2" : "flex-1 gap-3 p-4"
      )}
      onDragOver={(e) => {
        if (!canUpload || !hasFiles(e.dataTransfer)) return
        e.preventDefault()
        setDragging(true)
      }}
      onDragLeave={(e) => {
        if (!e.currentTarget.contains(e.relatedTarget as Node | null))
          setDragging(false)
      }}
      onDrop={(e) => {
        if (!canUpload || !hasFiles(e.dataTransfer)) return
        e.preventDefault()
        setDragging(false)
        const { files, folders } = droppedFiles(e.dataTransfer)
        uploads.start(files, folders)
      }}
    >
      {dragging && (
        <div className="pointer-events-none absolute inset-2 z-10 grid place-items-center rounded-md border-2 border-dashed border-ring bg-background/90 font-medium text-foreground">
          Drop to upload into {folder}
        </div>
      )}
      {!bar && <FileIcon className="size-6" />}
      {bar ? null : canUpload ? (
        <p>
          {tree ? "Pick a file in the tree, or press" : "No file open. Press"}{" "}
          <kbd className="rounded border px-1 font-mono">/</kbd> to go to{" "}
          {tree ? "one" : "a file"} by name.
        </p>
      ) : (
        <p>{tree ? `Pick a file of ${dir} in the tree.` : "No file open."}</p>
      )}
      <div className="flex flex-wrap justify-center gap-2">
        {!tree && (
          <Button size="xs" variant="outline" onClick={onShowTree}>
            <SidebarSimpleIcon />
            Show the tree
          </Button>
        )}
        {canUpload && (
          <Button
            size="xs"
            variant={bar ? "outline" : "ghost"}
            className="pointer-coarse:h-10 pointer-coarse:px-3 pointer-coarse:text-sm"
            title={`Upload files into ${folder}; you can also drop them here`}
            onClick={() => input.current?.click()}
          >
            <UploadSimpleIcon />
            Upload into {dir.split("/").at(-1) || "workspace"}…
          </Button>
        )}
      </div>
      <input
        ref={input}
        type="file"
        multiple
        className="hidden"
        onChange={(e) => {
          uploads.start(Array.from(e.currentTarget.files ?? []))
          e.currentTarget.value = ""
        }}
      />
      {uploads.items.length > 0 && (
        <div className="min-h-0 w-full max-w-sm overflow-auto text-left text-foreground">
          <UploadList
            items={uploads.items}
            onClear={uploads.clear}
            onCancel={uploads.cancel}
            onCancelAll={uploads.cancelAll}
          />
        </div>
      )}
      <AlertDialog
        open={uploads.clash !== null}
        onOpenChange={(open) => {
          if (!open) uploads.cancelClash()
        }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>
              {uploads.clash?.taken.length === 1
                ? `${uploads.clash.taken[0]} already exists`
                : `${uploads.clash?.taken.length} files already exist`}
            </AlertDialogTitle>
            <AlertDialogDescription>
              Replace the existing file, or keep both: the new one is saved
              beside it with a number, like “name (2).ext”.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction onClick={() => uploads.decide("keep")}>
              Keep both
            </AlertDialogAction>
            <AlertDialogAction
              variant="destructive"
              onClick={() => uploads.decide("replace")}
            >
              Replace
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  )
}

function decodeText(base64: string) {
  const bytes = Uint8Array.from(atob(base64), (c) => c.charCodeAt(0))
  return new TextDecoder().decode(bytes)
}

function FileView({
  env,
  sandboxId,
  path,
  changed,
  phone,
}: {
  env: string
  sandboxId: string
  path: string
  changed: boolean
  /** The path above names the file already, and long lines wrap unless turned off. */
  phone: boolean
}) {
  const [wrap, setWrap] = useState(phone)
  const [wrapFor, setWrapFor] = useState(phone)
  if (wrapFor !== phone) {
    setWrapFor(phone)
    setWrap(phone)
  }
  const content = $api.useQuery(
    "get",
    "/api/environments/{env}/sandboxes/{id}/files/content",
    { params: { path: { env, id: sandboxId }, query: filesQuery(path) } }
  )
  const { refetch } = content
  const name = path.split("/").at(-1) ?? path
  const c = content.data
  // A mention names a workspace path, so files outside it can't be mentioned.
  const canMention =
    useSyncExternalStore(watchMentionTargets, () => canMentionIn(sandboxId)) &&
    !outside(path)
  const body = useRef<HTMLDivElement>(null)
  const view = useRef<HTMLDivElement>(null)
  const findInput = useRef<HTMLInputElement>(null)
  const [finding, setFinding] = useState(false)
  const [find, setFind] = useState<Find>({
    query: "",
    matchCase: false,
    current: 0,
  })
  const [matches, setMatches] = useState(0)
  // The query stays for the next file, from its first match.
  const [findIn, setFindIn] = useState(path)
  if (findIn !== path) {
    setFindIn(path)
    setFind((f) => ({ ...f, current: 0 }))
  }
  const openFind = () => {
    setFinding(true)
    requestAnimationFrame(() => findInput.current?.select())
  }
  // Ctrl+F (⌘F on a Mac) in Files, its tree too, finds in the file while it shows as text.
  const panel = useRef<HTMLElement>(null)
  useLayoutEffect(() => {
    panel.current = view.current?.closest("[data-files-panel]") ?? view.current
  }, [])
  useFindView(panel, {
    fills: true,
    open: () => {
      if (!view.current?.querySelector("pre")) return false
      openFind()
      return true
    },
  })
  const mention = () => {
    const m: Mention = { path }
    const lines = selectedLines(body.current)
    if (lines) [m.start, m.end] = lines[0] === lines[1] ? [lines[0], 0] : lines
    mentionInChat(sandboxId, m)
  }

  const text = c && !c.unreadable && !c.tooLarge && !c.binary && c.data
  return (
    <div ref={view} className="flex min-h-0 min-w-0 flex-1 flex-col gap-2">
      <div className="flex min-w-0 shrink-0 items-center gap-1">
        <span
          className={cn(
            "min-w-0 truncate font-mono text-xs font-semibold",
            changed && "text-amber-700 dark:text-amber-400",
            phone && "sr-only"
          )}
          title={changed ? "Changed by the selected message" : undefined}
        >
          {name}
        </span>
        <span className="min-w-0 flex-1 truncate text-caption text-muted-foreground">
          {c &&
            [languageName(path), formatBytes(c.size)]
              .filter(Boolean)
              .join(" · ")}
        </span>
        {c && !c.unreadable && (
          <Button
            variant="ghost"
            size="icon-xs"
            className={fingerSize}
            title="Download"
            render={
              <DownloadLink
                env={env}
                sandboxId={sandboxId}
                path={path}
                name={name}
                size={c.size}
              />
            }
          >
            <DownloadSimpleIcon />
          </Button>
        )}
        {text && !c.mimeType?.startsWith("image/") && (
          <Button
            variant="ghost"
            size="icon-xs"
            className={cn(fingerSize, "aria-pressed:bg-muted")}
            title="Wrap long lines"
            aria-label="Wrap long lines"
            aria-pressed={wrap}
            onClick={() => setWrap(!wrap)}
          >
            <TextAlignLeftIcon />
          </Button>
        )}
        {text && !c.mimeType?.startsWith("image/") && (
          <Button
            variant="ghost"
            size="icon-xs"
            className={fingerSize}
            title={`Find in file (${modKey}F)`}
            aria-label="Find in file"
            onClick={openFind}
          >
            <MagnifyingGlassIcon />
          </Button>
        )}
        {canMention && (
          <Button
            variant="ghost"
            size="icon-xs"
            className={fingerSize}
            title="Mention in chat: the lines selected, or the file"
            aria-label="Mention in chat"
            // The selection stays for the lines.
            onMouseDown={(e) => e.preventDefault()}
            onClick={mention}
          >
            <AtIcon />
          </Button>
        )}
        <Button
          variant="ghost"
          size="icon-xs"
          className={fingerSize}
          title="Refresh"
          aria-label="Refresh"
          disabled={content.isFetching}
          onClick={() => void refetch()}
        >
          {content.isFetching ? <Spinner /> : <ArrowClockwiseIcon />}
        </Button>
      </div>
      {content.isError && (
        <p className="text-muted-foreground">
          Can't show this file: {errorMessage(content.error)}
        </p>
      )}
      {finding && (
        <FindBar
          input={findInput}
          label="Find in file"
          query={{ text: find.query, matchCase: find.matchCase }}
          found={{ count: matches, current: around(find.current, 0, matches) }}
          onQuery={(q) =>
            setFind({ query: q.text, matchCase: q.matchCase, current: 0 })
          }
          onStep={(by) =>
            setFind((f) => ({ ...f, current: around(f.current, by, matches) }))
          }
          onClose={() => setFinding(false)}
        />
      )}
      <div ref={body} className="flex min-h-0 min-w-0 flex-col">
        {c && (
          <FileBody
            key={path}
            file={c}
            name={name}
            path={path}
            env={env}
            sandboxId={sandboxId}
            find={finding ? find : undefined}
            onMatches={setMatches}
            wrap={wrap}
          />
        )}
      </div>
    </div>
  )
}

/** The first and last line of a selection within el's code, if it has one. */
function selectedLines(el: HTMLElement | null): [number, number] | undefined {
  const sel = window.getSelection()
  if (!el || !sel || sel.isCollapsed || sel.rangeCount === 0) return
  const line = (n: Node | null) => {
    const e = n instanceof Element ? n : n?.parentElement
    const l = e?.closest<HTMLElement>("[data-line]")
    return l && el.contains(l) ? Number(l.dataset.line) : undefined
  }
  const range = sel.getRangeAt(0)
  const a = line(range.startContainer)
  const b = line(range.endContainer)
  if (a === undefined || b === undefined) return
  return [Math.min(a, b), Math.max(a, b)]
}

/** The largest picture shown from the stream rather than with the file's data. */
const maxStreamedPicture = 32 << 20

const pictureName = /\.(png|jpe?g|gif|webp)$/i

/**
 * A link that downloads the file: streamed from the sandbox, so of any size. The browser saves
 * it where it saves downloads.
 */
function DownloadLink({
  env,
  sandboxId,
  path,
  name,
  size,
  ...props
}: {
  env: string
  sandboxId: string
  path: string
  name: string
  size: number
} & React.ComponentProps<"a">) {
  return (
    <a
      {...props}
      href={rawFileURL(env, sandboxId, path, true)}
      download={name}
      onClick={(e) => {
        props.onClick?.(e)
        announceDownload(name, size)
      }}
    />
  )
}

function FileBody({
  file: c,
  name,
  path,
  env,
  sandboxId,
  find,
  onMatches,
  wrap,
}: {
  file: FileContent
  name: string
  path: string
  env: string
  sandboxId: string
  find?: Find
  onMatches: (count: number) => void
  wrap: boolean
}) {
  const [streamFailed, setStreamFailed] = useState(false)
  const note = (text: string, download = false) => (
    <div className="flex flex-col items-start gap-2">
      <p className="text-muted-foreground">{text}</p>
      {download && (
        <Button
          variant="outline"
          size="sm"
          render={
            <DownloadLink
              env={env}
              sandboxId={sandboxId}
              path={path}
              name={name}
              size={c.size}
            />
          }
        >
          <DownloadSimpleIcon />
          Download ({formatBytes(c.size)})
        </Button>
      )}
    </div>
  )
  if (c.unreadable)
    return note("This file is locked: not even your teammate can read it.")
  // A picture too large to come with the file's data streams instead.
  if (
    c.tooLarge &&
    !streamFailed &&
    pictureName.test(name) &&
    c.size <= maxStreamedPicture
  )
    return (
      <ScrollArea className="min-h-0">
        <PictureMenu url={rawFileURL(env, sandboxId, path)} name={name}>
          <img
            src={rawFileURL(env, sandboxId, path)}
            alt={name}
            onError={() => setStreamFailed(true)}
            className="max-w-full rounded-md ring-1 ring-foreground/10 [image-rendering:auto]"
          />
        </PictureMenu>
      </ScrollArea>
    )
  if (c.tooLarge)
    return note(
      `At ${formatBytes(c.size)} this file is too large to show here.`,
      true
    )
  if (c.binary || c.data === undefined)
    return note("This kind of file can't be shown here.", true)
  if (c.mimeType?.startsWith("image/")) {
    return (
      <ScrollArea className="min-h-0">
        <PictureMenu url={`data:${c.mimeType};base64,${c.data}`} name={name}>
          <img
            src={`data:${c.mimeType};base64,${c.data}`}
            alt={name}
            className="max-w-full rounded-md ring-1 ring-foreground/10 [image-rendering:auto]"
          />
        </PictureMenu>
      </ScrollArea>
    )
  }
  const text = decodeText(c.data)
  if (!text) return note("This file is empty.")
  return (
    <CodeView
      path={path}
      text={text}
      find={find}
      onMatches={onMatches}
      wrap={wrap}
    />
  )
}
