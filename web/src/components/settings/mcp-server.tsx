import { Fragment, useState } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { Link, useNavigate } from "@tanstack/react-router"
import { toast } from "sonner"
import {
  ArrowLeftIcon,
  ClockCounterClockwiseIcon,
  DotsThreeIcon,
  GearSixIcon,
  MonitorIcon,
  PackageIcon,
  PlugsConnectedIcon,
  PowerIcon,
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
  switchable,
  useFieldSecrets,
} from "@/components/mcp/fields"
import {
  SettingsGroup,
  extrasBody,
  extrasOf,
  extrasProblem,
} from "@/components/mcp/extras"
import { ImageRows } from "@/components/mcp/image"
import {
  InstallLog,
  PackageCommand,
  PlaceholderMode,
  ReinstallButton,
  hostless,
  parseHosts,
} from "@/components/mcp/package"
import {
  ServerProblems,
  useTestServer,
  type ServerTab,
} from "@/components/mcp/problems"
import { ServerTools, useServerTools } from "@/components/mcp/server-tools"
import { refreshMcp } from "@/components/mcp/tools"
import { VersionUpdate } from "@/components/mcp/update"
import { CountPill } from "@/components/count-pill"
import { Ident } from "@/components/ident"
import { BrokerSignInSection } from "@/components/mcp/broker-sign-in"
import { BrokerVmSection } from "@/components/mcp/broker-vm"
import { CompanionsSection } from "@/components/mcp/companions"
import { LimitsSection, ScriptingSection } from "@/components/mcp/scripting"
import { ServerWatches } from "@/components/mcp/watches"
import { SignInSection } from "@/components/mcp/sign-in"
import { SectionHeader } from "@/components/section-header"
import { SettingsPage } from "@/components/settings/page"
import { StatusDot, type Status } from "@/components/status-dot"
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
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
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
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs"
import { $api, errorMessage, errorStatus } from "@/lib/api/client"
import {
  callStatusLabels,
  decidedByLabels,
  packageLabel,
  runsLabel,
  thousands,
  type McpCall,
  type McpField,
  type McpServer,
} from "@/lib/mcp"
import { plural } from "@/lib/approval-kinds"
import { formatAge } from "@/lib/utils"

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

const serverTabs: ServerTab[] = ["tools", "access", "runtime", "calls"]

/** A ?tab= value as one of the page's tabs; Tools when it names none. */
export function serverTab(v: unknown): ServerTab | undefined {
  return serverTabs.find((t) => t === v)
}

/**
 * An MCP server's page: a header that says how it stands, what is wrong with it on top, and
 * four tabs: its tools with what agents may do with each and Try, Access (sign-ins, the
 * computers that have it, scripting and limits), Runtime (how Studio reaches or runs it, and
 * its setup) and Calls (the recent calls and the watches). The tab is ?tab=.
 */
export function McpServerSettings({
  env,
  id,
  tab = "tools",
  onTab,
}: {
  env: string
  id: string
  tab?: ServerTab
  onTab: (tab: ServerTab) => void
}) {
  const server = $api.useQuery("get", "/api/environments/{env}/mcp/{id}", {
    params: { path: { env, id } },
  })
  const calls = $api.useQuery("get", "/api/environments/{env}/mcp/{id}/calls", {
    params: { path: { env, id }, query: { limit: 100 } },
  })
  const { listed, tools } = useServerTools(env, id)
  const m = server.data
  const callList = calls.data ?? undefined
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
        <Subline env={env} server={m} tools={tools.data ? listed : undefined} />
      }
    >
      <ServerProblems env={env} server={m} tab={tab} onTab={onTab} />
      <Tabs
        value={tab}
        onValueChange={(v: ServerTab) => onTab(v)}
        className="min-w-0 gap-4"
      >
        <TabsList className="w-full sm:w-fit">
          <TabsTrigger value="tools">
            Tools
            {tools.data && <CountPill count={listed} />}
          </TabsTrigger>
          <TabsTrigger value="access">Access</TabsTrigger>
          <TabsTrigger value="runtime">Runtime</TabsTrigger>
          <TabsTrigger value="calls">Calls</TabsTrigger>
        </TabsList>
        <TabsContent value="tools" className="grid min-w-0 grid-cols-1">
          <ServerTools env={env} server={m} calls={callList} />
        </TabsContent>
        <TabsContent value="access" className="grid min-w-0 grid-cols-1 gap-6">
          <SignInSection env={env} server={m} />
          <BrokerSignInSection env={env} server={m} />
          <Computers env={env} server={m} />
          <ScriptingSection env={env} server={m} />
          <LimitsSection env={env} server={m} />
        </TabsContent>
        <TabsContent value="runtime" className="grid min-w-0 grid-cols-1 gap-6">
          <About server={m} />
          {m.install && <Install env={env} server={m} />}
          {m.install && <BrokerVmSection env={env} server={m} />}
          {m.install && !m.image && <CompanionsSection env={env} server={m} />}
          <Setup key={setupKey(m)} env={env} server={m} />
        </TabsContent>
        <TabsContent value="calls" className="grid min-w-0 grid-cols-1 gap-6">
          <Calls env={env} calls={callList} pending={calls.isPending} />
          <ServerWatches env={env} mcpId={m.id} />
        </TabsContent>
      </Tabs>
    </SettingsPage>
  )
}

/** The header's line under the title: the server's address or package, its tools and computers. */
function Subline({
  env,
  server: m,
  tools,
}: {
  env: string
  server: McpServer
  tools?: number
}) {
  const { list: computers } = useComputers(env)
  const ids = m.sandboxIds ?? []
  const used = m.assignAll
    ? "used by every computer"
    : ids.length === 1
      ? `used by ${computers.find((s) => s.id === ids[0])?.name ?? "1 computer"}`
      : ids.length === 0
        ? "used by no computer"
        : `used by ${ids.length} computers`
  return (
    <span data-testid="server-subline" className="font-mono wrap-anywhere">
      {m.image
        ? packageLabel(m.install!).replace(/^image /, "")
        : m.install
          ? `${m.install.package}@${m.install.version}`
          : m.url}
      {tools !== undefined && ` · ${plural(tools, "tool")}`} · {used}
    </span>
  )
}

/** How Studio reaches the server, the name agents call it by, and when it was added. */
function About({ server: m }: { server: McpServer }) {
  return (
    <section aria-label="Server" className="grid gap-2">
      <SectionHeader title="Server" icon={PlugsConnectedIcon} />
      <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-1.5 rounded-(--radius) border bg-card px-4 py-3 text-xs">
        <dt className="text-muted-foreground">
          {m.image ? "Image" : m.install ? "Package" : "Address"}
        </dt>
        <dd className="grid">
          <Ident>
            {m.image
              ? packageLabel(m.install!).replace(/^image /, "")
              : m.install
                ? `${m.install.package} ${m.install.version}`
                : m.url}
          </Ident>
          <span className="text-muted-foreground">
            {runsLabel(m)}
            {m.auth === "header" && ", signed in with a header Studio sends"}
            {m.auth === "oauth" && ", with an OAuth sign-in Studio keeps"}
          </span>
        </dd>
        <dt className="text-muted-foreground">Agents</dt>
        <dd className="grid">
          <span>
            call it <span className="font-mono">{m.slug}</span>, at
          </span>
          <Ident copy>{m.endpoint}</Ident>
          <span className="text-muted-foreground">
            Studio passes each call on, with no credentials of theirs.
          </span>
        </dd>
        <dt className="text-muted-foreground">Added</dt>
        <dd>{formatAge(m.createdAt)}</dd>
      </dl>
    </section>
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
          <dt className="text-muted-foreground">
            {m.image ? "Image" : "Package"}
          </dt>
          <dd className="font-mono break-all">
            {packageLabel(install).replace(/^image /, "")}
          </dd>
          {m.image && <ImageRows image={m.image} />}
          {!m.image && install.integrity && (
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
        <VersionUpdate env={env} server={m} />
        {m.command && <PackageCommand command={m.command} />}
        <InstallLog env={env} server={m} />
      </div>
    </section>
  )
}

/** How the server stands, in a word with its dot, for the header. */
function StatusPill({ server: m }: { server: McpServer }) {
  const [status, label, pulse]: [Status, string, boolean?] =
    m.status === "off"
      ? ["stopped", "Off"]
      : m.installing || m.status === "installing"
        ? ["waiting", "Installing…", true]
        : m.brokerLogin?.waiting
          ? ["waiting", "Signing in…", true]
          : m.status === "needs-login"
            ? ["waiting", "Needs sign-in"]
            : m.status === "failed" || m.failing?.state === "failing"
              ? ["failed", "Failing"]
              : m.failing
                ? ["waiting", "Restarted"]
                : ["running", "Ready"]
  return (
    <Badge
      variant="outline"
      data-testid="server-status"
      className="h-6 shrink-0"
      title={m.statusNote || undefined}
    >
      <StatusDot status={status} label={label} pulse={pulse} />
    </Badge>
  )
}

/** The header's actions: the status, Test, and in ⋯ Turn off or on and Delete. */
function ServerActions({ env, server }: { env: string; server: McpServer }) {
  const queryClient = useQueryClient()
  const navigate = useNavigate()
  const [deleting, setDeleting] = useState(false)
  const path = { params: { path: { env, id: server.id } } }
  const test = useTestServer(server)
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
      <StatusPill server={server} />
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
      <DropdownMenu>
        <DropdownMenuTrigger
          render={
            <Button
              variant="ghost"
              size="icon-sm"
              aria-label={`More for ${server.title}`}
            />
          }
        >
          {patch.isPending ? <Spinner /> : <DotsThreeIcon weight="bold" />}
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end" className="w-60">
          <DropdownMenuItem
            disabled={patch.isPending || server.installing}
            onClick={() => patch.mutate({ ...path, body: { off: !off } })}
          >
            <PowerIcon />
            <span className="grid">
              {off ? "Turn on" : "Turn off"}
              <span className="text-caption text-muted-foreground">
                {server.installing
                  ? "It installs now"
                  : off
                    ? "Its computers get it again"
                    : "Its computers lose it, and Studio calls it no more"}
              </span>
            </span>
          </DropdownMenuItem>
          <DropdownMenuSeparator />
          <DropdownMenuItem
            variant="destructive"
            onClick={() => setDeleting(true)}
          >
            <TrashIcon />
            Delete server
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
      <AlertDialog open={deleting} onOpenChange={setDeleting}>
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
 * The note under a field of the Setup form that switches between a value and a secret: what
 * saving a switch does, or, for a secret whose name isn't a secret's (as a server set up
 * before Studio told them apart keeps a host or a port), why it might rather be a value.
 */
function switchHint(f: McpField, switched: boolean) {
  if (!switchable(f)) return undefined
  if (switched)
    return f.secret
      ? "Saving moves its value into Studio's vault, unless you paste another."
      : "Saving makes it a plain value: the value Studio kept for it comes back here, unless you type another. A secret of your own stays in the vault, so type its value."
  if (f.secret && !f.secretName)
    return `${f.name} is kept as a secret, though its name isn't a secret's: Studio masks its value in every result, and drops a result the mask would break. If it is no secret, such as a host, a port or true, switch it to Value.`
  return undefined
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
  const declared = (m.fields ?? []).filter((f) => !f.name.includes(":"))
  // Fields switched between a value and a secret, by name: true is a secret.
  const [secretSwitch, setSecretSwitch] = useState<Record<string, boolean>>({})
  const switched = Object.fromEntries(
    declared.flatMap((f) =>
      f.name in secretSwitch && secretSwitch[f.name] !== f.secret
        ? [[f.name, secretSwitch[f.name]]]
        : []
    )
  )
  const fields = declared.map((f) =>
    f.name in switched ? { ...f, secret: switched[f.name] } : f
  )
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
            return (secretIds[f.name] ?? newValue) === newValue && v
              ? [[f.name, v]]
              : []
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
    secretFields: Object.keys(switched).length > 0 ? switched : undefined,
  }
  const dirty =
    body.title !== undefined ||
    body.secretFields !== undefined ||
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
        current={f.name in switched ? undefined : f.secretId}
        kept={
          pkg && f.secret
            ? "Kept in Studio's vault. Computers never see it."
            : undefined
        }
        onSecret={
          switchable(f)
            ? (secret) =>
                setSecretSwitch((cur) => ({ ...cur, [f.name]: secret }))
            : undefined
        }
        hint={switchHint(f, f.name in switched)}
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

const callStatusDots = {
  ok: "running",
  error: "failed",
  denied: "stopped",
  off: "stopped",
  queued: "waiting",
  limited: "stopped",
} as const

/** The server's latest calls: who made and decided each, and how it went. */
function Calls({
  env,
  calls,
  pending,
}: {
  env: string
  calls: McpCall[] | undefined
  pending: boolean
}) {
  const { list: computers } = useComputers(env)
  const names = new Map(computers.map((s) => [s.id, s.name]))
  const list = calls ?? []
  return (
    <section aria-label="Recent calls" className="grid gap-2">
      <SectionHeader
        title="Recent calls"
        icon={ClockCounterClockwiseIcon}
        count={calls ? list.length : undefined}
      />
      {pending ? (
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
                <TableHead>Caller</TableHead>
                <TableHead>Outcome</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {list.map((c) => (
                <TableRow key={c.id}>
                  <TableCell className="text-muted-foreground">
                    {formatAge(c.at)}
                  </TableCell>
                  <TableCell className="font-mono break-all whitespace-normal">
                    {c.tool}
                  </TableCell>
                  <TableCell className="whitespace-normal">
                    {c.decidedBy === "you"
                      ? "You"
                      : c.decidedBy === "notify"
                        ? "Studio notifications"
                        : c.sandboxId
                          ? (names.get(c.sandboxId) ?? "a computer")
                          : "Studio"}
                  </TableCell>
                  <TableCell className="whitespace-normal">
                    <span className="inline-flex flex-wrap items-center gap-x-1.5 gap-y-0.5">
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
                        {c.decidedBy !== "you" &&
                          c.decidedBy !== "notify" &&
                          decidedByLabels[c.decidedBy]}
                        {c.ms > 0 &&
                          `${c.decidedBy === "you" || c.decidedBy === "notify" ? "" : ", "}${c.ms} ms`}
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
