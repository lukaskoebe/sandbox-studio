import { useState } from "react"
import { Link } from "@tanstack/react-router"
import { WifiSlashIcon, XIcon } from "@phosphor-icons/react"
import { Notice } from "@/components/notice"
import { Button } from "@/components/ui/button"
import { $api } from "@/lib/api/client"
import { useOnDevice } from "@/lib/remote"

const dismissKey = "studio.remote-idle-notice"

/**
 * Home's notice while remote access is on but listens on no network: this computer is on a
 * network that isn't ticked, such as a laptop on another Wi-Fi or a router that hands out
 * another subnet, so paired devices can't reach Studio. Dismissing it hides it for those
 * networks; another one shows it again. Only on the host.
 */
export function RemoteIdleNotice({ env }: { env: string }) {
  const device = useOnDevice()
  // A cheap call: off, Studio lists nothing; on, the interfaces, and looks up no name.
  const unticked =
    $api.useQuery("get", "/api/remote/unticked", {}, { enabled: !device }).data
      ?.networks ?? []
  const key = unticked.map((n) => `${n.interface} ${n.subnet}`).join(", ")
  const [dismissed, setDismissed] = useState(() => {
    try {
      return localStorage.getItem(dismissKey)
    } catch {
      return null
    }
  })
  if (device || unticked.length === 0 || dismissed === key) return null
  const dismiss = () => {
    setDismissed(key)
    try {
      localStorage.setItem(dismissKey, key)
    } catch {
      // It shows again next time.
    }
  }
  const named = unticked.map((n, i) => (
    <span key={`${n.interface} ${n.subnet}`}>
      {i > 0 && (i === unticked.length - 1 ? " and " : ", ")}
      <span className="font-mono">{n.subnet}</span> ({n.label || n.interface}
      {n.label && (
        <>
          , <span className="font-mono">{n.interface}</span>
        </>
      )}
      )
    </span>
  ))
  return (
    <Notice
      aria-label="Remote access"
      tone="waiting"
      icon={<WifiSlashIcon />}
      actions={
        <>
          <Button
            size="sm"
            variant="outline"
            render={<Link to="/e/$env/settings/remote" params={{ env }} />}
          >
            Open Remote access
          </Button>
          <Button
            size="icon-sm"
            variant="ghost"
            aria-label="Dismiss"
            title="Dismiss until this computer is on another network"
            onClick={dismiss}
          >
            <XIcon />
          </Button>
        </>
      }
    >
      <strong className="font-medium text-foreground">
        Remote access listens on no network now
      </strong>
      : this computer is on {named},{" "}
      {unticked.length === 1 ? "which isn't" : "which aren't"} ticked, so your
      paired devices can't reach Studio. Tick it in Remote access if you trust
      that network.
    </Notice>
  )
}
