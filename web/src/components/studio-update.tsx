import { useState } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { ArrowCircleUpIcon, ArrowSquareOutIcon } from "@phosphor-icons/react"
import { toast } from "sonner"
import { SettingsLink } from "@/components/settings/link"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { SidebarMenuButton, SidebarMenuItem } from "@/components/ui/sidebar"
import { Spinner } from "@/components/ui/spinner"
import { $api, errorMessage } from "@/lib/api/client"
import type { components } from "@/lib/api/schema.gen"
import { formatAge } from "@/lib/utils"

type UpdateState = components["schemas"]["UpdateState"]
type InstallProgress = components["schemas"]["InstallProgress"]

/** Studio's newest release as the last check found it, and installing it. */
export function useStudioUpdate() {
  const queryClient = useQueryClient()
  const state = $api.useQuery("get", "/api/system/updates", undefined, {
    // An install under way moves through its phases; poll while it does.
    refetchInterval: (q) => (installing(q.state.data) ? 3000 : 60 * 60 * 1000),
  })
  const install = $api.useMutation("post", "/api/system/updates/install", {
    onSuccess: (data) =>
      queryClient.setQueryData(["get", "/api/system/updates"], data),
    onError: (err) =>
      toast.error("Could not update Studio", {
        description: errorMessage(err),
      }),
  })
  return { state, install }
}

export function installing(st: UpdateState | undefined) {
  const phase = st?.install?.phase
  return (
    phase === "downloading" || phase === "waiting" || phase === "restarting"
  )
}

/**
 * The install under way, or how the last one ended. One that waits for running chats can
 * restart right away instead.
 */
export function InstallLine({
  install,
  onRestart,
  restarting,
}: {
  install: InstallProgress
  onRestart: () => void
  restarting: boolean
}) {
  const v = <span className="font-mono">{install.version}</span>
  switch (install.phase) {
    case "downloading":
      return (
        <p className="flex items-center gap-2 text-muted-foreground">
          <Spinner /> Downloading and verifying {v}…
        </p>
      )
    case "waiting":
      return (
        <p className="flex flex-wrap items-center gap-2 text-muted-foreground">
          <Spinner /> {v} is ready. It installs once Studio is idle
          {install.detail ? `; now ${install.detail}` : ""}.
          <Button
            size="sm"
            variant="outline"
            disabled={restarting}
            title="Restart into the update now; running chats, template builds and sign-ins are cut off"
            onClick={onRestart}
          >
            Restart now
          </Button>
        </p>
      )
    case "restarting":
      return (
        <p className="flex items-center gap-2 text-muted-foreground">
          <Spinner /> Restarting into {v}…
        </p>
      )
    case "installed":
      return (
        <p className="text-muted-foreground">
          Updated to {v}
          {install.from && <> from {install.from}</>} {formatAge(install.at)}.
        </p>
      )
    case "failed":
      return (
        <p className="text-destructive">
          Installing {v} failed: {install.error}.
          {install.from && <> Studio went back to {install.from}.</>}
        </p>
      )
  }
}

/**
 * The sidebar's word that a newer Studio is out, while there is one: it opens what the update
 * is and installs it from there (docs/updates.md).
 */
export function UpdateItem() {
  const { state, install } = useStudioUpdate()
  const [open, setOpen] = useState(false)
  const st = state.data
  if (!st?.available && !installing(st) && !open) return null
  const busy = installing(st)
  return (
    <SidebarMenuItem>
      <SidebarMenuButton
        size="sm"
        tooltip={`Update available: ${st?.latest ?? ""}`}
        className="text-primary"
        onClick={() => setOpen(true)}
      >
        {busy ? <Spinner /> : <ArrowCircleUpIcon />}
        <span>{busy ? "Updating Studio" : "Update available"}</span>
        <span className="ml-auto font-mono text-meta">{st?.latest}</span>
      </SidebarMenuButton>
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>Studio {st?.latest} is out</DialogTitle>
            <DialogDescription>
              You run <span className="font-mono">{st?.current}</span>.{" "}
              {st?.canInstall
                ? "Studio downloads and verifies the release, and restarts into it once no chat, template build or sign-in is running. Your computers stay as they are."
                : (st?.cannotInstall ??
                  "This Studio can't install releases itself. Install it with install.sh or from the release page.")}
            </DialogDescription>
          </DialogHeader>
          {st?.install && (busy || st.install.phase === "failed") && (
            <div className="text-xs">
              <InstallLine
                install={st.install}
                onRestart={() => install.mutate({ body: { restart: true } })}
                restarting={install.isPending}
              />
            </div>
          )}
          <DialogFooter className="sm:items-center">
            <Button
              variant="ghost"
              size="sm"
              className="sm:mr-auto"
              render={<SettingsLink section="updates" />}
              onClick={() => setOpen(false)}
            >
              Update settings
            </Button>
            {st?.url && (
              <Button
                variant="outline"
                size="sm"
                render={
                  <a href={st.url} target="_blank" rel="noreferrer">
                    What&apos;s new
                  </a>
                }
              >
                What&apos;s new
                <ArrowSquareOutIcon />
              </Button>
            )}
            {st?.canInstall && !busy && (
              <Button
                size="sm"
                disabled={install.isPending}
                onClick={() => install.mutate({ body: {} })}
              >
                {install.isPending ? <Spinner /> : <ArrowCircleUpIcon />}
                Update now
              </Button>
            )}
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </SidebarMenuItem>
  )
}
