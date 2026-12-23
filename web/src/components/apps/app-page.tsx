import { useEffect, useRef, useState, type ReactNode } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { Link, useNavigate } from "@tanstack/react-router"
import { toast } from "sonner"
import {
  AppWindowIcon,
  ArrowClockwiseIcon,
  ArrowLeftIcon,
  ArrowSquareOutIcon,
  BroadcastIcon,
  DotsThreeIcon,
  FileTextIcon,
  MoonIcon,
  PlayIcon,
  StopIcon,
  TrashIcon,
  WarningIcon,
  type Icon,
} from "@phosphor-icons/react"
import {
  DevicesDialog,
  DevicesSwitch,
  openOnDevice,
} from "@/components/apps/devices"
import { AppIcon, AppStatus } from "@/components/apps/parts"
import { ArtifactView, useArtifactFile } from "@/components/artifacts/viewer"
import { PreviewFrame, PreviewsOff } from "@/components/chat/preview-panel"
import { JobLogDialog } from "@/components/jobs"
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
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import {
  Empty,
  EmptyContent,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from "@/components/ui/empty"
import { Spinner } from "@/components/ui/spinner"
import { $api, errorMessage, errorStatus } from "@/lib/api/client"
import { runsWhen, useApp, type App } from "@/lib/apps"
import { frameSrc } from "@/lib/artifacts"
import { usePreviewSetting } from "@/lib/preview-setting"
import { notHereYet, useConnected } from "@/lib/connected"
import { onStudioMachine, openPreviewTab } from "@/lib/previews"
import { useOnDevice, useStepUpBlock } from "@/lib/remote"
import { useResolvedTheme, useStyleName } from "@/lib/theme"

/** How often an open app says it is in use: one nobody uses stops after its idle-stop. */
const useEvery = 60_000

/** An app changed, or how it stands: read the lists again. */
function useRefreshApps() {
  const client = useQueryClient()
  return () => {
    for (const path of [
      "/api/environments/{env}/apps",
      "/api/environments/{env}/apps/{id}",
    ] as const)
      void client.invalidateQueries({ queryKey: ["get", path] })
  }
}

/**
 * An app in Studio's frame (docs/design/apps.md). The bar above it is Studio's and says whose
 * app it is, so a page can't pass for Studio. Opening a served one starts its computer and its
 * program; a failed one says why and starts again only when asked.
 */
export function AppPage({ env, id }: { env: string; id: string }) {
  const app = useApp(env, id)
  if (app.isPending)
    return (
      <p className="flex flex-1 items-center justify-center gap-2 text-xs text-muted-foreground">
        <Spinner /> Opening…
      </p>
    )
  if (!app.data)
    return (
      <Says
        icon={AppWindowIcon}
        title={
          errorStatus(app.error) === 404
            ? "This app is gone"
            : "The app didn't load"
        }
        actions={
          <Button
            size="sm"
            variant="outline"
            render={<Link to="/e/$env/apps" params={{ env }} />}
            nativeButton={false}
          >
            All apps
          </Button>
        }
      >
        {errorStatus(app.error) === 404
          ? "Its teammate or you removed it."
          : errorMessage(app.error)}
      </Says>
    )
  return app.data.serve ? (
    <ServedApp key={app.data.id} env={env} app={app.data} />
  ) : (
    <PageApp key={app.data.id} env={env} app={app.data} />
  )
}

/** What stands in the frame's place, such as why an app doesn't run. */
function Says({
  icon: I,
  title,
  children,
  actions,
}: {
  icon?: Icon
  title: string
  children: ReactNode
  actions?: ReactNode
}) {
  return (
    <Empty data-testid="app-says">
      <EmptyHeader>
        <EmptyMedia variant="icon">{I ? <I /> : <Spinner />}</EmptyMedia>
        <EmptyTitle>{title}</EmptyTitle>
        <EmptyDescription className="[overflow-wrap:anywhere]">
          {children}
        </EmptyDescription>
      </EmptyHeader>
      {actions && (
        <EmptyContent className="flex-row justify-center gap-1.5">
          {actions}
        </EmptyContent>
      )}
    </Empty>
  )
}

/** Studio's bar above an app: what it is, whose, how it stands, and what can be done with it. */
function AppBar({
  env,
  app: a,
  menu,
  children,
}: {
  env: string
  app: App
  menu?: ReactNode
  children?: ReactNode
}) {
  const navigate = useNavigate()
  const refresh = useRefreshApps()
  const blocked = useStepUpBlock()
  const [removing, setRemoving] = useState(false)
  const remove = $api.useMutation(
    "delete",
    "/api/environments/{env}/apps/{id}",
    {
      onSuccess: () => {
        refresh()
        toast.success(`Removed ${a.title}`)
        void navigate({ to: "/e/$env/apps", params: { env } })
      },
      onError: (err) =>
        toast.error(`Could not remove ${a.title}`, {
          description: errorMessage(err),
        }),
    }
  )
  return (
    <header
      data-testid="app-bar"
      className="flex min-h-11 shrink-0 items-center gap-2 border-b px-3 py-1.5"
    >
      <AppIcon icon={a.icon} className="size-7 [&>svg]:size-4" />
      <div className="grid min-w-0 flex-1 leading-tight">
        <h1 className="truncate text-sm font-medium">{a.title}</h1>
        <p className="truncate text-caption text-muted-foreground">
          App by{" "}
          <Link
            to="/e/$env/teammates/$id"
            params={{ env, id: a.teammateId }}
            className="underline-offset-2 hover:text-foreground hover:underline"
          >
            {a.teammateName}
          </Link>
        </p>
      </div>
      <span className="shrink-0 text-xs text-muted-foreground">
        <AppStatus app={a} />
      </span>
      <div className="flex shrink-0 items-center gap-0.5">
        {children}
        <DropdownMenu>
          <DropdownMenuTrigger
            render={
              <Button variant="ghost" size="icon-sm" aria-label="App options" />
            }
          >
            <DotsThreeIcon weight="bold" />
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" className="w-60">
            {menu}
            <DropdownMenuItem
              variant="destructive"
              disabled={!!blocked}
              title={blocked}
              onClick={() => setRemoving(true)}
            >
              <TrashIcon /> Remove the app…
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      </div>
      <AlertDialog open={removing} onOpenChange={setRemoving}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Remove {a.title}?</AlertDialogTitle>
            <AlertDialogDescription>
              {a.serve
                ? `Its program stops and it leaves Studio. Its code and data stay on ${a.teammateName}'s computer.`
                : `It leaves Studio. Its page stays in ${a.teammateName}'s Studio repository.`}{" "}
              {a.teammateName} can propose it again.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Keep it</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              disabled={remove.isPending}
              onClick={() =>
                remove.mutate({ params: { path: { env, id: a.id } } })
              }
            >
              Remove
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </header>
  )
}

/** An app that is a page: the file as main has it, in the artifacts' frame. */
function PageApp({ env, app: a }: { env: string; app: App }) {
  const page = a.page ?? ""
  const [path, setPath] = useState(page)
  const theme = useResolvedTheme()
  const style = useStyleName()
  // Main may have moved since the page was last shown: the version is asked for on each open.
  const file = useArtifactFile(env, a.teammateId, path, undefined)
  const again = useRef(file.refetch)
  useEffect(() => {
    again.current = file.refetch
  })
  useEffect(() => {
    void again.current()
  }, [path])
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <AppBar env={env} app={a}>
        {path !== page && (
          <Button
            variant="ghost"
            size="icon-sm"
            aria-label="Back to the app's first page"
            title="Back to the app's first page"
            onClick={() => setPath(page)}
          >
            <ArrowLeftIcon />
          </Button>
        )}
        {file.data && (
          <Button
            variant="ghost"
            size="icon-sm"
            aria-label="Open in new tab"
            title="Open in new tab"
            nativeButton={false}
            render={
              <a
                href={frameSrc(file.data.src, theme, style)}
                target="_blank"
                rel="noopener noreferrer"
              />
            }
          >
            <ArrowSquareOutIcon />
          </Button>
        )}
      </AppBar>
      {a.state === "failed" ? (
        <Says icon={WarningIcon} title="Its page is missing">
          {a.reason} Ask {a.teammateName} to put it back, or remove the app.
        </Says>
      ) : (
        <ArtifactView
          env={env}
          teammate={a.teammateId}
          path={path}
          onOpenFile={setPath}
          bare
          className="flex-1"
        />
      )}
    </div>
  )
}

/** An app its teammate's computer serves, framed as a preview of its port. */
function ServedApp({ env, app: a }: { env: string; app: App }) {
  const refresh = useRefreshApps()
  const previews = usePreviewSetting()
  const onDevice = useOnDevice()
  const [asking, setAsking] = useState(false)
  const [log, setLog] = useState(false)
  // Each start of the program loads the frame again.
  const port = a.serve?.port ?? 0
  const sandboxId = a.sandboxId ?? ""
  const params = { path: { env, id: a.id } }
  const onError = (err: unknown) =>
    toast.error(`Could not start ${a.title}`, {
      description: errorMessage(err),
    })
  const open = $api.useMutation(
    "post",
    "/api/environments/{env}/apps/{id}/open",
    { onSettled: refresh }
  )
  const restart = $api.useMutation(
    "post",
    "/api/environments/{env}/apps/{id}/restart",
    { onSettled: refresh, onError }
  )
  const stop = $api.useMutation(
    "post",
    "/api/environments/{env}/apps/{id}/stop",
    {
      onSettled: refresh,
      onError: (err) =>
        toast.error(`Could not stop ${a.title}`, {
          description: errorMessage(err),
        }),
    }
  )
  const there = useConnected()
  const usable = onStudioMachine && previews.enabled
  const start = () => open.mutate({ params }, { onError })

  // Opening the page opens the app, once: one that is stopped while it shows stays stopped.
  const opened = useRef(false)
  const openNow = useRef(start)
  useEffect(() => {
    openNow.current = start
  })
  useEffect(() => {
    if (!usable || opened.current) return
    opened.current = true
    openNow.current()
  }, [usable])
  // While it runs and shows, it is in use, also when its page asks the program for nothing.
  const running = a.state === "running"
  useEffect(() => {
    if (!usable || !running) return
    const timer = setInterval(() => {
      if (document.visibilityState === "visible") openNow.current()
    }, useEvery)
    return () => clearInterval(timer)
  }, [usable, running])

  const starting = a.state === "starting" || open.isPending || restart.isPending
  const again = (
    <Button
      size="sm"
      disabled={starting}
      onClick={() => restart.mutate({ params })}
    >
      {restart.isPending ? <Spinner /> : <ArrowClockwiseIcon />}
      Restart
    </Button>
  )
  const logs = a.jobId && (
    <Button size="sm" variant="outline" onClick={() => setLog(true)}>
      <FileTextIcon />
      Logs
    </Button>
  )
  let body: ReactNode
  if (there)
    body = (
      <Says icon={BroadcastIcon} title={`Open it on ${there.name}`}>
        {notHereYet("Apps")}
      </Says>
    )
  else if (!onStudioMachine && !(onDevice && a.devices))
    body = (
      <Says icon={BroadcastIcon} title="Open it on the computer running Studio">
        This app runs in {a.teammateName}&apos;s computer. To open it here too,
        turn on “Also on paired devices” in its options there.
      </Says>
    )
  else if (onDevice && a.deviceProblem)
    body = (
      <Says icon={WarningIcon} title={`${a.title} can't open here`}>
        {a.deviceProblem}
      </Says>
    )
  else if (!onDevice && previews.loaded && !previews.enabled)
    body = <PreviewsOff env={env} sandboxId={sandboxId} port={port} />
  else if (a.state === "failed")
    body = (
      <Says
        icon={WarningIcon}
        title={`${a.title} doesn't run`}
        actions={
          <>
            {again}
            {logs}
          </>
        }
      >
        {a.reason}
      </Says>
    )
  else if (onDevice)
    body = (
      <Says
        icon={AppWindowIcon}
        title={`${a.title} opens in its own tab`}
        actions={
          <Button size="sm" onClick={() => void openOnDevice(env, a)}>
            <ArrowSquareOutIcon />
            Open
          </Button>
        }
      >
        {a.teammateName} wrote its page. It is not a page of Studio&apos;s:
        don&apos;t type a password of yours there.
      </Says>
    )
  else if (starting && !running)
    body = (
      <Says title="Starting…" actions={a.reason ? logs : undefined}>
        {a.reason ||
          `${a.title} starts in ${a.teammateName}'s computer. If that is off, this takes a little longer.`}
      </Says>
    )
  else if (!running)
    body = (
      <Says
        icon={MoonIcon}
        title={`${a.title} is asleep`}
        actions={
          <Button size="sm" onClick={start}>
            <PlayIcon />
            Start
          </Button>
        }
      >
        {runsWhen(a.serve)}.
      </Says>
    )
  else
    body = (
      <PreviewFrame
        key={a.jobId}
        env={env}
        sandboxId={sandboxId}
        port={port}
        app={a.title}
        reloadKey=""
      />
    )

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <AppBar
        env={env}
        app={a}
        menu={
          <>
            <DropdownMenuItem
              disabled={starting}
              onClick={() => restart.mutate({ params })}
            >
              <ArrowClockwiseIcon /> Restart
            </DropdownMenuItem>
            <DropdownMenuItem
              disabled={!running && a.state !== "starting"}
              onClick={() => stop.mutate({ params })}
            >
              <StopIcon /> Stop
            </DropdownMenuItem>
            {a.jobId && (
              <DropdownMenuItem onClick={() => setLog(true)}>
                <FileTextIcon /> Logs
              </DropdownMenuItem>
            )}
            <DropdownMenuSeparator />
            <p className="px-2 py-1 text-caption text-muted-foreground">
              {runsWhen(a.serve)}. It runs on {a.sandboxName || "no computer"},
              port {port}.
            </p>
            <DropdownMenuSeparator />
            {!onDevice && (
              <DevicesSwitch
                env={env}
                app={a}
                onAsk={() => setAsking(true)}
                onChanged={refresh}
              />
            )}
          </>
        }
      >
        {running && usable && (
          <Button
            variant="ghost"
            size="icon-sm"
            aria-label="Open in new tab"
            title="Open in new tab"
            onClick={() => void openPreviewTab(env, sandboxId, port)}
          >
            <ArrowSquareOutIcon />
          </Button>
        )}
      </AppBar>
      {body}
      {!onDevice && (
        <DevicesDialog
          env={env}
          app={a}
          open={asking}
          onOpenChange={setAsking}
          onChanged={refresh}
        />
      )}
      {a.jobId && (
        <JobLogDialog env={env} id={a.jobId} open={log} onOpenChange={setLog} />
      )}
    </div>
  )
}
