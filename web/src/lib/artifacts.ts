import {
  BracketsCurlyIcon,
  FileHtmlIcon,
  FileSvgIcon,
  ImageIcon,
  NotepadIcon,
  TableIcon,
  type Icon,
} from "@phosphor-icons/react"
import type { components } from "@/lib/api/schema.gen"
import { diffSequences } from "@/lib/myers"

/**
 * Artifacts (docs/design/studio-repository.md#artifacts): the pages, markdown, SVG, pictures,
 * tables and JSON a teammate writes in its Studio repository, each commit that changes one a
 * version. The API lists them; this file has what the viewer, the panel and the chat's cards
 * share.
 */
export type Artifact = components["schemas"]["Artifact"]
export type ArtifactVersion = components["schemas"]["ArtifactVersion"]
export type ArtifactFile = components["schemas"]["ArtifactFile"]
export type ArtifactKind = Artifact["kind"]

export const kindMeta: Record<
  ArtifactKind,
  { label: string; icon: Icon; tile: string }
> = {
  html: {
    label: "Page",
    icon: FileHtmlIcon,
    tile: "bg-orange-500/12 text-orange-700 dark:text-orange-300",
  },
  markdown: {
    label: "Markdown",
    icon: NotepadIcon,
    tile: "bg-teal-500/12 text-teal-700 dark:text-teal-300",
  },
  svg: {
    label: "SVG",
    icon: FileSvgIcon,
    tile: "bg-sky-500/12 text-sky-700 dark:text-sky-300",
  },
  image: {
    label: "Picture",
    icon: ImageIcon,
    tile: "bg-fuchsia-500/12 text-fuchsia-700 dark:text-fuchsia-300",
  },
  table: {
    label: "Table",
    icon: TableIcon,
    tile: "bg-violet-500/12 text-violet-700 dark:text-violet-300",
  },
  json: {
    label: "JSON",
    icon: BracketsCurlyIcon,
    tile: "bg-amber-500/12 text-amber-700 dark:text-amber-300",
  },
}

const kindsByExt: Record<string, ArtifactKind> = {
  html: "html",
  htm: "html",
  md: "markdown",
  markdown: "markdown",
  svg: "svg",
  png: "image",
  jpg: "image",
  jpeg: "image",
  gif: "image",
  webp: "image",
  csv: "table",
  tsv: "table",
  json: "json",
}

/** How Studio shows a file, by its extension: an artifact kind, or none. */
export function fileKind(path: string): ArtifactKind | undefined {
  return kindsByExt[path.split(".").at(-1)?.toLowerCase() ?? ""]
}

/** Kinds shown in a sandboxed frame. */
export const framed = (kind: ArtifactKind) => kind === "html" || kind === "svg"

/** A version's short name, as "v3": the third commit that changed the file. */
export function versionName(v: ArtifactVersion) {
  return `v${v.n}`
}

/** What a version changed, as "new" or "+18 −3". */
export function versionChange(v: ArtifactVersion) {
  if (v.new) return "new"
  if (!v.counted) return ""
  return `+${v.added} −${v.deleted}`
}

/**
 * The frame's address for a file: what look Studio is in goes along, so the page's
 * theme.v1.css follows it.
 */
export function frameSrc(
  src: string,
  theme: "light" | "dark",
  style: "pixel" | "quiet"
) {
  return `${src}?theme=${theme}&style=${style}`
}

export function downloadURL(
  env: string,
  teammate: string,
  path: string,
  ref?: string
) {
  const q = new URLSearchParams({ path })
  if (ref) q.set("ref", ref)
  return `/api/environments/${encodeURIComponent(env)}/teammates/${encodeURIComponent(teammate)}/artifact/download?${q}`
}

/**
 * A path of the repository from a link of a file in folder from's: undefined for one that leaves
 * the repository.
 */
export function joinPath(from: string, target: string): string | undefined {
  const parts = from.split("/").slice(0, -1)
  for (const p of target.split("/")) {
    if (p === "" || p === ".") continue
    if (p === "..") {
      if (!parts.length) return undefined
      parts.pop()
    } else parts.push(p)
  }
  return parts.join("/") || undefined
}

/** Reads CSV (or TSV with tabs) as rows of cells: quotes, doubled quotes and line breaks in quotes. */
export function parseCSV(text: string, tab = false): string[][] {
  const sep = tab ? "\t" : ","
  const rows: string[][] = []
  let row: string[] = []
  let cell = ""
  let quoted = false
  for (let i = 0; i < text.length; i++) {
    const c = text[i]
    if (quoted) {
      if (c === '"') {
        if (text[i + 1] === '"') {
          cell += '"'
          i++
        } else quoted = false
      } else cell += c
    } else if (c === '"' && cell === "") quoted = true
    else if (c === sep) {
      row.push(cell)
      cell = ""
    } else if (c === "\n" || c === "\r") {
      if (c === "\r" && text[i + 1] === "\n") i++
      row.push(cell)
      rows.push(row)
      row = []
      cell = ""
    } else cell += c
  }
  if (cell !== "" || row.length) {
    row.push(cell)
    rows.push(row)
  }
  return rows
}

export type WordPart = { op: "+" | "-" | " "; text: string }

/** A word diff of two texts: words and the space after them, as removed, added or kept. */
export function diffWords(a: string, b: string): WordPart[] {
  const words = (t: string) => t.match(/\s+|[^\s]+/g) ?? []
  const edits = diffSequences(words(a), words(b), 4000)
  const out: WordPart[] = []
  for (const e of edits) {
    const last = out.at(-1)
    if (last && last.op === e.op) last.text += e.text
    else out.push({ op: e.op, text: e.text })
  }
  return out
}

export type RowDiff =
  | { op: " " | "+" | "-"; cells: string[] }
  | { op: "~"; cells: string[]; old: string[] }

/**
 * Two tables by row and cell: rows matched by their first cell when it is unique in both (a key
 * column), else by position. A row in both whose cells differ is changed, with its old cells.
 */
export function diffTables(a: string[][], b: string[][]): RowDiff[] {
  const key = (rows: string[][]) => {
    const seen = new Map<string, number>()
    rows.forEach((r) => seen.set(r[0] ?? "", (seen.get(r[0] ?? "") ?? 0) + 1))
    return [...seen.values()].every((n) => n === 1)
  }
  const same = (x: string[], y: string[]) =>
    x.length === y.length && x.every((c, i) => c === y[i])
  const out: RowDiff[] = []
  if (key(a) && key(b)) {
    const old = new Map(a.map((r) => [r[0] ?? "", r]))
    const kept = new Set<string>()
    for (const r of b) {
      const o = old.get(r[0] ?? "")
      if (!o) out.push({ op: "+", cells: r })
      else {
        kept.add(r[0] ?? "")
        out.push(
          same(o, r) ? { op: " ", cells: r } : { op: "~", cells: r, old: o }
        )
      }
    }
    // Removed rows go after the row they followed.
    a.forEach((r, i) => {
      if (kept.has(r[0] ?? "")) return
      const before = a[i - 1]?.[0]
      const at = out.findIndex((d) => d.cells[0] === before && d.op !== "-")
      out.splice(at + 1, 0, { op: "-", cells: r })
    })
    return out
  }
  const n = Math.max(a.length, b.length)
  for (let i = 0; i < n; i++) {
    if (i >= a.length) out.push({ op: "+", cells: b[i] })
    else if (i >= b.length) out.push({ op: "-", cells: a[i] })
    else
      out.push(
        same(a[i], b[i])
          ? { op: " ", cells: b[i] }
          : { op: "~", cells: b[i], old: a[i] }
      )
  }
  return out
}

/**
 * What Studio's frame asks of the page it shows, as the iframe's csp attribute (CSP Embedded
 * Enforcement, in Chromium): the address's own policy (artifacts.FramePolicy) without what the
 * attribute can't carry. A page that moves the frame to an address that doesn't agree to it
 * isn't loaded.
 */
export function framePolicy(origin: string, base: string) {
  const own = origin + base
  const files = `${own} ${origin}/_studio/`
  return (
    `default-src 'none'; script-src ${files} 'unsafe-inline'; style-src ${files} 'unsafe-inline'; ` +
    `img-src ${files} data: blob:; font-src ${files} data:; media-src ${files} data: blob:; ` +
    `connect-src ${own}; form-action 'none'; base-uri 'none'`
  )
}

/** The addresses a link out of an artifact may open, after asking: web and mail. */
export function linkOut(url: string): string | undefined {
  try {
    const u = new URL(url)
    return ["http:", "https:", "mailto:"].includes(u.protocol)
      ? u.href
      : undefined
  } catch {
    return undefined
  }
}
