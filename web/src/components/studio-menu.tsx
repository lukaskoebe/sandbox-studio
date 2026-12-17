import { useRef, useState } from "react"
import { useNavigate, useParams } from "@tanstack/react-router"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import {
  ArrowClockwiseIcon,
  ArrowCircleUpIcon,
  CaretUpIcon,
  PowerIcon,
  SparkleIcon,
  StarIcon,
} from "@phosphor-icons/react"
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
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import { Ident } from "@/components/ident"
import { cn } from "@/lib/utils"
import { $api, errorMessage, fetchClient } from "@/lib/api/client"
import { hostOnlyShort, useOnDevice } from "@/lib/remote"
import { repositoryURL } from "@/lib/studio"
import {
  askPower,
  closePower,
  studioQuit,
  usePower,
  type PowerAction,
} from "@/lib/power"

const releases = `${repositoryURL}/releases`

/** The release notes of version, or the list of releases for a build that isn't one. */
function releaseNotes(version?: string) {
  return version && /^v\d+\.\d+\.\d+(-[0-9A-Za-z.]+)?$/.test(version)
    ? `${releases}/tag/${version}`
    : releases
}

/**
 * Says that Studio is an alpha, after its version: every 0.x release is one
 * (site/src/content/docs/getting-started.md#status).
 */
export function Alpha({ className }: { className?: string }) {
  return <span className={cn("font-mono text-primary", className)}>alpha</span>
}

/** When the Studio that answers started, or undefined while none does. */
async function startedAt(): Promise<string | undefined> {
  try {
    const { data } = await fetchClient.GET("/api/health")
    return data?.started
  } catch {
    return undefined
  }
}

/**
 * Waits for another Studio process to answer after a restart, for at most a minute, and
 * reports whether one did. One that came back between two looks counts too.
 */
async function awaitRestart(before: string | undefined): Promise<boolean> {
  let wentAway = false
  const until = Date.now() + 60_000
  while (Date.now() < until) {
    await new Promise((r) => setTimeout(r, 1000))
    const now = await startedAt()
    if (now === undefined) wentAway = true
    else if (wentAway || (before !== undefined && now !== before)) return true
  }
  return false
}

/**
 * The Studio menu, which the version line in the sidebar's footer opens: what's app-wide rather
 * than a setting, checking for updates, the release notes, and restarting or quitting Studio.
 */
export function StudioMenu({ version }: { version?: string }) {
  const queryClient = useQueryClient()
  // A paired device can't restart or quit Studio (docs/design/remote-access.md).
  const device = useOnDevice()
  const navigate = useNavigate()
  const { env } = useParams({ strict: false })
  const showUpdates = () =>
    void navigate({
      to: "/e/$env/settings/updates",
      params: { env: env ?? "" },
    })
  const check = $api.useMutation("post", "/api/system/updates/check", {
    onSuccess: (data) => {
      queryClient.setQueryData(["get", "/api/system/updates"], data)
      if (data.error)
        toast.error("Could not check for updates", { description: data.error })
      else if (data.available)
        toast.info(`Studio ${data.latest} is out`, {
          description: `This is ${data.current}.`,
          action: { label: "Update…", onClick: showUpdates },
        })
      else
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

  return (
    <DropdownMenu>
      <DropdownMenuTrigger
        aria-label={
          version ? `Sandbox Studio ${version} alpha` : "Sandbox Studio alpha"
        }
        render={
          <Button
            variant="ghost"
            size="xs"
            // A dev build's version is long: the line shrinks, rather than pushing the theme
            // toggle out of the sidebar.
            className="min-w-0 shrink justify-start gap-1 px-1 text-meta font-normal text-muted-foreground"
          />
        }
      >
        <span className="truncate">
          {/* A narrow sidebar has room for the version alone. */}
          <span className="hidden @[15rem]:inline">Sandbox Studio </span>
          <span className="font-mono">{version}</span>
        </span>
        {/* Past a long version, such as a development build's, which truncates. */}
        <Alpha className="shrink-0" />
        <CaretUpIcon className="size-3 shrink-0" />
      </DropdownMenuTrigger>
      <DropdownMenuContent
        side="top"
        align="start"
        className="w-56 max-w-(--available-width)"
      >
        <DropdownMenuGroup>
          <DropdownMenuLabel>
            Sandbox Studio{" "}
            <span className="font-mono break-all">{version}</span> <Alpha />
          </DropdownMenuLabel>
          <DropdownMenuItem
            closeOnClick={false}
            disabled={check.isPending}
            onClick={() => check.mutate({})}
          >
            <ArrowCircleUpIcon />
            {check.isPending ? "Checking…" : "Check for updates"}
          </DropdownMenuItem>
          <DropdownMenuItem
            render={
              <a
                href={releaseNotes(version)}
                target="_blank"
                rel="noreferrer"
              />
            }
          >
            <SparkleIcon />
            What's new
          </DropdownMenuItem>
          <DropdownMenuItem
            render={<a href={repositoryURL} target="_blank" rel="noreferrer" />}
          >
            <StarIcon />
            Star on GitHub
          </DropdownMenuItem>
          <DropdownMenuItem
            disabled={device}
            title={device ? hostOnlyShort : undefined}
            onClick={() => askPower("restart")}
          >
            <ArrowClockwiseIcon />
            Restart Studio…
          </DropdownMenuItem>
        </DropdownMenuGroup>
        <DropdownMenuSeparator />
        <DropdownMenuItem
          disabled={device}
          title={device ? hostOnlyShort : undefined}
          onClick={() => askPower("quit")}
        >
          <PowerIcon />
          Quit Studio…
        </DropdownMenuItem>
        {device && (
          <p className="px-2 py-1 text-caption text-muted-foreground">
            Restart and quit work on the computer running Studio.
          </p>
        )}
      </DropdownMenuContent>
    </DropdownMenu>
  )
}

/**
 * Asks whether to restart or quit Studio, for the Studio menu and the command palette, and
 * says so once Studio quit, wherever it was quit from.
 */
export function StudioPower() {
  const queryClient = useQueryClient()
  const { asking, stopped } = usePower()
  // What the dialog asks, kept while it closes so its words don't flip as it fades.
  const [kind, setKind] = useState<PowerAction>("restart")
  if (asking && asking !== kind) setKind(asking)
  // The Studio that answered before the restart, to tell the new one by.
  const before = useRef<string | undefined>(undefined)
  const restart = $api.useMutation("post", "/api/system/restart", {
    onSuccess: async () => {
      closePower()
      const id = toast.loading("Restarting Studio…")
      if (await awaitRestart(before.current)) {
        toast.success("Studio restarted", { id })
        void queryClient.invalidateQueries()
      } else
        toast.error("Studio hasn't come back", {
          id,
          description: "Start it again with studio in a terminal.",
        })
    },
    onError: (err) =>
      toast.error("Could not restart Studio", {
        description: errorMessage(err),
      }),
  })
  const quit = $api.useMutation("post", "/api/system/shutdown", {
    onSuccess: studioQuit,
    onError: (err) =>
      toast.error("Could not quit Studio", { description: errorMessage(err) }),
  })

  if (stopped) {
    return (
      <div className="fixed inset-0 z-50 flex items-center justify-center bg-background p-6 text-center">
        <div className="max-w-sm space-y-2">
          <h1 className="font-heading text-base font-medium">
            Studio has stopped
          </h1>
          <p className="text-sm text-muted-foreground">
            The computers keep running. To start it again, run{" "}
            <Ident>studio</Ident> or <Ident>studio app</Ident>.
          </p>
        </div>
      </div>
    )
  }
  const pending = restart.isPending || quit.isPending
  return (
    <Dialog
      open={asking !== null}
      onOpenChange={(open) => !open && closePower()}
    >
      <DialogContent>
        <DialogHeader>
          <DialogTitle>
            {kind === "restart" ? "Restart Studio?" : "Quit Studio?"}
          </DialogTitle>
          <DialogDescription>
            {kind === "restart" ? (
              <>
                Chats in the middle of a turn stop. The computers keep running,
                and this page reconnects once Studio is back.
              </>
            ) : (
              <>
                This page and every other one stop working until you start it
                again with <Ident>studio</Ident>, and the Studio app closes. The
                computers keep running.
              </>
            )}
          </DialogDescription>
        </DialogHeader>
        <DialogFooter>
          <Button variant="outline" onClick={closePower}>
            Cancel
          </Button>
          <Button
            disabled={pending}
            onClick={() => {
              if (kind === "quit") return quit.mutate({})
              void startedAt().then((s) => {
                before.current = s
                restart.mutate({})
              })
            }}
          >
            {kind === "restart" ? "Restart" : "Quit"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
