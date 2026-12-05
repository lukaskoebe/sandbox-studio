import { useEffect, useRef, useState } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { useNavigate } from "@tanstack/react-router"
import { toast } from "sonner"
import { AssignmentPicker, type Assignment } from "@/components/mcp/assignments"
import {
  RegistrySearch,
  TemplatePicker,
  useTemplates,
} from "@/components/mcp/catalog"
import {
  McpFieldInput,
  newValue,
  useFieldSecrets,
} from "@/components/mcp/fields"
import { refreshMcp } from "@/components/mcp/tools"
import { refreshDecisions } from "@/components/approval-decision"
import { textareaClass } from "@/components/memory-dialogs"
import { Ident } from "@/components/ident"
import { Button } from "@/components/ui/button"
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
import type { McpParsed, McpSource, McpTemplate } from "@/lib/mcp"

const example = `{
  "mcpServers": {
    "linear": {
      "type": "http",
      "url": "https://mcp.linear.app/mcp",
      "headers": { "Authorization": "Bearer \${LINEAR_API_KEY}" }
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
}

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
 * Adds a server in two steps: where it comes from, which Studio reads without storing
 * anything, then a form of the fields it found, the name and the computers. A server comes
 * from one of Studio's templates, the MCP Registry, or Custom JSON. Create has Studio connect
 * and list the tools, and the server's page opens on them; from an mcp.connect card, the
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
  const [remote, setRemote] = useState(0)
  const [title, setTitle] = useState("")
  const [slug, setSlug] = useState("")
  const [values, setValues] = useState<Record<string, string>>({})
  const [secretIds, setSecretIds] = useState<Record<string, string>>({})
  const [assignment, setAssignment] = useState<Assignment>(
    start?.sandboxId
      ? { all: false, ids: [start.sandboxId] }
      : { all: true, ids: [] }
  )
  const [error, setError] = useState<string>()
  const [busy, setBusy] = useState(false)

  const r = parsed?.remotes?.[remote]
  const given = new Set(r?.given ?? [])
  const fields = (r?.fields ?? []).filter((f) => !given.has(f.name))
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
      return
    }
    setSource(from)
    setParsed(data)
    setRemote(0)
    setTitle(data.title)
    setSlug(data.slug)
    setValues({})
    setSecretIds({})
  }

  // A card's Set up starts at the template's or entry's form, once.
  const started = useRef(false)
  useEffect(() => {
    if (started.current || !start?.source) return
    started.current = true
    void read(start.source)
  }, [])

  const create = async () => {
    if (!r || !source) return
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
          remote,
          title: title.trim() || undefined,
          slug: slug.trim() || undefined,
          values: typed,
          secretIds: chosen,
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
          body: { action: "allow", scope: "environment", mcpId: data.id },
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
        toast.success(`${data.title} is set up and given`, {
          description:
            "The agent sees its tools after a restart: Restart to apply, on the computer's screen.",
          action: { label: "Tools", onClick: open },
        })
      onDone()
      return
    }
    setBusy(false)
    toast.success(`${data.title} is set up`, {
      description: "Choose what agents may do with each tool.",
    })
    onDone()
    open()
  }

  if (!parsed && start?.source && (busy || !error))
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
            Studio connects to the server itself and keeps its keys. Agents
            reach it through Studio, and you choose what they may call.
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
                  A server.json with remotes, or a Claude-style mcpServers entry
                  of type http or sse. Studio runs only servers reached at a URL
                  for now.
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
      className="grid min-w-0 gap-4"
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
      {(parsed.remotes?.length ?? 0) > 1 ? (
        <Field>
          <FieldLabel htmlFor="mcp-remote">Remote</FieldLabel>
          <Select
            value={String(remote)}
            onValueChange={(v) => {
              setRemote(Number(v))
              setValues({})
              setSecretIds({})
            }}
            items={Object.fromEntries(
              (parsed.remotes ?? []).map((x, i) => [String(i), x.url])
            )}
          >
            <SelectTrigger id="mcp-remote" className="w-full font-mono">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {(parsed.remotes ?? []).map((x, i) => (
                <SelectItem key={i} value={String(i)} className="font-mono">
                  {x.url}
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
      {fields.map((f) => (
        <McpFieldInput
          key={`${remote}-${f.name}`}
          id={`mcp-field-${f.name}`}
          field={f}
          value={values[f.name] ?? ""}
          onValue={(v) => setValues((cur) => ({ ...cur, [f.name]: v }))}
          secretId={secretIds[f.name]}
          onSecretId={(id) => setSecretIds((cur) => ({ ...cur, [f.name]: id }))}
          secrets={secrets}
        />
      ))}
      {r && fields.length === 0 && given.size === 0 && (
        <p className="text-xs text-muted-foreground">
          This server takes no key. If it wants you to sign in, Studio can't set
          it up yet: sign-ins come later.
        </p>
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
          . Studio keeps {given.size === 1 ? "it" : "them"} in its vault.
        </p>
      )}
      <Field>
        <FieldTitle>Computers</FieldTitle>
        <AssignmentPicker
          env={env}
          value={assignment}
          onChange={setAssignment}
        />
      </Field>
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
          disabled={busy || missing.length > 0 || !slug.trim()}
          title={
            missing.length > 0
              ? `Fill in ${missing.map((f) => f.name).join(", ")}`
              : undefined
          }
        >
          {busy && <Spinner />}
          {busy ? "Connecting…" : "Add server"}
        </Button>
      </DialogFooter>
    </form>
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
