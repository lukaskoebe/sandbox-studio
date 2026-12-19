import { useEffect, useState } from "react"
import { ArrowLeftIcon, MagnifyingGlassIcon } from "@phosphor-icons/react"
import { Ident } from "@/components/ident"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { FieldDescription } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Spinner } from "@/components/ui/spinner"
import { $api, errorMessage, errorStatus } from "@/lib/api/client"
import {
  thousands,
  type McpRegistryServer,
  type McpSource,
  type McpTemplate,
} from "@/lib/mcp"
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
 * Whether a search is a link or a package Studio looks up rather than a name it searches the
 * registry for: a link to GitHub, npm or PyPI, owner/repo, @scope/name, npm:name, pypi:name or
 * name==1.2.3. A link to another website searches the registry for what its owner published.
 */
function isLink(s: string) {
  return (
    /^((https?:\/\/)?(www\.)?(github\.com|npmjs\.com|registry\.npmjs\.org|pypi\.org)\/|git\+|git@|npm:|pypi:)/i.test(
      s
    ) ||
    /^[A-Za-z0-9-]+\/[\w.-]+$/.test(s) ||
    /^@[\w.-]+\/[\w.-]+/.test(s) ||
    s.includes("==")
  )
}

/**
 * The Registry tab: a search of the official MCP Registry, through Studio. A result opens to
 * its remotes and packages; one with a remote Studio reaches can be set up, one with packages
 * only runs in a VM of its own, which comes with local servers. A server the registry doesn't
 * list is found on npm, or looked up by its link or package name (LinkLookupView).
 */
export function RegistrySearch({
  initial,
  onPick,
  onEdit,
  busy,
}: {
  initial?: string
  onPick: (source: McpSource) => void
  /** Opens a draft in Custom JSON, to change it before reading it. */
  onEdit?: (json: string) => void
  busy?: string
}) {
  const [text, setText] = useState(initial ?? "")
  const search = useSettled(text.trim(), 400)
  const [open, setOpen] = useState<string>()
  // A package picked from npm's hits, or a name looked up as a package.
  const [picked, setPicked] = useState<string>()
  const [more, setMore] = useState(false)
  const link = isLink(search)
  const results = $api.useQuery(
    "get",
    "/api/mcp/registry",
    { params: { query: { search } } },
    {
      enabled: search.length >= 3 && !link,
      staleTime: 5 * 60_000,
      retry: false,
    }
  )
  const list = results.data?.servers ?? []
  const domain = results.data?.domain
  const lookup = picked ?? (link ? search : undefined)
  // A link to another website may be the address the server itself answers at.
  const address = !link && /^https:\/\/[^\s/]+\/?\S*$/i.test(search)
  return (
    <div className="grid min-w-0 gap-3">
      <div className="relative">
        <MagnifyingGlassIcon className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-muted-foreground" />
        <Input
          aria-label="Search the MCP Registry"
          placeholder="Search by name, or paste a link to its site, GitHub, npm or PyPI"
          autoComplete="off"
          spellCheck={false}
          className="pl-8"
          value={text}
          onChange={(e) => {
            setText(e.target.value)
            setPicked(undefined)
            setMore(false)
          }}
        />
      </div>
      {address && (
        <div
          className="flex min-w-0 flex-wrap items-center justify-between gap-2 rounded-lg px-3 py-2 text-xs ring-1 ring-foreground/10"
          data-testid="mcp-address"
        >
          <span className="min-w-0">
            Is this the address the server answers at?{" "}
            <span className="font-mono break-all text-muted-foreground">
              {search}
            </span>
          </span>
          <Button
            size="sm"
            variant="outline"
            disabled={!!busy}
            onClick={() => onPick({ json: search })}
          >
            {busy === "json" && <Spinner />}
            Set up from this link
          </Button>
        </div>
      )}
      {lookup ? (
        <LinkLookupView
          link={lookup}
          onBack={picked ? () => setPicked(undefined) : undefined}
          onPick={onPick}
          onEdit={onEdit}
          onSearch={(name) => {
            setText(name)
            setPicked(undefined)
            setMore(false)
          }}
          busy={busy}
        />
      ) : search.length < 3 ? (
        <p className="text-xs text-muted-foreground">
          Type at least 3 letters of the server's name, or paste a link to its
          publisher's site, GitHub repository, npm package or PyPI project.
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
          {domain
            ? `The registry has no server published by ${domain}. Search by the server's name, paste a link to its GitHub repository, npm package or PyPI project, or paste its JSON in Custom JSON.`
            : `The registry has no server whose name holds “${search}”.`}
        </p>
      ) : (
        <div className="grid min-w-0 gap-1.5">
          {domain && (
            <p className="text-xs text-muted-foreground">
              Published by{" "}
              {new Intl.ListFormat("en").format(
                results.data.publishers ?? [domain]
              )}
              : the registry checks that publishers own the domain in their
              servers&apos; names.
            </p>
          )}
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
          {results.data.more && (
            <p className="text-xs text-muted-foreground">
              More servers hold “{search}” than these {list.length}, the
              closest. Type more of the name to narrow it.
            </p>
          )}
        </div>
      )}
      {!lookup &&
        !domain &&
        search.length >= 3 &&
        results.isSuccess &&
        (list.length === 0 || more ? (
          <PackageSearch search={search} onLookup={setPicked} />
        ) : (
          <Button
            type="button"
            variant="link"
            size="sm"
            className="justify-self-start px-0"
            onClick={() => setMore(true)}
          >
            Not listed? Search npm
          </Button>
        ))}
      <FieldDescription>
        The MCP Registry, npm, PyPI and GitHub are public: anyone can publish a
        server. Read what a server does before you add it.
      </FieldDescription>
    </div>
  )
}

/** A package name as npm or PyPI may have it, to look up by its name. */
const packageName = /^(@[a-z0-9][\w.-]*\/)?[A-Za-z0-9][\w.-]*$/

/**
 * Servers the registry doesn't list: npm packages with the keyword mcp, and a name looked up
 * on npm and PyPI, which has no search.
 */
function PackageSearch({
  search,
  onLookup,
}: {
  search: string
  onLookup: (link: string) => void
}) {
  const hits = $api.useQuery(
    "get",
    "/api/mcp/packages",
    { params: { query: { search } } },
    { staleTime: 5 * 60_000, retry: false }
  )
  const list = hits.data ?? []
  return (
    <section className="grid min-w-0 gap-2" aria-label="Not in the registry">
      <h3 className="text-xs font-medium">Not in the registry: on npm</h3>
      {hits.isPending ? (
        <Spinner className="mx-auto block" />
      ) : hits.isError ? (
        <p className="text-xs text-muted-foreground" role="alert">
          {errorStatus(hits.error) === 501
            ? "This Studio doesn't search npm."
            : `Could not search npm: ${errorMessage(hits.error)}`}
        </p>
      ) : list.length === 0 ? (
        <p className="text-xs text-muted-foreground">
          npm has no package with the keyword mcp that matches “{search}”.
        </p>
      ) : (
        <ul className="grid max-h-64 min-w-0 divide-y overflow-y-auto rounded-lg text-xs ring-1 ring-foreground/10">
          {list.map((p) => (
            <li
              key={p.package}
              className="flex min-w-0 items-start gap-2 px-2.5 py-2"
            >
              <span className="grid min-w-0 flex-1 gap-0.5">
                <span className="font-mono font-medium break-all">
                  {p.package}
                </span>
                <span className="text-caption text-muted-foreground">
                  npm {p.version} · {thousands(p.weeklyDownloads)} downloads a
                  week
                </span>
                {p.description && (
                  <span className="line-clamp-2 text-muted-foreground">
                    {p.description}
                  </span>
                )}
              </span>
              <Button
                type="button"
                size="sm"
                variant="outline"
                aria-label={`Look up ${p.package}`}
                onClick={() => onLookup(`npm:${p.package}`)}
              >
                Look up
              </Button>
            </li>
          ))}
        </ul>
      )}
      {packageName.test(search) && (
        <Button
          type="button"
          variant="link"
          size="sm"
          className="justify-self-start px-0"
          onClick={() => onLookup(search)}
        >
          Look up “{search}” on npm and PyPI by its name
        </Button>
      )}
    </section>
  )
}

/**
 * What a link or a package name points at, read by Studio: the Custom JSON it drafted of the
 * repository's server.json, its package, or the mcpServers entries of its docs, each package
 * pinned to an exact version. Set up reads a draft as Custom JSON is read; Edit opens it in the
 * Custom JSON tab first. A repository whose server runs from its source, which Studio can't
 * install yet, says so, with a registry search for its name and its entry for Custom JSON.
 */
function LinkLookupView({
  link,
  onBack,
  onPick,
  onEdit,
  onSearch,
  busy,
}: {
  link: string
  onBack?: () => void
  onPick: (source: McpSource) => void
  onEdit?: (json: string) => void
  /** Searches the registry for a name instead. */
  onSearch?: (name: string) => void
  busy?: string
}) {
  const [clicked, setClicked] = useState<number>()
  const lookup = $api.useQuery(
    "get",
    "/api/mcp/lookup",
    { params: { query: { link } } },
    { staleTime: 5 * 60_000, retry: false }
  )
  const l = lookup.data
  const drafts = l?.drafts ?? []
  const skipped = l?.skipped ?? []
  const fromSource =
    drafts.length === 0 &&
    skipped.length > 0 &&
    skipped.every((s) => s.fromSource)
  // The README's entries Custom JSON can be filled with: one goes on the notice, more on their rows.
  const entries = onEdit ? skipped.filter((s) => s.json) : []
  return (
    <section className="grid min-w-0 gap-2 text-xs" aria-label="Looked up">
      {onBack && (
        <Button
          type="button"
          variant="link"
          size="sm"
          className="justify-self-start px-0"
          onClick={onBack}
        >
          <ArrowLeftIcon />
          Back to the search
        </Button>
      )}
      {lookup.isPending ? (
        <p className="flex items-center gap-2 text-muted-foreground">
          <Spinner />
          Reading {link}…
        </p>
      ) : lookup.isError ? (
        <p className="text-muted-foreground" role="alert">
          {errorStatus(lookup.error) === 502
            ? `Could not read it: ${errorMessage(lookup.error)}`
            : errorMessage(lookup.error)}
        </p>
      ) : (
        l && (
          <>
            <div className="grid min-w-0 gap-0.5">
              <span className="font-mono font-medium break-all">{l.name}</span>
              {l.description && (
                <span className="text-muted-foreground">{l.description}</span>
              )}
              {l.source && (
                <a
                  href={l.source}
                  target="_blank"
                  rel="noreferrer"
                  className="justify-self-start underline underline-offset-4"
                >
                  Source
                </a>
              )}
            </div>
            {fromSource ? (
              <div
                className="grid min-w-0 gap-1.5 rounded-lg px-2.5 py-2 ring-1 ring-foreground/10"
                data-testid="mcp-from-source"
              >
                <p>
                  This server runs from its source, which Studio can&apos;t
                  install yet. The registry may list it as a package or a remote
                  {entries.length > 0
                    ? ", or change its entry in Custom JSON to one Studio runs."
                    : "."}
                </p>
                <div className="flex flex-wrap items-center gap-1.5">
                  {l.search && onSearch && (
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      onClick={() => onSearch(l.search!)}
                    >
                      <MagnifyingGlassIcon />
                      Search the registry for “{l.search}”
                    </Button>
                  )}
                  {entries.length === 1 && (
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      disabled={!!busy}
                      onClick={() => onEdit?.(entries[0].json!)}
                    >
                      Edit in Custom JSON
                    </Button>
                  )}
                </div>
              </div>
            ) : drafts.length === 0 ? (
              <p className="text-muted-foreground">
                Studio found nothing here it can set up.
              </p>
            ) : (
              <ul className="grid max-h-80 min-w-0 divide-y overflow-y-auto rounded-lg ring-1 ring-foreground/10">
                {drafts.map((d, i) => (
                  <li key={d.json} className="grid min-w-0 gap-1 px-2.5 py-2">
                    {d.label && <span className="font-medium">{d.label}</span>}
                    <Ident>{d.title}</Ident>
                    <span className="text-caption text-muted-foreground">
                      From {d.from}
                      {(d.fields?.length ?? 0) > 0 &&
                        ` · takes ${d.fields!.join(", ")}`}
                    </span>
                    {(d.notes ?? []).map((n) => (
                      <span key={n} className="text-muted-foreground">
                        {n}.
                      </span>
                    ))}
                    <div className="flex flex-wrap items-center justify-end gap-1.5">
                      {onEdit && (
                        <Button
                          type="button"
                          size="sm"
                          variant="outline"
                          disabled={!!busy}
                          onClick={() => onEdit(d.json)}
                        >
                          Edit JSON
                        </Button>
                      )}
                      <Button
                        type="button"
                        size="sm"
                        disabled={!!busy}
                        onClick={() => {
                          setClicked(i)
                          onPick({ json: d.json })
                        }}
                      >
                        {busy === "json" && clicked === i && <Spinner />}
                        Set up
                      </Button>
                    </div>
                  </li>
                ))}
              </ul>
            )}
            {skipped.length > 0 && (
              <div className="grid min-w-0 gap-1">
                <span className="text-muted-foreground">
                  Shown there, but Studio can't set it up:
                </span>
                <ul className="grid min-w-0 gap-1">
                  {skipped.map((s) => (
                    <li
                      key={`${s.title}|${s.why}`}
                      className="grid min-w-0 gap-0.5 text-muted-foreground"
                    >
                      <span className="font-mono break-all">
                        {s.label ? `${s.label}: ` : ""}
                        {s.title}
                      </span>
                      <span className="text-caption">{s.why}.</span>
                      {entries.includes(s) &&
                        !(fromSource && entries.length === 1) && (
                          <Button
                            type="button"
                            size="sm"
                            variant="link"
                            className="justify-self-start px-0"
                            disabled={!!busy}
                            onClick={() => onEdit?.(s.json!)}
                          >
                            Edit JSON
                          </Button>
                        )}
                    </li>
                  ))}
                </ul>
              </div>
            )}
          </>
        )
      )}
    </section>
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
          {packages.some((p) => p.registryType !== "oci") && (
            <Badge variant="outline">Package</Badge>
          )}
          {packages.some((p) => p.registryType === "oci") && (
            <Badge variant="outline">Image</Badge>
          )}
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
                    {p.registryType === "oci" ? "image" : p.registryType}{" "}
                    {p.identifier}
                    {p.version && ` ${p.version}`}
                  </span>
                  <span className="text-caption text-muted-foreground">
                    {p.usable
                      ? p.registryType === "oci"
                        ? "Studio pulls it and runs it in a VM of its own"
                        : "Studio installs it and runs it in a VM of its own"
                      : `Studio can't run it: ${p.unusable}`}
                  </span>
                </dd>
              ))}
            </dl>
          )}
          {!settable && (
            <p className="text-muted-foreground">
              Studio can't set this server up: it has no remote Studio reaches,
              and no package or container image it can run.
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
