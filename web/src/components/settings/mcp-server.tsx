import { Fragment, useState } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { Link, useNavigate } from "@tanstack/react-router"
import { toast } from "sonner"
import {
  ArrowLeftIcon,
  ClockCounterClockwiseIcon,
  GearSixIcon,
  MonitorIcon,
  PackageIcon,
  PlugsConnectedIcon,
  PowerIcon,
  ToolboxIcon,
  TrashIcon,
} from "@phosphor-icons/react"
import {
  AssignmentPicker,
  useComputers,
  type Assignment,
} from "@/components/mcp/assignments"
import {
  McpFieldInput,
  newValue,
  useFieldSecrets,
} from "@/components/mcp/fields"
import {
  SettingsGroup,
  extrasBody,
  extrasOf,
  extrasProblem,
} from "@/components/mcp/extras"
import {
  InstallLog,
  PackageCommand,
  PlaceholderMode,
  ReinstallButton,
  hostless,
  parseHosts,
} from "@/components/mcp/package"
import {
  ReadOnlyBadge,
  ToolDescription,
  ToolPolicySwitch,
  TreatAsReadSwitch,
  refreshMcp,
  useSetToolPolicy,
} from "@/components/mcp/tools"
import { Ident } from "@/components/ident"
import { BrokerSignInSection } from "@/components/mcp/broker-sign-in"
import { BrokerVmSection } from "@/components/mcp/broker-vm"
import { ToolViewLine } from "@/components/mcp/call-view"
import { CompanionsSection } from "@/components/mcp/companions"
import { LimitsSection, ScriptingSection } from "@/components/mcp/scripting"
import { ServerWatches } from "@/components/mcp/watches"
import { SignInSection } from "@/components/mcp/sign-in"
import { SectionHeader } from "@/components/section-header"
import { SuggestionBanner } from "@/components/suggestion"
import { usePendingSuggestions } from "@/hooks/use-pending-approvals"
import { ServerStatus } from "@/components/settings/mcp"
import { SettingsPage } from "@/components/settings/page"
import { StatusDot } from "@/components/status-dot"
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogTrigger,
} from "@/components/ui/alert-dialog"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Field, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Spinner } from "@/components/ui/spinner"
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table"
import { $api, errorMessage, errorStatus } from "@/lib/api/client"
import {
  callStatusLabels,
  decidedByLabels,
  thousands,
  toolDescription,
  toolReadOnly,
  transportLabels,
  type McpServer,
  type McpTool,
} from "@/lib/mcp"
import { plural } from "@/lib/approval-kinds"
import { cn, formatAge } from "@/lib/utils"
import { dated } from "@/lib/time"

function Back({ env }: { env: string }) {
  return (
    <Link
      to="/e/$env/settings/mcp"
      params={{ env }}
      className="-ml-1.5 inline-flex h-6 items-center gap-1.5 rounded-md px-1.5 text-xs font-medium text-muted-foreground outline-none hover:bg-accent hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring/50"
    >
      <ArrowLeftIcon className="size-3.5 shrink-0" />
      MCP servers
    </Link>
  )
}

/**
 * An MCP server's page: how it stands, its setup, the computers that have it, its tools with
 * what agents may do with each, and its recent calls.
 */
export function McpServerSettings({ env, id }: { env: string; id: string }) {
  const server = $api.useQuery("get", "/api/environments/{env}/mcp/{id}", {
    params: { path: { env, id } },
  })
  const m = server.data
  if (!m)
    return (
      <SettingsPage title="MCP server" back={<Back env={env} />}>
        {server.isError ? (
          <p className="text-xs text-muted-foreground" role="alert">
            {errorStatus(server.error) === 404
              ? "This server is gone."
              : `Could not load the server: ${errorMessage(server.error)}`}
          </p>
        ) : (
          <Spinner className="mx-auto block" />
        )}
      </SettingsPage>
    )
  return (
    <SettingsPage
      title={m.title}
      back={<Back env={env} />}
      actions={<ServerActions env={env} server={m} />}
      intro={
        <>
          Agents call it <span className="font-mono">{m.slug}</span>; their
          computers reach it at{" "}
          <span className="font-mono break-all">{m.endpoint}</span>, and Studio
          passes each call on.
        </>
      }
    >
      <section aria-label="Status" className="grid gap-2">
        <SectionHeader title="Status" icon={PlugsConnectedIcon} />
        <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-1.5 rounded-(--radius) border bg-card px-4 py-3 text-xs">
          <dt className="text-muted-foreground">State</dt>
          <dd>
            <ServerStatus server={m} />
          </dd>
          <dt className="text-muted-foreground">Server</dt>
          <dd className="grid">
            <Ident>
              {m.install ? `${m.install.package} ${m.install.version}` : m.url}
            </Ident>
            <span className="text-muted-foreground">
              {transportLabels[m.transport]}
              {m.auth === "header" && ", signed in with a header Studio sends"}
              {m.auth === "oauth" && ", with an OAuth sign-in Studio keeps"}
            </span>
          </dd>
          <dt className="text-muted-foreground">Added</dt>
          <dd>{formatAge(m.createdAt)}</dd>
        </dl>
      </section>
      <SignInSection env={env} server={m} />
      <BrokerSignInSection env={env} server={m} />
      {m.install && <Install env={env} server={m} />}
      {m.install && <BrokerVmSection env={env} server={m} />}
      {m.install && <CompanionsSection env={env} server={m} />}
      <Setup key={setupKey(m)} env={env} server={m} />
      <Computers env={env} server={m} />
      <ScriptingSection env={env} server={m} />
      <LimitsSection env={env} server={m} />
      <ServerWatches env={env} mcpId={m.id} />
      <Tools env={env} server={m} />
      <Calls env={env} server={m} />
    </SettingsPage>
  )
}

/**
 * A package server's install: how it stands, what was pinned, the exact commands, Reinstall
 * and the log.
 */
function Install({ env, server: m }: { env: string; server: McpServer }) {
  const install = m.install!
  return (
    <section aria-label="Install" className="grid gap-2">
      <SectionHeader
        title="Install"
        icon={PackageIcon}
        actions={<ReinstallButton env={env} server={m} />}
      />
      <div className="grid min-w-0 gap-3 rounded-(--radius) border bg-card px-4 py-3 text-xs">
        <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-1.5">
          <dt className="text-muted-foreground">State</dt>
          <dd>
            {m.installing ? (
              <span className="inline-flex items-center gap-1.5">
                <Spinner />
                {m.statusNote || "Installing"}
              </span>
            ) : install.at ? (
              `Installed ${formatAge(install.at)}`
            ) : (
              "Not installed"
            )}
          </dd>
          <dt className="text-muted-foreground">Package</dt>
          <dd className="font-mono break-all">
            {install.registry} {install.package} {install.version}
          </dd>
          {install.integrity && (
            <>
              <dt className="text-muted-foreground">Pinned</dt>
              <dd className="grid gap-0.5">
                <span className="font-mono break-all">{install.integrity}</span>
                <span className="text-caption text-muted-foreground">
                  A reinstall must find the same files.
                </span>
              </dd>
            </>
          )}
        </dl>
        {m.command && <PackageCommand command={m.command} />}
        <InstallLog env={env} server={m} />
      </div>
    </section>
  )
}

/** Test, Turn off or on, and Delete. */
function ServerActions({ env, server }: { env: string; server: McpServer }) {
  const queryClient = useQueryClient()
  const navigate = useNavigate()
  const path = { params: { path: { env, id: server.id } } }
  const test = $api.useMutation(
    "post",
    "/api/environments/{env}/mcp/{id}/test",
    {
      onSettled: () => refreshMcp(queryClient),
      onSuccess: (r) => {
        if (!r.ok) {
          toast.error(`Could not reach ${server.title}`, {
            description: r.error,
          })
          return
        }
        toast.success(
          `${server.title} answered in ${r.ms} ms and lists ${plural(r.tools?.length ?? 0, "tool")}`,
          {
            description: r.changed
              ? "The list changed: a card on Home shows how."
              : undefined,
          }
        )
      },
      onError: (err) =>
        toast.error(`Could not test ${server.title}`, {
          description: errorMessage(err),
        }),
    }
  )
  const patch = $api.useMutation("patch", "/api/environments/{env}/mcp/{id}", {
    onSettled: () => refreshMcp(queryClient),
    onError: (err) =>
      toast.error(`Could not change ${server.title}`, {
        description: errorMessage(err),
      }),
  })
  const remove = $api.useMutation(
    "delete",
    "/api/environments/{env}/mcp/{id}",
    {
      onSuccess: () => {
        refreshMcp(queryClient)
        void queryClient.invalidateQueries({
          queryKey: ["get", "/api/environments/{env}/secrets"],
        })
        void navigate({ to: "/e/$env/settings/mcp", params: { env } })
      },
      onError: (err) =>
        toast.error(`Could not delete ${server.title}`, {
          description: errorMessage(err),
        }),
    }
  )
  const off = server.status === "off"
  return (
    <>
      <Button
        size="sm"
        variant="outline"
        disabled={test.isPending || off || server.installing}
        title={
          off
            ? "Turn it on to test it"
            : server.installing
              ? "It installs now"
              : "Connect and list its tools"
        }
        onClick={() => test.mutate(path)}
      >
        {test.isPending && <Spinner />}
        Test
      </Button>
      <Button
        size="sm"
        variant="outline"
        disabled={patch.isPending || server.installing}
        title={
          server.installing
            ? "It installs now"
            : off
              ? "Its computers get it again"
              : "Its computers lose it, and Studio calls it no more"
        }
        onClick={() => patch.mutate({ ...path, body: { off: !off } })}
      >
        {patch.isPending ? <Spinner /> : <PowerIcon />}
        {off ? "Turn on" : "Turn off"}
      </Button>
      <AlertDialog>
        <AlertDialogTrigger
          render={
            <Button
              variant="ghost"
              size="icon-sm"
              title="Delete server"
              aria-label={`Delete ${server.title}`}
            />
          }
        >
          <TrashIcon />
        </AlertDialogTrigger>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Delete {server.title}?</AlertDialogTitle>
            <AlertDialogDescription>
              Its computers lose it, and its tools, call log and the secrets
              Studio made for it go too. Secrets of your own that it used stay.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              disabled={remove.isPending}
              onClick={() => remove.mutate(path)}
            >
              {remove.isPending && <Spinner />}
              Delete
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </>
  )
}

/**
 * What the Setup form starts from. It starts over when that changes, as after a save, and not
 * on every other update of the server, such as its tools or its install, which would drop what
 * was typed.
 */
function setupKey(m: McpServer) {
  return JSON.stringify([
    m.title,
    (m.fields ?? []).map((f) => [f.name, f.value, f.secretId]),
    m.placeholderHosts,
    m.extras,
  ])
}

/**
 * The title and the fields the server takes, with a package's environment variables or a
 * remote's headers in a group of their own, where the user adds ones its server.json doesn't
 * declare. Saving new values or another secret has a remote server connect with them first,
 * and it changes nothing if that fails; a package server's processes start again with them.
 */
function Setup({ env, server: m }: { env: string; server: McpServer }) {
  const queryClient = useQueryClient()
  const secrets = useFieldSecrets(env)
  // The server.json's fields; the extra settings' come with them, as env:<NAME> or header:<Name>.
  const fields = (m.fields ?? []).filter((f) => !f.name.includes(":"))
  const pkg = !!m.install
  const kind = pkg ? "env" : "header"
  const [title, setTitle] = useState(m.title)
  const [values, setValues] = useState<Record<string, string>>(() =>
    Object.fromEntries(
      fields.filter((f) => !f.secret).map((f) => [f.name, f.value ?? ""])
    )
  )
  const [secretIds, setSecretIds] = useState<Record<string, string>>(() =>
    Object.fromEntries(
      fields
        .filter((f) => f.secret)
        .map((f) => [f.name, f.secretId ?? newValue])
    )
  )
  const [extras, setExtras] = useState(() => extrasOf(m))
  // A package's secret fields in placeholder mode: the hosts, as typed, by field.
  const saved: Record<string, string | undefined> = Object.fromEntries(
    Object.entries(m.placeholderHosts).map(([f, hs]) => [
      f,
      (hs ?? []).join(" "),
    ])
  )
  const [placeholders, setPlaceholders] = useState<Record<string, string>>(() =>
    Object.fromEntries(
      Object.entries(saved).flatMap(([f, h]) =>
        h === undefined || f.includes(":") ? [] : [[f, h]]
      )
    )
  )
  const save = $api.useMutation("patch", "/api/environments/{env}/mcp/{id}", {
    onSettled: () => {
      refreshMcp(queryClient)
      void queryClient.invalidateQueries({
        queryKey: ["get", "/api/environments/{env}/secrets"],
      })
    },
  })
  // A field that changed mode or hosts: its hosts, or none for the real value again.
  const changedPlaceholders = Object.fromEntries(
    fields.flatMap((f) => {
      if (!pkg || !f.secret) return []
      const was = saved[f.name]
      if (!(f.name in placeholders))
        return was === undefined ? [] : [[f.name, [] as string[]]]
      const hosts = parseHosts(placeholders[f.name])
      return was !== undefined && hosts.join(" ") === parseHosts(was).join(" ")
        ? []
        : [[f.name, hosts]]
    })
  )
  const noHosts = pkg ? hostless(placeholders) : []
  const extraPart = extrasBody(extras, m)
  const extraGap = extrasProblem(
    extras,
    fields.filter((f) => f.in === kind).map((f) => f.name)
  )
  const body = {
    title: title.trim() !== m.title ? title.trim() : undefined,
    values: {
      ...Object.fromEntries(
        fields.flatMap((f) => {
          const v = values[f.name] ?? ""
          if (f.secret)
            return secretIds[f.name] === newValue && v ? [[f.name, v]] : []
          return v !== (f.value ?? "") ? [[f.name, v]] : []
        })
      ),
      ...extraPart.values,
    },
    secretIds: {
      ...Object.fromEntries(
        fields.flatMap((f) =>
          f.secret &&
          secretIds[f.name] !== newValue &&
          secretIds[f.name] !== f.secretId
            ? [[f.name, secretIds[f.name]]]
            : []
        )
      ),
      ...extraPart.secretIds,
    },
    placeholders: pkg
      ? { ...changedPlaceholders, ...extraPart.placeholders }
      : undefined,
    extras: extraPart.extras,
  }
  const dirty =
    body.title !== undefined ||
    Object.keys(body.values).length > 0 ||
    Object.keys(body.secretIds).length > 0 ||
    Object.keys(changedPlaceholders).length > 0 ||
    extraPart.dirty
  const fieldInput = (f: (typeof fields)[number]) => (
    <Fragment key={f.name}>
      <McpFieldInput
        id={`mcp-edit-${f.name}`}
        field={f}
        value={values[f.name] ?? ""}
        onValue={(v) => setValues((cur) => ({ ...cur, [f.name]: v }))}
        secretId={secretIds[f.name]}
        onSecretId={(sid) => setSecretIds((cur) => ({ ...cur, [f.name]: sid }))}
        secrets={secrets}
        current={f.secretId}
        kept={
          pkg && f.secret
            ? "Kept in Studio's vault. Computers never see it."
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
  const problem = noHosts.length
    ? `Name the hosts for ${noHosts.join(", ")}`
    : extraGap
  return (
    <section aria-label="Setup" className="grid gap-2">
      <SectionHeader title="Setup" icon={GearSixIcon} />
      <form
        className="grid gap-4 rounded-(--radius) border bg-card px-4 py-3"
        onSubmit={(e) => {
          e.preventDefault()
          save.mutate({
            params: { path: { env, id: m.id } },
            body,
          })
        }}
      >
        <Field>
          <FieldLabel htmlFor="mcp-edit-title">Title</FieldLabel>
          <Input
            id="mcp-edit-title"
            autoComplete="off"
            maxLength={100}
            className="max-w-sm"
            value={title}
            onChange={(e) => setTitle(e.target.value)}
          />
        </Field>
        {fields.filter((f) => f.in !== kind).map(fieldInput)}
        <SettingsGroup
          kind={kind}
          drafts={extras}
          onDrafts={setExtras}
          secrets={secrets}
          pkg={pkg}
          idPrefix="mcp-edit-extra"
          hint={
            m.source === "registry" &&
            fields.length === 0 &&
            !m.extras?.length &&
            (pkg
              ? "This server's registry entry declares no settings. If its docs name environment variables (such as an URL or token), add them below."
              : "This server's registry entry declares no settings. If its docs name headers (such as a token), add them below.")
          }
          note={
            pkg
              ? "A change restarts the server's processes: each starts again with it at its next call. A secret is kept in Studio's vault and never shown again."
              : "Studio sends them with every request to the server, and computers never see them. A secret is kept in Studio's vault and never shown again."
          }
        >
          {fields.filter((f) => f.in === kind).map(fieldInput)}
        </SettingsGroup>
        {save.isError && (
          <p className="text-xs text-destructive" role="alert">
            {errorMessage(save.error)}
          </p>
        )}
        <div className="flex justify-end">
          <Button
            type="submit"
            size="sm"
            disabled={!dirty || save.isPending || !!problem}
            title={problem}
          >
            {save.isPending && <Spinner />}
            {save.isPending ? (pkg ? "Saving…" : "Connecting…") : "Save"}
          </Button>
        </div>
      </form>
    </section>
  )
}

/** The computers that have the server; a change saves at once. */
function Computers({ env, server: m }: { env: string; server: McpServer }) {
  const queryClient = useQueryClient()
  const saved: Assignment = { all: m.assignAll, ids: m.sandboxIds ?? [] }
  const assign = $api.useMutation(
    "put",
    "/api/environments/{env}/mcp/{id}/assignments",
    {
      onSettled: () => refreshMcp(queryClient),
      onError: (err) =>
        toast.error("Could not change the computers", {
          description: errorMessage(err),
        }),
    }
  )
  // What was asked for shows until the server's answer replaces it.
  const value: Assignment = assign.isPending
    ? {
        all: assign.variables.body.all,
        ids: assign.variables.body.sandboxIds ?? [],
      }
    : saved
  return (
    <section aria-label="Computers" className="grid gap-2">
      <SectionHeader title="Computers" icon={MonitorIcon} />
      <div className="grid gap-2 rounded-(--radius) border bg-card px-4 py-3">
        <AssignmentPicker
          env={env}
          value={value}
          onChange={(next) =>
            assign.mutate({
              params: { path: { env, id: m.id } },
              body: { all: next.all, sandboxIds: next.ids },
            })
          }
        />
        <p className="text-caption text-muted-foreground">
          A computer that loses it can't call it from then on. One that gets it
          has it once its agents restart.
        </p>
      </div>
    </section>
  )
}

const stateOrder: Record<McpTool["state"], number> = {
  changed: 0,
  seen: 1,
  removed: 2,
}

/** The server's tools, each with its description in full and what agents may do with it. */
function Tools({ env, server: m }: { env: string; server: McpServer }) {
  const tools = $api.useQuery("get", "/api/environments/{env}/mcp/{id}/tools", {
    params: { path: { env, id: m.id } },
  })
  const views = $api.useQuery("get", "/api/environments/{env}/mcp/{id}/views", {
    params: { path: { env, id: m.id } },
  })
  const setPolicy = useSetToolPolicy()
  const list = [...(tools.data ?? [])].sort(
    (a, b) =>
      stateOrder[a.state] - stateOrder[b.state] || a.name.localeCompare(b.name)
  )
  const listed = list.filter((t) => t.state !== "removed")
  // Policies teammates suggested for this server's tools, in a banner over them.
  const suggestions = usePendingSuggestions()
  const suggested = (suggestions.data ?? []).filter(
    (a) => a.environmentId === env && a.suggestion?.tool?.mcpId === m.id
  )
  return (
    <section aria-label="Tools" className="grid gap-2">
      <SectionHeader
        title="Tools"
        icon={ToolboxIcon}
        count={tools.data ? listed.length : undefined}
      />
      <SuggestionBanner approvals={suggested} />
      {tools.isPending ? (
        <Spinner className="mx-auto block" />
      ) : list.length === 0 ? (
        <p className="text-xs text-muted-foreground">
          The server lists no tools.
        </p>
      ) : (
        <ul className="divide-y rounded-(--radius) border bg-card">
          {list.map((t) => {
            const pending =
              setPolicy.isPending &&
              setPolicy.variables.params.path.name === t.name
            const policy =
              (pending ? setPolicy.variables.body.policy : undefined) ??
              t.policy
            const treated =
              (pending ? setPolicy.variables.body.treatAsRead : undefined) ??
              t.treatAsRead
            return (
              <li
                key={t.name}
                aria-label={t.name}
                className={cn(
                  "grid gap-1.5 px-4 py-3 sm:grid-cols-[minmax(0,1fr)_auto] sm:gap-x-6",
                  t.state === "removed" && "opacity-60"
                )}
              >
                <div className="flex min-w-0 flex-wrap items-center gap-1.5">
                  <span className="font-mono text-xs font-medium break-all">
                    {t.name}
                  </span>
                  {toolReadOnly(t.def) && <ReadOnlyBadge />}
                  {t.state === "changed" && (
                    <Badge
                      variant="outline"
                      className="border-(--st-waiting)"
                      title="Its card on Home shows what changed"
                    >
                      {t.prevDef ? "Changed" : "New"}
                    </Badge>
                  )}
                  {t.state === "removed" && (
                    <Badge variant="outline">No longer listed</Badge>
                  )}
                  {policy === "allow" && t.policyUntil && (
                    <Badge
                      variant="outline"
                      title="Allowed for a time from a call's card; after it, calls are reviewed again"
                    >
                      Until {dated(t.policyUntil)}
                    </Badge>
                  )}
                </div>
                {t.state !== "removed" && (
                  <ToolPolicySwitch
                    tool={t.name}
                    value={policy}
                    disabled={pending}
                    onChange={(p) =>
                      setPolicy.mutate({
                        params: { path: { env, id: m.id, name: t.name } },
                        body: { policy: p },
                      })
                    }
                    className="sm:row-span-2 sm:self-start"
                  />
                )}
                <ToolDescription text={toolDescription(t.def)} />
                {t.state !== "removed" && !toolReadOnly(t.def) && (
                  <TreatAsReadSwitch
                    tool={t.name}
                    checked={treated}
                    disabled={pending}
                    onChange={(next) =>
                      setPolicy.mutate({
                        params: { path: { env, id: m.id, name: t.name } },
                        body: { treatAsRead: next },
                      })
                    }
                  />
                )}
                <ToolViewLine
                  env={env}
                  mcpId={m.id}
                  tv={views.data?.find(
                    (v) => v.tool === t.name && v.hash === t.hash
                  )}
                />
              </li>
            )
          })}
        </ul>
      )}
    </section>
  )
}

const callStatusDots = {
  ok: "running",
  error: "failed",
  denied: "stopped",
  off: "stopped",
  queued: "waiting",
  limited: "stopped",
} as const

/** The server's latest calls: who decided each and how it went. */
function Calls({ env, server: m }: { env: string; server: McpServer }) {
  const calls = $api.useQuery("get", "/api/environments/{env}/mcp/{id}/calls", {
    params: { path: { env, id: m.id }, query: { limit: 50 } },
  })
  const { list: computers } = useComputers(env)
  const names = new Map(computers.map((s) => [s.id, s.name]))
  const list = calls.data ?? []
  return (
    <section aria-label="Recent calls" className="grid gap-2">
      <SectionHeader
        title="Recent calls"
        icon={ClockCounterClockwiseIcon}
        count={calls.data ? list.length : undefined}
      />
      {calls.isPending ? (
        <Spinner className="mx-auto block" />
      ) : list.length === 0 ? (
        <p className="text-xs text-muted-foreground">
          No calls yet. Studio keeps a week of them, without their arguments.
        </p>
      ) : (
        <div className="rounded-lg ring-1 ring-foreground/10">
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>When</TableHead>
                <TableHead>Tool</TableHead>
                <TableHead>Computer</TableHead>
                <TableHead>Outcome</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {list.map((c) => (
                <TableRow key={c.id}>
                  <TableCell className="text-muted-foreground">
                    {formatAge(c.at)}
                  </TableCell>
                  <TableCell className="font-mono">{c.tool}</TableCell>
                  <TableCell>
                    {c.sandboxId
                      ? (names.get(c.sandboxId) ?? "a computer")
                      : "Studio"}
                  </TableCell>
                  <TableCell>
                    <span className="inline-flex items-center gap-1.5">
                      <StatusDot
                        status={callStatusDots[c.status]}
                        label={callStatusLabels[c.status]}
                      />
                      {c.count > 1 && (
                        <span
                          className="tabular-nums"
                          title={`${thousands(c.count)} calls in that minute, the last at this time`}
                        >
                          ×{thousands(c.count)}
                        </span>
                      )}
                      <span className="text-muted-foreground">
                        {decidedByLabels[c.decidedBy]}
                        {c.ms > 0 && `, ${c.ms} ms`}
                      </span>
                      {c.edited && (
                        <Badge
                          variant="outline"
                          title="You changed its arguments on its card before it ran"
                        >
                          Edited
                        </Badge>
                      )}
                    </span>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </div>
      )}
    </section>
  )
}
