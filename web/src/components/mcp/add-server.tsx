import { useState } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { useNavigate } from "@tanstack/react-router"
import { toast } from "sonner"
import { AssignmentPicker, type Assignment } from "@/components/mcp/assignments"
import {
  McpFieldInput,
  newValue,
  useFieldSecrets,
} from "@/components/mcp/fields"
import { refreshMcp } from "@/components/mcp/tools"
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
import { errorMessage, fetchClient } from "@/lib/api/client"
import type { McpParsed } from "@/lib/mcp"

const example = `{
  "mcpServers": {
    "linear": {
      "type": "http",
      "url": "https://mcp.linear.app/mcp",
      "headers": { "Authorization": "Bearer \${LINEAR_API_KEY}" }
    }
  }
}`

export function AddServerDialog({
  env,
  open,
  onOpenChange,
}: {
  env: string
  open: boolean
  onOpenChange: (open: boolean) => void
}) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-xl lg:max-w-2xl">
        {/* The form, and any value typed in it, exists only while the dialog is open. */}
        <AddServerForm env={env} onDone={() => onOpenChange(false)} />
      </DialogContent>
    </Dialog>
  )
}

/**
 * Adds a server in two steps: the Custom JSON, which Studio reads without storing anything,
 * then a form of the fields it found, the name and the computers. Create has Studio connect
 * and list the tools, and the server's page opens on them.
 */
function AddServerForm({ env, onDone }: { env: string; onDone: () => void }) {
  const queryClient = useQueryClient()
  const navigate = useNavigate()
  const secrets = useFieldSecrets(env)
  const [json, setJson] = useState("")
  const [parsed, setParsed] = useState<McpParsed>()
  const [remote, setRemote] = useState(0)
  const [title, setTitle] = useState("")
  const [slug, setSlug] = useState("")
  const [values, setValues] = useState<Record<string, string>>({})
  const [secretIds, setSecretIds] = useState<Record<string, string>>({})
  const [assignment, setAssignment] = useState<Assignment>({
    all: true,
    ids: [],
  })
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

  const read = async () => {
    setBusy(true)
    setError(undefined)
    const { data, error: err } = await fetchClient
      .POST("/api/environments/{env}/mcp/parse", {
        params: { path: { env } },
        body: { json },
      })
      .catch((e: unknown) => ({ data: undefined, error: e }))
    setBusy(false)
    if (!data) {
      setError(errorMessage(err))
      return
    }
    setParsed(data)
    setRemote(0)
    setTitle(data.title)
    setSlug(data.slug)
    setValues({})
    setSecretIds({})
  }

  const create = async () => {
    if (!r) return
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
          json,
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
    setBusy(false)
    if (!data) {
      setError(errorMessage(err))
      return
    }
    refreshMcp(queryClient)
    void queryClient.invalidateQueries({
      queryKey: ["get", "/api/environments/{env}/secrets"],
    })
    toast.success(`${data.title} is set up`, {
      description: "Choose what agents may do with each tool.",
    })
    onDone()
    void navigate({
      to: "/e/$env/settings/mcp/$id",
      params: { env, id: data.id },
    })
  }

  if (!parsed)
    return (
      <form
        className="grid min-w-0 gap-4"
        onSubmit={(e) => {
          e.preventDefault()
          void read()
        }}
      >
        <DialogHeader>
          <DialogTitle>Add MCP server</DialogTitle>
          <DialogDescription>
            Studio connects to the server itself and keeps its keys. Agents
            reach it through Studio, and you choose what they may call.
          </DialogDescription>
        </DialogHeader>
        <Field>
          <FieldLabel htmlFor="mcp-json">Custom JSON</FieldLabel>
          <textarea
            id="mcp-json"
            autoFocus
            rows={10}
            spellCheck={false}
            placeholder={example}
            value={json}
            aria-invalid={!!error}
            onChange={(e) => setJson(e.target.value)}
            className={`${textareaClass} max-h-96 min-h-40 aria-invalid:border-destructive`}
          />
          <FieldDescription>
            A server.json with remotes, or a Claude-style mcpServers entry of
            type http or sse. Studio runs only servers reached at a URL for now.
          </FieldDescription>
        </Field>
        {error && <FieldError>{error}</FieldError>}
        <DialogFooter>
          <Button type="submit" disabled={!json.trim() || busy}>
            {busy && <Spinner />}
            Next
          </Button>
        </DialogFooter>
      </form>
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
