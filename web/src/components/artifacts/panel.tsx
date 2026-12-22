import { useEffect, useMemo, useState } from "react"
import { useNavigate } from "@tanstack/react-router"
import { useWideScreen } from "@/components/side-panel"
import { toast } from "sonner"
import {
  ArrowLeftIcon,
  ArrowSquareOutIcon,
  ArrowsInSimpleIcon,
  ArrowsOutSimpleIcon,
  ChatCircleIcon,
  ClockCounterClockwiseIcon,
  CodeIcon,
  CopyIcon,
  DotsThreeIcon,
  DownloadSimpleIcon,
  EyeIcon,
  FolderOpenIcon,
} from "@phosphor-icons/react"
import { ArtifactCompare } from "@/components/artifacts/compare"
import { ArtifactView, useArtifactFile } from "@/components/artifacts/viewer"
import { NeedsStudio } from "@/components/offline"
import { Button } from "@/components/ui/button"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { Spinner } from "@/components/ui/spinner"
import { $api, errorMessage, type Teammate } from "@/lib/api/client"
import {
  downloadURL,
  fileKind,
  frameSrc,
  kindMeta,
  versionChange,
  versionName,
  type Artifact,
  type ArtifactKind,
  type ArtifactVersion,
} from "@/lib/artifacts"
import type { ScreenSearch } from "@/lib/computer"
import { useOffline } from "@/lib/offline/state"
import { useResolvedTheme, useStyleName } from "@/lib/theme"
import { ago } from "@/lib/time"
import { cn } from "@/lib/utils"

/** What the Artifacts tab asks of the screen: another artifact, version, comparison or list. */
export type ArtifactsChange = Partial<
  Pick<ScreenSearch, "artifact" | "version" | "compare" | "artifacts">
> & { full?: boolean; push?: boolean }

export const artifactsPath = "/api/environments/{env}/teammates/{id}/artifacts"

/** The teammate's artifacts, all of them or those of one chat. */
export function useArtifacts(
  env: string,
  teammate: string,
  chat?: string,
  enabled = true
) {
  return $api.useQuery(
    "get",
    artifactsPath,
    { params: { path: { env, id: teammate }, query: { chat: chat ?? "" } } },
    { enabled }
  )
}

/** The kind tile an artifact shows beside its title. */
export function KindTile({
  kind,
  className,
}: {
  kind: ArtifactKind
  className?: string
}) {
  const M = kindMeta[kind]
  return (
    <span
      title={M.label}
      className={cn(
        "inline-flex size-7 shrink-0 items-center justify-center rounded-md",
        M.tile,
        className
      )}
    >
      <M.icon weight="duotone" className="size-4" />
    </span>
  )
}

/**
 * The screen's Artifacts tab (docs/design/studio-repository.md#artifacts): the artifacts of the
 * open chat or all the teammate's, and one opened with its versions: the picker here, the rail
 * beside it when the screen takes the page. Rendered or its source, and any two versions
 * compared.
 */
export function ArtifactsPanel({
  env,
  teammate,
  chatId,
  search,
  full,
  onChange,
}: {
  env: string
  teammate: Teammate
  chatId?: string
  search: ScreenSearch
  full: boolean
  onChange: (change: ArtifactsChange) => void
}) {
  const scope = search.artifacts === "all" || !chatId ? "all" : "chat"
  const all = useArtifacts(env, teammate.id)
  const mine = useArtifacts(env, teammate.id, chatId, !!chatId)
  const offline = useOffline()
  const opened = all.data?.artifacts.find((a) => a.path === search.artifact)
  // A version just made, opened from its card, may not be in the list yet: it is read again, and
  // the version shows meanwhile. One that still isn't in it is gone, and the latest shows.
  const version = search.artifact ? search.version : undefined
  const unknown =
    !!version && !!all.data && !opened?.versions.some((v) => v.hash === version)
  const [looked, setLooked] = useState<string>()
  const { refetch } = all
  useEffect(() => {
    if (!unknown || offline) return
    let on = true
    void refetch().then(() => {
      if (on) setLooked(version)
    })
    return () => {
      on = false
    }
  }, [unknown, offline, version, refetch])
  if (search.artifact && offline)
    return <NeedsStudio title="This artifact needs Studio" />
  if (search.artifact)
    return (
      <OpenArtifact
        env={env}
        teammate={teammate}
        artifact={opened}
        unlisted={unknown && looked !== version}
        loading={all.isPending}
        chatId={chatId}
        path={search.artifact}
        search={search}
        full={full}
        onChange={onChange}
      />
    )
  const list = scope === "chat" ? mine : all
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex shrink-0 items-center gap-1 border-b px-3 py-2">
        {chatId && (
          <div
            role="group"
            aria-label="Which artifacts"
            className="flex items-center gap-0.5 rounded-lg bg-foreground/5 p-[3px]"
          >
            {(
              [
                ["chat", "This chat", mine.data?.artifacts.length],
                [
                  "all",
                  `All of ${teammate.name}'s`,
                  all.data?.artifacts.length,
                ],
              ] as const
            ).map(([s, label, n]) => (
              <button
                key={s}
                type="button"
                aria-pressed={scope === s}
                onClick={() =>
                  onChange({ artifacts: s === "all" ? "all" : undefined })
                }
                className={cn(
                  "flex h-6 items-center gap-1.5 rounded-md px-2.5 text-xs text-muted-foreground",
                  scope === s &&
                    "bg-background font-medium text-foreground shadow-xs dark:bg-accent"
                )}
              >
                {label}
                {n !== undefined && (
                  <span className="font-mono text-meta">{n}</span>
                )}
              </button>
            ))}
          </div>
        )}
      </div>
      <div className="min-h-0 flex-1 overflow-auto">
        {list.isPending ? (
          <p className="flex items-center gap-2 p-3 text-xs text-muted-foreground">
            <Spinner /> Reading the Studio repository…
          </p>
        ) : list.isError ? (
          <p className="p-3 text-xs text-destructive">
            Can't list the artifacts: {errorMessage(list.error)}
          </p>
        ) : (
          <ArtifactList
            artifacts={list.data.artifacts}
            empty={
              scope === "chat"
                ? `This chat hasn't written an artifact yet. Pages, markdown, tables and pictures ${teammate.name} pushes to one-time/ or projects/ show here.`
                : `${teammate.name} hasn't written an artifact yet. Pages, markdown, tables and pictures in its Studio repository's one-time/, projects/ and task notes show here.`
            }
            onOpen={(a) =>
              onChange({
                artifact: a.path,
                version: undefined,
                compare: undefined,
                push: true,
              })
            }
          />
        )}
        <p className="px-3 py-4 text-caption text-muted-foreground">
          Artifacts are the pages, markdown, SVG, pictures, tables and JSON in{" "}
          {teammate.name}'s Studio repository under one-time/, projects/ and
          tasks/*/notes/. Each version is a commit.
        </p>
      </div>
    </div>
  )
}

const dayFormat = new Intl.DateTimeFormat(undefined, {
  weekday: "short",
  month: "short",
  day: "numeric",
})

function dayLabel(iso: string, now = new Date()) {
  const d = new Date(iso)
  const start = (x: Date) =>
    new Date(x.getFullYear(), x.getMonth(), x.getDate()).getTime()
  const days = Math.round((start(now) - start(d)) / 86400000)
  if (days === 0) return "Today"
  if (days === 1) return "Yesterday"
  return dayFormat.format(d)
}

function ArtifactList({
  artifacts,
  empty,
  onOpen,
}: {
  artifacts: Artifact[]
  empty: string
  onOpen: (a: Artifact) => void
}) {
  const groups = useMemo(() => {
    const out: { day: string; items: Artifact[] }[] = []
    for (const a of artifacts) {
      const day = dayLabel(a.when)
      if (out.at(-1)?.day !== day) out.push({ day, items: [] })
      out.at(-1)?.items.push(a)
    }
    return out
  }, [artifacts])
  if (!artifacts.length)
    return <p className="p-3 text-xs text-muted-foreground">{empty}</p>
  return (
    <div className="grid">
      {groups.map((g) => (
        <section key={g.day} aria-label={g.day} className="grid">
          <h3 className="px-3 pt-3 pb-1 section-label text-muted-foreground">
            {g.day}
          </h3>
          <ul className="grid divide-y border-y">
            {g.items.map((a) => {
              const v = a.versions[0]
              return (
                <li key={a.path}>
                  <button
                    type="button"
                    onClick={() => onOpen(a)}
                    className="flex w-full min-w-0 items-center gap-3 px-3 py-2 text-left hover:bg-muted/60"
                  >
                    <KindTile kind={a.kind} />
                    <span className="grid min-w-0 flex-1">
                      <span className="truncate text-xs font-medium">
                        {a.title}
                      </span>
                      <span className="truncate font-mono text-meta text-muted-foreground">
                        {a.path}
                      </span>
                    </span>
                    <span className="grid shrink-0 justify-items-end gap-0.5 text-meta text-muted-foreground">
                      <span>{ago(a.when)}</span>
                      <span className="flex items-center gap-1 font-mono">
                        {a.wip && <WipMark />}
                        {versionName(v)}
                      </span>
                    </span>
                  </button>
                </li>
              )
            })}
          </ul>
        </section>
      ))}
    </div>
  )
}

export function WipMark() {
  return (
    <span
      title="Saved at the end of a turn on a wip/ branch: not pushed to main"
      className="rounded-sm bg-(--st-waiting)/15 px-1 font-mono text-meta text-(--st-waiting-fg)"
    >
      unpushed
    </span>
  )
}

function OpenArtifact({
  env,
  teammate,
  artifact,
  unlisted,
  loading,
  chatId,
  path,
  search,
  full,
  onChange,
}: {
  env: string
  teammate: Teammate
  artifact?: Artifact
  /** The version asked for isn't in the artifact's list yet. */
  unlisted: boolean
  loading: boolean
  chatId?: string
  path: string
  search: ScreenSearch
  full: boolean
  onChange: (change: ArtifactsChange) => void
}) {
  const navigate = useNavigate()
  // A narrow screen shows the screen over the conversation already.
  const wide = useWideScreen()
  const theme = useResolvedTheme()
  const style = useStyleName()
  const [source, setSource] = useState(false)
  const kind = artifact?.kind ?? fileKind(path)
  const versions = artifact?.versions ?? []
  const current =
    versions.find((v) => v.hash === search.version) ??
    (unlisted ? undefined : versions.at(0))
  // A wip/ version is read from its commit like any other.
  const ref = current?.hash ?? search.version
  const comparing = search.compare !== undefined && versions.length > 1
  const older =
    versions.find((v) => v.hash === search.compare) ??
    versions.find((v) => current && v.n < current.n)
  // Compare starts with the version shown and the one before it, or after it for the first.
  const compareFrom = (): ArtifactsChange => {
    if (!current) return {}
    const before = versions.find((v) => v.n < current.n)
    if (before) return { compare: before.hash, version: current.hash }
    const after = [...versions].reverse().find((v) => v.n > current.n)
    return after ? { compare: current.hash, version: after.hash } : {}
  }
  const file = useArtifactFile(env, teammate.id, path, ref)
  const name = path.split("/").at(-1) ?? path
  const back = () =>
    onChange({
      artifact: undefined,
      version: undefined,
      compare: undefined,
      push: true,
    })
  const openFile = (p: string) =>
    onChange({
      artifact: p,
      // The same version of the repository, when the file is an artifact of it.
      version: ref,
      compare: undefined,
      push: true,
    })
  const pick = (v: ArtifactVersion, shift: boolean) => {
    if (shift && current && v.hash !== current.hash)
      onChange({
        compare: v.n < current.n ? v.hash : current.hash,
        version: v.n < current.n ? current.hash : v.hash,
      })
    else onChange({ version: v.hash })
  }
  if (!kind)
    return (
      <p className="p-3 text-xs text-muted-foreground">
        <span className="font-mono">{path}</span> isn't something Studio shows
        rendered.
      </p>
    )
  const versionItems = Object.fromEntries(
    versions.map((v, i) => [
      v.hash,
      `${versionName(v)}${i === 0 ? " · latest" : ""}${v.branch ? " · unpushed" : ""}`,
    ])
  )
  return (
    <div className="flex min-h-0 flex-1">
      <div className="flex min-h-0 min-w-0 flex-1 flex-col">
        <header className="flex shrink-0 flex-wrap items-center gap-x-2 gap-y-1.5 border-b px-2 py-1.5">
          <Button
            variant="ghost"
            size="icon-sm"
            aria-label="All artifacts"
            title="All artifacts"
            onClick={back}
          >
            <ArrowLeftIcon />
          </Button>
          <KindTile kind={kind} className="size-6" />
          <div className="grid min-w-0 flex-1 basis-40">
            <h3
              className="truncate text-xs font-medium"
              title={file.data?.title}
            >
              {file.data?.title ?? artifact?.title ?? name}
            </h3>
            <p
              className="truncate font-mono text-meta text-muted-foreground"
              title={path}
            >
              {path}
            </p>
          </div>
          <div className="flex items-center gap-1">
            {versions.length > 0 && current && (
              <Select
                value={current.hash}
                onValueChange={(v) => v && onChange({ version: v })}
                items={versionItems}
              >
                <SelectTrigger
                  aria-label="Version"
                  size="sm"
                  className="font-mono text-xs"
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {versions.map((v) => (
                    <SelectItem
                      key={v.hash}
                      value={v.hash}
                      className="font-mono"
                    >
                      {versionItems[v.hash]}
                      <span className="ml-auto pl-3 font-sans text-meta text-muted-foreground">
                        {ago(v.when)}
                      </span>
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            )}
            <div
              role="group"
              aria-label="Show"
              className="flex items-center rounded-md border p-px"
            >
              <Button
                variant={source ? "ghost" : "secondary"}
                size="icon-sm"
                aria-label="Rendered"
                title="Rendered"
                aria-pressed={!source}
                onClick={() => setSource(false)}
              >
                <EyeIcon />
              </Button>
              <Button
                variant={source ? "secondary" : "ghost"}
                size="icon-sm"
                aria-label="Source"
                title="Source"
                aria-pressed={source}
                onClick={() => setSource(true)}
              >
                <CodeIcon />
              </Button>
            </div>
            {versions.length > 1 && (
              <Button
                variant={comparing ? "secondary" : "outline"}
                size="sm"
                aria-pressed={comparing}
                onClick={() =>
                  onChange(comparing ? { compare: undefined } : compareFrom())
                }
              >
                <ClockCounterClockwiseIcon /> Compare
              </Button>
            )}
            {wide && (
              <Button
                variant="ghost"
                size="icon-sm"
                aria-label={full ? "Back beside the chat" : "Full view"}
                title={full ? "Back beside the chat" : "Full view"}
                onClick={() => onChange({ full: !full })}
              >
                {full ? <ArrowsInSimpleIcon /> : <ArrowsOutSimpleIcon />}
              </Button>
            )}
            <DropdownMenu>
              <DropdownMenuTrigger
                render={
                  <Button
                    variant="ghost"
                    size="icon-sm"
                    aria-label="More for this artifact"
                    title="More"
                  />
                }
              >
                <DotsThreeIcon weight="bold" />
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end" className="w-60">
                <DropdownMenuItem
                  render={
                    <a
                      href={downloadURL(env, teammate.id, path, ref)}
                      download={name}
                    />
                  }
                >
                  <DownloadSimpleIcon /> Download {name}
                </DropdownMenuItem>
                {file.data && (
                  <DropdownMenuItem
                    render={
                      <a
                        href={frameSrc(file.data.src, theme, style)}
                        target="_blank"
                        rel="noopener noreferrer"
                      />
                    }
                  >
                    <ArrowSquareOutIcon /> Open in new tab
                  </DropdownMenuItem>
                )}
                <DropdownMenuSeparator />
                <DropdownMenuItem
                  onClick={() =>
                    void navigator.clipboard
                      .writeText(path)
                      .then(() => toast.success("Path copied"))
                  }
                >
                  <CopyIcon /> Copy path
                </DropdownMenuItem>
                <DropdownMenuItem
                  onClick={() =>
                    void navigate({
                      to: "/e/$env/teammates/$id",
                      params: { env, id: teammate.id },
                      search: {
                        thread: chatId,
                        profile: "repository",
                        open: path,
                      },
                    })
                  }
                >
                  <FolderOpenIcon /> Show in the repository
                </DropdownMenuItem>
                {current?.chat && current.chat !== chatId && (
                  <DropdownMenuItem
                    onClick={() =>
                      void navigate({
                        to: "/e/$env/teammates/$id",
                        params: { env, id: teammate.id },
                        search: {
                          thread: current.chat,
                          tab: "artifacts",
                          artifact: path,
                          version: current.hash,
                        },
                      })
                    }
                  >
                    <ChatCircleIcon /> Open its chat
                  </DropdownMenuItem>
                )}
              </DropdownMenuContent>
            </DropdownMenu>
          </div>
        </header>
        {comparing && older && current && (
          <CompareBar
            versions={versions}
            older={older}
            newer={current}
            onChange={(o, n) => onChange({ compare: o, version: n })}
          />
        )}
        {loading && !artifact ? (
          <p className="flex items-center gap-2 p-3 text-xs text-muted-foreground">
            <Spinner /> Reading…
          </p>
        ) : comparing && older && current ? (
          <div className="flex min-h-0 flex-1 flex-col overflow-auto">
            <ArtifactCompare
              env={env}
              teammate={teammate.id}
              path={path}
              kind={kind}
              older={older}
              newer={current}
              source={source}
            />
          </div>
        ) : (
          <ArtifactView
            env={env}
            teammate={teammate.id}
            path={path}
            gitRef={ref}
            source={source}
            onOpenFile={openFile}
            className="flex-1"
          />
        )}
      </div>
      {full && versions.length > 0 && (
        <VersionRail
          versions={versions}
          current={current}
          older={comparing ? older : undefined}
          onPick={pick}
        />
      )}
    </div>
  )
}

function CompareBar({
  versions,
  older,
  newer,
  onChange,
}: {
  versions: ArtifactVersion[]
  older: ArtifactVersion
  newer: ArtifactVersion
  onChange: (older: string, newer: string) => void
}) {
  const items = Object.fromEntries(
    versions.map((v) => [v.hash, `${versionName(v)} · ${v.hash.slice(0, 7)}`])
  )
  const picker = (label: string, value: string, set: (v: string) => void) => (
    <Select value={value} onValueChange={(v) => v && set(v)} items={items}>
      <SelectTrigger aria-label={label} size="sm" className="font-mono text-xs">
        <SelectValue />
      </SelectTrigger>
      <SelectContent>
        {versions.map((v) => (
          <SelectItem key={v.hash} value={v.hash} className="font-mono">
            {items[v.hash]}
            <span className="ml-auto pl-3 font-sans text-meta text-muted-foreground">
              {ago(v.when)}
            </span>
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  )
  return (
    <div className="flex shrink-0 flex-wrap items-center gap-1.5 border-b px-3 py-1.5 text-xs text-muted-foreground">
      {picker("Older version", older.hash, (h) => onChange(h, newer.hash))}
      <span aria-hidden>→</span>
      {picker("Newer version", newer.hash, (h) => onChange(older.hash, h))}
    </div>
  )
}

const byLabel: Record<ArtifactVersion["by"], string> = {
  teammate: "",
  studio: "Studio",
  you: "You",
  other: "Other",
}

/** The versions beside an artifact in the full view, newest first; shift-click compares. */
function VersionRail({
  versions,
  current,
  older,
  onPick,
}: {
  versions: ArtifactVersion[]
  current?: ArtifactVersion
  older?: ArtifactVersion
  onPick: (v: ArtifactVersion, shift: boolean) => void
}) {
  return (
    <aside
      aria-label="Versions"
      className="hidden w-64 shrink-0 flex-col border-l md:flex"
    >
      <div className="flex items-baseline justify-between px-3 pt-3 pb-1.5">
        <h3 className="section-label text-muted-foreground">Versions</h3>
        <span className="text-meta text-muted-foreground">
          shift-click to compare
        </span>
      </div>
      <ol className="min-h-0 flex-1 overflow-auto">
        {versions.map((v, i) => {
          const on = v.hash === current?.hash
          const was = v.hash === older?.hash
          return (
            <li key={v.hash}>
              <button
                type="button"
                aria-current={on ? "true" : undefined}
                onClick={(e) => onPick(v, e.shiftKey)}
                className={cn(
                  "grid w-full gap-0.5 border-l-2 border-transparent px-3 py-2 text-left hover:bg-muted/60",
                  on && "border-primary bg-muted",
                  was && "border-primary/50"
                )}
              >
                <span className="flex items-baseline gap-2">
                  <span className="font-mono text-xs font-semibold">
                    {versionName(v)}
                  </span>
                  {i === 0 && (
                    <span className="text-meta text-muted-foreground">
                      latest
                    </span>
                  )}
                  {v.branch && <WipMark />}
                  <span className="ml-auto text-meta text-muted-foreground">
                    {ago(v.when)}
                  </span>
                </span>
                <span className="truncate text-caption">{v.subject}</span>
                <span className="flex items-center gap-1.5 font-mono text-meta text-muted-foreground">
                  <span className="rounded-sm bg-muted px-1 font-sans">
                    {byLabel[v.by] || v.authorName}
                  </span>
                  {v.hash.slice(0, 7)}
                  <span>{versionChange(v)}</span>
                </span>
              </button>
            </li>
          )
        })}
      </ol>
    </aside>
  )
}
