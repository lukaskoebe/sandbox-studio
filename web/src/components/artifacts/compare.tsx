import { useMemo, useState, type ReactNode } from "react"
import { Diff } from "@/components/chat/tool-call-card"
import {
  ArtifactFrame,
  useArtifactFile,
  useRepoText,
} from "@/components/artifacts/viewer"
import { Spinner } from "@/components/ui/spinner"
import {
  diffTables,
  diffWords,
  framed,
  parseCSV,
  versionChange,
  versionName,
  type ArtifactKind,
  type ArtifactVersion,
} from "@/lib/artifacts"
import { cn } from "@/lib/utils"

/**
 * Two versions of an artifact: pages, SVG and pictures side by side (one at a time, flipped, on a
 * narrow screen), markdown as a word diff, a table by row and cell, JSON and source as a line
 * diff. The source diff is always one click away.
 */
export function ArtifactCompare({
  env,
  teammate,
  path,
  kind,
  older,
  newer,
  source,
}: {
  env: string
  teammate: string
  path: string
  kind: ArtifactKind
  older: ArtifactVersion
  newer: ArtifactVersion
  source: boolean
}) {
  const sideBySide = !source && (framed(kind) || kind === "image")
  if (sideBySide)
    return (
      <SideBySide
        env={env}
        teammate={teammate}
        path={path}
        older={older}
        newer={newer}
      />
    )
  return (
    <TextCompare
      env={env}
      teammate={teammate}
      path={path}
      kind={source ? undefined : kind}
      older={older}
      newer={newer}
    />
  )
}

function VersionLabel({
  v,
  className,
}: {
  v: ArtifactVersion
  className?: string
}) {
  return (
    <p
      className={cn(
        "flex min-w-0 items-baseline gap-1.5 truncate font-mono text-meta text-muted-foreground",
        className
      )}
      title={`${v.subject}\n${v.hash}`}
    >
      <span className="font-semibold text-foreground">{versionName(v)}</span>·
      <span>{v.hash.slice(0, 7)}</span>·
      <span className="min-w-0 truncate font-sans">{v.subject}</span>
      {versionChange(v) && !v.new && (
        <span className="ml-auto shrink-0">{versionChange(v)}</span>
      )}
    </p>
  )
}

function SideBySide({
  env,
  teammate,
  path,
  older,
  newer,
}: {
  env: string
  teammate: string
  path: string
  older: ArtifactVersion
  newer: ArtifactVersion
}) {
  const [shown, setShown] = useState<"older" | "newer">("newer")
  const pane = (v: ArtifactVersion, which: "older" | "newer") => (
    <section
      aria-label={versionName(v)}
      className={cn(
        "flex min-h-0 min-w-0 flex-1 flex-col gap-1",
        shown !== which && "@max-[44rem]:hidden"
      )}
    >
      <VersionLabel v={v} />
      <Pane env={env} teammate={teammate} path={path} v={v} />
    </section>
  )
  return (
    <div className="@container flex min-h-0 flex-1 flex-col gap-2 p-3">
      {/* A narrow screen shows one version at a time and flips between them. */}
      <div
        role="group"
        aria-label="Version shown"
        className="hidden items-center gap-1 @max-[44rem]:flex"
      >
        {(["older", "newer"] as const).map((w) => {
          const v = w === "older" ? older : newer
          return (
            <button
              key={w}
              type="button"
              aria-pressed={shown === w}
              onClick={() => setShown(w)}
              className={cn(
                "rounded-md border px-2 py-0.5 font-mono text-xs",
                shown === w && "border-primary bg-primary/10 font-semibold"
              )}
            >
              {versionName(v)} · {v.hash.slice(0, 7)}
            </button>
          )
        })}
        <span className="text-caption text-muted-foreground">tap to flip</span>
      </div>
      <div className="flex min-h-0 flex-1 gap-3">
        {pane(older, "older")}
        {pane(newer, "newer")}
      </div>
    </div>
  )
}

function Pane({
  env,
  teammate,
  path,
  v,
}: {
  env: string
  teammate: string
  path: string
  v: ArtifactVersion
}) {
  const file = useArtifactFile(env, teammate, path, v.hash)
  if (!file.data)
    return (
      <div className="grid flex-1 place-items-center rounded-md border">
        <Spinner />
      </div>
    )
  return file.data.kind === "image" ? (
    <div className="grid flex-1 place-items-center rounded-md border p-2">
      <img
        src={file.data.src}
        alt={versionName(v)}
        className="max-h-full max-w-full"
      />
    </div>
  ) : (
    <ArtifactFrame
      src={file.data.src}
      base={file.data.base}
      html={file.data.kind === "html"}
      title={`${file.data.title}, ${versionName(v)}`}
      className="min-h-[24rem] flex-1 rounded-md border"
    />
  )
}

function TextCompare({
  env,
  teammate,
  path,
  kind,
  older,
  newer,
}: {
  env: string
  teammate: string
  path: string
  /** How to compare; undefined for the source diff. */
  kind?: ArtifactKind
  older: ArtifactVersion
  newer: ArtifactVersion
}) {
  const a = useRepoText(env, teammate, path, older.hash)
  const b = useRepoText(env, teammate, path, newer.hash)
  if (!a.data || !b.data)
    return (
      <p className="flex items-center gap-2 p-3 text-xs text-muted-foreground">
        <Spinner /> Reading both versions…
      </p>
    )
  const oldText = a.data.text ?? ""
  const newText = b.data.text ?? ""
  let body: ReactNode
  if (kind === "markdown") body = <WordDiff a={oldText} b={newText} />
  else if (kind === "table")
    body = (
      <TableDiff
        a={oldText}
        b={newText}
        tab={path.toLowerCase().endsWith(".tsv")}
      />
    )
  else body = <Diff path={path} oldText={oldText} newText={newText} />
  return (
    <div className="grid min-w-0 content-start gap-2 p-3">
      <div className="grid gap-0.5">
        <VersionLabel v={older} />
        <VersionLabel v={newer} />
      </div>
      {body}
    </div>
  )
}

function WordDiff({ a, b }: { a: string; b: string }) {
  const parts = useMemo(() => diffWords(a, b), [a, b])
  const added = parts.filter((p) => p.op === "+").length
  const removed = parts.filter((p) => p.op === "-").length
  return (
    <section aria-label="Word changes" className="grid gap-1">
      <p className="text-caption text-muted-foreground">
        {added + removed === 0
          ? "The text is the same."
          : `${added} ${added === 1 ? "passage" : "passages"} added, ${removed} removed`}
      </p>
      <div className="rounded-md border px-4 py-3 text-sm/relaxed whitespace-pre-wrap">
        {parts.map((p, i) =>
          p.op === " " ? (
            <span key={i}>{p.text}</span>
          ) : p.op === "+" ? (
            <ins
              key={i}
              className="bg-emerald-500/15 text-emerald-900 no-underline dark:text-emerald-200"
            >
              {p.text}
            </ins>
          ) : (
            <del
              key={i}
              className="bg-destructive/10 text-destructive decoration-destructive/60"
            >
              {p.text}
            </del>
          )
        )}
      </div>
    </section>
  )
}

function TableDiff({ a, b, tab }: { a: string; b: string; tab: boolean }) {
  const { head, rows } = useMemo(() => {
    const [ha = [], ...ra] = parseCSV(a, tab)
    const [hb = [], ...rb] = parseCSV(b, tab)
    return { head: hb.length ? hb : ha, rows: diffTables(ra, rb) }
  }, [a, b, tab])
  const changed = rows.filter((r) => r.op !== " ").length
  return (
    <section aria-label="Table changes" className="grid gap-1">
      <p className="text-caption text-muted-foreground">
        {changed === 0
          ? "The rows are the same."
          : `${changed} ${changed === 1 ? "row" : "rows"} changed: ${rows.filter((r) => r.op === "+").length} added, ${rows.filter((r) => r.op === "-").length} removed, ${rows.filter((r) => r.op === "~").length} edited`}
      </p>
      <div className="min-w-0 overflow-auto rounded-md border">
        <table className="w-full border-collapse text-xs tabular-nums">
          <thead>
            <tr>
              <th className="w-6 border-b" />
              {head.map((h, i) => (
                <th
                  key={i}
                  className="border-b px-3 py-1.5 text-left font-medium text-muted-foreground"
                >
                  {h}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {rows.map((r, i) => (
              <tr
                key={i}
                data-change={r.op}
                className={cn(
                  r.op === "+" && "bg-emerald-500/10",
                  r.op === "-" &&
                    "bg-destructive/10 text-muted-foreground line-through"
                )}
              >
                <td className="border-b px-1.5 text-center font-mono text-muted-foreground">
                  {r.op === "~" ? "±" : r.op.trim()}
                </td>
                {head.map((_, j) => {
                  const edited = r.op === "~" && r.old[j] !== r.cells[j]
                  return (
                    <td
                      key={j}
                      className={cn(
                        "border-b px-3 py-1 align-top",
                        edited && "bg-amber-500/15"
                      )}
                      title={edited ? `was ${r.old[j] ?? "empty"}` : undefined}
                    >
                      {edited && (
                        <del className="mr-1 text-muted-foreground">
                          {r.old[j]}
                        </del>
                      )}
                      {r.cells[j]}
                    </td>
                  )
                })}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </section>
  )
}
