import { useEffect, useRef, useState } from "react"
import { CaretRightIcon } from "@phosphor-icons/react"
import { KindTile, WipMark } from "@/components/artifacts/panel"
import { SandboxFrame } from "@/components/artifacts/frame"
import { useArtifactFile } from "@/components/artifacts/viewer"
import { Button } from "@/components/ui/button"
import {
  framed,
  kindMeta,
  versionChange,
  versionName,
  type Artifact,
  type ArtifactVersion,
} from "@/lib/artifacts"
import { cn } from "@/lib/utils"

/**
 * The artifacts a turn's push (or end-of-turn rescue) added or changed, under the turn: each a
 * card with its kind, title, path and version, and Open. A page, an SVG or a picture shows a
 * live preview: the artifact itself, scaled, in the same sandbox, loaded when the card scrolls
 * into view, never clickable. The thread never runs an artifact any other way.
 */
export function ArtifactCards({
  env,
  teammate,
  turnId,
  artifacts,
  onOpen,
}: {
  env: string
  teammate: string
  turnId: string
  artifacts: Artifact[]
  onOpen?: (path: string, version: string) => void
}) {
  const made = artifacts.flatMap((a) => {
    const v = a.versions.find((x) => x.turn === turnId)
    return v ? [{ a, v }] : []
  })
  if (!made.length) return null
  return (
    <div className="grid gap-2">
      {made.map(({ a, v }) => (
        <ArtifactCard
          key={a.path}
          env={env}
          teammate={teammate}
          artifact={a}
          version={v}
          onOpen={onOpen}
        />
      ))}
    </div>
  )
}

function ArtifactCard({
  env,
  teammate,
  artifact: a,
  version: v,
  onOpen,
}: {
  env: string
  teammate: string
  artifact: Artifact
  version: ArtifactVersion
  onOpen?: (path: string, version: string) => void
}) {
  const previewed = framed(a.kind) || a.kind === "image"
  const change = versionChange(v)
  const name = a.path.split("/").at(-1)
  return (
    <article
      aria-label={`${kindMeta[a.kind].label}: ${a.title}`}
      className="grid max-w-xl overflow-hidden rounded-md border bg-card"
    >
      {previewed && (
        <LivePreview
          env={env}
          teammate={teammate}
          path={a.path}
          commit={v.hash}
          kind={a.kind}
          title={a.title}
        />
      )}
      <div
        className={cn(
          "flex min-w-0 items-center gap-3 px-3 py-2",
          previewed && "border-t"
        )}
      >
        <KindTile kind={a.kind} />
        <div className="grid min-w-0 flex-1 gap-0.5">
          <span className="truncate text-xs font-semibold">{a.title}</span>
          <span className="flex min-w-0 items-center gap-1.5 text-meta text-muted-foreground">
            <span>{kindMeta[a.kind].label}</span>·
            <span className="truncate font-mono" title={a.path}>
              {name}
            </span>
            ·
            {v.new ? (
              <span className="rounded-sm bg-emerald-500/15 px-1 font-mono text-emerald-700 dark:text-emerald-300">
                new
              </span>
            ) : (
              <span className="shrink-0 font-mono">
                {versionName(v)}
                {change && ` · ${change}`}
              </span>
            )}
            {v.branch && <WipMark />}
          </span>
        </div>
        {onOpen && (
          <Button
            variant="outline"
            size="sm"
            className="shrink-0"
            aria-label={`Open ${a.title}`}
            onClick={() => onOpen(a.path, v.hash)}
          >
            Open <CaretRightIcon data-icon="inline-end" />
          </Button>
        )}
      </div>
    </article>
  )
}

/**
 * The size a preview's page is laid out at before it is scaled to the card, which shows its top.
 * It is a screen's shape whatever the card's: a page that fills its window (100vh) looked squashed
 * in a window only as high as the card shows.
 */
const pageWidth = 1024
const pageHeight = 768

function LivePreview({
  env,
  teammate,
  path,
  commit,
  kind,
  title,
}: {
  env: string
  teammate: string
  path: string
  commit: string
  kind: Artifact["kind"]
  title: string
}) {
  const box = useRef<HTMLDivElement>(null)
  const [seen, setSeen] = useState(false)
  const [size, setSize] = useState({ width: 0, height: 0 })
  useEffect(() => {
    const el = box.current
    if (!el) return
    const io = new IntersectionObserver(
      (es) => {
        if (es.some((e) => e.isIntersecting)) setSeen(true)
      },
      { rootMargin: "200px" }
    )
    io.observe(el)
    const measure = () =>
      setSize({ width: el.clientWidth, height: el.clientHeight })
    const ro = new ResizeObserver(measure)
    ro.observe(el)
    measure()
    return () => {
      io.disconnect()
      ro.disconnect()
    }
  }, [])
  const file = useArtifactFile(env, teammate, path, commit, seen)
  const scale = size.width / pageWidth
  return (
    <div
      ref={box}
      aria-hidden
      data-testid="artifact-preview"
      className="relative h-44 overflow-hidden bg-muted/40"
    >
      {file.data &&
        (kind === "image" ? (
          <img
            src={file.data.src}
            alt=""
            className="h-full w-full object-contain object-top"
          />
        ) : scale === 0 ? null : (
          <SandboxFrame
            preview
            title={`Preview of ${title}`}
            src={file.data.src}
            base={file.data.base}
            watch={kind === "html"}
            // Shown, not used: the page is the card's picture, and Open opens it.
            className="pointer-events-none absolute top-0 left-0 origin-top-left"
            style={{
              width: pageWidth,
              height: Math.max(pageHeight, size.height / scale),
              transform: `scale(${scale})`,
            }}
          />
        ))}
    </div>
  )
}
