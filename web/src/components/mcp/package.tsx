import { useState } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import { ArrowClockwiseIcon, CaretRightIcon } from "@phosphor-icons/react"
import { useComputers } from "@/components/mcp/assignments"
import { refreshMcp } from "@/components/mcp/tools"
import { Button } from "@/components/ui/button"
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/components/ui/collapsible"
import { Field, FieldDescription, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { Spinner } from "@/components/ui/spinner"
import { $api, errorMessage } from "@/lib/api/client"
import type { McpCommand, McpField, McpServer } from "@/lib/mcp"

/** A line of shell, as the box of commands shows it. */
function Line({ children }: { children: string }) {
  return (
    <code className="block font-mono text-xs/relaxed break-all whitespace-pre-wrap">
      {children}
    </code>
  )
}

/**
 * What Studio installs and runs for a package server, exactly: in the setup form with fields
 * as {name}, on its page with their values, a secret one as **** or its placeholder.
 */
export function PackageCommand({ command: c }: { command: McpCommand }) {
  const env = Object.entries(c.env)
  return (
    <div className="grid min-w-0 gap-2 rounded-md bg-muted/50 px-2.5 py-2 text-xs">
      <div className="grid gap-1">
        <p className="text-muted-foreground">
          Studio runs this in a VM of its own, one process for each computer
          that calls it:
        </p>
        <Line>{c.run}</Line>
        {env.length > 0 && (
          <div className="grid gap-0.5">
            <p className="text-muted-foreground">With these variables:</p>
            {env.map(([k, v]) => (
              <Line key={k}>{`${k}=${v}`}</Line>
            ))}
          </div>
        )}
      </div>
      <div className="grid gap-1">
        <p className="text-muted-foreground">
          The install runs first, in the same VM
          {(c.hosts?.length ?? 0) > 0 &&
            `, which reaches ${c.hosts!.join(", ")} only while it installs`}
          :
        </p>
        {(c.install ?? []).map((line) => (
          <Line key={line}>{line}</Line>
        ))}
      </div>
    </div>
  )
}

/** The hosts typed for a placeholder, as a list. */
export function parseHosts(text: string) {
  return text
    .split(/[\s,]+/)
    .map((h) => h.trim().toLowerCase())
    .filter(Boolean)
}

const valueMode = "value"
const placeholderMode = "placeholder"

/**
 * Where a package's secret field goes. By default the server's VM gets the real value. With a
 * placeholder, the VM gets a stand-in, and Studio swaps in the real value only on the server's
 * requests to the hosts named. hosts is the text typed, or undefined for the real value.
 */
export function PlaceholderMode({
  field,
  hosts,
  onHosts,
}: {
  field: McpField
  hosts?: string
  onHosts: (hosts: string | undefined) => void
}) {
  const id = `mcp-hosts-${field.name}`
  const mode = hosts === undefined ? valueMode : placeholderMode
  const items = {
    [valueMode]: "Keep the real value in the server's VM",
    [placeholderMode]: "Give it a placeholder",
  }
  return (
    <div className="-mt-2 grid gap-2 border-l-2 pl-3">
      <Select
        value={mode}
        onValueChange={(v) => onHosts(v === placeholderMode ? "" : undefined)}
        items={items}
      >
        <SelectTrigger
          aria-label={`Where the server's VM gets ${field.name}`}
          className="w-full sm:w-80"
        >
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          <SelectItem value={valueMode}>{items[valueMode]}</SelectItem>
          <SelectItem value={placeholderMode}>
            {items[placeholderMode]}
          </SelectItem>
        </SelectContent>
      </Select>
      {hosts === undefined ? (
        <FieldDescription>
          The server's process gets {field.name} when it starts. The VM runs
          only this server.
        </FieldDescription>
      ) : (
        <Field>
          <FieldLabel htmlFor={id} className="font-normal">
            Studio swaps in the real value only on requests to:
          </FieldLabel>
          <Input
            id={id}
            autoComplete="off"
            spellCheck={false}
            className="font-mono"
            placeholder="api.example.com"
            aria-invalid={parseHosts(hosts).length === 0}
            value={hosts}
            onChange={(e) => onHosts(e.target.value)}
          />
          <FieldDescription>
            The hosts the server sends {field.name} to, separated by spaces or
            commas. The VM never holds the real value. It fails where the server
            signs with the value or checks its format.
          </FieldDescription>
        </Field>
      )}
    </div>
  )
}

/** The placeholders of a form, for the API: each field's hosts. */
export function placeholderBody(placeholders: Record<string, string>) {
  return Object.fromEntries(
    Object.entries(placeholders).map(([f, text]) => [f, parseHosts(text)])
  )
}

/** The secret fields in placeholder mode without a host, which can't be saved. */
export function hostless(placeholders: Record<string, string>) {
  return Object.entries(placeholders)
    .filter(([, text]) => parseHosts(text).length === 0)
    .map(([f]) => f)
}

/** Installs a package server again, in the VM it has. */
export function ReinstallButton({
  env,
  server,
}: {
  env: string
  server: McpServer
}) {
  const queryClient = useQueryClient()
  const reinstall = $api.useMutation(
    "post",
    "/api/environments/{env}/mcp/{id}/install",
    {
      onSettled: () => refreshMcp(queryClient),
      onError: (err) =>
        toast.error(`Could not reinstall ${server.title}`, {
          description: errorMessage(err),
        }),
    }
  )
  return (
    <Button
      type="button"
      size="sm"
      variant="outline"
      disabled={reinstall.isPending || server.installing}
      title={
        server.installing
          ? "The install runs now"
          : server.image
            ? "Install the same image again in its VM"
            : "Install it again in its VM: it must find the files the first install pinned"
      }
      onClick={() =>
        reinstall.mutate({ params: { path: { env, id: server.id } } })
      }
    >
      {reinstall.isPending ? <Spinner /> : <ArrowClockwiseIcon />}
      Reinstall
    </Button>
  )
}

/**
 * A package server's log, read when opened: the last install's output and the stderr of each
 * process while its VM runs.
 */
export function InstallLog({
  env,
  server,
}: {
  env: string
  server: McpServer
}) {
  const [open, setOpen] = useState(false)
  const log = $api.useQuery(
    "get",
    "/api/environments/{env}/mcp/{id}/log",
    { params: { path: { env, id: server.id } } },
    // While Studio waits for its process, which may load data for minutes, the log moves.
    { enabled: open, refetchInterval: server.installing ? 3000 : false }
  )
  const { list: computers } = useComputers(env)
  const names = new Map(computers.map((s) => [s.id, s.name]))
  const processes = Object.entries(log.data?.processes ?? {})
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
        ) : (
          <>
            <LogPart
              title="Install"
              text={log.data.install}
              empty="No install yet."
            />
            {processes.map(([who, text]) => (
              <LogPart
                key={who}
                title={
                  who === "studio"
                    ? "Studio's own process, which lists the tools"
                    : who === "you"
                      ? "The process for your own calls (Try)"
                      : `The process for ${names.get(who) ?? "a computer"}`
                }
                text={text}
                empty="Nothing on stderr."
              />
            ))}
            {processes.length === 0 && (
              <p className="text-muted-foreground">
                No process runs now. Their stderr shows here while the VM runs.
              </p>
            )}
          </>
        )}
      </CollapsibleContent>
    </Collapsible>
  )
}

function LogPart({
  title,
  text,
  empty,
}: {
  title: string
  text?: string
  empty: string
}) {
  return (
    <div className="grid min-w-0 gap-1">
      <p className="text-muted-foreground">{title}</p>
      {text ? (
        <pre className="max-h-64 overflow-auto rounded-md bg-muted/50 px-2.5 py-2 font-mono text-xs/relaxed whitespace-pre-wrap">
          {text}
        </pre>
      ) : (
        <p className="text-muted-foreground">{empty}</p>
      )}
    </div>
  )
}
