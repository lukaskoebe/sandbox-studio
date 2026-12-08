import { useState } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import { CaretRightIcon, KeyIcon, PlusIcon, XIcon } from "@phosphor-icons/react"
import { CaddyfileEditor } from "./caddyfile-editor"
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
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
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import {
  Field,
  FieldDescription,
  FieldError,
  FieldLabel,
} from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { ScrollArea, ScrollBar } from "@/components/ui/scroll-area"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { Spinner } from "@/components/ui/spinner"
import { Textarea } from "@/components/ui/textarea"
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group"
import {
  $api,
  errorMessage,
  errorStatus,
  type Rule,
  type Sandbox,
} from "@/lib/api/client"

type Action = "allow" | "proxy" | "caddy" | "deny"
const actions: Action[] = ["allow", "proxy", "caddy", "deny"]

/** Read-only access to the host: GET and HEAD go through, everything else is refused. */
function caddyExample(host: string) {
  const upstream = /^[a-z0-9.-]+\.[a-z]+$/i.test(host)
    ? host
    : "api.example.com"
  return `@read method GET HEAD
handle @read {
  reverse_proxy https://${upstream}
}
handle {
  respond "Forbidden" 403
}`
}

export function RuleDialog({
  env,
  rule,
  sandboxes,
  open,
  onOpenChange,
}: {
  env: string
  /** The rule to edit; absent for a new rule. */
  rule?: Rule
  sandboxes: Sandbox[]
  open: boolean
  onOpenChange: (open: boolean) => void
}) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-sm [&:has(form[data-action=caddy])]:sm:max-w-3xl">
        <RuleForm
          key={rule?.id ?? "new"}
          env={env}
          rule={rule}
          sandboxes={sandboxes}
          onDone={() => onOpenChange(false)}
        />
      </DialogContent>
    </Dialog>
  )
}

/** Comma-separated ports; empty means any port, null when one is not a number from 1 to 65535. */
function parsePorts(text: string): number[] | null {
  const ports = text
    .split(",")
    .map((p) => p.trim())
    .filter(Boolean)
    .map(Number)
  return ports.every((p) => Number.isInteger(p) && p >= 1 && p <= 65535)
    ? ports
    : null
}

/** A header row in the form; the id keys the row while it is edited. */
type HeaderRow = { id: number; name: string; value: string }

let headerRowIds = 0
function headerRow(name = "", value = ""): HeaderRow {
  headerRowIds += 1
  return { id: headerRowIds, name, value }
}

/** The rows of an existing rule's headers, or one empty row to start from. */
function initialHeaders(rule?: Rule): HeaderRow[] {
  const rows = Object.entries(rule?.config.headers ?? {}).map(([name, value]) =>
    headerRow(name, value)
  )
  return rows.length ? rows : [headerRow()]
}

const headerToken = /^[!#$%&'*+\-.^_`|~0-9A-Za-z]+$/

/** Why each row cannot be sent, by index; blank rows are ignored. */
function headerProblems(rows: HeaderRow[]): (string | undefined)[] {
  const names = rows.map((r) => r.name.trim().toLowerCase())
  return rows.map((row, i) => {
    const name = row.name.trim()
    if (!name) {
      return row.value.trim() ? "Each value needs a header name." : undefined
    }
    if (!headerToken.test(name)) return `${name} is not a valid header name.`
    if (names.indexOf(names[i]) !== i) return `${name} is set more than once.`
    return undefined
  })
}

/** The headers to send, trimmed, with blank rows dropped. */
function headerPayload(rows: HeaderRow[]): Record<string, string> | undefined {
  const entries = rows
    .map((r) => [r.name.trim(), r.value.trim()] as const)
    .filter(([name, value]) => name || value)
  return entries.length ? Object.fromEntries(entries) : undefined
}

function RuleForm({
  env,
  rule,
  sandboxes,
  onDone,
}: {
  env: string
  rule?: Rule
  sandboxes: Sandbox[]
  onDone: () => void
}) {
  const queryClient = useQueryClient()
  const [host, setHost] = useState(rule?.host ?? "")
  const [ports, setPorts] = useState(rule?.ports?.join(", ") ?? "")
  const [action, setAction] = useState<Action>(
    rule?.action === "deny" ||
      rule?.action === "proxy" ||
      rule?.action === "caddy"
      ? rule.action
      : "allow"
  )
  const [headers, setHeaders] = useState(() => initialHeaders(rule))
  const [caddyfile, setCaddyfile] = useState(rule?.config.caddyfile ?? "")
  const [upstream, setUpstream] = useState(rule?.config.upstream ?? "")
  const [hostHeader, setHostHeader] = useState(rule?.config.hostHeader ?? "")
  const [sni, setSni] = useState(rule?.config.sni ?? "")
  const [ca, setCa] = useState(rule?.config.ca ?? "")
  const [advancedOpen, setAdvancedOpen] = useState(
    () => !!(upstream || hostHeader || sni || ca)
  )
  // "environment", a sandbox ID, or "teammate:" and a teammate ID.
  const [scope, setScope] = useState(
    rule?.sandboxId ??
      (rule?.teammateId ? `teammate:${rule.teammateId}` : "environment")
  )
  const teammates = $api.useQuery("get", "/api/environments/{env}/teammates", {
    params: { path: { env } },
  })
  const teammateList = teammates.data ?? []
  const mcpServers = $api.useQuery("get", "/api/environments/{env}/mcp", {
    params: { path: { env } },
  })
  // Studio's own VMs that have rules of their own: each MCP server's, and the one the rule names
  // already, such as a teammate's browser. Their values are VM IDs, as a computer's are.
  const helperScopes = new Map<string, string>(
    (mcpServers.data ?? []).flatMap((m) =>
      m.brokerSandboxId
        ? [[m.brokerSandboxId, `MCP server ${m.title}`] as const]
        : []
    )
  )
  if (rule?.sandboxId && rule.helper && !helperScopes.has(rule.sandboxId))
    helperScopes.set(
      rule.sandboxId,
      rule.helper.kind === "mcp-server"
        ? `MCP server ${rule.helper.name}`
        : `${rule.helper.name}'s browser`
    )
  // An MCP server's VM has no browser, so a rule for it can't be limited to one.
  const mcpScope =
    (mcpServers.data ?? []).some((m) => m.brokerSandboxId === scope) ||
    (rule?.helper?.kind === "mcp-server" && rule.sandboxId === scope)
  const [browserOnly, setBrowserOnly] = useState(rule?.browserOnly ?? false)
  const [note, setNote] = useState(rule?.note ?? "")
  const [formError, setFormError] = useState<string>()
  const clearFormError = () => setFormError(undefined)
  const portList = parsePorts(ports)
  const problems = headerProblems(headers)
  // Headers are only sent for proxy rules, so only proxy rules are checked.
  const headerError = action === "proxy" ? problems.find(Boolean) : undefined
  const caddyfileError = action === "caddy" && !caddyfile.trim()

  const onSaved = (saved: Rule) => {
    // The rule is saved either way; it just never applies (an address of this computer, say).
    if (saved.unreachable)
      toast.warning("No computer can reach this rule", {
        description: saved.unreachable,
        duration: 12_000,
      })
    queryClient.invalidateQueries({ queryKey: ["get", "/api/approvals"] })
    queryClient.invalidateQueries({
      queryKey: ["get", "/api/environments/{env}/approvals"],
    })
    queryClient.invalidateQueries({
      queryKey: ["get", "/api/environments/{env}/rules"],
    })
    onDone()
  }
  // A 422 explains which pattern, sandbox or header is wrong, so it stays in the form.
  const onFailed = (err: unknown) => {
    if (errorStatus(err) === 422) setFormError(errorMessage(err))
    else
      toast.error("Could not save the rule", { description: errorMessage(err) })
  }
  const create = $api.useMutation("post", "/api/environments/{env}/rules", {
    onSuccess: onSaved,
    onError: onFailed,
  })
  const update = $api.useMutation("put", "/api/environments/{env}/rules/{id}", {
    onSuccess: onSaved,
    onError: onFailed,
  })
  const saving = create.isPending || update.isPending
  const valid =
    host.trim() !== "" && portList !== null && !headerError && !caddyfileError

  const submit = () => {
    if (
      portList === null ||
      !host.trim() ||
      headerError ||
      caddyfileError ||
      saving
    )
      return
    setFormError(undefined)
    const headerValues = action === "proxy" ? headerPayload(headers) : undefined
    // Where a proxy rule sends its requests; an empty field keeps the default.
    const overrides =
      action === "proxy"
        ? {
            upstream: upstream.trim() || undefined,
            hostHeader: hostHeader.trim() || undefined,
            sni: sni.trim() || undefined,
            ca: ca.trim() || undefined,
          }
        : {}
    const config = {
      ...(action === "caddy" ? { caddyfile } : { headers: headerValues }),
      ...overrides,
    }
    const body = {
      host: host.trim(),
      ports: portList,
      action,
      sandboxId:
        scope === "environment" || scope.startsWith("teammate:")
          ? undefined
          : scope,
      teammateId: scope.startsWith("teammate:")
        ? scope.slice("teammate:".length)
        : undefined,
      browserOnly: (browserOnly && !mcpScope) || undefined,
      // The form doesn't show a rule's method and path; an allow or deny rule keeps them.
      ...(action === "allow" || action === "deny"
        ? { method: rule?.method, pathPrefix: rule?.pathPrefix }
        : {}),
      note: note.trim() || undefined,
      config: Object.values(config).some((v) => v !== undefined)
        ? config
        : undefined,
    }
    if (rule) update.mutate({ params: { path: { env, id: rule.id } }, body })
    else create.mutate({ params: { path: { env } }, body })
  }

  return (
    <form
      className="contents"
      data-action={action}
      onSubmit={(e) => {
        e.preventDefault()
        submit()
      }}
    >
      <DialogHeader>
        <DialogTitle>{rule ? "Edit rule" : "Add rule"}</DialogTitle>
        <DialogDescription>
          Allow or deny a host, proxy its requests to set headers, or handle
          them with a Caddyfile. An environment rule covers every computer.{" "}
          <a
            href="https://lukaskoebe.github.io/sandbox-studio/network/"
            target="_blank"
            rel="noreferrer"
            className="underline underline-offset-4"
          >
            Learn more
          </a>
        </DialogDescription>
      </DialogHeader>
      <Field>
        <FieldLabel htmlFor="rule-host">Host</FieldLabel>
        <Input
          id="rule-host"
          autoFocus
          autoComplete="off"
          placeholder="example.com or *.example.com"
          value={host}
          onChange={(e) => {
            setHost(e.target.value)
            clearFormError()
          }}
        />
      </Field>
      <Field data-invalid={portList === null || undefined}>
        <FieldLabel htmlFor="rule-ports">Ports</FieldLabel>
        <Input
          id="rule-ports"
          autoComplete="off"
          placeholder="Any port"
          value={ports}
          aria-invalid={portList === null}
          onChange={(e) => {
            setPorts(e.target.value)
            clearFormError()
          }}
        />
        {portList === null ? (
          <FieldError>
            Use port numbers from 1 to 65535, separated by commas.
          </FieldError>
        ) : (
          <FieldDescription>
            Comma-separated. Empty means any port.
          </FieldDescription>
        )}
      </Field>
      <Field>
        <FieldLabel>Action</FieldLabel>
        <ToggleGroup
          aria-label="Action"
          variant="outline"
          value={[action]}
          onValueChange={(v) => {
            const next = actions.find((a) => a === v[0])
            if (next) {
              setAction(next)
              clearFormError()
            }
          }}
          className="w-full"
        >
          <ToggleGroupItem value="allow" className="flex-1">
            Allow
          </ToggleGroupItem>
          <ToggleGroupItem value="proxy" className="flex-1">
            Proxy
          </ToggleGroupItem>
          <ToggleGroupItem value="caddy" className="flex-1">
            Caddy
          </ToggleGroupItem>
          <ToggleGroupItem value="deny" className="flex-1">
            Deny
          </ToggleGroupItem>
        </ToggleGroup>
      </Field>
      {action === "proxy" && (
        <HeadersField
          env={env}
          rows={headers}
          problems={problems}
          onChange={(rows) => {
            setHeaders(rows)
            clearFormError()
          }}
        />
      )}
      {action === "proxy" && (
        <Collapsible
          open={advancedOpen}
          onOpenChange={setAdvancedOpen}
          className="group/advanced grid gap-3"
        >
          <CollapsibleTrigger className="flex w-fit items-center gap-1.5 text-xs font-medium text-muted-foreground outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring/30">
            <CaretRightIcon className="size-3 transition-transform group-data-[open]/advanced:rotate-90" />
            Advanced
          </CollapsibleTrigger>
          <CollapsibleContent className="grid gap-3">
            <Field>
              <FieldLabel htmlFor="rule-upstream">Upstream</FieldLabel>
              <Input
                id="rule-upstream"
                autoComplete="off"
                placeholder="The host"
                value={upstream}
                onChange={(e) => {
                  setUpstream(e.target.value)
                  clearFormError()
                }}
              />
              <FieldDescription>
                Send the requests to this host or host:port instead. Secrets go
                only to the upstream they are bound to.
              </FieldDescription>
            </Field>
            <Field>
              <FieldLabel htmlFor="rule-host-header">Host header</FieldLabel>
              <Input
                id="rule-host-header"
                autoComplete="off"
                placeholder="The host the computer asked for"
                value={hostHeader}
                onChange={(e) => {
                  setHostHeader(e.target.value)
                  clearFormError()
                }}
              />
            </Field>
            <Field>
              <FieldLabel htmlFor="rule-sni">SNI</FieldLabel>
              <Input
                id="rule-sni"
                autoComplete="off"
                placeholder="The upstream"
                value={sni}
                onChange={(e) => {
                  setSni(e.target.value)
                  clearFormError()
                }}
              />
              <FieldDescription>
                The TLS server name, which the upstream's certificate must
                match.
              </FieldDescription>
            </Field>
            <Field>
              <FieldLabel htmlFor="rule-ca">CA</FieldLabel>
              <Textarea
                id="rule-ca"
                className="font-mono text-xs"
                placeholder="-----BEGIN CERTIFICATE-----"
                value={ca}
                onChange={(e) => {
                  setCa(e.target.value)
                  clearFormError()
                }}
              />
              <FieldDescription>
                PEM certificates trusted for the upstream, besides the system's,
                for a private CA.
              </FieldDescription>
            </Field>
          </CollapsibleContent>
        </Collapsible>
      )}
      {action === "caddy" && (
        <CaddyField
          env={env}
          host={host.trim()}
          value={caddyfile}
          onChange={(value) => {
            setCaddyfile(value)
            clearFormError()
          }}
          error={formError}
        />
      )}
      <Field>
        <FieldLabel htmlFor="rule-scope">Scope</FieldLabel>
        <Select
          value={scope}
          onValueChange={(v) => {
            setScope(v ?? "environment")
            clearFormError()
          }}
          items={{
            environment: "Environment",
            ...Object.fromEntries(sandboxes.map((sb) => [sb.id, sb.name])),
            ...Object.fromEntries(helperScopes),
            ...Object.fromEntries(
              teammateList.map((p) => [
                `teammate:${p.id}`,
                `Teammate ${p.name}`,
              ])
            ),
          }}
        >
          <SelectTrigger id="rule-scope" className="w-full">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="environment">Environment</SelectItem>
            {sandboxes.map((sb) => (
              <SelectItem key={sb.id} value={sb.id}>
                {sb.name}
              </SelectItem>
            ))}
            {[...helperScopes].map(([id, label]) => (
              <SelectItem key={id} value={id}>
                {label}
              </SelectItem>
            ))}
            {teammateList.map((p) => (
              <SelectItem key={p.id} value={`teammate:${p.id}`}>
                Teammate {p.name}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        {teammateList.length > 0 && (
          <FieldDescription>
            A teammate rule covers every computer the teammate owns.
          </FieldDescription>
        )}
      </Field>
      {mcpScope ? (
        <FieldDescription>
          An MCP server&apos;s rules cover its own VM&apos;s connections, and
          only its own: no other rule allows them.
        </FieldDescription>
      ) : (
        <Field>
          <label className="flex items-center gap-2 text-xs">
            <Checkbox
              checked={browserOnly}
              onCheckedChange={(v) => {
                setBrowserOnly(v)
                clearFormError()
              }}
            />
            Only in the browser
          </label>
          <FieldDescription>
            Covers what the browsers load, not the computers&apos; own
            connections.
          </FieldDescription>
        </Field>
      )}
      <Field>
        <FieldLabel htmlFor="rule-note">Note</FieldLabel>
        <Input
          id="rule-note"
          autoComplete="off"
          maxLength={500}
          placeholder="Optional"
          value={note}
          onChange={(e) => {
            setNote(e.target.value)
            clearFormError()
          }}
        />
      </Field>
      {formError && action !== "caddy" && <FieldError>{formError}</FieldError>}
      <DialogFooter>
        <Button type="submit" disabled={!valid || saving}>
          {saving && <Spinner />}
          {rule ? "Save" : "Add rule"}
        </Button>
      </DialogFooter>
    </form>
  )
}

/** A Caddyfile for handling the host's HTTP requests. */
function CaddyField({
  env,
  host,
  value,
  onChange,
  error,
}: {
  env: string
  host: string
  value: string
  onChange: (value: string) => void
  error?: string
}) {
  const [confirmReplace, setConfirmReplace] = useState(false)
  const secrets = $api.useQuery("get", "/api/environments/{env}/secrets", {
    params: { path: { env } },
  })

  const example = caddyExample(host)
  const insertExample = () => {
    if (value.length > 0) {
      setConfirmReplace(true)
      return
    }
    onChange(example)
  }

  return (
    <Field data-invalid={!!error || undefined}>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <FieldLabel>Caddyfile</FieldLabel>
        <Button
          type="button"
          variant="outline"
          size="sm"
          className="text-foreground"
          onClick={insertExample}
        >
          Insert example
        </Button>
      </div>
      <FieldDescription>
        Caddy routes for this host. Use <code>{"{secret.NAME}"}</code> in{" "}
        <code>header_up</code> to send a bound secret to an HTTPS upstream.
      </FieldDescription>
      <CaddyfileEditor
        value={value}
        onChange={onChange}
        secrets={secrets.data ?? []}
        error={error}
      />
      {error && <FieldError>{error}</FieldError>}
      <AlertDialog open={confirmReplace} onOpenChange={setConfirmReplace}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Replace the current Caddyfile?</AlertDialogTitle>
            <AlertDialogDescription>
              This replaces all current editor content with the example below.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <ScrollArea
            className="rounded-md bg-muted"
            viewportClassName="max-h-48"
          >
            <pre className="p-3 font-mono text-xs">{example}</pre>
            <ScrollBar orientation="horizontal" />
          </ScrollArea>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction
              type="button"
              onClick={() => {
                onChange(example)
                setConfirmReplace(false)
              }}
            >
              Replace with example
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </Field>
  )
}

/** The headers a proxy rule sets on every request, one row each. */
function HeadersField({
  env,
  rows,
  problems,
  onChange,
}: {
  env: string
  rows: HeaderRow[]
  problems: (string | undefined)[]
  onChange: (rows: HeaderRow[]) => void
}) {
  const secrets = $api.useQuery("get", "/api/environments/{env}/secrets", {
    params: { path: { env } },
  })
  const list = secrets.data ?? []
  const error = problems.find(Boolean)
  const change = (id: number, patch: Partial<HeaderRow>) =>
    onChange(rows.map((r) => (r.id === id ? { ...r, ...patch } : r)))

  return (
    <Field data-invalid={!!error || undefined}>
      <FieldLabel>Headers</FieldLabel>
      <ScrollArea
        className="-mx-0.5"
        viewportClassName="flex max-h-48 flex-col gap-2 px-0.5 py-0.5 data-has-overflow-y:pr-3"
      >
        {rows.map((row, i) => (
          <div key={row.id} className="flex items-center gap-1">
            <Input
              aria-label="Header name"
              autoComplete="off"
              placeholder="Header"
              className="w-2/5 shrink-0 font-mono"
              value={row.name}
              aria-invalid={!!problems[i]}
              onChange={(e) => change(row.id, { name: e.target.value })}
            />
            <Input
              aria-label="Header value"
              autoComplete="off"
              placeholder="Value"
              className="min-w-0 flex-1 font-mono"
              value={row.value}
              onChange={(e) => change(row.id, { value: e.target.value })}
            />
            {list.length > 0 && (
              <DropdownMenu>
                <DropdownMenuTrigger
                  render={
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon-sm"
                      title="Insert secret"
                      aria-label="Insert secret"
                    />
                  }
                >
                  <KeyIcon />
                </DropdownMenuTrigger>
                <DropdownMenuContent align="end" className="min-w-40">
                  <DropdownMenuGroup>
                    <DropdownMenuLabel>Insert a secret</DropdownMenuLabel>
                    {list.map((s) => (
                      <DropdownMenuItem
                        key={s.id}
                        className="font-mono"
                        onClick={() =>
                          change(row.id, {
                            value: `${row.value}{secret.${s.name}}`,
                          })
                        }
                      >
                        {s.name}
                      </DropdownMenuItem>
                    ))}
                  </DropdownMenuGroup>
                </DropdownMenuContent>
              </DropdownMenu>
            )}
            <Button
              type="button"
              variant="ghost"
              size="icon-sm"
              title="Remove header"
              aria-label="Remove header"
              onClick={() => onChange(rows.filter((r) => r.id !== row.id))}
            >
              <XIcon />
            </Button>
          </div>
        ))}
      </ScrollArea>
      <div>
        <Button
          type="button"
          variant="outline"
          size="sm"
          onClick={() => onChange([...rows, headerRow()])}
        >
          <PlusIcon />
          Add header
        </Button>
      </div>
      {error ? (
        <FieldError>{error}</FieldError>
      ) : (
        <FieldDescription>
          Set on every request, replacing the computer's own.{" "}
          <code>{"{secret.NAME}"}</code> is replaced by the secret's value, but
          only for hosts the secret is bound to.
        </FieldDescription>
      )}
    </Field>
  )
}
