import { toast } from "sonner"
import { WarningIcon } from "@phosphor-icons/react"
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
import {
  DropdownMenuCheckboxItem,
  DropdownMenuSeparator,
} from "@/components/ui/dropdown-menu"
import { $api, errorMessage, fetchClient } from "@/lib/api/client"
import type { App } from "@/lib/apps"
import { openInTab } from "@/lib/previews"

/** Opens a served app on this paired device, at an origin of its own in a tab of its own. */
export function openOnDevice(env: string, a: App) {
  return openInTab(async () => {
    const { data, error } = await fetchClient.POST(
      "/api/environments/{env}/apps/{id}/device-login",
      { params: { path: { env, id: a.id } } }
    )
    if (error) throw error
    const u = new URL(data.url)
    if (u.protocol !== "https:")
      throw new Error("Studio returned an invalid address.")
    return u.href
  }, `Could not open ${a.title}`)
}

function useSetDevices(env: string, a: App, onChanged: () => void) {
  const set = $api.useMutation(
    "put",
    "/api/environments/{env}/apps/{id}/devices",
    {
      onSuccess: (v) => {
        onChanged()
        if (v.devices && v.deviceProblem)
          toast.error(`Devices can't open ${a.title} yet`, {
            description: v.deviceProblem,
          })
        else if (v.devices) toast.success(`Devices can open ${a.title} now`)
        else toast.success(`${a.title} is closed to devices`)
      },
    }
  )
  return {
    ...set,
    to: (on: boolean, options?: Parameters<typeof set.mutate>[1]) =>
      set.mutate({ params: { path: { env, id: a.id } }, body: { on } }, options),
  }
}

/**
 * "Also on paired devices", in a served app's options on the computer running Studio. Turning it
 * on asks first (DevicesDialog).
 */
export function DevicesSwitch({
  env,
  app: a,
  onAsk,
  onChanged,
}: {
  env: string
  app: App
  onAsk: () => void
  onChanged: () => void
}) {
  const set = useSetDevices(env, a, onChanged)
  return (
    <>
      <DropdownMenuCheckboxItem
        checked={!!a.devices}
        disabled={set.isPending}
        onCheckedChange={(on) => {
          if (on) return onAsk()
          set.to(false, {
            onError: (err) =>
              toast.error(`Could not close ${a.title} to devices`, {
                description: errorMessage(err),
              }),
          })
        }}
      >
        Also on paired devices
      </DropdownMenuCheckboxItem>
      {a.devices && (
        <p className="px-2 pb-1 text-caption text-muted-foreground">
          {a.deviceProblem || `Devices open it on port ${a.devicePort}.`}
        </p>
      )}
      <DropdownMenuSeparator />
    </>
  )
}

/** What opening an app to devices changes, asked before: Studio gives its address up for apps. */
export function DevicesDialog({
  env,
  app: a,
  open,
  onOpenChange,
  onChanged,
}: {
  env: string
  app: App
  open: boolean
  onOpenChange: (open: boolean) => void
  onChanged: () => void
}) {
  const set = useSetDevices(env, a, onChanged)
  return (
      <AlertDialog
        open={open}
        onOpenChange={(to) => {
          if (!to) set.reset()
          onOpenChange(to)
        }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Open {a.title} on your devices?</AlertDialogTitle>
            <AlertDialogDescription className="grid gap-2">
              <span>
                Every phone and computer you paired can open it, through remote
                access, on a port of its own from 7900 on. A firewall has to let
                that port in.
              </span>
              <span>
                While an app is open to devices, Studio answers them by its name
                only, not by this computer&apos;s address. A device paired by
                the address has to pair again by the name.
              </span>
              <span>
                {a.teammateName} writes the app&apos;s page. It can&apos;t reach
                Studio or other apps. But if a device opens other web services
                at this computer&apos;s address, the page may read cookies those
                set for scripts.
              </span>
            </AlertDialogDescription>
          </AlertDialogHeader>
          {set.isError && (
            <p
              role="alert"
              className="flex gap-1.5 text-xs/relaxed text-destructive"
            >
              <WarningIcon className="mt-0.5 size-3.5 shrink-0" aria-hidden />
              {errorMessage(set.error)}
            </p>
          )}
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction
              disabled={set.isPending}
              onClick={(e) => {
                e.preventDefault()
                set.to(true, { onSuccess: () => onOpenChange(false) })
              }}
            >
              Open to devices
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
  )
}
