import { toast } from "sonner"
import { inApp } from "@/lib/desktop"
import { listen } from "@/lib/live"
import { pageBuild } from "./build"

/**
 * The service worker that keeps the app's files (public/sw.js), so that Studio opens while it
 * doesn't answer: on a paired device with its copies, and on the host with a page that says
 * Studio isn't running and goes on by itself once it is.
 */

const updated = "Studio was updated. Reload to use the new version."

/** Set once the page reloads itself for a new version, so it does only once. */
let reloading = false

/** Registers the worker, and offers to reload once Studio was updated. */
export async function registerShell(): Promise<
  ServiceWorkerRegistration | undefined
> {
  if (!("serviceWorker" in navigator) || !window.isSecureContext) return
  let r: ServiceWorkerRegistration
  try {
    r = await navigator.serviceWorker.register("/sw.js")
  } catch {
    // A certificate the browser doesn't trust refuses a worker: the page works on without.
    return
  }
  const look = () => void offerUpdate(r)
  r.addEventListener("updatefound", () => {
    const next = r.installing
    next?.addEventListener("statechange", () => {
      if (next.state === "installed") look()
    })
  })
  look()
  // Studio restarts for an update, and the socket opens again then.
  let first = true
  listen({
    open: () => {
      if (!first) void r.update().catch(() => {})
      first = false
    },
    change: () => {},
  })
  return r
}

/**
 * The desktop app's window has no worker, and may stay open for days: once Studio is back after
 * an update, it asks whether Studio's page is still the one this window runs.
 */
export function watchAppVersion(): () => void {
  let first = true
  return listen({
    open: () => {
      if (!first) void offerReload()
      first = false
    },
    change: () => {},
  })
}

async function offerReload() {
  const page = await fetch("/", { cache: "no-store" })
    .then((r) => (r.ok ? r.text() : ""))
    .catch(() => "")
  // Only Studio's own page tells: it names its script.
  if (!page.includes('src="/assets/') || page.includes(pageBuild())) return
  toast(updated, {
    id: "studio-updated",
    duration: Infinity,
    action: { label: "Reload", onClick: () => window.location.reload() },
  })
}

/** How long after the page loaded the host's own page keeps the app's files: work comes first. */
const settled = 10_000

/** Registers the worker on the host's own page. The app only watches for an update. */
export function registerHostShell(): () => void {
  // The e2e tests answer requests in the page's place, which a worker would get in the way of.
  const tested = window.__studioPollScale !== undefined
  if (!import.meta.env.PROD || tested) return () => {}
  if (inApp) return watchAppVersion()
  const timer = setTimeout(() => void registerShell(), settled)
  return () => clearTimeout(timer)
}

/**
 * A new version waits to take over. The page never reloads by itself, as something may be half
 * written in it: it says so, and the user reloads.
 */
async function offerUpdate(r: ServiceWorkerRegistration) {
  const next = r.waiting
  // Without a controller there was no version before.
  if (!next || !navigator.serviceWorker.controller) return
  const { same, pages } = await versionOf(next)
  // The page came from Studio after the update, so there is nothing to reload. Another page
  // may still run the version before.
  if (same) {
    if (pages === 1) next.postMessage({ type: "studio-activate" })
    return
  }
  toast(updated, {
    id: "studio-updated",
    duration: Infinity,
    action: {
      label: "Reload",
      onClick: () => {
        const reload = () => {
          if (!reloading) window.location.reload()
          reloading = true
        }
        navigator.serviceWorker.addEventListener("controllerchange", reload)
        ;(r.waiting ?? next).postMessage({ type: "studio-activate" })
        // Another tab may have let it take over already.
        if (!r.waiting) reload()
      },
    },
  })
}

/** Whether the page runs the version of the worker w already, and how many pages are open. */
function versionOf(
  w: ServiceWorker
): Promise<{ same: boolean; pages: number }> {
  return new Promise((resolve) => {
    const { port1, port2 } = new MessageChannel()
    port1.onmessage = (e: MessageEvent<{ same: boolean; pages: number }>) =>
      resolve(e.data)
    w.postMessage({ type: "studio-version", entry: pageBuild() }, [port2])
  })
}
