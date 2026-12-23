import {
  Fragment,
  useEffect,
  useImperativeHandle,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
  type Ref,
} from "react"
import {
  parsePatchFiles,
  registerCustomTheme,
  type CodeView as CodeViewInstance,
  type CodeViewDiffItem,
  type DiffLineAnnotation,
  type FileDiffLoadedFiles,
  type FileDiffMetadata,
  type SelectedLineRange,
} from "@pierre/diffs"
import {
  CodeView,
  WorkerPoolContext,
  type CodeViewHandle,
  type CodeViewReactOptions,
} from "@pierre/diffs/react"
import { getOrCreateWorkerPoolSingleton } from "@pierre/diffs/worker"
import DiffsWorker from "@pierre/diffs/worker/worker-portable.js?worker"
import { ChatCircleTextIcon, XIcon } from "@phosphor-icons/react"
import { toast } from "sonner"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Kbd } from "@/components/ui/kbd"
import { findInDiff, type DiffFindHost } from "@/components/diff-find"
import { DiffStyleSwitch } from "@/components/diff-style-switch"
import { textareaClass } from "@/components/memory-dialogs"
import {
  commentWhere,
  DiffFrameText,
  parseDiff,
  reviewKeys,
  type DiffLine,
  type LineComment,
  type LoadFileVersion,
  type ViewedProgress,
} from "@/components/review-feedback"
import { plural } from "@/lib/approval-kinds"
import { useDiffStyle } from "@/lib/diff-style"
import { useFindView } from "@/lib/find"
import { markCSS } from "@/lib/find-text"
import type { DiffPlace } from "@/lib/review-drafts"
import { cn } from "@/lib/utils"
import { useTextSize } from "@/lib/theme"
import { setViewed, useViewedFiles } from "@/lib/viewed-files"

/**
 * Token colors as Studio's own variables, so they follow the style and the scheme without
 * highlighting again. Shiki only takes a hex color in a theme, so each stands for a variable.
 */
const palette: [string, string, string[]][] = [
  ["#000002", "var(--muted-foreground)", ["comment", "string.comment"]],
  [
    "#000003",
    "var(--code-keyword)",
    [
      "keyword",
      "storage",
      "keyword.control",
      "storage.type",
      "storage.modifier",
    ],
  ],
  ["#000004", "var(--code-string)", ["string", "markup.inline.raw"]],
  [
    "#000005",
    "var(--code-operator)",
    [
      "constant.numeric",
      "constant.language",
      "constant.character",
      "keyword.operator",
    ],
  ],
  [
    "#000006",
    "var(--code-meta)",
    [
      "entity.name.type",
      "entity.name.class",
      "entity.other.inherited-class",
      "support.type",
      "support.class",
    ],
  ],
  [
    "#000007",
    "var(--code-variable)",
    ["entity.name.function", "support.function"],
  ],
]

registerCustomTheme("studio", async () => ({
  name: "studio",
  type: "dark",
  colors: { "editor.background": "#000000", "editor.foreground": "#000001" },
  fg: "#000001",
  bg: "#000000",
  colorReplacements: {
    "#000000": "var(--background)",
    "#000001": "var(--foreground)",
    ...Object.fromEntries(palette.map(([hex, v]) => [hex, v])),
  },
  tokenColors: [
    { settings: { foreground: "#000001", background: "#000000" } },
    ...palette.map(([hex, , scope]) => ({
      scope,
      settings: { foreground: hex },
    })),
  ],
}))

/** Longer lines stay plain: a regex on one could run for a long time. */
const maxTokenLine = 2000

/**
 * The heights the view reserves for rows and file headers it hasn't drawn yet, at a text size.
 * They must be what is drawn: a row is --diffs-line-height (styles.css, 20px at 100% in whole
 * pixels), and a file header the library's least height, one such line and three 8px gaps. The
 * library never measures a header: the space for the files above the drawn ones comes from these
 * heights, while a drawn header takes its own, so a header reserved shorter than drawn moved
 * every line on screen by the difference each time a file left the drawn range above or came
 * back, a jump at every file or so while scrolling.
 */
function diffRowHeights(scale: number) {
  const lineHeight = Math.round(20 * scale)
  return { lineHeight, diffHeaderHeight: lineHeight + 24 }
}

/**
 * How far past its edges the view keeps lines drawn, in pixels. A scroll that passes them before
 * the next frame is drawn finds the last lines pinned to the edge, where they don't belong, until
 * they jump back: with the library's own 200 that showed as flicker in most frames of a fast
 * scroll on a busy machine.
 */
const drawnAhead = 1500

/** The workers stay once started, so the next diff opens without starting them again. */
const pool = () =>
  getOrCreateWorkerPoolSingleton({
    poolOptions: { workerFactory: () => new DiffsWorker(), poolSize: 2 },
    highlighterOptions: {
      theme: "studio",
      lineDiffType: "word",
      tokenizeMaxLineLength: maxTokenLine,
      maxLineDiffLength: maxTokenLine,
    },
  })

/** How much of a diff gets its colours before it scrolls into view: enough for a large review,
 * while a huge one leaves the workers' cache of 100 files room for what's on screen. */
const primeFiles = 60
const primeLines = 20_000
/** How many files ahead of the reader get their colours in a diff larger than that. */
const aheadFiles = 12

/**
 * Starts colouring a diff's files as it opens, one at a time, so a file on screen waits for at
 * most one of them. A file is drawn plain until its colours arrive, which on a first fast
 * scroll through a large review left whole screens uncoloured for over a second.
 */
function usePrimedColors(files: FileDiffMetadata[]) {
  /** Primes some files in order, until lines run out or stop says so. */
  const prime = async (
    list: FileDiffMetadata[],
    lines: number,
    stop: () => boolean
  ) => {
    const workers = pool()
    for (const file of list) {
      lines -= file.unifiedLineCount
      if (stop() || lines < 0 || !workers.isWorkingPool()) return
      // A failed file colours when it shows, as before.
      await workers.primeDiffHighlightCache(file).catch(() => {})
    }
  }
  const last = useRef<{ files: FileDiffMetadata[]; at: number }>(undefined)
  useEffect(() => {
    let done = false
    void prime(files.slice(0, primeFiles), primeLines, () => done)
    return () => {
      done = true
      last.current = undefined
    }
  }, [files])
  /**
   * Told which file the reader is in: past the ones primed as the diff opened, the next ones the
   * way they scroll get their colours before they show. A file that has them costs nothing.
   */
  return (at: number) => {
    const was = last.current?.files === files ? last.current.at : 0
    if (was === at) return
    const here = { files, at }
    last.current = here
    const next =
      at > was
        ? files.slice(at, at + aheadFiles)
        : files.slice(Math.max(at - aheadFiles, 0), at + 1).reverse()
    void prime(next, primeLines / 2, () => last.current !== here)
  }
}

/** What a line of a file holds below it. */
type Note =
  { comment: number; text?: undefined } | { comment?: undefined; text: string }

const lineKey = (fileNo: number | string, side: string, line: number) =>
  `${fileNo}:${side}:${line}`
const sideOf = (l: DiffLine) => (l.removed ? "deletions" : "additions")

/** FNV-1a: which diff this is, not a secret. */
function hash(text: string) {
  let h = 0x811c9dc5
  for (let i = 0; i < text.length; i++) {
    h ^= text.charCodeAt(i)
    h = Math.imul(h, 0x01000193)
  }
  return (h >>> 0).toString(36)
}

/** A fingerprint of each file's patch, which a viewed mark holds until the file changes. */
function patchHashes(lines: DiffLine[], count: number) {
  const out = new Array<number>(count).fill(0x811c9dc5)
  for (const l of lines) {
    if (l.fileNo < 0 || l.fileNo >= count) continue
    let h = out[l.fileNo]
    for (let i = 0; i < l.text.length; i++) {
      h ^= l.text.charCodeAt(i)
      h = Math.imul(h, 0x01000193)
    }
    h ^= 0x0a
    out[l.fileNo] = Math.imul(h, 0x01000193)
  }
  return out.map((h) => (h >>> 0).toString(36))
}

/** Where a file stands with the reader: not marked, marked at this patch, or marked before
 * it changed. */
type Seen = "unviewed" | "viewed" | "changed"

/**
 * The patch the library reads and what it leaves out: notes Studio writes in a diff, such as
 * a file too large to show. A diff from a chat's snapshot starts at its --- line, which the
 * library reads as a rename.
 */
function readPatch(lines: DiffLine[]) {
  const notes = new Map<number, string[]>()
  const footer: string[] = []
  const hunks = new Set<number>()
  for (const l of lines) {
    if (l.text.startsWith("@@")) hunks.add(l.fileNo)
    if (!l.text.startsWith("[")) continue
    if (hunks.has(l.fileNo)) footer.push(l.text)
    else notes.set(l.fileNo, [...(notes.get(l.fileNo) ?? []), l.text])
  }
  const kept = lines
    .filter((l) => !l.text.startsWith("["))
    .map((l) => l.text)
    .join("\n")
  const header = /^--- a\/(.+)\n\+\+\+ b\/\1\n/.exec(kept)
  const patch = header
    ? `diff --git a/${header[1]} b/${header[1]}\n${kept}`
    : kept
  const files = parsePatchFiles(patch, {
    // The same diff opened again takes its highlighting from the workers' cache.
    cacheKeyPrefix: `${patch.length}-${hash(patch)}`,
  }).flatMap((p) => p.files)
  return { files, notes, footer }
}

/** A file's place in the overview: what happened to it and how many lines. */
const changeLabels: Record<FileDiffMetadata["type"], [string, string]> = {
  new: ["A", "Added"],
  deleted: ["D", "Deleted"],
  change: ["M", "Modified"],
  "rename-pure": ["R", "Renamed"],
  "rename-changed": ["R", "Renamed and modified"],
}
const changeColors: Record<FileDiffMetadata["type"], string> = {
  new: "text-emerald-600 dark:text-emerald-400",
  deleted: "text-destructive",
  change: "text-sky-700 dark:text-sky-400",
  "rename-pure": "text-muted-foreground",
  "rename-changed": "text-sky-700 dark:text-sky-400",
}

function counts(f: FileDiffMetadata) {
  let added = 0
  let removed = 0
  for (const h of f.hunks) {
    added += h.additionLines
    removed += h.deletionLines
  }
  return { added, removed }
}

/** How many unchanged lines one click shows between hunks; Expand all shows the rest. */
const expansionLines = 20

/** A whole git object ID: SHA-1's 40 hex digits, or SHA-256's 64. */
const objectId = /^(?:[0-9a-f]{40}|[0-9a-f]{64})$/

/**
 * Whether the lines between a diff's hunks can be shown: every changed file names both its
 * versions by whole object IDs, as a source that can fetch them writes its diffs (git diff
 * --full-index in a computer, Studio's staging repository for a push). An added or deleted
 * file shows whole already.
 */
function expandable(files: FileDiffMetadata[]) {
  const changed = files.filter(
    (f) =>
      (f.type === "change" || f.type === "rename-changed") && f.hunks.length > 0
  )
  return (
    changed.length > 0 &&
    changed.every(
      (f) =>
        objectId.test(f.prevObjectId ?? "") &&
        objectId.test(f.newObjectId ?? "")
    )
  )
}

/** A file's text in lines as the library splits it, each with its newline. */
const fileLines = (text: string) => (text === "" ? [] : text.split(/(?<=\n)/))

/** Where a hunk's side starts in its file, counted from 0. */
const sideStart = (start: number, count: number) =>
  start - (count === 0 ? 0 : 1)

/**
 * Whether two versions are the ones a file's patch was made from: each hunk's lines are where
 * it says on both sides, and as many lines follow the last hunk on each. A file changed since
 * the diff, or a patch cut short, would otherwise put the wrong lines into the hunks.
 */
function fits(f: FileDiffMetadata, old: string[], next: string[]) {
  const same = (
    file: string[],
    patch: string[],
    start: number,
    count: number,
    at: number
  ) => {
    const from = sideStart(start, count)
    if (from + count > file.length) return false
    for (let i = 0; i < count; i++)
      if (file[from + i] !== patch[at + i]) return false
    return true
  }
  for (const h of f.hunks) {
    const { deletionStart: ds, deletionCount: dc } = h
    const { additionStart: as, additionCount: ac } = h
    if (
      !same(old, f.deletionLines, ds, dc, h.deletionLineIndex) ||
      !same(next, f.additionLines, as, ac, h.additionLineIndex)
    )
      return false
  }
  const last = f.hunks.at(-1)
  if (!last) return true
  const oldEnd = sideStart(last.deletionStart, last.deletionCount)
  const newEnd = sideStart(last.additionStart, last.additionCount)
  return (
    old.length - oldEnd - last.deletionCount ===
    next.length - newEnd - last.additionCount
  )
}

/** Both versions of a changed file, checked against its patch. */
async function loadVersions(
  load: LoadFileVersion,
  f: FileDiffMetadata
): Promise<FileDiffLoadedFiles> {
  const oldName = f.prevName ?? f.name
  // A submodule's one line, the commit it is at, is all in the patch.
  const [old, next] =
    f.mode === "160000"
      ? [f.deletionLines.join(""), f.additionLines.join("")]
      : await Promise.all([
          load(f.prevObjectId ?? "", "old", oldName),
          load(f.newObjectId ?? "", "new", f.name),
        ])
  if (!fits(f, fileLines(old), fileLines(next)))
    throw new Error(
      "Its versions don't match this diff: the file may have changed since, or the diff was cut short."
    )
  return {
    oldFile: { name: oldName, contents: old },
    newFile: { name: f.name, contents: next },
  }
}

/**
 * The expand buttons between hunks as buttons: a name and a title saying what each shows, and a
 * place in the tab order. The library draws them as bare elements with icons.
 */
function labelExpanders(root: ShadowRoot) {
  for (const b of root.querySelectorAll<HTMLElement>("[data-expand-button]")) {
    const text =
      b.closest("[data-separator]")?.querySelector("[data-unmodified-lines]")
        ?.textContent ?? ""
    const n = Number(/^[\d,]+/.exec(text)?.[0].replaceAll(",", "") ?? NaN)
    const known = !Number.isNaN(n)
    const some = known ? Math.min(n, expansionLines) : expansionLines
    const label = b.hasAttribute("data-expand-all-button")
      ? known
        ? `Expand all ${plural(n, "line")}`
        : "Expand all lines"
      : b.hasAttribute("data-expand-both")
        ? known
          ? `Expand ${plural(n, "line")}`
          : "Expand the lines"
        : // The up button's chevron points down: it shows the lines below the ones above.
          `Expand ${plural(some, "line")} ${b.hasAttribute("data-expand-up") ? "down" : "up"}`
    if (b.getAttribute("aria-label") === label) continue
    b.setAttribute("aria-label", label)
    b.title = label
    b.tabIndex = 0
  }
}

/** Shadow roots whose expand buttons answer Enter and Space. */
const keyedRoots = new WeakSet<ShadowRoot>()

/** The button a key expanded with, to focus again once the lines show and it is drawn anew. */
const refocus = new WeakMap<ShadowRoot, { selector: string; until: number }>()

/**
 * Enter or Space on an expand button clicks it, Shift for all its lines as with the mouse, and
 * the focus stays on the button in its place once the lines show.
 */
function keyExpanders(root: ShadowRoot) {
  if (keyedRoots.has(root)) return
  keyedRoots.add(root)
  root.addEventListener("keydown", (e) => {
    const ev = e as KeyboardEvent
    if (ev.key !== "Enter" && ev.key !== " ") return
    const b =
      ev.target instanceof HTMLElement
        ? ev.target.closest<HTMLElement>("[data-expand-button]")
        : null
    const sep = b?.closest<HTMLElement>("[data-expand-index]")
    if (!b || !sep) return
    ev.preventDefault()
    const kind = [
      "data-expand-all-button",
      "data-expand-up",
      "data-expand-down",
      "data-expand-both",
    ].find((a) => b.hasAttribute(a))
    refocus.set(root, {
      selector: `[data-expand-index="${sep.dataset.expandIndex}"] [${kind}]`,
      until: performance.now() + 3000,
    })
    b.dispatchEvent(
      new MouseEvent("click", {
        bubbles: true,
        composed: true,
        shiftKey: ev.shiftKey,
      })
    )
  })
}

/** Puts the focus back on the button a key expanded with, once it is drawn again. */
function focusAgain(root: ShadowRoot) {
  const want = refocus.get(root)
  if (!want) return
  if (performance.now() > want.until) {
    refocus.delete(root)
    return
  }
  if (root.activeElement?.matches("[data-expand-button]")) return
  const b = [...root.querySelectorAll<HTMLElement>(want.selector)].find(
    (n) => n.getClientRects().length > 0
  )
  if (!b) return
  refocus.delete(root)
  b.focus({ preventScroll: true })
}

/** Expand all for a long gap, and a focus ring on the expand buttons: the library hides the one
 * and draws none of the other. Expand all shows in the stacked view only: a split view's gap
 * text runs on past its narrow gutter, under where the button would go, and this layer wins
 * over the library's, so it would show the right side's hidden copy too. Shift takes its place.
 * The icons let a click through to their button: WebKit's hit test otherwise lands in the SVG's
 * `use`, which tools driving the page take for something covering the button. */
const expanderCSS = `
[data-expand-button]:focus-visible {
  outline: 2px solid var(--ring);
  outline-offset: -2px;
}
[data-expand-button] svg {
  pointer-events: none;
}
[data-unified] [data-separator=line-info] [data-separator-wrapper]:has([data-expand-all-button]) {
  grid-template-columns: 34px minmax(0, 1fr) auto;
}
[data-unified] [data-separator=line-info] [data-expand-button][data-expand-all-button] {
  display: flex;
  grid-row: 1 / -1;
  grid-column: -2;
  padding-inline: 1ch;
  border-right: 0;
  border-left: 2px solid var(--diffs-bg);
  white-space: nowrap;
}
@media (pointer: coarse) {
  [data-unified] [data-separator=line-info] [data-separator-wrapper][data-separator-multi-button]:has([data-expand-all-button]) {
    grid-template-columns: 34px 34px minmax(0, 1fr) auto;
  }
}
`

/** The lines a comment is being written on: the last, and the first of a range. */
type Editing = { index: number; start?: number }

export type DiffViewHandle = {
  /** Brings line i of the diff into view. */
  scrollToLine: (i: number) => void
  /** Brings the next file not marked viewed into view, after the one being read. */
  nextUnviewed: () => void
  /** Goes to the next comment, or the previous one, from the one last gone to or the top. */
  nextComment: (dir: 1 | -1) => void
  /** Lists the keys it takes. */
  showKeys: () => void
}

/** What a key pressed in a text field, a terminal, a dialog or a menu is meant for. */
const typing =
  "input, textarea, select, [contenteditable=''], [contenteditable='true'], .xterm, [role='dialog'], [role='alertdialog'], [role='menu']"

/** The first of each file's changed lines, which a key that goes to the file puts in focus. */
function firstChanges(lines: DiffLine[]) {
  const out: Partial<Record<number, number>> = {}
  lines.forEach((l, i) => {
    if (l.line === undefined || out[l.fileNo] !== undefined) return
    if (l.text.startsWith("+") || l.text.startsWith("-")) out[l.fileNo] = i
  })
  return out
}

/** The shadow root a file's lines are drawn in, under the element the view keeps for it. */
function linesRoot(el: HTMLElement) {
  if (el.shadowRoot) return el.shadowRoot
  for (const n of el.querySelectorAll("*"))
    if (n.shadowRoot) return n.shadowRoot
  return undefined
}

/** Which side a drawn line is on: an unchanged line in a split diff's old column is old. */
function drawnSide(n: HTMLElement) {
  const type = n.dataset.lineType ?? ""
  return type.includes("deletion") ||
    (!type.includes("addition") && n.closest("[data-deletions]"))
    ? "deletions"
    : "additions"
}

export type DiffViewProps = {
  diff: string
  comments: LineComment[]
  onComment?: (comments: LineComment[]) => void
  /**
   * Fills its parent's height as the review's one scroll frame: each file's name on it, the
   * file overview beside it once there is room, and no switch of its own, as the review's bar
   * holds it.
   */
  fill?: boolean
  /** What scrolls in above the first file, such as the review's head, when it fills. */
  header?: ReactNode
  /** What scrolls in after the last file, when it fills. */
  after?: ReactNode
  commentLabel?: string
  /** Whether a comment can cover several lines, chosen by dragging over their numbers. */
  ranges?: boolean
  /** Whether it offers stacked or split lines; full-length diffs always do. */
  layouts?: boolean
  /** Where to open: a file by its path, and how far into it, as onPlace reported. */
  place?: DiffPlace
  /** Says where the reader is as they scroll, a moment after they stop. */
  onPlace?: (place: DiffPlace) => void
  /**
   * Offers a Viewed mark on each file, kept for a branch (viewedScope): a viewed file folds to
   * its name, and one whose patch changed since its mark says so and counts as not viewed.
   */
  viewed?: string
  /** How many of the files are viewed, as that changes. */
  onViewed?: (progress: ViewedProgress) => void
  /**
   * Takes the review's keys while it shows: j and k go through the files, n and p through the
   * comments, v marks a file viewed and goes on, c comments on the line in focus, ? lists them.
   */
  keys?: boolean
  /**
   * Fetches a file's versions by the object IDs of the diff's index lines, which lets the
   * reader expand the unchanged lines between hunks. Only a diff whose changed files all name
   * whole IDs offers it.
   */
  loadFile?: LoadFileVersion
  ref?: Ref<DiffViewHandle>
}

/** A diff, windowed and highlighted in workers, with comments under its lines: stacked, or
 * side by side when full-length and asked. */
export default function DiffView({
  diff,
  comments,
  onComment,
  fill,
  header,
  after,
  commentLabel,
  ranges = true,
  layouts = fill,
  place,
  onPlace,
  viewed,
  onViewed,
  keys,
  loadFile,
  ref,
}: DiffViewProps) {
  // The same text keeps the same files: an expanded file is expanded in its file's object,
  // which a new parse of the text would start over.
  const lines = useMemo(() => parseDiff(diff), [diff])
  // A small diff, as in a card, stays a single column.
  const picked = useDiffStyle()
  const style = layouts ? picked : "unified"
  const [editing, setEditing] = useState<Editing>()
  const view = useRef<CodeViewHandle<Note, undefined>>(null)
  // Where the reader is: the file at the top of the view and how far into it. Kept as they
  // scroll, while the view shows; a hidden view's box has no scroll position to read.
  const here = useRef<DiffPlace | undefined>(place)
  const box = useRef<HTMLDivElement>(null)
  // A line far from the view unmounts, and the editor on it: the draft outlives it.
  const draft = useRef<{
    index: number
    start?: number
    text: string
    focused: boolean
  }>(null)
  const { files, notes, footer } = useMemo(() => readPatch(lines), [lines])
  // Before each paint, as a view that is drawn anew starts with the library's own.
  useLayoutEffect(() => {
    const own = view.current?.getInstance()
    if (own) own.config.overscrollSize = drawnAhead
  })
  const primeNear = usePrimedColors(files)
  const patches = useMemo(
    () => patchHashes(lines, files.length),
    [lines, files.length]
  )
  const marks = useViewedFiles(viewed)
  const seen = useMemo(
    () =>
      files.map((f, i): Seen => {
        const m = marks[f.name]
        if (m === undefined) return "unviewed"
        return m === patches[i] ? "viewed" : "changed"
      }),
    [files, marks, patches]
  )
  // Viewed files the reader opened again, which stay marked.
  const [opened, setOpened] = useState<ReadonlySet<string>>(() => new Set())
  const folded = (i: number) =>
    seen[i] === "viewed" && !opened.has(files[i].name)
  const progress = useMemo(
    () => ({
      viewed: seen.filter((s) => s === "viewed").length,
      total: seen.length,
    }),
    [seen]
  )
  useEffect(() => {
    if (viewed) onViewed?.(progress)
  }, [viewed, onViewed, progress])
  const indexes = useMemo(() => {
    const out = new Map<string, number>()
    lines.forEach((l, i) => {
      if (l.line !== undefined) out.set(lineKey(l.fileNo, sideOf(l), l.line), i)
      // A selection may start on an unchanged line's old side.
      if (l.oldLine !== undefined)
        out.set(lineKey(l.fileNo, "deletions", l.oldLine), i)
    })
    return out
  }, [lines])
  // The comments in the diff's order, which n and p go through.
  const ordered = useMemo(
    () => [...comments].sort((a, b) => a.index - b.index),
    [comments]
  )
  const perFile = useMemo(() => {
    const out = new Array<number>(files.length).fill(0)
    for (const c of comments) {
      const f = c.index < lines.length ? lines[c.index].fileNo : -1
      if (f >= 0 && f < out.length) out[f]++
    }
    return out
  }, [comments, lines, files.length])
  const firstChanged = useMemo(() => firstChanges(lines), [lines])
  const [keysOpen, setKeysOpen] = useState(false)

  // An item keeps its version until its annotations move, so the others don't render again.
  const known = useRef(new Map<number, { key: string; version: number }>())
  // CodeView keeps an item's old data while its version stands, so the text has to count too.
  const diffKey = useMemo(() => `${diff.length}-${hash(diff)}`, [diff])
  const items = useMemo(() => {
    const byFile = new Map<number, DiffLineAnnotation<Note>[]>()
    const add = (fileNo: number, a: DiffLineAnnotation<Note>) =>
      byFile.set(fileNo, [...(byFile.get(fileNo) ?? []), a])
    for (const [fileNo, texts] of notes)
      for (const text of texts)
        add(fileNo, {
          side: "additions",
          lineNumber: 0,
          metadata: { text },
        })
    const marked = new Set(comments.map((c) => c.index))
    if (editing !== undefined) marked.add(editing.index)
    for (const i of marked) {
      const l = lines[i]
      if (l.line === undefined) continue
      add(l.fileNo, {
        side: sideOf(l),
        lineNumber: l.line,
        metadata: { comment: i },
      })
    }
    return files.map((fileDiff, fileNo): CodeViewDiffItem<Note> => {
      const annotations = byFile.get(fileNo)
      const collapsed = seen[fileNo] === "viewed" && !opened.has(fileDiff.name)
      // The header's mark is drawn from the item, so a new mark is a new version.
      const key =
        diffKey +
        ":" +
        seen[fileNo] +
        (collapsed ? ":folded:" : ":") +
        (annotations ?? [])
          .map((a) => `${a.side}${a.lineNumber}`)
          .sort()
          .join()
      const was = known.current.get(fileNo)
      const version = !was ? 0 : was.key === key ? was.version : was.version + 1
      known.current.set(fileNo, { key, version })
      return {
        id: String(fileNo),
        type: "diff",
        fileDiff,
        annotations,
        version,
        collapsed,
      }
    })
  }, [diffKey, files, notes, comments, editing, lines, seen, opened])

  useImperativeHandle(ref, () => ({
    scrollToLine: (i) => {
      // A jump as the view shows again goes where it was asked, not back to the place.
      if (!box.current?.offsetHeight) here.current = undefined
      goToLine(i)
    },
    nextUnviewed: () => {
      const at = here.current
        ? files.findIndex((f) => f.name === here.current?.file)
        : -1
      // Above the first file, the first is next; in a file, the one after it.
      const from = here.current && here.current.offset >= 0 ? at : -1
      const i = unviewedAfter(from)
      if (i !== undefined) jumpToFile(i)
    },
    nextComment,
    showKeys: () => setKeysOpen(true),
  }))

  const commentable = !!onComment
  const selectable = commentable && ranges
  /** The lines a selection of line numbers covers, as a comment on them. */
  const rangeOf = (id: string, r: SelectedLineRange): Editing | undefined => {
    const a = indexes.get(lineKey(id, r.side ?? "additions", r.start))
    const b = indexes.get(
      lineKey(id, r.endSide ?? r.side ?? "additions", r.end)
    )
    if (a === undefined || b === undefined) {
      const one = a ?? b
      return one === undefined ? undefined : { index: one }
    }
    const [lo, hi] = a <= b ? [a, b] : [b, a]
    return lo < hi ? { index: hi, start: lo } : { index: hi }
  }
  const open = (e: Editing) => {
    const c = comments.find((x) => x.index === e.index)
    setEditing(
      e.start === undefined && c?.start !== undefined
        ? { ...e, start: c.start }
        : e
    )
  }
  // The rows grow with the text size picked in Settings, as --diffs-line-height does.
  const scale = useTextSize() / 100
  // The loader the view has stays the same while the caller's changes, so the view keeps its
  // layout; it fetches with the caller's latest.
  const loader = useRef(loadFile)
  useEffect(() => {
    loader.current = loadFile
  })
  const expanding = !!loadFile && expandable(files)
  /** Says why a line shown around the patch's took no comment: it isn't one of the diff's. */
  const uncommentable = () => {
    if (expanding)
      toast("Comments go on the diff's own lines", {
        description: "The unchanged lines expanded around them can't take one.",
      })
  }
  const loadDiffFiles = useMemo(
    () => async (f: FileDiffMetadata) => {
      const load = loader.current
      if (!load) throw new Error("This diff can't show more lines.")
      try {
        return await loadVersions(load, f)
      } catch (err) {
        toast.error(`Couldn't show more of ${f.name}`, {
          description: err instanceof Error ? err.message : String(err),
        })
        throw err
      }
    },
    []
  )
  const options = useMemo<CodeViewReactOptions<Note, undefined>>(
    () => ({
      theme: "studio",
      diffStyle: style,
      overflow: "scroll",
      lineDiffType: "word",
      tokenizeMaxLineLength: maxTokenLine,
      maxLineDiffLength: maxTokenLine,
      // The lines between hunks expand from the files' versions, fetched on the first click.
      loadDiffFiles: expanding ? loadDiffFiles : undefined,
      expansionLineCount: expansionLines,
      unsafeCSS: expanding ? expanderCSS + markCSS : markCSS,
      onPostRender: expanding
        ? (node: HTMLElement) => {
            const root = linesRoot(node)
            if (!root) return
            labelExpanders(root)
            keyExpanders(root)
            focusAgain(root)
          }
        : undefined,
      stickyHeaders: true,
      // What the view reserves for what it hasn't drawn yet: rows reserved shorter than they
      // are drawn leave a gap at the bottom of a fast scroll until the real rows come in.
      itemMetrics: diffRowHeights(scale),
      disableFileHeader: !fill,
      enableGutterUtility: commentable,
      // A click on a number, a drag over several or a shift-click selects them, and the
      // comment covers what was selected. The gutter's button only shows on hover: a touch
      // screen taps the number.
      enableLineSelection: selectable,
      onLineSelectionEnd: selectable
        ? (
            range: SelectedLineRange | null,
            { item }: { item: { id: string } }
          ) => {
            const e = range && rangeOf(item.id, range)
            if (e) open(e)
            else if (range) uncommentable()
          }
        : undefined,
      onLineNumberClick:
        commentable && !selectable
          ? (line, { item }) => {
              const side =
                "annotationSide" in line ? line.annotationSide : "additions"
              const i = indexes.get(lineKey(item.id, side, line.lineNumber))
              if (i !== undefined) open({ index: i })
              else uncommentable()
            }
          : undefined,
    }),
    [
      fill,
      style,
      commentable,
      selectable,
      indexes,
      comments,
      scale,
      expanding,
      loadDiffFiles,
    ]
  )

  const set = (i: number, text?: string, start?: number) => {
    const rest = comments.filter((c) => c.index !== i)
    onComment?.(
      text
        ? [
            ...rest,
            start === undefined
              ? { index: i, text }
              : { index: i, text, start },
          ]
        : rest
    )
  }
  const close = () => {
    draft.current = null
    setEditing(undefined)
    view.current?.clearSelectedLines()
  }
  function jumpToFile(fileNo: number) {
    // A folded file opens where it is picked, and keeps its mark.
    if (folded(fileNo)) setOpened((o) => new Set(o).add(files[fileNo].name))
    toItem(fileNo)
  }
  // What waits for the files to change, such as a scroll into a file that is opening.
  const pending = useRef<() => void>(undefined)
  useEffect(() => {
    const then = pending.current
    if (!then) return
    pending.current = undefined
    then()
  }, [items])
  const toItem = (i: number) =>
    view.current?.scrollTo({ type: "item", id: String(i), align: "start" })
  const mark = (fileNo: number, on: boolean) => {
    if (!viewed) return
    const name = files[fileNo].name
    setViewed(viewed, name, on ? patches[fileNo] : undefined)
    setOpened((o) => {
      if (!o.has(name)) return o
      const next = new Set(o)
      next.delete(name)
      return next
    })
    // A file marked from inside it folds with the view at its name, the next file below.
    if (on && here.current?.file === name && here.current.offset > 0)
      pending.current = () => toItem(fileNo)
  }
  const toggleFold = (fileNo: number) => {
    const name = files[fileNo].name
    setOpened((o) => {
      const next = new Set(o)
      if (!next.delete(name)) next.add(name)
      return next
    })
  }
  const overview = fill && files.length > 1

  /** The next file after one that isn't viewed, going round, leaving out skip. */
  function unviewedAfter(from: number, skip?: number) {
    for (let k = 1; k <= files.length; k++) {
      const i = (from + k) % files.length
      if (i !== skip && seen[i] !== "viewed") return i
    }
    return undefined
  }
  // The comment last gone to, the line in focus for c, and the file a key went to: a key
  // pressed again before the view has scrolled there goes on from it.
  const cursor = useRef<number>(undefined)
  const focusLine = useRef<number>(undefined)
  const nav = useRef<{ file: number; at: number }>(undefined)
  const headerHeight = fill ? diffRowHeights(scale).diffHeaderHeight : 0
  /** The file being read and how far into it: less than 0 above the first one. */
  const current = () => {
    const n = nav.current
    if (n && performance.now() - n.at < 800) return { file: n.file, into: 0 }
    const p = here.current
    const i = p ? files.findIndex((f) => f.name === p.file) : -1
    return { file: Math.max(i, 0), into: p ? p.offset : -1 }
  }
  /** The top and bottom of what shows of the lines, under the name of the file at the top. */
  const visible = () => {
    const r = box.current?.getBoundingClientRect()
    return { top: (r?.top ?? 0) + headerHeight, bottom: r?.bottom ?? 0 }
  }
  const drawn = (fileNo: number) => {
    const el = view.current
      ?.getInstance()
      ?.getRenderedItems()
      .find((r) => r.id === String(fileNo))?.element
    return el && linesRoot(el)
  }
  /**
   * How far line i is below the top of what shows, less than 0 above it. A line the view
   * hasn't drawn is far off: above or below by its file, or by the lines drawn of its file.
   */
  const offsetOf = (i: number) => {
    const l = lines[i]
    const at = current().file
    const root = drawn(l.fileNo)
    if (!root || l.line === undefined)
      return l.fileNo >= at ? Infinity : -Infinity
    const rows = [
      ...root.querySelectorAll<HTMLElement>(`[data-line="${l.line}"]`),
    ]
    const row = rows.find((n) =>
      l.removed
        ? n.dataset.lineType?.includes("deletion")
        : drawnSide(n) === "additions"
    )
    if (row) return row.getBoundingClientRect().top - visible().top
    let least = Infinity
    for (const n of root.querySelectorAll<HTMLElement>("[data-line]"))
      least = Math.min(least, Number(n.dataset.line))
    if (least === Infinity) return l.fileNo >= at ? Infinity : -Infinity
    return l.line < least ? -Infinity : Infinity
  }
  const inView = (i: number) => {
    const o = offsetOf(i)
    const { top, bottom } = visible()
    return o >= -4 && o < bottom - top
  }
  /** The first changed line that shows, or else the first line. */
  const firstShown = () => {
    const { top, bottom } = visible()
    let plain: number | undefined
    for (const r of view.current?.getInstance()?.getRenderedItems() ?? []) {
      const root = linesRoot(r.element)
      if (!root) continue
      for (const n of root.querySelectorAll<HTMLElement>("[data-line]")) {
        const y = n.getBoundingClientRect().top
        if (y < top - 1 || y > bottom - 8) continue
        const i = indexes.get(
          lineKey(r.id, drawnSide(n), Number(n.dataset.line))
        )
        if (i === undefined) continue
        const type = n.dataset.lineType ?? ""
        if (type.includes("addition") || type.includes("deletion")) return i
        plain ??= i
      }
    }
    return plain
  }
  /** Brings line i to the middle of the view, opening its file when it is folded. */
  function goToLine(i: number) {
    const l = lines[i]
    if (l.line === undefined) return
    if (comments.some((c) => c.index === i)) cursor.current = i
    focusLine.current = i
    nav.current = undefined
    const go = () =>
      view.current?.scrollTo({
        type: "line",
        id: String(l.fileNo),
        lineNumber: l.line ?? 0,
        side: sideOf(l),
        align: "center",
      })
    if (!folded(l.fileNo)) return go()
    setOpened((o) => new Set(o).add(files[l.fileNo].name))
    pending.current = go
  }
  function nextComment(dir: 1 | -1) {
    const n = ordered.length
    if (!n) return
    const k = ordered.findIndex((c) => c.index === cursor.current)
    let to: number
    if (k >= 0 && inView(ordered[k].index)) to = (k + dir + n) % n
    else {
      // Gone elsewhere since: the first comment below the top, or the last above it.
      const offsets = ordered.map((c) => offsetOf(c.index))
      to = dir > 0 ? offsets.findIndex((o) => o > 4) : -1
      if (dir < 0)
        for (let j = n - 1; j >= 0 && to < 0; j--) if (offsets[j] < -4) to = j
      if (to < 0) to = dir > 0 ? 0 : n - 1
    }
    goToLine(ordered[to].index)
  }
  const goToFile = (i: number) => {
    nav.current = { file: i, at: performance.now() }
    focusLine.current = firstChanged[i]
    toItem(i)
  }
  const stepFile = (dir: 1 | -1) => {
    const { file, into } = current()
    if (dir > 0) {
      if (into < 0) goToFile(0)
      else if (file + 1 < files.length) goToFile(file + 1)
    } else if (into > 8) goToFile(file)
    else if (file > 0) goToFile(file - 1)
  }
  /** Marks the file being read viewed and goes to the next one that isn't. */
  const markAndNext = () => {
    if (!viewed) return
    const { file, into } = current()
    if (into < 0 || seen[file] === "viewed") {
      const to = unviewedAfter(into < 0 ? -1 : file)
      if (to !== undefined) goToFile(to)
      return
    }
    const to = unviewedAfter(file, file)
    mark(file, true)
    if (to === undefined) return
    nav.current = { file: to, at: performance.now() }
    pending.current = () => goToFile(to)
  }
  /** Opens a comment on the line in focus: the one last gone to, or the first that shows. */
  const commentHere = () => {
    if (!onComment) return
    const { file } = current()
    let i = focusLine.current
    const stays =
      i !== undefined &&
      (inView(i) || (lines[i].fileNo === file && folded(file)))
    if (!stays) i = firstShown() ?? firstChanged[file]
    if (i === undefined) return
    const l = lines[i]
    focusLine.current = i
    open({ index: i })
    if (!folded(l.fileNo)) return
    setOpened((o) => new Set(o).add(files[l.fileNo].name))
    pending.current = () => goToLine(i)
  }
  // Ctrl+F looks in the whole diff, of which only the lines near the reader are drawn.
  const findHost: DiffFindHost = {
    lines,
    names: fill ? files.map((f) => f.name) : [],
    drawn: () =>
      (view.current?.getInstance()?.getRenderedItems() ?? []).flatMap((r) => {
        const root = linesRoot(r.element)
        return root ? [{ fileNo: Number(r.id), root }] : []
      }),
    lineOf: (fileNo, row) =>
      indexes.get(lineKey(fileNo, drawnSide(row), Number(row.dataset.line))),
    goToLine,
    goToFile: jumpToFile,
    firstShown,
  }
  const finds = useRef(findHost)
  finds.current = findHost
  const [find] = useState(() => findInDiff(finds))
  useFindView(box, fill ? find : { ...find, fills: false })
  const onKey = useRef<(e: KeyboardEvent) => void>(undefined)
  onKey.current = (e) => {
    if (e.metaKey || e.ctrlKey || e.altKey || e.defaultPrevented) return
    if (e.target instanceof Element && e.target.closest(typing)) return
    // Kept behind another tab, it leaves the keys to what shows.
    if (!box.current?.offsetHeight) return
    const acts: Partial<Record<string, () => void>> = {
      j: () => stepFile(1),
      k: () => stepFile(-1),
      n: () => nextComment(1),
      p: () => nextComment(-1),
      v: markAndNext,
      c: commentHere,
      "?": () => setKeysOpen(true),
    }
    const act = acts[e.key]
    if (!act) return
    e.preventDefault()
    act()
  }
  useEffect(() => {
    if (!keys) return
    const on = (e: KeyboardEvent) => onKey.current?.(e)
    document.addEventListener("keydown", on)
    return () => document.removeEventListener("keydown", on)
  }, [keys])

  const goTo = (p: DiffPlace) => {
    const i = files.findIndex((f) => f.name === p.file)
    if (i < 0) return false
    // An item's offset counts up the page; a place counts down into the file.
    view.current?.scrollTo({
      type: "item",
      id: String(i),
      align: "start",
      offset: -p.offset,
    })
    return true
  }
  // Back where the reader was: once, when the view first has the files.
  const placed = useRef(false)
  useEffect(() => {
    if (placed.current || !place) return
    if (goTo(place)) placed.current = true
  })
  // Hidden behind another tab and shown again, the box starts at the top: back to the place.
  const back = useRef(goTo)
  back.current = goTo
  const hasFiles = files.length > 0
  useEffect(() => {
    const el = box.current
    if (!el) return
    let shown = el.offsetHeight > 0
    const watch = new ResizeObserver(() => {
      const now = el.offsetHeight > 0
      if (now && !shown && here.current) back.current(here.current)
      shown = now
    })
    watch.observe(el)
    return () => watch.disconnect()
  }, [hasFiles])
  const reporting = useRef<number>(undefined)
  useEffect(() => () => window.clearTimeout(reporting.current), [])
  const track = (top: number, viewer: CodeViewInstance<Note, undefined>) => {
    if (!box.current?.offsetHeight || !files.length) return
    // The last file that starts at or above the top of the view.
    let lo = 0
    let hi = files.length - 1
    let at = 0
    while (lo <= hi) {
      const mid = (lo + hi) >> 1
      if ((viewer.getTopForItem(String(mid)) ?? 0) <= top) {
        at = mid
        lo = mid + 1
      } else hi = mid - 1
    }
    // Above the first file, in what scrolls in before it, the offset is less than 0.
    const p = {
      file: files[at].name,
      offset: Math.round(top - (viewer.getTopForItem(String(at)) ?? 0)),
    }
    here.current = p
    primeNear(at)
    if (!onPlace) return
    window.clearTimeout(reporting.current)
    reporting.current = window.setTimeout(() => onPlace(p), 250)
  }

  // Nothing the library reads as a file, such as a diff that is only Studio's notes.
  if (!files.length)
    return fill ? (
      <DiffFrameText header={header} after={after}>
        <pre className="overflow-auto font-mono text-caption">{diff}</pre>
      </DiffFrameText>
    ) : (
      <pre className="overflow-auto rounded-md p-2 font-mono text-caption ring-1 ring-foreground/10">
        {diff}
      </pre>
    )
  return (
    <WorkerPoolContext.Provider value={pool()}>
      <div
        className={cn(
          "@container min-w-0",
          fill && "flex min-h-0 flex-1 flex-col"
        )}
      >
        <div
          className={cn("min-w-0 gap-2", fill ? "flex min-h-0 flex-1" : "grid")}
        >
          {/* Beside the diff once there is room; in a narrow one it scrolls in with the head. */}
          {overview && (
            <FileOverview
              files={files}
              onPick={jumpToFile}
              seen={viewed ? seen : undefined}
              onMark={mark}
              notes={perFile}
              className="hidden w-64 shrink-0 @3xl:grid"
            />
          )}
          <div
            className={cn(
              "min-w-0 gap-1.5",
              fill ? "flex min-h-0 flex-1 flex-col" : "grid content-start"
            )}
          >
            {layouts && !fill && <DiffStyleSwitch />}
            <div
              ref={box}
              className={cn(
                "diff-view min-w-0 overflow-hidden rounded-md ring-1 ring-foreground/10",
                fill && "flex min-h-0 flex-1 flex-col"
              )}
            >
              <CodeView<Note, undefined>
                ref={view}
                items={items}
                onScroll={track}
                className={cn(
                  "overflow-auto",
                  fill ? "min-h-0 flex-1" : "max-h-[60vh]"
                )}
                options={options}
                renderCodeViewHeader={
                  fill && (header || overview)
                    ? () => (
                        <div
                          className={cn(
                            "grid min-w-0 gap-3 p-3 font-sans text-xs whitespace-normal",
                            // The files are beside the diff then.
                            !header && "@3xl:hidden"
                          )}
                        >
                          {header}
                          {overview && (
                            <FileOverview
                              files={files}
                              onPick={jumpToFile}
                              seen={viewed ? seen : undefined}
                              onMark={mark}
                              notes={perFile}
                              className="max-h-40 @3xl:hidden"
                            />
                          )}
                        </div>
                      )
                    : undefined
                }
                renderHeaderMetadata={
                  viewed
                    ? (item) => {
                        const i = Number(item.id)
                        return (
                          <ViewedMark
                            name={files[i].name}
                            seen={seen[i]}
                            folded={folded(i)}
                            onMark={(on) => mark(i, on)}
                            onFold={() => toggleFold(i)}
                          />
                        )
                      }
                    : undefined
                }
                renderGutterUtility={
                  onComment
                    ? (hovered, item) => (
                        <CommentButton
                          hovered={hovered}
                          onPick={(range) => {
                            const e = rangeOf(item.id, range)
                            if (!e) return uncommentable()
                            open(e)
                            // What the comment covers stays marked while it's written.
                            if (selectable)
                              view.current?.setSelectedLines({
                                id: item.id,
                                range,
                              })
                          }}
                          onDrag={
                            selectable
                              ? (range) =>
                                  view.current?.setSelectedLines({
                                    id: item.id,
                                    range,
                                  })
                              : undefined
                          }
                          selection={() => {
                            const sel = selectable
                              ? view.current?.getSelectedLines()
                              : null
                            return sel?.id === item.id ? sel.range : undefined
                          }}
                        />
                      )
                    : undefined
                }
                renderAnnotation={(...[annotation]) => {
                  const note = annotation.metadata
                  if (note.text !== undefined)
                    return (
                      <p className="px-3 py-1.5 font-sans text-xs text-amber-600 dark:text-amber-400">
                        {note.text}
                      </p>
                    )
                  const i = note.comment
                  const comment = comments.find((c) => c.index === i)
                  if (editing?.index === i) {
                    if (
                      draft.current?.index !== i ||
                      draft.current.start !== editing.start
                    )
                      draft.current = {
                        index: i,
                        start: editing.start,
                        text:
                          draft.current?.index === i
                            ? draft.current.text
                            : (comment?.text ?? ""),
                        focused: false,
                      }
                    const d = draft.current
                    const where = commentWhere(lines, {
                      index: i,
                      start: d.start,
                      text: "",
                    })
                    return (
                      <CommentEditor
                        where={where}
                        initial={d.text}
                        focus={!d.focused}
                        onFocused={() => (d.focused = true)}
                        onChange={(text) => (d.text = text)}
                        onSave={(text) => {
                          set(i, text.trim(), d.start)
                          close()
                        }}
                        onCancel={close}
                      />
                    )
                  }
                  if (!comment) return null
                  const where = commentWhere(lines, comment)
                  const l = lines[i]
                  const nth = ordered.findIndex((c) => c.index === i) + 1
                  return (
                    <div
                      role="note"
                      aria-label={`Comment on ${where}`}
                      className="mx-2 my-1 flex items-start gap-2 rounded-md bg-background px-2 py-1.5 font-sans text-xs whitespace-normal ring-1 ring-foreground/10"
                    >
                      <ChatCircleTextIcon className="mt-0.5 shrink-0 text-muted-foreground" />
                      <button
                        type="button"
                        className="min-w-0 flex-1 text-left"
                        title="Edit the comment"
                        onClick={() => open({ index: i, start: comment.start })}
                      >
                        {(commentLabel ||
                          comment.start !== undefined ||
                          ordered.length > 1) && (
                          <span className="block text-caption text-muted-foreground">
                            {[
                              commentLabel,
                              comment.start !== undefined
                                ? `lines ${lines[comment.start]?.line}–${l.line}`
                                : `line ${l.line}`,
                              ordered.length > 1
                                ? `${nth} of ${ordered.length}`
                                : undefined,
                            ]
                              .filter(Boolean)
                              .join(" · ")}
                          </span>
                        )}
                        {comment.text}
                      </button>
                      {onComment && (
                        <Button
                          size="icon-xs"
                          variant="ghost"
                          aria-label="Remove the comment"
                          onClick={() => set(i)}
                        >
                          <XIcon />
                        </Button>
                      )}
                    </div>
                  )
                }}
                renderCodeViewFooter={
                  footer.length || (fill && after)
                    ? () => (
                        <div className="grid min-w-0 gap-3 font-sans text-xs whitespace-normal">
                          {footer.length > 0 && (
                            <div className="px-3 py-1.5 text-amber-600 dark:text-amber-400">
                              {footer.map((text) => (
                                <p key={text}>{text}</p>
                              ))}
                            </div>
                          )}
                          {fill && after && <div className="p-3">{after}</div>}
                        </div>
                      )
                    : undefined
                }
              />
            </div>
          </div>
        </div>
      </div>
      {keys && (
        <Dialog open={keysOpen} onOpenChange={setKeysOpen}>
          <DialogContent className="sm:max-w-sm">
            <DialogHeader>
              <DialogTitle>Keys in a review</DialogTitle>
              <DialogDescription>
                While the diff shows and you aren't typing.
              </DialogDescription>
            </DialogHeader>
            <dl className="grid grid-cols-[auto_1fr] items-baseline gap-x-4 gap-y-2 text-xs">
              {reviewKeys
                .filter((k) => !k.comments || commentable)
                .filter((k) => k.keys[0] !== "v" || !!viewed)
                .map((k) => (
                  <Fragment key={k.keys[0]}>
                    <dt className="flex gap-1">
                      {k.keys.map((key) => (
                        <Kbd key={key}>{key}</Kbd>
                      ))}
                    </dt>
                    <dd>{k.does}</dd>
                  </Fragment>
                ))}
            </dl>
          </DialogContent>
        </Dialog>
      )}
    </WorkerPoolContext.Provider>
  )
}

/** The diff's files with what happened to each and their lines, jumping to one on a click. */
function FileOverview({
  files,
  onPick,
  seen,
  onMark,
  notes,
  className,
}: {
  files: FileDiffMetadata[]
  onPick: (fileNo: number) => void
  /** Each file's viewed mark, when the diff offers them. */
  seen?: Seen[]
  onMark?: (fileNo: number, on: boolean) => void
  /** How many comments each file has. */
  notes?: number[]
  className?: string
}) {
  const all = files.map(counts)
  const added = all.reduce((n, c) => n + c.added, 0)
  const removed = all.reduce((n, c) => n + c.removed, 0)
  return (
    <nav
      aria-label="Files in the diff"
      className={cn(
        "grid min-w-0 content-start overflow-auto rounded-md py-1 ring-1 ring-foreground/10",
        className
      )}
    >
      <p className="flex h-6 items-center gap-2 px-2.5 section-label text-muted-foreground">
        Files
        <span className="ml-auto font-mono text-caption tracking-normal normal-case">
          {files.length} ·{" "}
          <span className="text-emerald-600 dark:text-emerald-400">
            +{added}
          </span>{" "}
          <span className="text-destructive">−{removed}</span>
        </span>
      </p>
      <ul className="grid min-w-0">
        {files.map((f, i) => {
          const [mark, label] = changeLabels[f.type]
          const dir = f.name.includes("/")
            ? f.name.slice(0, f.name.lastIndexOf("/") + 1)
            : ""
          const base = f.name.slice(dir.length)
          return (
            <li
              key={i}
              className={cn(
                "flex min-w-0 items-center hover:bg-muted",
                seen && "pl-2.5"
              )}
            >
              {seen && (
                <Checkbox
                  aria-label={`Viewed ${f.name}`}
                  checked={seen[i] === "viewed"}
                  onCheckedChange={(on) => onMark?.(i, on)}
                  className="size-3.5"
                />
              )}
              <button
                type="button"
                title={f.prevName ? `${f.prevName} → ${f.name}` : f.name}
                className={cn(
                  "flex min-h-6 w-full min-w-0 items-center gap-2 px-2.5 py-0.5 text-left focus-visible:bg-muted focus-visible:outline-none",
                  seen?.[i] === "viewed" && "opacity-60"
                )}
                onClick={() => onPick(i)}
              >
                <span
                  aria-label={label}
                  className={cn(
                    "w-3 shrink-0 text-center font-mono text-caption font-semibold",
                    changeColors[f.type]
                  )}
                >
                  {mark}
                </span>
                <span
                  className="min-w-0 flex-1 truncate font-mono text-caption"
                  dir="rtl"
                >
                  {/* Right-to-left keeps the file name visible when a long path is cut. */}
                  <bdi>
                    <span className="text-muted-foreground">{dir}</span>
                    {base}
                  </bdi>
                </span>
                {!!notes?.[i] && (
                  <span
                    title={plural(notes[i], "comment")}
                    className="flex shrink-0 items-center gap-0.5 font-mono text-caption text-muted-foreground"
                  >
                    <ChatCircleTextIcon aria-hidden className="size-3" />
                    <span aria-hidden>{notes[i]}</span>
                    <span className="sr-only">
                      {plural(notes[i], "comment")}
                    </span>
                  </span>
                )}
                {seen?.[i] === "changed" && (
                  <span
                    title="Changed since you viewed it"
                    className="size-1.5 shrink-0 rounded-full bg-amber-500"
                  >
                    <span className="sr-only">Changed since you viewed it</span>
                  </span>
                )}
                <span className="shrink-0 font-mono text-caption">
                  {all[i].added > 0 && (
                    <span className="text-emerald-600 dark:text-emerald-400">
                      +{all[i].added}
                    </span>
                  )}{" "}
                  {all[i].removed > 0 && (
                    <span className="text-destructive">−{all[i].removed}</span>
                  )}
                </span>
              </button>
            </li>
          )
        })}
      </ul>
    </nav>
  )
}

/** A file header's Viewed mark, and the way to open a viewed file again without unmarking it. */
function ViewedMark({
  name,
  seen,
  folded,
  onMark,
  onFold,
}: {
  name: string
  seen: Seen
  folded: boolean
  onMark: (on: boolean) => void
  onFold: () => void
}) {
  return (
    <span
      data-testid="viewed-mark"
      className="flex items-center gap-3 font-sans text-xs whitespace-nowrap text-muted-foreground"
    >
      {seen === "changed" && (
        <span className="text-amber-600 dark:text-amber-400">
          <span className="@lg:hidden">Changed</span>
          <span className="hidden @lg:inline">Changed since you viewed it</span>
        </span>
      )}
      {seen === "viewed" && (
        <button
          type="button"
          className="hover:text-foreground"
          aria-label={`${folded ? "Show" : "Fold"} ${name}`}
          onClick={onFold}
        >
          {folded ? "Show" : "Fold"}
        </button>
      )}
      <label className="flex cursor-pointer items-center gap-1.5 hover:text-foreground">
        <Checkbox
          aria-label={`Viewed ${name}`}
          checked={seen === "viewed"}
          onCheckedChange={onMark}
          className="size-3.5"
        />
        Viewed
      </label>
    </span>
  )
}

type Hovered = () =>
  { lineNumber: number; side?: unknown; annotationSide?: unknown } | undefined

const pointOf = (h: NonNullable<ReturnType<Hovered>>) => ({
  line: h.lineNumber,
  side:
    h.side === "deletions" ? ("deletions" as const) : ("additions" as const),
})

/**
 * The line under a point of a file's diff, which draws its lines in a shadow root: the
 * library's hovered line stays put while the pointer is over this button.
 */
function lineAt(x: number, y: number, inside: HTMLElement) {
  let host = inside.parentElement
  while (host && !host.shadowRoot) host = host.parentElement
  const hit = host?.shadowRoot
    ?.elementsFromPoint(x, y)
    .find(
      (n): n is HTMLElement =>
        n instanceof HTMLElement &&
        n.dataset.lineIndex !== undefined &&
        (n.dataset.columnNumber ?? n.dataset.line) !== undefined
    )
  if (!hit) return undefined
  return {
    line: Number(hit.dataset.columnNumber ?? hit.dataset.line),
    // An unchanged line in a split diff's old column is on the old side.
    side:
      hit.dataset.lineType?.includes("deletion") ||
      (!hit.dataset.lineType?.includes("addition") &&
        hit.closest("[data-deletions]"))
        ? ("deletions" as const)
        : ("additions" as const),
  }
}

/**
 * The button at the start of the hovered line. A click comments on the line, or on the
 * selection it is on; pressing it and dragging over more lines comments on all of them.
 */
function CommentButton({
  hovered,
  onPick,
  onDrag,
  selection,
}: {
  hovered: Hovered
  onPick: (range: SelectedLineRange) => void
  onDrag?: (range: SelectedLineRange) => void
  selection: () => SelectedLineRange | undefined
}) {
  const range = (
    a: ReturnType<typeof pointOf>,
    b: ReturnType<typeof pointOf>
  ): SelectedLineRange => ({
    start: a.line,
    side: a.side,
    end: b.line,
    endSide: b.side,
  })
  /** A click on a line of the selection takes the selection. */
  const pick = (at: ReturnType<typeof pointOf>, moved: boolean) => {
    const sel = selection()
    if (!moved && sel) {
      const lo = Math.min(sel.start, sel.end)
      const hi = Math.max(sel.start, sel.end)
      if (at.line >= lo && at.line <= hi) return onPick(sel)
    }
    onPick(range(at, at))
  }
  return (
    <button
      type="button"
      aria-label="Comment on this line"
      title="Comment on this line, or drag over several"
      className="relative z-10 grid size-4 touch-none place-items-center rounded-sm bg-primary text-primary-foreground"
      onPointerDown={(e) => {
        const h = hovered()
        if (e.button !== 0 || !h || !onDrag) return
        e.preventDefault()
        const at = pointOf(h)
        // Shift extends the selection to here, as on a line's number.
        const sel = selection()
        if (e.shiftKey && sel) {
          onPick({ ...sel, end: at.line, endSide: at.side })
          return
        }
        const anchor = at
        let last = anchor
        const button = e.currentTarget
        const move = (ev: PointerEvent) => {
          const now = lineAt(ev.clientX, ev.clientY, button)
          if (!now) return
          last = now
          if (last.line !== anchor.line || last.side !== anchor.side)
            onDrag(range(anchor, last))
        }
        const up = (ev: PointerEvent) => {
          last = lineAt(ev.clientX, ev.clientY, button) ?? last
          document.removeEventListener("pointermove", move)
          document.removeEventListener("pointerup", up)
          const moved = last.line !== anchor.line || last.side !== anchor.side
          if (moved) onPick(range(anchor, last))
          else pick(anchor, false)
        }
        document.addEventListener("pointermove", move)
        document.addEventListener("pointerup", up)
      }}
      onClick={(e) => {
        // A pointer's press was handled above; this is the keyboard, or no dragging.
        if (e.detail !== 0 && onDrag) return
        const h = hovered()
        if (h) pick(pointOf(h), false)
      }}
    >
      <ChatCircleTextIcon className="size-3" />
    </button>
  )
}

/** The editor of one line's comment, holding its draft so typing renders only itself. */
function CommentEditor({
  where,
  initial,
  focus,
  onFocused,
  onChange,
  onSave,
  onCancel,
}: {
  where: string
  initial: string
  focus: boolean
  onFocused: () => void
  onChange: (text: string) => void
  onSave: (text: string) => void
  onCancel: () => void
}) {
  const [draft, setDraft] = useState(initial)
  return (
    <div className="mx-2 my-1 grid gap-1.5 rounded-md bg-background p-2 font-sans whitespace-normal ring-1 ring-foreground/10">
      <textarea
        aria-label={`Comment on ${where}`}
        autoFocus={focus}
        onFocus={onFocused}
        rows={2}
        maxLength={2000}
        value={draft}
        onChange={(e) => {
          setDraft(e.target.value)
          onChange(e.target.value)
        }}
        onKeyDown={(e) => {
          if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) onSave(draft)
          if (e.key === "Escape") onCancel()
        }}
        className={textareaClass}
      />
      <div className="flex justify-end gap-1.5">
        <Button size="xs" variant="ghost" onClick={onCancel}>
          Cancel
        </Button>
        <Button size="xs" onClick={() => onSave(draft)}>
          Save comment
        </Button>
      </div>
    </div>
  )
}
