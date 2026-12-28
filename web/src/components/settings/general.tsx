import { useRef, useState, type ReactNode } from "react"
import { Link, useNavigate } from "@tanstack/react-router"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import {
  ArrowCircleUpIcon,
  ArrowClockwiseIcon,
  BellIcon,
  CaretRightIcon,
  BroadcastIcon,
  DownloadSimpleIcon,
  HardDriveIcon,
  ListChecksIcon,
  ListDashesIcon,
  MinusIcon,
  PaletteIcon,
  TextAaIcon,
  PencilSimpleIcon,
  PowerIcon,
  SignOutIcon,
  SparkleIcon,
  SunIcon,
  TerminalIcon,
  TerminalWindowIcon,
  TrashIcon,
  UploadSimpleIcon,
} from "@phosphor-icons/react"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/components/ui/collapsible"
import { Input } from "@/components/ui/input"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { HarnessUpdatesSection } from "@/components/harness-updates"
import { SettingsLink } from "@/components/settings/link"
import { RemoveOldImages } from "@/components/old-images"
import { SettingsPage } from "@/components/settings/page"
import { NotifyElsewhere } from "@/components/settings/notify-elsewhere"
import { EnvironmentRepositorySection } from "@/components/settings/environment-repository"
import { RepositoryCopySection } from "@/components/settings/repository-copy"
import { ThemeToggle } from "@/components/theme-toggle"
import { Spinner } from "@/components/ui/spinner"
import { Ident } from "@/components/ident"
import { inApp } from "@/lib/desktop"
import { useSSHAccess } from "@/components/ssh-dialog"
import {
  InstallLine,
  installing,
  useStudioUpdate,
} from "@/components/studio-update"
import { SettingRow, SettingsGroup } from "@/components/setting-row"
import { Alpha } from "@/components/studio-menu"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { Switch } from "@/components/ui/switch"
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group"
import {
  useConnectionNotices,
  useNotificationPermission,
} from "@/lib/notifications"
import { useChatStepsSetting } from "@/lib/chat-steps-setting"
import { usePreviewSetting } from "@/lib/preview-setting"
import { setupOver, useSetup } from "@/lib/setup"
import { useOnboarding } from "@/lib/onboarding"
import {
  setStyleName,
  setTextSize,
  textSizes,
  useStyleName,
  useTextSize,
  type StyleName,
} from "@/lib/theme"
import {
  $api,
  errorMessage,
  fetchClient,
  type ImportedEnvironment,
  type UpdateMode,
} from "@/lib/api/client"
import { listNames } from "@/lib/secrets"
import { describeAgent, useOnDevice } from "@/lib/remote"
import { ago } from "@/lib/time"
import { formatAge, formatBytes } from "@/lib/utils"

/** Switches for the whole of Studio on this machine, in every environment and browser. */
export function GeneralSettings({ env }: { env: string }) {
  return (
    <SettingsPage title="General">
      <SettingsGroup>
        <AutostartSection />
        <SessionsSection />
        <SSHSection />
        <PreviewsSection />
        <TerminalShellSection />
        <ChatStepsSection />
        <PlainDashesSection />
        <HarnessUpdatesSection />
        <StorageSection />
        <SetupSection env={env} />
        <TipsSection env={env} />
      </SettingsGroup>
    </SettingsPage>
  )
}

/** The environment on show: its name, its file, and deleting it. */
export function EnvironmentSettings({ env }: { env: string }) {
  return (
    <SettingsPage title="Name and file">
      <SettingsGroup>
        <EnvironmentNameSection key={env} env={env} />
        <EnvironmentFilesSection env={env} />
        <EnvironmentRepositorySection env={env} />
        <RepositoryCopySection env={env} />
        <EnvironmentDeleteSection key={`delete-${env}`} env={env} />
      </SettingsGroup>
    </SettingsPage>
  )
}

/** How Studio looks, which each browser keeps for itself. */
export function AppearanceSettings() {
  return (
    <SettingsPage
      title="Appearance"
      intro="Kept by this browser. Other browsers keep their own."
    >
      <SettingsGroup>
        <StyleSection />
        <TextSizeSection />
        <ThemeSection />
      </SettingsGroup>
    </SettingsPage>
  )
}

/**
 * The notifications this browser shows while Studio isn't in front, and where Studio also
 * tells the user, for the environment (docs/notifications.md).
 */
export function NotificationsSettings({ env }: { env: string }) {
  return (
    <SettingsPage
      title="Notifications"
      intro="This browser's own notifications, and where Studio also tells you what needs you."
    >
      <SettingsGroup label="This browser">
        <NotificationsSection />
      </SettingsGroup>
      <NotifyElsewhere env={env} />
    </SettingsPage>
  )
}

/** Studio's version and how it updates, for the whole installation. */
export function UpdatesSettings() {
  return (
    <SettingsPage title="Updates">
      <SettingsGroup>
        <UpdatesSection />
      </SettingsGroup>
    </SettingsPage>
  )
}

/** Renames this environment. Its ID stays, so links and sandboxes keep working. */
function EnvironmentNameSection({ env }: { env: string }) {
  const queryClient = useQueryClient()
  const list = $api.useQuery("get", "/api/environments")
  const current = list.data?.find((e) => e.id === env)?.name ?? ""
  const [draft, setDraft] = useState<string>()
  const rename = $api.useMutation("patch", "/api/environments/{env}", {
    onSuccess: (data) => {
      queryClient.setQueryData<(typeof data)[]>(
        ["get", "/api/environments"],
        (old) => old?.map((e) => (e.id === data.id ? data : e))
      )
      queryClient.invalidateQueries({ queryKey: ["get", "/api/environments"] })
      setDraft(undefined)
      toast.success(`Renamed to ${data.name}`)
    },
    onError: (err) =>
      toast.error("Could not rename the environment", {
        description: errorMessage(err),
      }),
  })
  const value = draft ?? current
  const changed = value.trim() !== "" && value.trim() !== current
  const save = () => {
    if (changed)
      rename.mutate({ params: { path: { env } }, body: { name: value.trim() } })
  }
  return (
    <SettingRow
      icon={PencilSimpleIcon}
      title="Name"
      description="What the environment switcher calls this environment. Its computers, teammates and links stay as they are."
      control={
        <form
          className="flex items-center gap-2"
          onSubmit={(e) => {
            e.preventDefault()
            save()
          }}
        >
          <Input
            aria-label="Environment name"
            className="w-48"
            value={value}
            maxLength={64}
            disabled={!list.data || rename.isPending}
            onChange={(e) => setDraft(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Escape") setDraft(undefined)
            }}
          />
          <Button
            type="submit"
            size="sm"
            variant="outline"
            disabled={!changed || rename.isPending}
          >
            {rename.isPending && <Spinner />}
            Rename
          </Button>
        </form>
      }
    />
  )
}

/**
 * Deletes this environment with everything in it, after its name is typed. The server refuses
 * the last environment and one with an operation running.
 */
function EnvironmentDeleteSection({ env }: { env: string }) {
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const list = $api.useQuery("get", "/api/environments")
  const environments = list.data ?? []
  const current = environments.find((e) => e.id === env)
  const next = environments.find((e) => e.id !== env)
  const [open, setOpen] = useState(false)
  const [typed, setTyped] = useState("")
  const remove = $api.useMutation("delete", "/api/environments/{env}", {
    onSuccess: async () => {
      setOpen(false)
      toast.success(`Deleted ${current?.name ?? "the environment"}`)
      if (next) await navigate({ to: "/e/$env", params: { env: next.id } })
      await queryClient.invalidateQueries({
        queryKey: ["get", "/api/environments"],
      })
    },
    onError: (err) =>
      toast.error("Could not delete the environment", {
        description: errorMessage(err),
      }),
  })
  const name = current?.name ?? ""
  const confirmed = name !== "" && typed.trim() === name
  return (
    <SettingRow
      icon={TrashIcon}
      title="Delete environment"
      description={
        next
          ? "Removes its computers and their disks, templates, teammates, providers, secrets and rules. It can't be undone."
          : "The only environment can't be deleted. Create another first."
      }
      control={
        <Button
          size="sm"
          variant="destructive"
          disabled={!next || !current}
          onClick={() => {
            setTyped("")
            setOpen(true)
          }}
        >
          Delete…
        </Button>
      }
    >
      {open && (
        <Dialog open onOpenChange={(o) => !remove.isPending && setOpen(o)}>
          <DialogContent>
            <DialogHeader>
              <DialogTitle>Delete {name}?</DialogTitle>
              <DialogDescription>
                Studio stops and removes this environment's computers with their
                disks, and deletes its templates, teammates, chats, providers,
                secrets and rules. Export it first to keep its configuration.
              </DialogDescription>
            </DialogHeader>
            <form
              className="grid gap-2"
              onSubmit={(e) => {
                e.preventDefault()
                if (confirmed) remove.mutate({ params: { path: { env } } })
              }}
            >
              <label className="text-xs" htmlFor="delete-environment-name">
                Type <Ident>{name}</Ident> to confirm
              </label>
              <Input
                id="delete-environment-name"
                autoComplete="off"
                value={typed}
                disabled={remove.isPending}
                onChange={(e) => setTyped(e.target.value)}
              />
              <DialogFooter>
                <Button
                  type="button"
                  variant="outline"
                  disabled={remove.isPending}
                  onClick={() => setOpen(false)}
                >
                  Cancel
                </Button>
                <Button
                  type="submit"
                  variant="destructive"
                  disabled={!confirmed || remove.isPending}
                >
                  {remove.isPending && <Spinner />}
                  Delete environment
                </Button>
              </DialogFooter>
            </form>
          </DialogContent>
        </Dialog>
      )}
    </SettingRow>
  )
}

/** Exports this environment's configuration as a file, and imports one as a new environment. */
function EnvironmentFilesSection({ env }: { env: string }) {
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const picker = useRef<HTMLInputElement>(null)
  const [importing, setImporting] = useState(false)
  const [imported, setImported] = useState<ImportedEnvironment>()

  const importFile = async (file: File) => {
    setImporting(true)
    try {
      // The server checks the file again; parsing here only turns it into the request body.
      const body = JSON.parse(await file.text())
      const result = await fetchClient.POST("/api/environment-imports", {
        body,
      })
      if (result.error) {
        toast.error("Could not import the environment", {
          description: errorMessage(result.error),
        })
        return
      }
      queryClient.invalidateQueries({ queryKey: ["get", "/api/environments"] })
      setImported(result.data)
    } catch (err) {
      toast.error("Could not import the environment", {
        description:
          err instanceof SyntaxError
            ? "The file is not JSON."
            : errorMessage(err),
      })
    } finally {
      setImporting(false)
      if (picker.current) picker.current.value = ""
    }
  }

  return (
    <SettingRow
      icon={DownloadSimpleIcon}
      title="Environment file"
      description="A file of this environment's providers, teammates, rules, secret names and template specs, without keys, secret values, computers, memory or approvals. Read it before you share it: template setup and soul text are included."
      control={
        <>
          <Button
            variant="outline"
            size="sm"
            render={
              <a
                href={`/api/environments/${encodeURIComponent(env)}/export`}
                download
              />
            }
          >
            <DownloadSimpleIcon />
            Export environment
          </Button>
          <Button
            variant="outline"
            size="sm"
            disabled={importing}
            onClick={() => picker.current?.click()}
          >
            {importing ? <Spinner /> : <UploadSimpleIcon />}
            Import environment
          </Button>
          <input
            ref={picker}
            type="file"
            accept=".studio-environment,application/json"
            className="hidden"
            aria-label="Environment file"
            onChange={(e) => {
              const file = e.target.files?.[0]
              if (file) void importFile(file)
            }}
          />
        </>
      }
    >
      {imported && (
        <ImportReport
          result={imported}
          onOpenChange={(open) => {
            if (!open) setImported(undefined)
          }}
          onOpen={() => {
            const id = imported.environment.id
            setImported(undefined)
            navigate({ to: "/e/$env", params: { env: id } })
          }}
        />
      )}
    </SettingRow>
  )
}

/** What an import created, and what the file could not carry: keys, secret values and templates. */
function ImportReport({
  result,
  onOpenChange,
  onOpen,
}: {
  result: ImportedEnvironment
  onOpenChange: (open: boolean) => void
  onOpen: () => void
}) {
  const env = result.environment.id
  const toAdd = result.toAdd ?? []
  const templates = result.templates ?? []
  const suggests = result.suggests ?? []
  const keys = toAdd.filter((item) => item.kind === "providerKey")
  const secrets = toAdd.filter((item) => item.kind === "secret")
  return (
    <Dialog open onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{result.environment.name} is ready</DialogTitle>
          <DialogDescription>
            The file's providers, teammates, rules, secret names and template
            specs are in place. Add what the file leaves out:
          </DialogDescription>
        </DialogHeader>
        <ul className="grid gap-2 text-xs">
          {keys.map((item) => (
            <li key={`key-${item.providerId}`}>
              <SettingsLink
                section="providers"
                className="underline underline-offset-4"
              >
                Add the API key of {item.name}
              </SettingsLink>
            </li>
          ))}
          {secrets.map((item) => (
            <li key={`secret-${item.name}-${(item.teammates ?? []).join(",")}`}>
              <Link
                to="/e/$env/secrets"
                params={{ env }}
                className="underline underline-offset-4"
              >
                Add the value of {item.name}
              </Link>
              <span className="text-muted-foreground">
                {" "}
                for {item.hosts?.join(", ")}
                {item.teammates?.length
                  ? `, the computers of ${listNames(item.teammates)}`
                  : ""}
              </span>
            </li>
          ))}
          {templates.length > 0 && (
            <li>
              <SettingsLink
                section="templates"
                className="underline underline-offset-4"
              >
                Build {templates.length} template
                {templates.length === 1 ? "" : "s"}
              </SettingsLink>
              <span className="text-muted-foreground">
                {" "}
                from the specs in the file
              </span>
            </li>
          )}
          {toAdd.length === 0 && templates.length === 0 && (
            <li className="text-muted-foreground">Nothing else is needed.</li>
          )}
        </ul>
        {suggests.length > 0 && (
          <p className="text-xs text-muted-foreground">
            {listNames(suggests)} acted on{" "}
            {suggests.length === 1 ? "its" : "their"} own in the file. Here{" "}
            {suggests.length === 1 ? "it suggests" : "they suggest"} the next
            step, until you turn Acts on in the teammate&apos;s settings.
          </p>
        )}
        <DialogFooter>
          <Button onClick={onOpen}>Open {result.environment.name}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

/** The browser's permission to notify about approvals while Studio's window is not in front. */
function NotificationsSection() {
  const { permission, request } = useNotificationPermission()
  const connections = useConnectionNotices()
  return (
    <SettingRow
      icon={BellIcon}
      title="Notifications"
      description="Tells you when an approval waits while Studio's window is not in front."
      control={
        permission === "default" ? (
          <Button size="sm" variant="outline" onClick={request}>
            Enable notifications
          </Button>
        ) : (
          <span className="text-xs text-muted-foreground">
            {permission === "granted"
              ? "On"
              : permission === "denied"
                ? "Blocked"
                : "Not supported in this browser"}
          </span>
        )
      }
    >
      {permission === "denied" && (
        <p className="text-muted-foreground">
          The browser blocks them for this site. Allow notifications in its site
          settings, next to the address bar.
        </p>
      )}
      {permission === "granted" && (
        <label className="flex items-start gap-2">
          <Switch
            checked={connections.on}
            onCheckedChange={connections.set}
            className="mt-0.5"
          />
          <span className="grid gap-0.5">
            <span>
              Tell me when a connection is held and Studio isn't in front
            </span>
            <span className="text-muted-foreground">
              One notification per computer, gathered over a few seconds. Never
              while you are looking at Studio.
            </span>
          </span>
        </label>
      )}
    </SettingRow>
  )
}

const styles: { value: StyleName; label: string }[] = [
  { value: "pixel", label: "Pixel" },
  { value: "quiet", label: "Quiet" },
]

/** How Studio looks in this browser; lib/theme.ts stores it beside light and dark. */
function StyleSection() {
  const style = useStyleName()
  return (
    <SettingRow
      icon={PaletteIcon}
      title="Style"
      description="Pixel is square, with hard edges and titles and labels in mono. Quiet is soft and rounded, in sans."
      control={
        <ToggleGroup
          aria-label="Style"
          variant="outline"
          size="sm"
          value={[style]}
          onValueChange={(v) => {
            const next = styles.find((s) => s.value === v[0])
            if (next) setStyleName(next.value)
          }}
        >
          {styles.map((s) => (
            <ToggleGroupItem key={s.value} value={s.value}>
              {s.label}
            </ToggleGroupItem>
          ))}
        </ToggleGroup>
      }
    />
  )
}

/** How large Studio's text is in this browser, beside its style. */
function TextSizeSection() {
  const size = useTextSize()
  return (
    <SettingRow
      icon={TextAaIcon}
      title="Text size"
      description={
        inApp
          ? "Everything scales with the text. Ctrl and + or − change it too, and Ctrl and 0 sets it back."
          : "Everything scales with the text, as when the browser zooms."
      }
      control={
        <ToggleGroup
          aria-label="Text size"
          variant="outline"
          size="sm"
          value={[String(size)]}
          onValueChange={(v) => {
            const next = textSizes.find((s) => String(s) === v[0])
            if (next) setTextSize(next)
          }}
        >
          {textSizes.map((s) => (
            <ToggleGroupItem key={s} value={String(s)}>
              {s}%
            </ToggleGroupItem>
          ))}
        </ToggleGroup>
      }
    />
  )
}

/** Light or dark, or as the system is; the buttons in the sidebar's foot set the same. */
function ThemeSection() {
  return (
    <SettingRow
      icon={SunIcon}
      title="Light or dark"
      description="The buttons at the bottom of the sidebar set the same."
      control={<ThemeToggle labelled />}
    />
  )
}

const shells = [
  { value: "bash", label: "bash" },
  { value: "zsh", label: "zsh" },
] as const

/** The shell sandboxes' new terminals start; agents' sessions run bash either way. */
function TerminalShellSection() {
  const queryClient = useQueryClient()
  const setting = $api.useQuery("get", "/api/system/terminal")
  const set = $api.useMutation("put", "/api/system/terminal", {
    onSuccess: (data) =>
      queryClient.setQueryData(["get", "/api/system/terminal"], data),
    onError: (err) =>
      toast.error("Could not change the terminal shell", {
        description: errorMessage(err),
      }),
  })
  const shell = set.isPending ? set.variables.body.shell : setting.data?.shell
  return (
    <SettingRow
      icon={TerminalWindowIcon}
      title="Terminal shell"
      description="The shell a new terminal starts in every computer. Terminals that are open keep theirs, agents run bash either way, and a computer whose image has no zsh starts bash."
      control={
        <ToggleGroup
          aria-label="Terminal shell"
          variant="outline"
          size="sm"
          value={shell ? [shell] : []}
          disabled={!setting.data || set.isPending}
          onValueChange={(v) => {
            const next = shells.find((s) => s.value === v[0])
            if (next && next.value !== shell)
              set.mutate({ body: { shell: next.value } })
          }}
        >
          {shells.map((s) => (
            <ToggleGroupItem key={s.value} value={s.value}>
              {s.label}
            </ToggleGroupItem>
          ))}
        </ToggleGroup>
      }
    />
  )
}

/** Whether chats fold the steps an agent takes between its messages. */
function ChatStepsSection() {
  const steps = useChatStepsSetting()
  return (
    <SettingRow
      icon={ListDashesIcon}
      title="Show every step"
      description="Show each step an agent takes in a chat as its own card. Off, the steps between two of its messages fold into one row that says how long they took, which files they edited and what failed; a row opens to the steps."
      control={
        <Switch
          aria-label="Show every step"
          checked={steps.every}
          disabled={!steps.loaded || steps.pending}
          onCheckedChange={steps.setEvery}
        />
      }
    />
  )
}

/** Whether Studio replaces the em dashes in what teammates write. */
function PlainDashesSection() {
  const queryClient = useQueryClient()
  const setting = $api.useQuery("get", "/api/system/writing")
  const set = $api.useMutation("put", "/api/system/writing", {
    onSuccess: (data) =>
      queryClient.setQueryData(["get", "/api/system/writing"], data),
    onError: (err) =>
      toast.error("Could not change how teammates write", {
        description: errorMessage(err),
      }),
  })
  const on = set.isPending
    ? set.variables.body.plainDashes
    : !!setting.data?.plainDashes
  return (
    <SettingRow
      icon={MinusIcon}
      title="Replace em dashes in what teammates write"
      description="Files, commit messages, pull requests, comments, tasks and MCP tool calls get a hyphen instead. Text that was already there stays as it is, and so do chat messages and other shell commands. An agent that is running may need a new session to take the change."
      control={
        <Switch
          aria-label="Replace em dashes in what teammates write"
          checked={on}
          disabled={!setting.data || set.isPending}
          onCheckedChange={(plainDashes) =>
            set.mutate({ body: { plainDashes } })
          }
        />
      }
    />
  )
}

/** Whether the pages offer previews of the ports a sandbox listens on. */
function PreviewsSection() {
  const previews = usePreviewSetting()
  return (
    <SettingRow
      icon={BroadcastIcon}
      title="Previews"
      description="Open a computer's ports in a tab of this browser, from a computer's Previews menu, the Preview tab next to a chat and the links to ports in an agent's messages; the terminal UI shows their addresses. When this is off, all of these are hidden and the ports are only listed."
      control={
        <Switch
          aria-label="Offer previews of computer ports"
          checked={previews.enabled}
          disabled={!previews.loaded || previews.pending}
          onCheckedChange={previews.setEnabled}
        />
      }
    />
  )
}

/** What the base images take, and removing the old ones. */
function StorageSection() {
  const images = $api.useQuery("get", "/api/system/images").data
  const old = images?.candidates ?? 0
  return (
    <SettingRow
      icon={HardDriveIcon}
      title="Storage"
      description="Every Studio release brings a base image for computers, and the old ones stay on the disk. Removing them keeps the ones a computer, a checkpoint or a template needs."
      control={<RemoveOldImages size="sm" />}
    >
      {images && (
        <p className="text-muted-foreground">
          {images.images} {images.images === 1 ? "image" : "images"},{" "}
          {formatBytes(images.bytes)}
          {old > 0 && `, ${old} of them from earlier releases`}
        </p>
      )}
    </SettingRow>
  )
}

function AutostartSection() {
  const queryClient = useQueryClient()
  const status = $api.useQuery("get", "/api/system/autostart")
  const set = $api.useMutation("put", "/api/system/autostart", {
    onSuccess: (data) =>
      queryClient.setQueryData(["get", "/api/system/autostart"], data),
    onError: (err) =>
      toast.error("Could not change autostart", {
        description: errorMessage(err),
      }),
  })
  const st = status.data
  return (
    <SettingRow
      icon={PowerIcon}
      title="Start at login"
      description="Starts Studio when you log in, using a user-level systemd unit, LaunchAgent or Run registry entry. It takes effect at your next login."
      control={
        st && !st.supported ? (
          <span className="text-xs text-muted-foreground">
            Not supported on this platform
          </span>
        ) : (
          <Switch
            aria-label="Start Sandbox Studio at login"
            checked={!!st?.enabled}
            disabled={!st || set.isPending}
            onCheckedChange={(enabled) => set.mutate({ body: { enabled } })}
          />
        )
      }
    >
      {st?.enabled && st.path && (
        <p className="text-muted-foreground">
          Entry: <Ident>{st.path}</Ident>
        </p>
      )}
      {st?.stale && (
        <p className="flex items-center gap-2">
          The entry is out of date.
          <Button
            size="xs"
            variant="outline"
            onClick={() => set.mutate({ body: { enabled: true } })}
          >
            Update it
          </Button>
        </p>
      )}
    </SettingRow>
  )
}

/**
 * A session's program, as Settings lists it: a browser by its platform and name, and anything
 * else as a command line program: the terminal UI and studio command are Go's, and a login
 * link fetched with curl is curl's.
 */
function describeSession(ua: string): string {
  if (/^Go-http-client\//.test(ua))
    return "Command line · terminal UI or studio command"
  if (!/^Mozilla\//.test(ua))
    return `Command line · ${ua.split(/[/\s]/)[0] || "unnamed program"}`
  return describeAgent(ua)
}

/** Sessions unused for longer than this fold under Older. */
const sessionOldAfter = 7 * 24 * 60 * 60 * 1000

/**
 * The browser sessions login links started on this computer, each with Sign out, and Sign out
 * everywhere, which ends them all, this page's too (docs/design/remote-access.md, finding 2).
 * This browser's comes first, then the others by their last use; the ones unused for a week
 * fold under Older. Only on the host: paired devices have their own list in Remote access.
 */
function SessionsSection() {
  const device = useOnDevice()
  const queryClient = useQueryClient()
  const sessions = $api.useQuery(
    "get",
    "/api/system/sessions",
    {},
    { enabled: !device }
  )
  const [open, setOpen] = useState(false)
  // The sessions being signed out, each with its own spinner.
  const [ending, setEnding] = useState<ReadonlySet<string>>(new Set())
  const signOut = $api.useMutation(
    "post",
    "/api/system/sessions/sign-out-everywhere",
    {
      onSuccess: () => {
        setOpen(false)
        // The login page says how to log in again (auth-gate.tsx).
        window.dispatchEvent(
          new CustomEvent("studio-auth-expired", {
            detail: "You signed out everywhere, this browser too.",
          })
        )
      },
      onError: (err) =>
        toast.error("Could not sign out everywhere", {
          description: errorMessage(err),
        }),
    }
  )
  const signOutOne = $api.useMutation(
    "post",
    "/api/system/sessions/{id}/sign-out",
    {
      onSettled: (_data, _err, vars) => {
        setEnding((prev) => {
          const next = new Set(prev)
          next.delete(vars.params.path.id)
          return next
        })
        void queryClient.invalidateQueries({
          queryKey: ["get", "/api/system/sessions"],
        })
      },
      onError: (err) =>
        toast.error("Could not sign the session out", {
          description: errorMessage(err),
        }),
    }
  )
  if (device) return null
  const list = sessions.data?.sessions ?? []
  // The fold moves with the list's refetches.
  const now = Date.now()
  const recent = list.filter(
    (s) => s.current || now - Date.parse(s.lastUsedAt) <= sessionOldAfter
  )
  const older = list.filter((s) => !recent.includes(s))
  const row = (s: (typeof list)[number]): ReactNode => {
    const label = describeSession(s.userAgent)
    const isEnding = ending.has(s.id)
    return (
      <li
        key={s.id}
        aria-label={s.current ? `${label}, this browser` : label}
        className="flex min-w-0 items-center gap-2 border-t border-border/60 py-1.5 first:border-t-0"
      >
        <span className="grid min-w-0 flex-1">
          <span className="flex min-w-0 flex-wrap items-center gap-x-1.5 text-foreground">
            <span className="truncate">{label}</span>
            {s.current && <Badge variant="secondary">This browser</Badge>}
          </span>
          <span className="text-muted-foreground">
            signed in {ago(s.createdAt)}
            {!s.current && <> · last used {ago(s.lastUsedAt)}</>}
          </span>
        </span>
        {!s.current && (
          <Button
            size="xs"
            variant="outline"
            disabled={isEnding}
            aria-label={`Sign out ${label}, last used ${ago(s.lastUsedAt)}`}
            onClick={() => {
              setEnding((prev) => new Set(prev).add(s.id))
              signOutOne.mutate({ params: { path: { id: s.id } } })
            }}
          >
            {isEnding && <Spinner />}
            Sign out
          </Button>
        )}
      </li>
    )
  }
  return (
    <SettingRow
      icon={SignOutIcon}
      title="Browser sessions"
      description="Each login link starts a session on this computer: a browser's, the Studio app's, the terminal UI's, or a command line program's. A session lasts 30 days, or until it signs out; a login link opened again in the same browser replaces its session. Sign out everywhere ends them all, this one too. Paired devices stay paired."
      control={
        <Button
          size="sm"
          variant="outline"
          disabled={signOut.isPending || list.length === 0}
          onClick={() => setOpen(true)}
        >
          Sign out everywhere…
        </Button>
      }
    >
      {recent.length > 0 && (
        <ul className="grid" aria-label="Browser sessions">
          {recent.map(row)}
        </ul>
      )}
      {older.length > 0 && (
        <Collapsible className="group/older min-w-0">
          <CollapsibleTrigger className="flex items-center gap-1 text-muted-foreground outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring/30">
            <CaretRightIcon className="size-3 transition-transform group-data-[open]/older:rotate-90" />
            Older ({older.length})
          </CollapsibleTrigger>
          <CollapsibleContent className="mt-1">
            <ul
              className="grid"
              aria-label="Browser sessions unused for a week"
            >
              {older.map(row)}
            </ul>
          </CollapsibleContent>
        </Collapsible>
      )}
      {open && (
        <Dialog open onOpenChange={(o) => !signOut.isPending && setOpen(o)}>
          <DialogContent>
            <DialogHeader>
              <DialogTitle>Sign out everywhere?</DialogTitle>
              <DialogDescription>
                Every browser, the Studio app and the terminal UI on this
                computer sign out, this page too. Each needs a new login link
                then: run <code className="font-mono">studio login-url</code>,
                or open the Studio app. Paired devices stay paired.
              </DialogDescription>
            </DialogHeader>
            <DialogFooter>
              <Button
                type="button"
                variant="outline"
                disabled={signOut.isPending}
                onClick={() => setOpen(false)}
              >
                Cancel
              </Button>
              <Button
                type="button"
                variant="destructive"
                disabled={signOut.isPending}
                onClick={() => signOut.mutate({})}
              >
                {signOut.isPending && <Spinner />}
                Sign out everywhere
              </Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>
      )}
    </SettingRow>
  )
}

function SSHSection() {
  const { status, set } = useSSHAccess()
  const st = status.data
  const example = st?.hosts?.[0]?.alias ?? "my-app.studio"
  return (
    <SettingRow
      icon={TerminalIcon}
      title="SSH access"
      description="Reach each computer as <name>.studio from ssh, scp, rsync and editors that work over SSH, such as VS Code, Cursor, Zed and JetBrains Gateway. It adds one Include line at the top of your SSH config, for Studio's config with a host per computer and Studio's own key. Studio starts or resumes a computer you connect to."
      control={
        <Switch
          aria-label="Reach computers over SSH"
          checked={!!st?.enabled}
          disabled={!st || set.isPending}
          onCheckedChange={(enabled) => set.mutate({ body: { enabled } })}
        />
      }
    >
      {st?.enabled && (
        <p className="text-muted-foreground">
          <Ident>{st.userConfig}</Ident> includes <Ident>{st.config}</Ident>.
          Try <code className="font-mono">ssh {example}</code>.
        </p>
      )}
    </SettingRow>
  )
}

const updateModes: Record<UpdateMode, string> = {
  off: "Off",
  tell: "Tell me",
  install: "Install automatically",
}

function UpdatesSection() {
  const queryClient = useQueryClient()
  const { state, install } = useStudioUpdate()
  const set = $api.useMutation("put", "/api/system/updates", {
    onSuccess: (data) =>
      queryClient.setQueryData(["get", "/api/system/updates"], data),
    onError: (err) =>
      toast.error("Could not change updates", {
        description: errorMessage(err),
      }),
  })
  const check = $api.useMutation("post", "/api/system/updates/check", {
    onSuccess: (data) => {
      queryClient.setQueryData(["get", "/api/system/updates"], data)
      if (!data.error && !data.available)
        toast.success("Studio is up to date", {
          description: data.latest
            ? `${data.latest} is the newest release.`
            : undefined,
        })
    },
    onError: (err) =>
      toast.error("Could not check for updates", {
        description: errorMessage(err),
      }),
  })
  const st = state.data
  const modes = st?.canInstall
    ? updateModes
    : { off: updateModes.off, tell: updateModes.tell }
  return (
    <SettingRow
      icon={ArrowCircleUpIcon}
      title="Updates"
      titleHidden
      description={
        st?.mode === "install"
          ? "Checks GitHub for a newer release once a day. Studio downloads it, verifies its build attestation, and restarts into it once no chat, template build or sign-in is running. If the new version doesn't start, the old one and its database come back."
          : "Checks GitHub for a newer release once a day and tells you here. Install automatically also downloads, verifies and installs it when Studio is idle."
      }
      control={
        <Select
          value={st?.mode ?? "tell"}
          onValueChange={(v) => v && set.mutate({ body: { mode: v } })}
          items={modes}
          disabled={!st || set.isPending}
        >
          <SelectTrigger size="sm" aria-label="Updates" className="w-48">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {Object.entries(modes).map(([v, text]) => (
              <SelectItem key={v} value={v}>
                {text}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      }
    >
      {st && (
        <p className="flex flex-wrap items-center gap-x-2 gap-y-1 text-muted-foreground">
          <span>
            Running <span className="font-mono">{st.current}</span> <Alpha />
            {st.checkedAt && <> · checked {formatAge(st.checkedAt)}</>}
          </span>
          <Button
            size="xs"
            variant="outline"
            disabled={check.isPending || installing(st)}
            onClick={() => check.mutate({})}
          >
            {check.isPending ? <Spinner /> : <ArrowClockwiseIcon />}
            Check for updates
          </Button>
        </p>
      )}
      {st && !st.canInstall && (
        <p className="text-muted-foreground">
          {st.cannotInstall ??
            "This Studio can't install releases itself, like a development build. Install them with install.sh or from the release page."}
        </p>
      )}
      {st?.error && (
        <p className="text-destructive">Last check failed: {st.error}</p>
      )}
      {st?.available && !installing(st) && (
        <p className="flex flex-wrap items-center gap-2">
          <Badge>Update available</Badge>
          {st.url ? (
            <a
              href={st.url}
              target="_blank"
              rel="noreferrer"
              className="underline underline-offset-4"
            >
              {st.latest}
            </a>
          ) : (
            st.latest
          )}
          {st.canInstall && (
            <Button
              size="sm"
              disabled={install.isPending}
              onClick={() => install.mutate({ body: {} })}
            >
              {install.isPending ? <Spinner /> : <ArrowCircleUpIcon />}
              Update now
            </Button>
          )}
        </p>
      )}
      {st?.install && (
        <InstallLine
          install={st.install}
          onRestart={() => install.mutate({ body: { restart: true } })}
          restarting={install.isPending}
        />
      )}
    </SettingRow>
  )
}

/** The way back to the guided setup once Home's card for it is gone (dismissed or complete). */
function SetupSection({ env }: { env: string }) {
  const { setup } = useSetup(env)
  if (!setup || !setupOver(setup)) return null
  return (
    <SettingRow
      icon={ListChecksIcon}
      title="Guided setup"
      description="The setup card on Home is hidden. The guided setup walks through the same steps whenever you open it."
      control={
        <Button size="sm" variant="outline" render={<Link to="/setup" />}>
          Open setup
        </Button>
      }
    />
  )
}

/** Brings back the first-time tips and Home's Get to know Studio card (docs/frontend.md#onboarding). */
function TipsSection({ env }: { env: string }) {
  const { onboarding, restart, saving } = useOnboarding(env)
  if (!onboarding) return null
  const fresh =
    !onboarding.tipsOff &&
    !onboarding.dismissed &&
    onboarding.features.every((f) => !f.seen)
  return (
    <SettingRow
      icon={SparkleIcon}
      title="Tips"
      description={
        onboarding.tipsOff
          ? "The tips are off. Showing them again also brings back Get to know Studio on Home."
          : "Network requests, pushes, the browser, previews and secrets each explain themselves the first time they happen."
      }
      control={
        <Button
          size="sm"
          variant="outline"
          disabled={saving || fresh}
          onClick={() => {
            restart()
            toast.success("The tips show again")
          }}
        >
          Show tips again
        </Button>
      }
    />
  )
}
