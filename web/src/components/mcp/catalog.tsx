import { useEffect, useState } from "react"
import { MagnifyingGlassIcon } from "@phosphor-icons/react"
import { Ident } from "@/components/ident"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { FieldDescription } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Spinner } from "@/components/ui/spinner"
import { $api, errorMessage, errorStatus } from "@/lib/api/client"
import type { McpRegistryServer, McpSource, McpTemplate } from "@/lib/mcp"
import { cn } from "@/lib/utils"

/** Studio's templates, for the Add server dialog and the template a setup starts from. */
export function useTemplates() {
  return $api.useQuery("get", "/api/mcp/templates", {}, { staleTime: Infinity })
}

/** Whether a template fits a filter: by its title, ID, aliases or description. */
function fits(t: McpTemplate, filter: string) {
  const q = filter.trim().toLowerCase()
  if (!q) return true
  return [t.title, t.id, t.description, ...(t.aliases ?? [])].some((s) =>
    s.toLowerCase().includes(q)
  )
}

/**
 * The Templates tab: remote servers Studio knows how to set up, each with the key it takes.
 * Picking one opens the setup form with its fields.
 */
export function TemplatePicker({
  onPick,
  busy,
}: {
  onPick: (source: McpSource) => void
  busy?: string
}) {
  const templates = useTemplates()
  const [filter, setFilter] = useState("")
  const list = (templates.data ?? []).filter((t) => fits(t, filter))
  return (
    <div className="grid min-w-0 gap-3">
      <Input
        aria-label="Filter templates"
        placeholder="Filter, such as github or search"
        autoComplete="off"
        spellCheck={false}
        value={filter}
        onChange={(e) => setFilter(e.target.value)}
      />
      {templates.isPending ? (
        <Spinner className="mx-auto block" />
      ) : templates.isError ? (
        <p className="text-xs text-muted-foreground" role="alert">
          Could not list the templates: {errorMessage(templates.error)}
        </p>
      ) : list.length === 0 ? (
        <p className="text-xs text-muted-foreground">
          No template fits. Search the registry, or paste Custom JSON.
        </p>
      ) : (
        <ul className="grid max-h-80 min-w-0 gap-2 overflow-y-auto p-px sm:grid-cols-2">
          {list.map((t) => (
            <li key={t.id} className="min-w-0">
              <button
                type="button"
                aria-label={t.title}
                disabled={!!busy}
                onClick={() => onPick({ template: t.id })}
                className="grid h-full w-full min-w-0 content-start gap-1 rounded-lg p-2.5 text-left text-xs ring-1 ring-foreground/10 transition-colors outline-none hover:bg-muted/60 focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-60"
              >
                <span className="flex min-w-0 items-center gap-1.5 font-medium">
                  <span className="truncate">{t.title}</span>
                  {busy === t.id && <Spinner className="size-3" />}
                </span>
                <span className="line-clamp-2 text-muted-foreground">
                  {t.description}
                </span>
                <span className="text-caption text-muted-foreground">
                  Takes: {t.key}
                </span>
              </button>
            </li>
          ))}
        </ul>
      )}
      <FieldDescription>
        Each template takes a key you make at the service. Studio keeps it;
        servers that need a sign-in come later.
      </FieldDescription>
    </div>
  )
}

/** A value that follows another after it stops changing for ms. */
function useSettled<T>(value: T, ms: number) {
  const [settled, setSettled] = useState(value)
  useEffect(() => {
    const t = setTimeout(() => setSettled(value), ms)
    return () => clearTimeout(t)
  }, [value, ms])
  return settled
}

/**
 * The Registry tab: a search of the official MCP Registry, through Studio. A result opens to
 * its remotes and packages; one with a remote Studio reaches can be set up, one with packages
 * only runs in a VM of its own, which comes with local servers.
 */
export function RegistrySearch({
  initial,
  onPick,
  busy,
}: {
  initial?: string
  onPick: (source: McpSource) => void
  busy?: string
}) {
  const [text, setText] = useState(initial ?? "")
  const search = useSettled(text.trim(), 400)
  const [open, setOpen] = useState<string>()
  const results = $api.useQuery(
    "get",
    "/api/mcp/registry",
    { params: { query: { search } } },
    { enabled: search.length >= 3, staleTime: 5 * 60_000, retry: false }
  )
  const list = results.data?.servers ?? []
  return (
    <div className="grid min-w-0 gap-3">
      <div className="relative">
        <MagnifyingGlassIcon className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-muted-foreground" />
        <Input
          aria-label="Search the MCP Registry"
          placeholder="Search by name, such as notion"
          autoComplete="off"
          spellCheck={false}
          className="pl-8"
          value={text}
          onChange={(e) => setText(e.target.value)}
        />
      </div>
      {search.length < 3 ? (
        <p className="text-xs text-muted-foreground">
          Type at least 3 letters of the server's name.
        </p>
      ) : results.isPending ? (
        <Spinner className="mx-auto block" />
      ) : results.isError ? (
        <p className="text-xs text-muted-foreground" role="alert">
          {errorStatus(results.error) === 501
            ? "This Studio doesn't search the MCP Registry."
            : `Could not search the registry: ${errorMessage(results.error)}`}
        </p>
      ) : list.length === 0 ? (
        <p className="text-xs text-muted-foreground">
          The registry has no server whose name holds “{search}”.
        </p>
      ) : (
        <ul className="grid max-h-80 min-w-0 divide-y overflow-y-auto rounded-lg text-xs ring-1 ring-foreground/10">
          {list.map((s) => (
            <RegistryResult
              key={s.name}
              server={s}
              open={open === s.name}
              onOpen={() => setOpen(open === s.name ? undefined : s.name)}
              onPick={onPick}
              busy={busy}
            />
          ))}
        </ul>
      )}
      <FieldDescription>
        The MCP Registry lists public servers: anyone can add one. Read what a
        server does before you add it.
      </FieldDescription>
    </div>
  )
}

function RegistryResult({
  server: s,
  open,
  onOpen,
  onPick,
  busy,
}: {
  server: McpRegistryServer
  open: boolean
  onOpen: () => void
  onPick: (source: McpSource) => void
  busy?: string
}) {
  const remotes = s.remotes ?? []
  const packages = s.packages ?? []
  const fromRegistry = { registry: { name: s.name, version: s.version } }
  const settable = s.remote || s.local
  return (
    <li className="grid min-w-0">
      <button
        type="button"
        aria-expanded={open}
        onClick={onOpen}
        className="grid min-w-0 gap-0.5 px-2.5 py-2 text-left outline-none hover:bg-muted/60 focus-visible:bg-muted/60"
      >
        <span className="flex min-w-0 flex-wrap items-center gap-1.5">
          <span className="font-medium">{s.title || s.name}</span>
          {s.remote && <Badge variant="outline">Remote</Badge>}
          {packages.length > 0 && <Badge variant="outline">Package</Badge>}
          {s.status === "deprecated" && (
            <Badge variant="destructive">Deprecated</Badge>
          )}
        </span>
        <span className="font-mono text-caption break-all text-muted-foreground">
          {s.name} {s.version}
        </span>
        {s.description && (
          <span
            className={cn("text-muted-foreground", !open && "line-clamp-1")}
          >
            {s.description}
          </span>
        )}
      </button>
      {open && (
        <div className="grid min-w-0 gap-2 px-2.5 pb-2.5">
          {remotes.length > 0 && (
            <dl className="grid min-w-0 gap-1">
              <dt className="text-muted-foreground">Reached at</dt>
              {remotes.map((r) => (
                <dd key={r.url} className="grid min-w-0 gap-0.5">
                  <Ident>{r.url}</Ident>
                  <span className="text-caption text-muted-foreground">
                    {r.type === "sse" ? "SSE" : "Streamable HTTP"}
                    {(r.headers?.length ?? 0) > 0 &&
                      ` · takes ${r.headers!.join(", ")}`}
                    {!r.usable &&
                      " · Studio can't reach it: it wants https, with secrets in headers only"}
                  </span>
                </dd>
              ))}
            </dl>
          )}
          {packages.length > 0 && (
            <dl className="grid min-w-0 gap-1">
              <dt className="text-muted-foreground">Packages</dt>
              {packages.map((p) => (
                <dd
                  key={`${p.registryType}:${p.identifier}`}
                  className="grid min-w-0 gap-0.5"
                >
                  <span className="font-mono break-all">
                    {p.registryType} {p.identifier}
                    {p.version && ` ${p.version}`}
                  </span>
                  <span className="text-caption text-muted-foreground">
                    {p.usable
                      ? "Studio installs it and runs it in a VM of its own"
                      : `Studio can't run it: ${p.unusable}`}
                  </span>
                </dd>
              ))}
            </dl>
          )}
          {!settable && (
            <p className="text-muted-foreground">
              Studio can't set this server up: it has no remote Studio reaches,
              and no npm or PyPI package.
            </p>
          )}
          {s.template && (
            <p className="text-muted-foreground">
              Studio has a template for this server, which says what key it
              takes and where to make one.
            </p>
          )}
          <div className="flex flex-wrap items-center gap-1.5">
            {s.websiteUrl && (
              <a
                href={s.websiteUrl}
                target="_blank"
                rel="noreferrer"
                className="underline underline-offset-4"
              >
                Website
              </a>
            )}
            {s.repository && (
              <a
                href={s.repository}
                target="_blank"
                rel="noreferrer"
                className="underline underline-offset-4"
              >
                Source
              </a>
            )}
            {settable && (
              <Button
                type="button"
                size="sm"
                variant={s.template ? "outline" : "default"}
                className="ml-auto"
                disabled={!!busy}
                onClick={() => onPick(fromRegistry)}
              >
                {busy === s.name && <Spinner />}
                Set up
              </Button>
            )}
            {s.template && (
              <Button
                type="button"
                size="sm"
                className={cn(!settable && "ml-auto")}
                disabled={!!busy}
                onClick={() => onPick({ template: s.template! })}
              >
                {busy === s.template && <Spinner />}
                Use the template
              </Button>
            )}
          </div>
        </div>
      )}
    </li>
  )
}
