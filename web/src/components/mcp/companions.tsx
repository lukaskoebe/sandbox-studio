import { useEffect, useRef, useState } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import {
  ArrowClockwiseIcon,
  CaretRightIcon,
  CornersInIcon,
  CornersOutIcon,
  PencilSimpleIcon,
  PlusIcon,
  TerminalWindowIcon,
  TrashIcon,
  TreeStructureIcon,
} from "@phosphor-icons/react"
import { newValue, useFieldSecrets } from "@/components/mcp/fields"
import { refreshMcp } from "@/components/mcp/tools"
import { SectionHeader } from "@/components/section-header"
import { StatusDot, type Status } from "@/components/status-dot"
import { Terminal, type TerminalSize } from "@/components/terminal"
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
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/components/ui/collapsible"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import {
  Field,
  FieldDescription,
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
import { Textarea } from "@/components/ui/textarea"
import { $api, errorMessage } from "@/lib/api/client"
import type { McpCompanion, McpCompanionStatus, McpServer } from "@/lib/mcp"
import { cn, formatAge } from "@/lib/utils"

/** How many companion programs a server has at most (agentproto.MaxCompanions). */
export const maxCompanions = 4

/** A companion program as its form holds it: lists as lines of text, numbers as typed. */
export type CompanionDraft = {
  key: number
  name: string
  source: "program" | "download"
  program: string
  url: string
  path: string
  hash: "pin" | "sha256" | "checksum"
  sha256: string
  checksumUrl: string
  args: string
  env: string
  /**
   * Variables that take a secret: one of the environment's (source is its ID), or a value typed
   * here (source is newValue), which Studio keeps; kept is the secret it keeps already.
   */
  secrets: { name: string; source: string; value: string; kept?: string }[]
  readyPort: string
  readyTimeout: string
  mode: McpCompanion["mode"]
}

let nextKey = 0

export function newCompanion(): CompanionDraft {
  return {
    key: nextKey++,
    name: "",
    source: "program",
    program: "",
    url: "",
    path: "",
    hash: "pin",
    sha256: "",
    checksumUrl: "",
    args: "",
    env: "",
    secrets: [],
    readyPort: "",
    readyTimeout: "",
    mode: "server",
  }
}

export function toDraft(c: McpCompanion): CompanionDraft {
  return {
    ...newCompanion(),
    name: c.name,
    source: c.url ? "download" : "program",
    program: c.program ?? "",
    url: c.url ?? "",
    path: c.path ?? "",
    hash: c.sha256 ? "sha256" : c.checksumUrl ? "checksum" : "pin",
    sha256: c.sha256 ?? "",
    checksumUrl: c.checksumUrl ?? "",
    args: (c.args ?? []).join("\n"),
    env: Object.entries(c.env)
      .map(([k, v]) => `${k}=${v}`)
      .join("\n"),
    secrets: Object.entries(c.secrets).map(([name, id]) =>
      c.kept?.includes(name)
        ? { name, source: newValue, value: "", kept: id }
        : { name, source: id, value: "" }
    ),
    readyPort: c.readyPort ? String(c.readyPort) : "",
    readyTimeout: c.readyTimeout ? String(c.readyTimeout) : "",
    mode: c.mode,
  }
}

function lines(text: string) {
  return text
    .split("\n")
    .map((l) => l.trim())
    .filter(Boolean)
}

export function fromDraft(d: CompanionDraft): McpCompanion {
  const download = d.source === "download"
  const env: Record<string, string> = {}
  for (const l of lines(d.env)) {
    const i = l.indexOf("=")
    if (i > 0) env[l.slice(0, i).trim()] = l.slice(i + 1)
    else env[l] = ""
  }
  return {
    name: d.name.trim(),
    program: download ? undefined : d.program.trim() || undefined,
    url: download ? d.url.trim() || undefined : undefined,
    path: download && isArchive(d.url) ? d.path.trim() || undefined : undefined,
    sha256:
      download && d.hash === "sha256"
        ? d.sha256.trim().toLowerCase() || undefined
        : undefined,
    checksumUrl:
      download && d.hash === "checksum"
        ? d.checksumUrl.trim() || undefined
        : undefined,
    args: d.args.split("\n").filter((a) => a.trim() !== ""),
    env,
    secrets: Object.fromEntries(
      d.secrets.flatMap((s) => {
        const id = s.source === newValue ? s.kept : s.source
        return s.name.trim() && id ? [[s.name.trim(), id]] : []
      })
    ),
    values: Object.fromEntries(
      d.secrets
        .filter((s) => s.source === newValue && s.name.trim() && s.value)
        .map((s) => [s.name.trim(), s.value])
    ),
    readyPort: Number(d.readyPort) || undefined,
    readyTimeout: Number(d.readyPort)
      ? Number(d.readyTimeout) || undefined
      : undefined,
    mode: d.mode,
  }
}

/** Whether a download's address names a .tar.gz or .zip, which needs the program's path in it. */
function isArchive(url: string) {
  const path = url.split(/[?#]/)[0].toLowerCase()
  return /\.(tar\.gz|tgz|zip)$/.test(path)
}

/** What a companion's form misses before it can be saved, if anything. */
export function companionMissing(list: CompanionDraft[]) {
  for (const d of list) {
    const who = d.name.trim() || "A companion program"
    if (!d.name.trim()) return "Name each companion program"
    if (d.source === "program" && !d.program.trim())
      return `${who} needs the program's name`
    if (d.source === "download" && !d.url.trim())
      return `${who} needs the download's address`
    if (d.source === "download" && isArchive(d.url) && !d.path.trim())
      return `${who} needs the program's path in the archive`
    if (d.source === "download" && d.hash === "sha256" && !d.sha256.trim())
      return `${who} needs the SHA-256`
    if (
      d.source === "download" &&
      d.hash === "checksum" &&
      !d.checksumUrl.trim()
    )
      return `${who} needs the checksum file's address`
    for (const s of d.secrets) {
      if (!s.name.trim()) return `${who} needs each secret's variable`
      if (s.source === newValue && !s.kept && !s.value)
        return `${who} needs the value of ${s.name.trim()}`
      if (!s.source) return `${who} needs the secret of ${s.name.trim()}`
    }
  }
  return undefined
}

const sourceItems = {
  program: "A program of the package",
  download: "A download",
}

const hashItems = {
  pin: "Pin it at the first install",
  sha256: "A SHA-256 I paste",
  checksum: "A checksum file",
}

const modeItems = {
  server: "With the server",
  keep: "Keep running",
}

/**
 * The companion programs of a package server's setup, in the Add server form and on the
 * server's page.
 */
export function CompanionFields({
  env,
  value,
  onChange,
  idPrefix,
}: {
  env: string
  value: CompanionDraft[]
  onChange: (next: CompanionDraft[]) => void
  idPrefix: string
}) {
  const secrets = useFieldSecrets(env)
  const set = (key: number, change: Partial<CompanionDraft>) =>
    onChange(value.map((d) => (d.key === key ? { ...d, ...change } : d)))
  return (
    <div className="grid gap-3">
      {value.map((d, i) => {
        const id = `${idPrefix}-${i}`
        const download = d.source === "download"
        return (
          <fieldset
            key={d.key}
            aria-label={d.name.trim() || `Companion program ${i + 1}`}
            className="grid min-w-0 grid-cols-1 gap-3 rounded-md border bg-background/40 px-3 py-3"
          >
            <div className="grid grid-cols-1 items-start gap-3 sm:grid-cols-[minmax(0,1fr)_minmax(0,1fr)_auto]">
              <Field>
                <FieldLabel htmlFor={`${id}-name`}>Name</FieldLabel>
                <Input
                  id={`${id}-name`}
                  autoComplete="off"
                  spellCheck={false}
                  maxLength={32}
                  className="font-mono"
                  value={d.name}
                  onChange={(e) =>
                    set(d.key, {
                      name: e.target.value
                        .toLowerCase()
                        .replace(/[^a-z0-9-]/g, "-"),
                    })
                  }
                />
              </Field>
              <Field>
                <FieldLabel htmlFor={`${id}-source`}>Program</FieldLabel>
                <Select
                  value={d.source}
                  onValueChange={(v) => v && set(d.key, { source: v })}
                  items={sourceItems}
                >
                  <SelectTrigger id={`${id}-source`} className="w-full">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="program">
                      {sourceItems.program}
                    </SelectItem>
                    <SelectItem value="download">
                      {sourceItems.download}
                    </SelectItem>
                  </SelectContent>
                </Select>
              </Field>
              <Button
                type="button"
                variant="ghost"
                size="icon-sm"
                className="sm:mt-6"
                aria-label={`Remove ${d.name.trim() || "this companion program"}`}
                title="Remove"
                onClick={() => onChange(value.filter((x) => x.key !== d.key))}
              >
                <TrashIcon />
              </Button>
            </div>
            {download ? (
              <>
                <Field>
                  <FieldLabel htmlFor={`${id}-url`}>Download</FieldLabel>
                  <Input
                    id={`${id}-url`}
                    autoComplete="off"
                    spellCheck={false}
                    className="font-mono"
                    placeholder="https://example.com/releases/tool-linux-{arch}"
                    value={d.url}
                    onChange={(e) => set(d.key, { url: e.target.value })}
                  />
                  <FieldDescription>
                    An https address.{" "}
                    <span className="font-mono">{"{arch}"}</span> stands for
                    amd64 or arm64, <span className="font-mono">{"{os}"}</span>{" "}
                    for linux. A .tar.gz or .zip is unpacked.
                  </FieldDescription>
                </Field>
                {isArchive(d.url) && (
                  <Field>
                    <FieldLabel htmlFor={`${id}-path`}>
                      Program in the archive
                    </FieldLabel>
                    <Input
                      id={`${id}-path`}
                      autoComplete="off"
                      spellCheck={false}
                      className="font-mono"
                      placeholder="bin/tool"
                      value={d.path}
                      onChange={(e) => set(d.key, { path: e.target.value })}
                    />
                  </Field>
                )}
                <div className="grid grid-cols-1 items-start gap-3 sm:grid-cols-[minmax(0,14rem)_minmax(0,1fr)]">
                  <Field>
                    <FieldLabel htmlFor={`${id}-hash`}>Checked by</FieldLabel>
                    <Select
                      value={d.hash}
                      onValueChange={(v) => v && set(d.key, { hash: v })}
                      items={hashItems}
                    >
                      <SelectTrigger id={`${id}-hash`} className="w-full">
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        {Object.entries(hashItems).map(([k, label]) => (
                          <SelectItem key={k} value={k}>
                            {label}
                          </SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                  </Field>
                  {d.hash === "sha256" && (
                    <Field>
                      <FieldLabel htmlFor={`${id}-sha256`}>SHA-256</FieldLabel>
                      <Input
                        id={`${id}-sha256`}
                        autoComplete="off"
                        spellCheck={false}
                        className="font-mono"
                        maxLength={64}
                        value={d.sha256}
                        onChange={(e) => set(d.key, { sha256: e.target.value })}
                      />
                    </Field>
                  )}
                  {d.hash === "checksum" && (
                    <Field>
                      <FieldLabel htmlFor={`${id}-checksum`}>
                        Checksum file
                      </FieldLabel>
                      <Input
                        id={`${id}-checksum`}
                        autoComplete="off"
                        spellCheck={false}
                        className="font-mono"
                        placeholder="https://example.com/releases/tool-linux-{arch}.sha256"
                        value={d.checksumUrl}
                        onChange={(e) =>
                          set(d.key, { checksumUrl: e.target.value })
                        }
                      />
                    </Field>
                  )}
                  {d.hash === "pin" && (
                    <p className="text-caption text-muted-foreground sm:mt-6">
                      Studio keeps the hash of the first download, and a
                      reinstall must find the same file.
                    </p>
                  )}
                </div>
              </>
            ) : (
              <Field>
                <FieldLabel htmlFor={`${id}-program`}>Program name</FieldLabel>
                <Input
                  id={`${id}-program`}
                  autoComplete="off"
                  spellCheck={false}
                  className="max-w-sm font-mono"
                  value={d.program}
                  onChange={(e) => set(d.key, { program: e.target.value })}
                />
                <FieldDescription>
                  Another program the package installs: a bin of the npm
                  package, or a script of the PyPI package.
                </FieldDescription>
              </Field>
            )}
            <Field>
              <FieldLabel htmlFor={`${id}-args`}>Arguments</FieldLabel>
              <Textarea
                id={`${id}-args`}
                rows={2}
                spellCheck={false}
                className="font-mono"
                value={d.args}
                onChange={(e) => set(d.key, { args: e.target.value })}
              />
              <FieldDescription>
                One per line. Never a secret: put secrets in the environment.
              </FieldDescription>
            </Field>
            <Field>
              <FieldLabel htmlFor={`${id}-env`}>Environment</FieldLabel>
              <Textarea
                id={`${id}-env`}
                rows={2}
                spellCheck={false}
                className="font-mono"
                placeholder="NAME=value"
                value={d.env}
                onChange={(e) => set(d.key, { env: e.target.value })}
              />
            </Field>
            <Field>
              <FieldTitle>Secrets</FieldTitle>
              {d.secrets.map((s, j) => {
                const row = (change: Partial<(typeof d.secrets)[number]>) =>
                  set(d.key, {
                    secrets: d.secrets.map((x, k) =>
                      k === j ? { ...x, ...change } : x
                    ),
                  })
                const items: Record<string, string> = {
                  [newValue]: s.kept ? "A new value" : "A value I paste here",
                  ...Object.fromEntries(secrets.map((x) => [x.id, x.name])),
                }
                const label = s.name.trim() || "the variable"
                return (
                  <div
                    key={j}
                    className="grid grid-cols-1 gap-2 sm:grid-cols-[minmax(0,1fr)_minmax(0,1fr)_auto]"
                  >
                    <Input
                      aria-label="Variable"
                      autoComplete="off"
                      spellCheck={false}
                      className="font-mono"
                      placeholder="NAME"
                      value={s.name}
                      onChange={(e) => row({ name: e.target.value })}
                    />
                    <Select
                      value={s.source}
                      onValueChange={(v) => v && row({ source: v })}
                      items={items}
                    >
                      <SelectTrigger
                        aria-label={`Where ${label} comes from`}
                        className="w-full"
                      >
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        <SelectItem value={newValue}>
                          {items[newValue]}
                        </SelectItem>
                        {secrets.map((x) => (
                          <SelectItem key={x.id} value={x.id}>
                            <span className="font-mono">{x.name}</span>
                          </SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon-sm"
                      aria-label={`Remove ${s.name || "this secret"}`}
                      onClick={() =>
                        set(d.key, {
                          secrets: d.secrets.filter((_, k) => k !== j),
                        })
                      }
                    >
                      <TrashIcon />
                    </Button>
                    {s.source === newValue && (
                      <Input
                        aria-label={`The value of ${label}`}
                        type="password"
                        className="font-mono sm:col-span-2"
                        autoComplete="off"
                        data-1p-ignore
                        data-lpignore="true"
                        spellCheck={false}
                        placeholder={
                          s.kept
                            ? "Studio keeps it: leave empty to keep it"
                            : undefined
                        }
                        value={s.value}
                        onChange={(e) => row({ value: e.target.value })}
                      />
                    )}
                  </div>
                )
              })}
              <div>
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  onClick={() =>
                    set(d.key, {
                      secrets: [
                        ...d.secrets,
                        { name: "", source: newValue, value: "" },
                      ],
                    })
                  }
                >
                  <PlusIcon />
                  Add secret
                </Button>
              </div>
              <FieldDescription>
                Variables that take a secret's value: one you paste here, which
                Studio keeps for this server, or a secret of the environment. It
                stays in the broker VM, and computers never see it.
              </FieldDescription>
            </Field>
            <div className="grid grid-cols-1 items-start gap-3 sm:grid-cols-3">
              <Field>
                <FieldLabel htmlFor={`${id}-port`}>Ready port</FieldLabel>
                <Input
                  id={`${id}-port`}
                  inputMode="numeric"
                  autoComplete="off"
                  className="font-mono"
                  placeholder="None"
                  value={d.readyPort}
                  onChange={(e) =>
                    set(d.key, { readyPort: e.target.value.replace(/\D/g, "") })
                  }
                />
                <FieldDescription>
                  On 127.0.0.1. The server's program starts once it answers.
                </FieldDescription>
              </Field>
              <Field>
                <FieldLabel htmlFor={`${id}-timeout`}>Wait, seconds</FieldLabel>
                <Input
                  id={`${id}-timeout`}
                  inputMode="numeric"
                  autoComplete="off"
                  className="font-mono"
                  placeholder="60"
                  disabled={!d.readyPort}
                  value={d.readyTimeout}
                  onChange={(e) =>
                    set(d.key, {
                      readyTimeout: e.target.value.replace(/\D/g, ""),
                    })
                  }
                />
              </Field>
              <Field>
                <FieldLabel htmlFor={`${id}-mode`}>Runs</FieldLabel>
                <Select
                  value={d.mode}
                  onValueChange={(v) => v && set(d.key, { mode: v })}
                  items={modeItems}
                >
                  <SelectTrigger id={`${id}-mode`} className="w-full">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="server">{modeItems.server}</SelectItem>
                    <SelectItem value="keep">{modeItems.keep}</SelectItem>
                  </SelectContent>
                </Select>
                <FieldDescription>
                  {d.mode === "keep"
                    ? "Studio keeps the server's VM running for it."
                    : "It stops when the server's VM stops, after its Stop when idle for."}
                </FieldDescription>
              </Field>
            </div>
          </fieldset>
        )
      })}
      <div>
        <Button
          type="button"
          size="sm"
          variant="outline"
          disabled={value.length >= maxCompanions}
          title={
            value.length >= maxCompanions
              ? `A server has at most ${maxCompanions} companion programs`
              : undefined
          }
          onClick={() => onChange([...value, newCompanion()])}
        >
          <PlusIcon />
          Add companion program
        </Button>
      </div>
    </div>
  )
}

/** When an exited companion starts again, from now: "in 8 s", "in 1 min". */
function startsIn(next: string) {
  const s = Math.ceil((Date.parse(next) - Date.now()) / 1000)
  if (s <= 0) return "now"
  return s < 60 ? `in ${s} s` : `in ${Math.round(s / 60)} min`
}

/** A companion's state as a dot and its words. */
function companionState(
  m: McpServer,
  c: McpCompanion,
  s: McpCompanionStatus | undefined
): { status: Status; label: string; pulse?: boolean } {
  switch (s?.state) {
    case "running":
      return { status: "running", label: "Running" }
    case "starting":
      return { status: "waiting", label: "Starting", pulse: true }
    case "waiting":
      return {
        status: "waiting",
        label: `Waiting for port ${c.readyPort}`,
        pulse: true,
      }
    case "exited":
      return {
        status: "failed",
        label: s.error
          ? "Couldn't start"
          : s.code === -1
            ? "Stopped by a signal"
            : `Exited with code ${s.code ?? 0}`,
      }
    case "not-installed":
      return { status: "waiting", label: "Waits for a reinstall" }
  }
  if (m.status === "off") return { status: "stopped", label: "Off" }
  if (m.installing) return { status: "stopped", label: "Installing" }
  return {
    status: "stopped",
    label: c.mode === "keep" ? "Not running" : "Stopped",
  }
}

/**
 * Why a server's companion program doesn't run as it should, for the list of servers: one
 * that waits for a reinstall, exited, or should keep running and doesn't. Undefined when all
 * are well, or the server is off or installing.
 */
export function companionTrouble(m: McpServer): string | undefined {
  if (m.status === "off" || m.installing) return undefined
  const states = new Map((m.companionStates ?? []).map((s) => [s.name, s]))
  for (const c of m.companions ?? []) {
    const s = states.get(c.name)
    if (s?.state === "not-installed")
      return `Companion ${c.name} waits for a reinstall`
    if (s?.state === "exited")
      return `Companion ${c.name} isn't running: ${companionState(m, c, s).label.toLowerCase()}`
    if (c.mode === "keep" && (!s || s.state === "stopped"))
      return `Companion ${c.name} isn't running`
  }
  return undefined
}

/** A line of what a companion runs: its program, or its download and how it's checked. */
function CompanionSource({
  c,
  s,
}: {
  c: McpCompanion
  s: McpCompanionStatus | undefined
}) {
  return (
    <div className="grid min-w-0 gap-0.5 text-caption text-muted-foreground">
      {c.url ? (
        <span className="font-mono break-all">
          {c.url}
          {c.path && ` → ${c.path}`}
        </span>
      ) : (
        <span>
          <span className="font-mono">{c.program}</span> of the package
        </span>
      )}
      {c.url && (
        <span className="font-mono break-all">
          {s?.sha256
            ? `SHA-256 ${s.sha256}${c.sha256 || c.checksumUrl ? "" : ", pinned at the first install"}`
            : c.sha256
              ? `SHA-256 ${c.sha256}`
              : c.checksumUrl
                ? `Checked against ${c.checksumUrl}`
                : "Pinned at the first install"}
        </span>
      )}
      {s?.program && <span className="font-mono break-all">{s.program}</span>}
      <span>
        {c.mode === "keep" ? "Keeps running" : "Runs with the server"}
        {c.readyPort ? `, ready on 127.0.0.1:${c.readyPort}` : ""}
        {(c.args?.length ?? 0) > 0 && (
          <>
            , runs with{" "}
            <span className="font-mono break-all">{c.args!.join(" ")}</span>
          </>
        )}
      </span>
    </div>
  )
}

/**
 * A package server's companion programs: how each stands, its terminal, Restart and its log;
 * Edit changes them, and asks for a reinstall when a source changed.
 */
export function CompanionsSection({
  env,
  server: m,
}: {
  env: string
  server: McpServer
}) {
  const [editing, setEditing] = useState(false)
  const companions = m.companions ?? []
  const states = new Map((m.companionStates ?? []).map((s) => [s.name, s]))
  return (
    <section aria-label="Companion programs" className="grid gap-2">
      <SectionHeader
        title="Companion programs"
        icon={TreeStructureIcon}
        count={companions.length || undefined}
        actions={
          !editing && (
            <Button
              size="sm"
              variant="outline"
              disabled={m.installing}
              title={m.installing ? "The install runs now" : undefined}
              onClick={() => setEditing(true)}
            >
              {companions.length ? <PencilSimpleIcon /> : <PlusIcon />}
              {companions.length ? "Edit" : "Add"}
            </Button>
          )
        }
      />
      {editing ? (
        <CompanionsForm env={env} server={m} onDone={() => setEditing(false)} />
      ) : companions.length === 0 ? (
        <p className="text-xs text-muted-foreground">
          None. A companion program runs next to the server's program in its VM,
          such as a daemon the server is a client of.
        </p>
      ) : (
        <ul className="divide-y rounded-(--radius) border bg-card">
          {companions.map((c) => (
            <CompanionRow
              key={c.name}
              env={env}
              server={m}
              companion={c}
              status={states.get(c.name)}
            />
          ))}
        </ul>
      )}
    </section>
  )
}

function CompanionRow({
  env,
  server: m,
  companion: c,
  status: s,
}: {
  env: string
  server: McpServer
  companion: McpCompanion
  status: McpCompanionStatus | undefined
}) {
  const queryClient = useQueryClient()
  const [terminal, setTerminal] = useState(false)
  const path = { params: { path: { env, id: m.id, name: c.name } } }
  const restart = $api.useMutation(
    "post",
    "/api/environments/{env}/mcp/{id}/companions/{name}/restart",
    {
      onSettled: () => refreshMcp(queryClient),
      onError: (err) =>
        toast.error(`Could not start ${c.name}`, {
          description: errorMessage(err),
        }),
    }
  )
  const state = companionState(m, c, s)
  const installed = s?.state !== "not-installed"
  const usable = installed && m.status !== "off" && !m.installing
  const stopped = !s || s.state === "stopped"
  const why =
    m.status === "off"
      ? "Turn the server on first"
      : m.installing
        ? "The install runs now"
        : !installed
          ? "Reinstall the server first"
          : undefined
  return (
    <li
      aria-label={c.name}
      className="grid grid-cols-1 gap-2 px-4 py-3 text-xs sm:grid-cols-[minmax(0,1fr)_auto] sm:gap-x-6"
    >
      <div className="grid min-w-0 gap-1">
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
          <span className="font-mono font-medium break-all">{c.name}</span>
          <StatusDot
            status={state.status}
            label={state.label}
            pulse={state.pulse}
          />
          {s?.started && s.state !== "stopped" && (
            <span className="text-caption text-muted-foreground">
              started {formatAge(s.started)}
            </span>
          )}
          {(s?.restarts ?? 0) > 0 && (
            <span className="text-caption text-muted-foreground">
              {s!.restarts === 1 ? "1 restart" : `${s!.restarts} restarts`}
            </span>
          )}
        </div>
        {s?.error && (
          <p className="text-caption break-words text-muted-foreground">
            {s.error}
          </p>
        )}
        {s?.state === "exited" && s.next && (
          <p className="text-caption text-muted-foreground">
            Studio starts it again {startsIn(s.next)}.
          </p>
        )}
        <CompanionSource c={c} s={s} />
        <CompanionLog env={env} server={m} name={c.name} />
      </div>
      <div className="flex flex-wrap items-start gap-1.5 sm:justify-end">
        <Button
          size="sm"
          variant="outline"
          disabled={!usable || restart.isPending}
          title={
            why ??
            (stopped
              ? "Start the server's VM and open the program's terminal"
              : "See the program's screen and type into it")
          }
          onClick={() => {
            if (!stopped) {
              setTerminal(true)
              return
            }
            restart.mutate(path, { onSuccess: () => setTerminal(true) })
          }}
        >
          {restart.isPending && stopped ? <Spinner /> : <TerminalWindowIcon />}
          Open terminal
        </Button>
        <Button
          size="sm"
          variant="outline"
          disabled={!usable || restart.isPending}
          title={why ?? (stopped ? "Start it" : "Start it again now")}
          onClick={() => restart.mutate(path)}
        >
          {restart.isPending && !stopped ? <Spinner /> : <ArrowClockwiseIcon />}
          {stopped ? "Start" : "Restart"}
        </Button>
      </div>
      <CompanionTerminal
        env={env}
        server={m}
        name={c.name}
        open={terminal}
        onOpenChange={setTerminal}
      />
    </li>
  )
}

/**
 * A companion program's terminal: its screen, and keys to it. It is the program alone, never a
 * shell; when the program exits the terminal says so, and Studio starts it again.
 */
function CompanionTerminal({
  env,
  server: m,
  name,
  open,
  onOpenChange,
}: {
  env: string
  server: McpServer
  name: string
  open: boolean
  onOpenChange: (open: boolean) => void
}) {
  const [closed, setClosed] = useState(false)
  const [attempt, setAttempt] = useState(0)
  const [maximized, setMaximized] = useState(false)
  const body = (
    <>
      <DialogHeader className="pr-14">
        <DialogTitle>
          <span className="font-mono">{name}</span> of {m.title}
        </DialogTitle>
        <DialogDescription>
          The program's own screen in its VM. What you type goes to it, as for a
          code it asks for. There is no shell here. Maximize it to see all of a
          QR code.
        </DialogDescription>
      </DialogHeader>
      <div
        className={cn(
          "overflow-hidden rounded-md ring-1 ring-foreground/10",
          maximized ? "min-h-0 flex-1" : "h-96"
        )}
      >
        {open && (
          <Terminal
            key={attempt}
            url={`/api/environments/${env}/mcp/${m.id}/companions/${name}/terminal`}
            active
            onExit={() => setClosed(true)}
            minSize={maximized ? qrSize : undefined}
            className="h-full"
          />
        )}
      </div>
      {closed && (
        <div className="flex items-center justify-between gap-3 text-xs text-muted-foreground">
          <span>The terminal closed.</span>
          <Button
            size="sm"
            variant="outline"
            onClick={() => {
              setClosed(false)
              setAttempt((a) => a + 1)
            }}
          >
            Open again
          </Button>
        </div>
      )}
    </>
  )
  return (
    <Dialog
      open={open}
      onOpenChange={(o) => {
        onOpenChange(o)
        if (!o) {
          setClosed(false)
          setMaximized(false)
        }
      }}
    >
      <DialogContent
        bare={maximized}
        className={maximized ? fullWindow : "sm:max-w-3xl"}
      >
        {maximized ? (
          <div className="flex h-full flex-col gap-4 p-4">{body}</div>
        ) : (
          body
        )}
        <MaximizeButton maximized={maximized} onChange={setMaximized} />
      </DialogContent>
    </Dialog>
  )
}

/**
 * What a QR code needs to show whole, as a bridge draws it in half blocks: a messenger's pairing
 * code is a QR code of up to 57 modules, 65 columns and 33 rows with its quiet zone. A
 * maximized terminal or log makes its text smaller to fit this much.
 */
const qrSize: TerminalSize = { cols: 66, rows: 34 }

/** A dialog that fills the window. */
const fullWindow =
  "top-0 left-0 h-dvh w-full max-w-none translate-x-0 translate-y-0 rounded-none sm:max-w-none"

/** Switches a dialog between its own size and the whole window, beside its Close button. */
function MaximizeButton({
  maximized,
  onChange,
}: {
  maximized: boolean
  onChange: (maximized: boolean) => void
}) {
  return (
    <Button
      variant="ghost"
      size="icon-sm"
      className="absolute top-2 right-9"
      aria-pressed={maximized}
      title={maximized ? "Restore" : "Maximize"}
      onClick={() => onChange(!maximized)}
    >
      {maximized ? <CornersInIcon /> : <CornersOutIcon />}
      <span className="sr-only">{maximized ? "Restore" : "Maximize"}</span>
    </Button>
  )
}

/** A companion program's output, read when opened. */
function CompanionLog({
  env,
  server: m,
  name,
}: {
  env: string
  server: McpServer
  name: string
}) {
  const [open, setOpen] = useState(false)
  const [maximized, setMaximized] = useState(false)
  // Maximized, it reads the log again every few seconds: a code a program shows may change.
  const log = $api.useQuery(
    "get",
    "/api/environments/{env}/mcp/{id}/companions/{name}/log",
    { params: { path: { env, id: m.id, name } } },
    { enabled: open || maximized, refetchInterval: maximized ? 3000 : false }
  )
  const output = log.data?.output
  return (
    <Collapsible open={open} onOpenChange={setOpen}>
      <CollapsibleTrigger className="group inline-flex cursor-pointer items-center gap-1 text-xs text-muted-foreground hover:text-foreground">
        <CaretRightIcon className="size-3 shrink-0 transition-transform group-data-[panel-open]:rotate-90" />
        Log
      </CollapsibleTrigger>
      <CollapsibleContent className="grid min-w-0 gap-2 pt-2 text-xs">
        {log.isPending ? (
          <Spinner />
        ) : log.isError ? (
          <p className="text-muted-foreground" role="alert">
            Could not read the log: {errorMessage(log.error)}
          </p>
        ) : output ? (
          <div className="relative">
            <pre className="max-h-64 overflow-auto rounded-md bg-muted/50 px-2.5 py-2 pr-9 font-mono text-xs/relaxed whitespace-pre-wrap">
              {output}
            </pre>
            <Button
              variant="ghost"
              size="icon-sm"
              className="absolute top-1 right-1"
              title="Maximize the log"
              onClick={() => setMaximized(true)}
            >
              <CornersOutIcon />
              <span className="sr-only">Maximize the log</span>
            </Button>
          </div>
        ) : (
          <p className="text-muted-foreground">
            No output. It shows here while the server's VM runs.
          </p>
        )}
      </CollapsibleContent>
      <Dialog open={maximized} onOpenChange={setMaximized}>
        <DialogContent bare className={fullWindow}>
          <div className="flex h-full flex-col gap-4 p-4">
            <DialogHeader className="pr-8">
              <DialogTitle>
                Log of <span className="font-mono">{name}</span>
              </DialogTitle>
              <DialogDescription>
                Its output so far, read again every few seconds.
              </DialogDescription>
            </DialogHeader>
            <LogScreen output={output ?? ""} />
          </div>
        </DialogContent>
      </Dialog>
    </Collapsible>
  )
}

/** The maximized log's text size, in px: the page's at most. */
const logFont = { max: 13, min: 5 }

/**
 * A log as a terminal would show it: lines unwrapped, rows touching, and text small enough
 * that a QR code drawn in block characters fits whole (qrSize). It keeps to the end, where a
 * new code shows.
 */
function LogScreen({ output }: { output: string }) {
  const ref = useRef<HTMLPreElement>(null)
  const probe = useRef<HTMLSpanElement>(null)
  const [fontSize, setFontSize] = useState(logFont.max)
  useEffect(() => {
    const el = ref.current
    if (el) el.scrollTop = el.scrollHeight
  }, [output])
  // The text is as large as the page's, or smaller till a row of qrSize, as the browser draws
  // it, fits the screen's width and qrSize's rows its height. A cell's width is measured, not
  // reckoned: some systems round it to whole pixels.
  useEffect(() => {
    const el = ref.current
    const row = probe.current
    if (!el || !row) return
    const fit = () => {
      const style = getComputedStyle(el)
      const width =
        el.clientWidth -
        parseFloat(style.paddingLeft) -
        parseFloat(style.paddingRight)
      const height =
        el.clientHeight -
        parseFloat(style.paddingTop) -
        parseFloat(style.paddingBottom)
      const fits = (size: number) => {
        row.style.fontSize = `${size}px`
        const box = row.getBoundingClientRect()
        return box.width <= width && box.height * qrSize.rows <= height
      }
      let size = logFont.max
      while (size > logFont.min && !fits(size)) size -= 0.5
      setFontSize(size)
    }
    const observer = new ResizeObserver(fit)
    observer.observe(el)
    return () => observer.disconnect()
  }, [])
  // At JetBrains Mono's own line height block characters fill their cells, so the rows of a
  // QR code touch without a gap or an overlap.
  return (
    <div className="relative flex min-h-0 flex-1 flex-col overflow-hidden">
      <span
        ref={probe}
        aria-hidden
        className="pointer-events-none invisible absolute top-0 left-0 font-mono leading-normal whitespace-pre"
      >
        {"█".repeat(qrSize.cols)}
      </span>
      <pre
        ref={ref}
        aria-label="Log"
        className="min-h-0 flex-1 overflow-auto rounded-md bg-muted/50 p-2 font-mono leading-normal whitespace-pre"
        style={{ fontSize }}
      >
        {output}
      </pre>
    </div>
  )
}

/** Edits a server's companion programs; a new or changed source asks for a reinstall. */
function CompanionsForm({
  env,
  server: m,
  onDone,
}: {
  env: string
  server: McpServer
  onDone: () => void
}) {
  const queryClient = useQueryClient()
  const [drafts, setDrafts] = useState(() => (m.companions ?? []).map(toDraft))
  const [reinstallFor, setReinstallFor] = useState<string[]>()
  const save = $api.useMutation("patch", "/api/environments/{env}/mcp/{id}", {
    onSettled: () => {
      refreshMcp(queryClient)
    },
  })
  const reinstall = $api.useMutation(
    "post",
    "/api/environments/{env}/mcp/{id}/install",
    {
      onSettled: () => refreshMcp(queryClient),
      onError: (err) =>
        toast.error(`Could not reinstall ${m.title}`, {
          description: errorMessage(err),
        }),
    }
  )
  const missing = companionMissing(drafts)
  return (
    <form
      className="grid gap-3 rounded-(--radius) border bg-card px-4 py-3"
      onSubmit={(e) => {
        e.preventDefault()
        save.mutate(
          {
            params: { path: { env, id: m.id } },
            body: { companions: drafts.map(fromDraft) },
          },
          {
            onSuccess: (v) => {
              const waiting = (v.companionStates ?? [])
                .filter((s) => s.state === "not-installed")
                .map((s) => s.name)
              if (waiting.length > 0) setReinstallFor(waiting)
              else onDone()
            },
          }
        )
      }}
    >
      <CompanionFields
        env={env}
        value={drafts}
        onChange={setDrafts}
        idPrefix="mcp-companion"
      />
      {save.isError && (
        <p className="text-xs text-destructive" role="alert">
          {errorMessage(save.error)}
        </p>
      )}
      <div className="flex justify-end gap-2">
        <Button type="button" size="sm" variant="outline" onClick={onDone}>
          Cancel
        </Button>
        <Button
          type="submit"
          size="sm"
          disabled={save.isPending || !!missing}
          title={missing}
        >
          {save.isPending && <Spinner />}
          Save
        </Button>
      </div>
      <AlertDialog
        open={!!reinstallFor}
        onOpenChange={(o) => {
          if (!o) {
            setReinstallFor(undefined)
            onDone()
          }
        }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Reinstall {m.title}?</AlertDialogTitle>
            <AlertDialogDescription>
              {reinstallFor?.length === 1
                ? `${reinstallFor[0]} has a new program, which a reinstall installs. It doesn't run until then.`
                : `${reinstallFor?.join(", ")} have new programs, which a reinstall installs. They don't run until then.`}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Later</AlertDialogCancel>
            <AlertDialogAction
              onClick={() => {
                reinstall.mutate({ params: { path: { env, id: m.id } } })
                setReinstallFor(undefined)
                onDone()
              }}
            >
              Reinstall
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </form>
  )
}
