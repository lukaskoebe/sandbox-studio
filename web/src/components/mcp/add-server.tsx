import { Fragment, useEffect, useRef, useState } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { useNavigate } from "@tanstack/react-router"
import { toast } from "sonner"
import { CaretRightIcon } from "@phosphor-icons/react"
import { AssignmentPicker, type Assignment } from "@/components/mcp/assignments"
import {
  RegistrySearch,
  TemplatePicker,
  useTemplates,
} from "@/components/mcp/catalog"
import {
  McpFieldInput,
  newValue,
  switchable,
  useFieldSecrets,
} from "@/components/mcp/fields"
import { ImageFacts } from "@/components/mcp/image"
import {
  PackageCommand,
  PlaceholderMode,
  hostless,
  placeholderBody,
} from "@/components/mcp/package"
import {
  CompanionFields,
  companionMissing,
  fromDraft,
  type CompanionDraft,
} from "@/components/mcp/companions"
import {
  SettingsGroup,
  extrasBody,
  extrasProblem,
  type ExtraDraft,
} from "@/components/mcp/extras"
import { refreshMcp } from "@/components/mcp/tools"
import { refreshDecisions } from "@/components/approval-decision"
import { textareaClass } from "@/components/memory-dialogs"
import { Ident } from "@/components/ident"
import { Button } from "@/components/ui/button"
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/components/ui/collapsible"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import {
  Field,
  FieldDescription,
  FieldError,
  FieldLabel,
  FieldTitle,
} from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { Spinner } from "@/components/ui/spinner"
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs"
import { errorMessage, fetchClient } from "@/lib/api/client"
import {
  packageLabel,
  policyHints,
  policyLabels,
  type McpField,
  type McpParsed,
  type McpPolicy,
  type McpSource,
  type McpTemplate,
  type SetupProposal,
} from "@/lib/mcp"

const example = `https://mcp.example.com/mcp

or

{
  "mcpServers": {
    "tracker": {
      "type": "http",
      "url": "https://mcp.example.com/mcp",
      "headers": { "Authorization": "Bearer \${TRACKER_API_KEY}" }
    }
  }
}`

type Tab = "templates" | "registry" | "json"

/**
 * Where the Add server dialog starts: a tab, a search of the registry, or straight at the
 * setup of a template or registry entry. From an mcp.connect card it also names the computer
 * that asked, which gets the server, and the card, which the new server answers.
 */
export type AddServerStart = {
  tab?: Tab
  search?: string
  source?: McpSource
  /** The computer an agent asked from: the server is assigned to it. */
  sandboxId?: string
  /** The mcp.connect card the new server answers, as Give access does. */
  approvalId?: string
  /** Who asked and why, in a line above the form. */
  request?: string
  /**
   * A setup an agent proposed on the card (studio mcp propose): the form opens with its
   * choices, secret fields empty for you, and its tool policies to keep or drop.
   */
  proposal?: SetupProposal
}

/** A policy kept from a proposal, or default for the one Studio starts the tool at. */
type KeptPolicy = McpPolicy | "default"

export function AddServerDialog({
  env,
  open,
  onOpenChange,
  start,
}: {
  env: string
  open: boolean
  onOpenChange: (open: boolean) => void
  start?: AddServerStart
}) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-xl lg:max-w-2xl">
        {/* The form, and any value typed in it, exists only while the dialog is open. */}
        <AddServerForm
          env={env}
          start={start}
          onDone={() => onOpenChange(false)}
        />
      </DialogContent>
    </Dialog>
  )
}

/** What a pick is called, for the spinner on what was picked. */
function sourceKey(source: McpSource) {
  if ("template" in source) return source.template
  if ("registry" in source) return source.registry.name
  return "json"
}

/**
 * The first way to reach a server: its first remote, else its first package Studio can run, an
 * npm or PyPI one before a container image, which takes a bigger VM.
 */
function firstWay(p: McpParsed) {
  if ((p.remotes?.length ?? 0) > 0) return "r0"
  const usable = (p.packages ?? []).map((x) => !x.unusable && x.registry)
  const pkg = usable.findIndex((x) => x && x !== "oci")
  const i = pkg >= 0 ? pkg : usable.indexOf("oci")
  return i >= 0 ? `p${i}` : "r0"
}

/**
 * Adds a server in two steps: where it comes from, which Studio reads without storing
 * anything, then a form of the fields it found, the name and the computers. A server comes
 * from one of Studio's templates, the MCP Registry, or Custom JSON. It is reached at a remote
 * URL, or it is a package, which Studio installs and runs in a VM of its own: the form shows
 * the exact commands. Create has Studio connect and list the tools of a remote server, or
 * start a package's install, and the server's page opens; from an mcp.connect card, the
 * computer that asked gets it, and the card is answered.
 */
function AddServerForm({
  env,
  start,
  onDone,
}: {
  env: string
  start?: AddServerStart
  onDone: () => void
}) {
  const queryClient = useQueryClient()
  const navigate = useNavigate()
  const secrets = useFieldSecrets(env)
  const templates = useTemplates()
  const [tab, setTab] = useState<Tab>(
    start?.tab ?? (start?.search ? "registry" : "templates")
  )
  const [json, setJson] = useState("")
  const [source, setSource] = useState<McpSource>()
  const [picking, setPicking] = useState<string>()
  const [parsed, setParsed] = useState<McpParsed>()
  // r<i> is the i-th remote, p<i> the i-th package.
  const [way, setWay] = useState("r0")
  const [title, setTitle] = useState("")
  const [slug, setSlug] = useState("")
  const [values, setValues] = useState<Record<string, string>>({})
  const [secretIds, setSecretIds] = useState<Record<string, string>>({})
  // A package's secret fields in placeholder mode: the hosts typed, by field.
  const [placeholders, setPlaceholders] = useState<Record<string, string>>({})
  // A package's companion programs, in the form's advanced part.
  const [companions, setCompanions] = useState<CompanionDraft[]>([])
  // Variables or headers the server.json doesn't declare, which the user adds.
  const [extras, setExtras] = useState<ExtraDraft[]>([])
  // Fields switched between a value and a secret, by name: true is a secret.
  const [secretSwitch, setSecretSwitch] = useState<Record<string, boolean>>({})
  const [assignment, setAssignment] = useState<Assignment>(
    start?.sandboxId
      ? { all: false, ids: [start.sandboxId] }
      : { all: true, ids: [] }
  )
  // The tool policies an agent proposed: each starts as Studio sets it, the agent's beside it,
  // and only what you pick is set. A proposed Allow is never chosen for you.
  const [policies, setPolicies] = useState<Record<string, KeptPolicy>>(
    Object.fromEntries(
      Object.keys(start?.proposal?.toolPolicies ?? {}).map((t) => [
        t,
        "default",
      ])
    )
  )
  const [error, setError] = useState<string>()
  const [busy, setBusy] = useState(false)

  const remotes = parsed?.remotes ?? []
  const packages = parsed?.packages ?? []
  const pkgIndex = way.startsWith("p") ? Number(way.slice(1)) : undefined
  const remote = pkgIndex === undefined ? Number(way.slice(1)) : 0
  const r = pkgIndex === undefined ? remotes[remote] : undefined
  const pkg = pkgIndex === undefined ? undefined : packages[pkgIndex]
  const ways = [
    ...remotes.map((x, i) => ({ value: `r${i}`, label: x.url })),
    ...packages.flatMap((x, i) =>
      x.unusable ? [] : [{ value: `p${i}`, label: packageLabel(x) }]
    ),
  ]
  const given = new Set((r ?? pkg)?.given ?? [])
  const original = (r ?? pkg)?.fields ?? []
  const declared = original.map((f) =>
    f.name in secretSwitch ? { ...f, secret: secretSwitch[f.name] } : f
  )
  const switched = Object.fromEntries(
    original.flatMap((f) =>
      f.name in secretSwitch && secretSwitch[f.name] !== f.secret
        ? [[f.name, secretSwitch[f.name]]]
        : []
    )
  )
  const givenSecret = declared.filter(
    (f) => given.has(f.name) && f.secret
  ).length
  const fields = declared.filter((f) => !given.has(f.name))
  // A package's environment variables, or a remote's headers, group with the extra ones.
  const kind = pkg ? "env" : "header"
  const grouped = fields.filter((f) => f.in === kind)
  const others = fields.filter((f) => f.in !== kind)
  const extraPart = extrasBody(extras)
  const extraGap = extrasProblem(
    extras,
    declared.filter((f) => f.in === kind).map((f) => f.name)
  )
  // A registry entry that declares nothing: its docs may name what it needs.
  const undeclared = !!source && "registry" in source && declared.length === 0
  const noHosts = pkg ? hostless(placeholders) : []
  // Companions run beside a package's program, not in a container.
  const companionable = !!pkg && pkg.registry !== "oci"
  const companionGap = companionable ? companionMissing(companions) : undefined
  const missing = fields.filter(
    (f) =>
      f.required &&
      (f.secret
        ? (secretIds[f.name] ?? newValue) === newValue && !values[f.name]
        : !values[f.name] && !f.default)
  )
  const template =
    source && "template" in source
      ? templates.data?.find((t) => t.id === source.template)
      : undefined

  const fieldInput = (f: McpField) => (
    <Fragment key={`${way}-${f.name}`}>
      <McpFieldInput
        id={`mcp-field-${f.name}`}
        field={f}
        value={values[f.name] ?? ""}
        onValue={(v) => setValues((cur) => ({ ...cur, [f.name]: v }))}
        secretId={secretIds[f.name]}
        onSecretId={(id) => setSecretIds((cur) => ({ ...cur, [f.name]: id }))}
        secrets={secrets}
        kept={
          pkg && f.secret ? (
            "Kept in Studio's vault. Computers never see it."
          ) : r && f.secret ? (
            <>
              Kept in Studio's vault and sent only to{" "}
              <span className="font-mono font-semibold text-foreground">
                {urlHost(r.url)}
              </span>
              . Computers never see it.
            </>
          ) : undefined
        }
        onSecret={
          switchable(f)
            ? (secret) => {
                setSecretSwitch((cur) => ({ ...cur, [f.name]: secret }))
                // A value has no placeholder mode.
                if (!secret)
                  setPlaceholders((cur) => {
                    const next = { ...cur }
                    delete next[f.name]
                    return next
                  })
              }
            : undefined
        }
      />
      {pkg && f.secret && (
        <PlaceholderMode
          field={f}
          hosts={placeholders[f.name]}
          onHosts={(h) =>
            setPlaceholders((cur) => {
              const next = { ...cur }
              if (h === undefined) delete next[f.name]
              else next[f.name] = h
              return next
            })
          }
        />
      )}
    </Fragment>
  )

  const read = async (from: McpSource) => {
    setBusy(true)
    setPicking(sourceKey(from))
    setError(undefined)
    const { data, error: err } = await fetchClient
      .POST("/api/environments/{env}/mcp/parse", {
        params: { path: { env } },
        body: from,
      })
      .catch((e: unknown) => ({ data: undefined, error: e }))
    setBusy(false)
    setPicking(undefined)
    if (!data) {
      setError(errorMessage(err))
      return false
    }
    setSource(from)
    setParsed(data)
    setWay(firstWay(data))
    setPlaceholders({})
    setCompanions([])
    setExtras([])
    setTitle(data.title)
    setSlug(data.slug)
    setValues({})
    setSecretIds({})
    setSecretSwitch({})
    return true
  }

  // An agent's proposal fills the form in as it chose: how Studio runs it, the name, the
  // plain values, the fields it made secret and the computers. Secret fields stay empty.
  const prefill = (p: SetupProposal) => {
    setWay(p.package != null ? `p${p.package}` : `r${p.remote ?? 0}`)
    setTitle(p.title)
    setSlug(p.slug)
    setValues(p.values ?? {})
    setSecretSwitch(p.secretFields ?? {})
    setAssignment(
      p.computers === "all"
        ? { all: true, ids: [] }
        : { all: false, ids: p.sandboxIds ?? [] }
    )
  }

  // A card's Set up starts at the template's or entry's form, once. Until that read ends the
  // dialog shows a spinner; Back later goes to the list of sources.
  const started = useRef(false)
  const [starting, setStarting] = useState(Boolean(start?.source))
  useEffect(() => {
    if (started.current || !start?.source) return
    started.current = true
    const proposal = start.proposal
    void read(start.source)
      .then((ok) => {
        if (ok && proposal) prefill(proposal)
      })
      .finally(() => setStarting(false))
  }, [])

  const create = async () => {
    if (!(r || pkg) || !source) return
    setBusy(true)
    setError(undefined)
    const typed = Object.fromEntries(
      fields.flatMap((f) =>
        values[f.name] &&
        (!f.secret || (secretIds[f.name] ?? newValue) === newValue)
          ? [[f.name, values[f.name]]]
          : []
      )
    )
    const chosen = Object.fromEntries(
      fields.flatMap((f) =>
        f.secret && secretIds[f.name] && secretIds[f.name] !== newValue
          ? [[f.name, secretIds[f.name]]]
          : []
      )
    )
    const { data, error: err } = await fetchClient
      .POST("/api/environments/{env}/mcp", {
        params: { path: { env } },
        body: {
          ...source,
          remote: pkg ? undefined : remote,
          package: pkgIndex,
          placeholders: pkg
            ? { ...placeholderBody(placeholders), ...extraPart.placeholders }
            : undefined,
          companions:
            companionable && companions.length > 0
              ? companions.map(fromDraft)
              : undefined,
          extras: extraPart.extras,
          title: title.trim() || undefined,
          slug: slug.trim() || undefined,
          values: { ...typed, ...extraPart.values },
          secretIds: { ...chosen, ...extraPart.secretIds },
          secretFields: Object.keys(switched).length > 0 ? switched : undefined,
          assignAll: assignment.all,
          sandboxIds: assignment.all ? undefined : assignment.ids,
        },
      })
      .catch((e: unknown) => ({ data: undefined, error: e }))
    if (!data) {
      setBusy(false)
      setError(errorMessage(err))
      return
    }
    refreshMcp(queryClient)
    void queryClient.invalidateQueries({
      queryKey: ["get", "/api/environments/{env}/secrets"],
    })
    const open = () =>
      void navigate({
        to: "/e/$env/settings/mcp/$id",
        params: { env, id: data.id },
      })
    if (start?.approvalId) {
      // The card that asked is answered with the new server, as Give access does.
      const answered = await fetchClient
        .POST("/api/environments/{env}/approvals/{id}/decide", {
          params: { path: { env, id: start.approvalId } },
          body: {
            action: "allow",
            scope: "environment",
            mcpId: data.id,
            options: Object.values(policies).some((v) => v !== "default")
              ? {
                  policies: Object.fromEntries(
                    Object.entries(policies).filter(([, v]) => v !== "default")
                  ),
                }
              : undefined,
          },
        })
        .catch((e: unknown) => ({ data: undefined, error: e }))
      refreshDecisions(queryClient)
      setBusy(false)
      if (!answered.data)
        toast.error(
          `${data.title} is set up, but the request wasn't answered`,
          {
            description: errorMessage(answered.error),
          }
        )
      else
        toast.success(
          pkg
            ? `${data.title} is given, and installs now`
            : `${data.title} is set up and given`,
          {
            description:
              "The agent sees its tools after a restart: Restart to apply, on the computer's screen.",
            action: { label: pkg ? "Its page" : "Tools", onClick: open },
          }
        )
      onDone()
      return
    }
    setBusy(false)
    toast.success(
      pkg ? `${data.title} is installing` : `${data.title} is set up`,
      {
        description: pkg
          ? "Studio installs it in a VM of its own; its page shows how that goes."
          : data.auth === "oauth"
            ? "Sign in on its page for Studio to list its tools."
            : "Choose what agents may do with each tool.",
      }
    )
    onDone()
    open()
  }

  if (!parsed && starting)
    return (
      <div className="grid min-w-0 gap-4">
        <DialogHeader>
          <DialogTitle>Add MCP server</DialogTitle>
          <DialogDescription>Reading the server…</DialogDescription>
        </DialogHeader>
        <Spinner className="mx-auto block" />
      </div>
    )

  if (!parsed)
    return (
      <div className="grid min-w-0 gap-4">
        <DialogHeader>
          <DialogTitle>Add MCP server</DialogTitle>
          <DialogDescription>
            Studio connects to the server, or runs it in a VM of its own, and
            keeps its keys. Agents reach it through Studio, and you choose what
            they may call.
          </DialogDescription>
        </DialogHeader>
        {start?.request && <RequestLine text={start.request} />}
        <Tabs
          value={tab}
          onValueChange={(v: Tab) => {
            setTab(v)
            setError(undefined)
          }}
          className="min-w-0"
        >
          <TabsList className="w-full">
            <TabsTrigger value="templates">Templates</TabsTrigger>
            <TabsTrigger value="registry">Registry</TabsTrigger>
            <TabsTrigger value="json">Custom JSON</TabsTrigger>
          </TabsList>
          <TabsContent value="templates" className="pt-2">
            <TemplatePicker
              onPick={(s) => void read(s)}
              busy={busy ? picking : undefined}
            />
          </TabsContent>
          <TabsContent value="registry" className="pt-2">
            <RegistrySearch
              initial={start?.search}
              onPick={(s) => void read(s)}
              onEdit={(draft) => {
                setJson(draft)
                setTab("json")
                setError(undefined)
              }}
              busy={busy ? picking : undefined}
            />
          </TabsContent>
          <TabsContent value="json" className="pt-2">
            <form
              className="grid min-w-0 gap-4"
              onSubmit={(e) => {
                e.preventDefault()
                void read({ json })
              }}
            >
              <Field>
                <FieldLabel htmlFor="mcp-json" className="sr-only">
                  Custom JSON
                </FieldLabel>
                <textarea
                  id="mcp-json"
                  rows={10}
                  spellCheck={false}
                  placeholder={example}
                  value={json}
                  aria-invalid={!!error}
                  onChange={(e) => setJson(e.target.value)}
                  className={`${textareaClass} max-h-96 min-h-40 aria-invalid:border-destructive`}
                />
                <FieldDescription>
                  The link the server answers at, alone; or a server.json with
                  remotes or packages; or a Claude-style mcpServers entry: of
                  type http or sse with a url, an npx or uvx command with an
                  exact version, or docker run with an image. Studio runs a
                  package or an image in a VM of its own.
                </FieldDescription>
              </Field>
              <DialogFooter>
                <Button type="submit" disabled={!json.trim() || busy}>
                  {busy && <Spinner />}
                  Next
                </Button>
              </DialogFooter>
            </form>
          </TabsContent>
        </Tabs>
        {error && <FieldError>{error}</FieldError>}
      </div>
    )

  return (
    <form
      className="grid min-w-0 grid-cols-1 gap-4"
      onSubmit={(e) => {
        e.preventDefault()
        void create()
      }}
    >
      <DialogHeader>
        <DialogTitle>Add {parsed.title}</DialogTitle>
        <DialogDescription>
          {parsed.description ||
            "Fill in what the server needs. Studio connects with it and lists the tools before it saves anything."}
        </DialogDescription>
      </DialogHeader>
      {start?.request && <RequestLine text={start.request} />}
      {template && <KeyHelp template={template} />}
      {source && "registry" in source && (
        <p className="text-xs text-muted-foreground">
          From the MCP Registry:{" "}
          <span className="font-mono">
            {source.registry.name} {source.registry.version}
          </span>
          . Studio keeps its server.json.
        </p>
      )}
      {ways.length > 1 ? (
        <Field>
          <FieldLabel htmlFor="mcp-remote">
            {packages.length > 0 ? "How Studio runs it" : "Remote"}
          </FieldLabel>
          <Select
            value={way}
            onValueChange={(v) => {
              if (!v) return
              setWay(v)
              setValues({})
              setSecretIds({})
              setPlaceholders({})
              setExtras([])
            }}
            items={Object.fromEntries(ways.map((w) => [w.value, w.label]))}
          >
            <SelectTrigger id="mcp-remote" className="w-full font-mono">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {ways.map((w) => (
                <SelectItem key={w.value} value={w.value} className="font-mono">
                  {w.label}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </Field>
      ) : (
        r && (
          <p className="grid gap-0.5 text-xs">
            <span className="text-muted-foreground">
              {r.transport === "sse" ? "SSE" : "Streamable HTTP"} at
            </span>
            <Ident>{r.url}</Ident>
          </p>
        )
      )}
      {packages
        .filter((x) => x.unusable)
        .map((x) => (
          <p
            key={`${x.registry}:${x.package}`}
            className="text-xs wrap-anywhere text-muted-foreground"
          >
            Studio can't use{" "}
            <span className="font-mono">{packageLabel(x)}</span>: {x.unusable}
          </p>
        ))}
      {pkg?.image && <ImageFacts image={pkg.image} />}
      {pkg?.registry === "oci" && !pkg.image && (
        <p className="text-xs text-muted-foreground">
          The image's registry didn't answer. Studio looks the image up again
          when it installs the server, and pins what the tag means then.
        </p>
      )}
      {pkg?.command && <PackageCommand command={pkg.command} />}
      <div className="grid items-start gap-4 sm:grid-cols-2">
        <Field>
          <FieldLabel htmlFor="mcp-title">Title</FieldLabel>
          <Input
            id="mcp-title"
            autoComplete="off"
            maxLength={100}
            value={title}
            onChange={(e) => setTitle(e.target.value)}
          />
        </Field>
        <Field>
          <FieldLabel htmlFor="mcp-slug">Name</FieldLabel>
          <Input
            id="mcp-slug"
            autoComplete="off"
            spellCheck={false}
            maxLength={32}
            className="font-mono"
            value={slug}
            onChange={(e) =>
              setSlug(e.target.value.toLowerCase().replace(/[^a-z0-9-]/g, "-"))
            }
          />
          <FieldDescription>
            What agents call it. Lower case, digits and dashes.
          </FieldDescription>
        </Field>
      </div>
      {others.map(fieldInput)}
      {r && fields.length === 0 && given.size === 0 && !undeclared && (
        <p className="text-xs text-muted-foreground">
          This server takes no key. If it wants a sign-in, Studio sets it up
          waiting for one, and you sign in on its page.
        </p>
      )}
      {(r || pkg) && (
        <SettingsGroup
          kind={kind}
          drafts={extras}
          onDrafts={setExtras}
          secrets={secrets}
          pkg={!!pkg}
          idPrefix="mcp-extra"
          hint={
            undeclared &&
            (pkg
              ? "This server's registry entry declares no settings. If its docs name environment variables (such as an URL or token), add them below."
              : "This server's registry entry declares no settings. If it wants a sign-in, Studio sets it up waiting for one. If its docs name headers (such as a token), add them below.")
          }
          note={
            pkg
              ? "The server's process gets them when it starts. A secret is kept in Studio's vault and never shown again."
              : "Studio sends them with every request to the server, and computers never see them. A secret is kept in Studio's vault and never shown again."
          }
        >
          {grouped.map(fieldInput)}
        </SettingsGroup>
      )}
      {given.size > 0 && (
        <p className="text-xs text-muted-foreground">
          The JSON already holds{" "}
          {[...given].map((g, i) => (
            <span key={g}>
              {i > 0 && ", "}
              <span className="font-mono">{g}</span>
            </span>
          ))}
          .
          {givenSecret === given.size
            ? ` Studio keeps ${given.size === 1 ? "it" : "them"} in its vault.`
            : givenSecret > 0 && " Studio keeps the secret ones in its vault."}
        </p>
      )}
      {Object.keys(policies).length > 0 && (
        <ProposedPolicies
          policies={policies}
          suggested={
            (start?.proposal?.toolPolicies ?? {}) as Record<string, McpPolicy>
          }
          onChange={setPolicies}
        />
      )}
      <Field>
        <FieldTitle>Computers</FieldTitle>
        <AssignmentPicker
          env={env}
          value={assignment}
          onChange={setAssignment}
        />
      </Field>
      {companionable && (
        <Collapsible defaultOpen={companions.length > 0}>
          <CollapsibleTrigger className="group inline-flex cursor-pointer items-center gap-1 text-xs text-muted-foreground hover:text-foreground">
            <CaretRightIcon className="size-3 shrink-0 transition-transform group-data-[panel-open]:rotate-90" />
            Advanced
          </CollapsibleTrigger>
          <CollapsibleContent className="grid min-w-0 gap-2 pt-2">
            <FieldTitle>Companion programs</FieldTitle>
            <p className="text-xs text-muted-foreground">
              Programs that run next to the server's program in its VM, such as
              a daemon it is a client of. The install downloads them.
            </p>
            <CompanionFields
              env={env}
              value={companions}
              onChange={setCompanions}
              idPrefix="mcp-new-companion"
            />
          </CollapsibleContent>
        </Collapsible>
      )}
      {error && <FieldError>{error}</FieldError>}
      <DialogFooter>
        <Button
          type="button"
          variant="outline"
          onClick={() => {
            setParsed(undefined)
            setSource(undefined)
            setError(undefined)
          }}
        >
          Back
        </Button>
        <Button
          type="submit"
          disabled={
            busy ||
            ways.length === 0 ||
            missing.length > 0 ||
            noHosts.length > 0 ||
            !slug.trim() ||
            !!companionGap ||
            !!extraGap
          }
          title={
            missing.length > 0
              ? `Fill in ${missing.map((f) => f.name).join(", ")}`
              : noHosts.length > 0
                ? `Name the hosts for ${noHosts.join(", ")}`
                : (companionGap ?? extraGap)
          }
        >
          {busy && <Spinner />}
          {busy ? (pkg ? "Adding…" : "Connecting…") : "Add server"}
        </Button>
      </DialogFooter>
    </form>
  )
}

const keptLabels: Record<KeptPolicy, string> = {
  ...policyLabels,
  default: "As Studio sets it",
}

/** The host of a remote's URL, which may hold {variables}. */
function urlHost(url: string) {
  try {
    return new URL(url).hostname || url
  } catch {
    return url.replace(/^[a-z]+:\/\//i, "").split("/")[0]
  }
}

/**
 * The tool policies an agent proposed with a setup. Each starts at the one Studio starts the
 * tool at (read-only tools allowed, the rest at review), with the agent's beside it: you pick
 * one, or take all of the agent's with a button. Studio sets what you pick, as yours, once the
 * server lists the tools.
 */
function ProposedPolicies({
  policies,
  suggested,
  onChange,
}: {
  policies: Record<string, KeptPolicy>
  suggested: Record<string, McpPolicy>
  onChange: (next: Record<string, KeptPolicy>) => void
}) {
  const taken = Object.entries(suggested).every(([t, v]) => policies[t] === v)
  return (
    <Field>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <FieldTitle>Tool policies the agent suggests</FieldTitle>
        <Button
          type="button"
          variant="ghost"
          size="xs"
          disabled={taken}
          onClick={() => onChange({ ...policies, ...suggested })}
        >
          Use the agent's suggestions
        </Button>
      </div>
      <ul
        aria-label="Proposed tool policies"
        className="grid min-w-0 divide-y rounded-lg text-xs ring-1 ring-foreground/10"
      >
        {Object.entries(policies).map(([tool, policy]) => (
          <li
            key={tool}
            aria-label={tool}
            className="flex min-w-0 items-center justify-between gap-2 px-2.5 py-1.5"
          >
            <span className="grid min-w-0">
              <span className="font-mono break-all">{tool}</span>
              <span className="text-caption text-muted-foreground">
                Agent suggests: {policyLabels[suggested[tool]]}
              </span>
            </span>
            <Select
              value={policy}
              onValueChange={(v) =>
                onChange({
                  ...policies,
                  [tool]: v ?? "default",
                })
              }
              items={keptLabels}
            >
              <SelectTrigger
                size="sm"
                aria-label={`Policy of ${tool}`}
                className="w-40 shrink-0"
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {(["allow", "review", "off", "default"] as const).map((v) => (
                  <SelectItem
                    key={v}
                    value={v}
                    title={v === "default" ? undefined : policyHints[v]}
                  >
                    {keptLabels[v]}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </li>
        ))}
      </ul>
      <FieldDescription>
        Studio sets what you pick, as yours, once the server lists its tools.
        &ldquo;As Studio sets it&rdquo; leaves read-only tools allowed and the
        rest at review.
      </FieldDescription>
    </Field>
  )
}

/** Who asked for a server and why, from an mcp.connect card. */
function RequestLine({ text }: { text: string }) {
  return (
    <p className="rounded-md bg-muted/50 px-2.5 py-2 text-xs break-words whitespace-pre-wrap">
      {text}
    </p>
  )
}

/** What key a template takes and where to make one, with the provider's docs. */
function KeyHelp({ template: t }: { template: McpTemplate }) {
  return (
    <div className="grid gap-1 rounded-md bg-muted/50 px-2.5 py-2 text-xs">
      <p>
        <span className="font-medium">{t.key}:</span> {t.keyHelp}
      </p>
      {t.note && <p className="text-muted-foreground">{t.note}</p>}
      <p className="flex flex-wrap gap-x-3">
        {t.keyUrl && (
          <a
            href={t.keyUrl}
            target="_blank"
            rel="noreferrer"
            className="underline underline-offset-4"
          >
            Make a key
          </a>
        )}
        <a
          href={t.docs}
          target="_blank"
          rel="noreferrer"
          className="underline underline-offset-4"
        >
          {t.title}'s docs
        </a>
      </p>
    </div>
  )
}
