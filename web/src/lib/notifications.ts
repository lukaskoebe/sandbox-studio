import { useSyncExternalStore } from "react"
import { appNotifies } from "@/lib/desktop"
import { registerShell } from "@/lib/offline/shell"

export type Permission = NotificationPermission | "unsupported"

/**
 * Whether the browser lets Studio notify, or can't at all. The Studio app notifies through
 * the system, which asks the user itself.
 */
export function notificationPermission(): Permission {
  if (appNotifies) return "granted"
  return typeof Notification === "undefined"
    ? "unsupported"
    : Notification.permission
}

const listeners = new Set<() => void>()
const changed = () => listeners.forEach((l) => l())

function subscribe(listener: () => void) {
  listeners.add(listener)
  // The permission also changes in the browser's site settings, outside the page.
  let status: PermissionStatus | undefined
  if ("permissions" in navigator)
    navigator.permissions
      .query({ name: "notifications" })
      .then((s) => {
        status = s
        s.addEventListener("change", changed)
      })
      .catch(() => {})
  return () => {
    listeners.delete(listener)
    status?.removeEventListener("change", changed)
  }
}

/**
 * The notification permission, shared by the approval stack, Settings → Notifications and Home's
 * banner, so asking in one place updates the others.
 */
export function useNotificationPermission() {
  const permission = useSyncExternalStore(subscribe, notificationPermission)
  return {
    permission,
    request: () => {
      void Notification.requestPermission().then(changed)
    },
  }
}

/**
 * Whether Studio should notify now: the window is not the one in front. A tab in view behind
 * another app or on another monitor counts as visible, so visibility alone is not enough.
 */
export function shouldNotify() {
  return !document.hasFocus() && notificationPermission() === "granted"
}

const connectionsKey = "studio-notify-connections"

function connectionNoticesOn() {
  try {
    return localStorage.getItem(connectionsKey) !== "off"
  } catch {
    return true
  }
}

/**
 * Whether this browser tells about held connections, which can come in numbers, as approvals of
 * other kinds it always tells about.
 */
export function useConnectionNotices() {
  const on = useSyncExternalStore(subscribe, connectionNoticesOn)
  return {
    on,
    set: (next: boolean) => {
      try {
        localStorage.setItem(connectionsKey, next ? "on" : "off")
      } catch {
        // It stays as it was for this page.
      }
      changed()
    },
  }
}

const studiosKey = "studio-notify-studios"

function studioNotices(): string[] {
  try {
    const kept: unknown = JSON.parse(localStorage.getItem(studiosKey) ?? "[]")
    return Array.isArray(kept)
      ? kept.filter((id): id is string => typeof id === "string")
      : []
  } catch {
    return []
  }
}

/** Whether this browser tells when something waits on another computer's Studio: not until asked. */
export function useStudioNotices(id: string) {
  const on = useSyncExternalStore(subscribe, () => studioNotices().includes(id))
  return {
    on,
    set: (next: boolean) => {
      const others = studioNotices().filter((s) => s !== id)
      try {
        localStorage.setItem(
          studiosKey,
          JSON.stringify(next ? [...others, id] : others)
        )
      } catch {
        // It stays as it was for this page.
      }
      changed()
    },
  }
}

/** Whether Studio should tell now about what waits on another computer's Studio. */
export function shouldNotifyStudio(id: string) {
  return shouldNotify() && studioNotices().includes(id)
}

/** Whether Studio should tell about a held connection now. */
export function shouldNotifyConnections() {
  return shouldNotify() && connectionNoticesOn()
}

let worker: ServiceWorkerRegistration | undefined
const clicks = new Map<string, () => void>()

/**
 * Registers Studio's service worker, on a paired device's origin (docs/design/remote-access.md).
 * Chrome on Android shows notifications only through one. There is no web push: that needs the
 * browser maker's push service, so a device is told only while a Studio page is open.
 */
export function registerWorker() {
  if (!("serviceWorker" in navigator) || !window.isSecureContext) return
  navigator.serviceWorker.addEventListener("message", (e: MessageEvent) => {
    const data = e.data as { type?: string; tag?: string } | null
    if (data?.type !== "studio-notification-click" || !data.tag) return
    const click = clicks.get(data.tag)
    clicks.delete(data.tag)
    click?.()
  })
  // Where the browser refuses a worker, the page notifies by itself.
  void registerShell().then((r) => {
    worker = r
  })
}

/**
 * Shows a notification: through the service worker where there is one, else from the page.
 * onClick runs when it is tapped, with the page in front.
 */
export function showNotification(
  title: string,
  { body, tag, onClick }: { body: string; tag: string; onClick?: () => void }
) {
  if (worker?.active) {
    if (onClick) clicks.set(tag, onClick)
    void worker.showNotification(title, { body, tag }).catch(() => {})
    return
  }
  const n = new Notification(title, { body, tag })
  n.onclick = () => {
    window.focus()
    onClick?.()
    n.close()
  }
}
