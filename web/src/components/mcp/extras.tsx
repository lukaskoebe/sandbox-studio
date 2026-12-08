import type { ReactNode } from "react"
import { PlusIcon, TrashIcon } from "@phosphor-icons/react"
import { newValue } from "@/components/mcp/fields"
import { PlaceholderMode, parseHosts } from "@/components/mcp/package"
import { Button } from "@/components/ui/button"
import { FieldDescription, FieldTitle } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import type { Secret } from "@/lib/api/client"
import type { McpServer } from "@/lib/mcp"

/**
 * Extra settings (docs/mcp.md#extra-settings): environment variables of a package server's
 * processes, or headers Studio sends a remote server, that its server.json doesn't declare but
 * its docs name. Each holds a value, shown, or a secret, which Studio keeps in its vault and
 * never shows again. The API names each one's value env:<NAME> or header:<Name>.
 */
export type ExtraKind = "env" | "header"

export type ExtraDraft = {
  key: string
  kind: ExtraKind
  name: string
  secret: boolean
  /** The value, or a secret's new value: empty keeps a secret the server has. */
  value: string
  /** newValue, or the environment's secret a secret one takes. */
  source: string
  /** Placeholder mode's hosts as typed, for a package's secret variable; undefined is value mode. */
  hosts?: string
  /** How the server has it now, on its page. */
  saved?: {
    secret: boolean
    value?: string
    secretId?: string
    hosts?: string
  }
}

const words = {
  env: {
    group: "Environment variables",
    add: "Add variable",
    one: "variable",
    placeholder: "NAME",
  },
  header: {
    group: "Headers",
    add: "Add header",
    one: "header",
    placeholder: "X-Api-Key",
  },
} as const

const envName = /^[A-Za-z_][A-Za-z0-9_]{0,127}$/
const headerName = /^[!#$%&'*+\-.^_`|~0-9A-Za-z]+$/

/** The field an extra's value goes in, for the API. */
export function extraField(d: Pick<ExtraDraft, "kind" | "name">) {
  return `${d.kind}:${d.name.trim()}`
}

let made = 0

/** A new, empty extra setting. */
export function newExtra(kind: ExtraKind): ExtraDraft {
  made += 1
  return {
    key: `new-${made}`,
    kind,
    name: "",
    secret: false,
    value: "",
    source: newValue,
  }
}

/** A server's extra settings as the form starts from them. */
export function extrasOf(m: McpServer): ExtraDraft[] {
  return (m.extras ?? []).map((e) => {
    const field = `${e.kind}:${e.name}`
    const f = m.fields?.find((x) => x.name === field)
    const hosts = m.placeholderHosts[field]
    const saved = {
      secret: e.secret,
      value: f?.value,
      secretId: f?.secretId,
      hosts: hosts ? hosts.join(" ") : undefined,
    }
    return {
      key: `saved-${field}`,
      kind: e.kind,
      name: e.name,
      secret: e.secret,
      value: e.secret ? "" : (f?.value ?? ""),
      source: (e.secret && f?.secretId) || newValue,
      hosts: saved.hosts,
      saved,
    }
  })
}

/** Whether the list itself (names, and value or secret) differs from the server's. */
function listChanged(drafts: ExtraDraft[], m?: McpServer) {
  const now = drafts.map((d) => [d.kind, d.name.trim(), d.secret])
  const was = (m?.extras ?? []).map((e) => [e.kind, e.name, e.secret])
  return JSON.stringify(now) !== JSON.stringify(was)
}

/**
 * The API's part of the extras: the list when it changed, and the values, secrets and
 * placeholders that are new or changed. Without a server, everything is new.
 */
export function extrasBody(drafts: ExtraDraft[], m?: McpServer) {
  const values: Record<string, string> = {}
  const secretIds: Record<string, string> = {}
  const placeholders: Record<string, string[]> = {}
  for (const d of drafts) {
    const field = extraField(d)
    const same = d.saved && d.saved.secret === d.secret ? d.saved : undefined
    if (!d.secret) {
      if (!same || d.value !== (same.value ?? "")) values[field] = d.value
      continue
    }
    if (d.source === newValue) {
      if (d.value) values[field] = d.value
    } else if (d.source !== same?.secretId) secretIds[field] = d.source
    if (d.kind !== "env") continue
    const hosts = d.hosts === undefined ? [] : parseHosts(d.hosts)
    const was = same?.hosts === undefined ? [] : parseHosts(same.hosts)
    if (hosts.join(" ") !== was.join(" ")) placeholders[field] = hosts
  }
  const changed = listChanged(drafts, m)
  return {
    extras: changed
      ? drafts.map((d) => ({
          kind: d.kind,
          name: d.name.trim(),
          secret: d.secret,
        }))
      : undefined,
    values,
    secretIds,
    placeholders,
    dirty:
      changed ||
      Object.keys(values).length > 0 ||
      Object.keys(secretIds).length > 0 ||
      Object.keys(placeholders).length > 0,
  }
}

/**
 * Why the extras can't be saved yet, or undefined: a name missing, not a name, there twice or
 * declared, a value missing, or placeholder mode without a host. Studio refuses the names it
 * sets itself, and says so.
 */
export function extrasProblem(drafts: ExtraDraft[], declared: string[]) {
  const seen: string[] = []
  for (const d of drafts) {
    const name = d.name.trim()
    const w = words[d.kind]
    const fold = (s: string) => (d.kind === "header" ? s.toLowerCase() : s)
    if (!name) return `Name each ${w.one}`
    if (!(d.kind === "env" ? envName : headerName).test(name))
      return d.kind === "env"
        ? `${name} isn't a variable name: letters, digits and underscores, not starting with a digit`
        : `${name} isn't a header name`
    if (declared.some((x) => fold(x) === fold(name)))
      return `The server already declares ${name}: fill it in above`
    if (seen.includes(fold(name))) return `${name} is there twice`
    seen.push(fold(name))
    const same = d.saved && d.saved.secret === d.secret
    if (!d.secret && !d.value) return `Give ${name} a value, or remove it`
    if (d.secret && d.source === newValue && !d.value && !same)
      return `Give ${name} a value, or remove it`
    if (d.hosts !== undefined && parseHosts(d.hosts).length === 0)
      return `Name the hosts for ${name}`
  }
  return undefined
}

/**
 * The environment variables of a package server, or the headers of a remote one: those its
 * server.json declares (children), then the extra ones, which the user adds, changes and
 * removes here.
 */
export function SettingsGroup({
  kind,
  drafts,
  onDrafts,
  secrets,
  pkg,
  idPrefix,
  hint,
  note,
  children,
}: {
  kind: ExtraKind
  drafts: ExtraDraft[]
  onDrafts: (next: ExtraDraft[]) => void
  secrets: Secret[]
  /** A package server, whose secret variables can be in placeholder mode. */
  pkg: boolean
  idPrefix: string
  /** A line above the rows, such as that the registry entry declares nothing. */
  hint?: ReactNode
  /** What a change does, below the rows. */
  note: ReactNode
  children?: ReactNode
}) {
  const w = words[kind]
  const set = (key: string, change: Partial<ExtraDraft>) =>
    onDrafts(drafts.map((d) => (d.key === key ? { ...d, ...change } : d)))
  return (
    <div role="group" aria-label={w.group} className="grid min-w-0 gap-3">
      <FieldTitle>{w.group}</FieldTitle>
      {hint && <p className="text-xs text-muted-foreground">{hint}</p>}
      {children}
      {drafts.map((d, i) => (
        <ExtraRow
          key={d.key}
          id={`${idPrefix}-${i}`}
          draft={d}
          kind={kind}
          secrets={secrets}
          pkg={pkg}
          onChange={(change) => set(d.key, change)}
          onRemove={() => onDrafts(drafts.filter((x) => x.key !== d.key))}
        />
      ))}
      <div>
        <Button
          type="button"
          size="sm"
          variant="outline"
          onClick={() => onDrafts([...drafts, newExtra(kind)])}
        >
          <PlusIcon />
          {w.add}
        </Button>
      </div>
      <FieldDescription>{note}</FieldDescription>
    </div>
  )
}

const valueKind = "value"
const secretKind = "secret"

/** One extra setting: its name, whether it holds a value or a secret, and that. */
function ExtraRow({
  id,
  draft: d,
  kind,
  secrets,
  pkg,
  onChange,
  onRemove,
}: {
  id: string
  draft: ExtraDraft
  kind: ExtraKind
  secrets: Secret[]
  pkg: boolean
  onChange: (change: Partial<ExtraDraft>) => void
  onRemove: () => void
}) {
  const w = words[kind]
  const name = d.name.trim()
  const label = name || `this ${w.one}`
  const kept = d.saved?.secret && d.secret
  const holds = { [valueKind]: "Value", [secretKind]: "Secret" }
  const sources: Record<string, string> = {
    [newValue]: kept ? "A new value" : "A value I paste here",
    ...Object.fromEntries(secrets.map((s) => [s.id, s.name])),
  }
  return (
    <div
      role="group"
      aria-label={name || `New ${w.one}`}
      className="grid min-w-0 gap-2 border-l-2 pl-3"
    >
      {/* On a phone the name has a row of its own, with Remove; Value or Secret goes below. */}
      <div className="grid grid-cols-[minmax(0,1fr)_auto] gap-2 sm:grid-cols-[minmax(0,1fr)_7rem_auto]">
        <Input
          id={`${id}-name`}
          aria-label={`${w.one === "variable" ? "Variable" : "Header"} name`}
          autoComplete="off"
          spellCheck={false}
          className="font-mono read-only:bg-muted/50"
          placeholder={w.placeholder}
          readOnly={!!d.saved}
          title={
            d.saved
              ? `To rename it, remove it and add another ${w.one}`
              : undefined
          }
          value={d.name}
          onChange={(e) => onChange({ name: e.target.value })}
        />
        <Select
          value={d.secret ? secretKind : valueKind}
          onValueChange={(v) =>
            v &&
            onChange({
              secret: v === secretKind,
              value: "",
              source:
                v === secretKind && d.saved?.secret
                  ? (d.saved.secretId ?? newValue)
                  : newValue,
              hosts:
                v === secretKind && d.saved?.secret ? d.saved.hosts : undefined,
            })
          }
          items={holds}
        >
          <SelectTrigger
            aria-label={`What ${label} holds`}
            className="order-last col-span-2 w-full sm:order-none sm:col-span-1"
          >
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value={valueKind}>{holds[valueKind]}</SelectItem>
            <SelectItem value={secretKind}>{holds[secretKind]}</SelectItem>
          </SelectContent>
        </Select>
        <Button
          type="button"
          variant="ghost"
          size="icon-sm"
          className="self-center"
          aria-label={`Remove ${label}`}
          title="Remove"
          onClick={onRemove}
        >
          <TrashIcon />
        </Button>
      </div>
      {!d.secret ? (
        <Input
          id={`${id}-value`}
          aria-label={`The value of ${label}`}
          autoComplete="off"
          spellCheck={false}
          className="font-mono"
          placeholder={
            kind === "env" ? "https://homeassistant.example:8123" : "value"
          }
          value={d.value}
          onChange={(e) => onChange({ value: e.target.value })}
        />
      ) : (
        <div
          className={
            d.source === newValue
              ? "grid gap-2 sm:grid-cols-[minmax(0,14rem)_minmax(0,1fr)]"
              : "grid gap-2 sm:max-w-md"
          }
        >
          <Select
            value={d.source}
            onValueChange={(v) => v && onChange({ source: v })}
            items={sources}
          >
            <SelectTrigger
              aria-label={`Where ${label} comes from`}
              className="w-full"
            >
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value={newValue}>{sources[newValue]}</SelectItem>
              {secrets.map((s) => (
                <SelectItem key={s.id} value={s.id}>
                  <span className="font-mono">{s.name}</span>
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          {d.source === newValue && (
            <Input
              id={`${id}-value`}
              aria-label={`The value of ${label}`}
              type="password"
              className="font-mono"
              autoComplete="off"
              data-1p-ignore
              data-lpignore="true"
              spellCheck={false}
              placeholder={kept ? "Leave empty to keep it" : undefined}
              value={d.value}
              onChange={(e) => onChange({ value: e.target.value })}
            />
          )}
        </div>
      )}
      {d.secret && pkg && kind === "env" && (
        <PlaceholderMode
          field={{ name: name || "the variable", required: true, secret: true }}
          hosts={d.hosts}
          onHosts={(hosts) => onChange({ hosts })}
        />
      )}
    </div>
  )
}
