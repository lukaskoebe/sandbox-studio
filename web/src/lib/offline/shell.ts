import { toast } from "sonner"
import { inApp } from "@/lib/desktop"
import { halfDone } from "@/lib/half-done"
import { listen } from "@/lib/live"
import { onWake } from "@/lib/socket-check"
import { pageBuild } from "./build"

/**
 * The service worker that keeps the app's files (public/sw.js), so that Studio opens while it
 * doesn't answer: on a paired device with its copies, and on the host with a page that says
 * Studio isn't running and goes on by itself once it is.
 */

const updated = "Studio was updated. Reload to use the new version."

/** How often a page that stays open asks for a new version, besides when it comes back in view. */
const lookEvery = 60 * 60 * 1000

/**
 * How long a reload waits for the new version to take over. The browser holds it back while the
 * version before still has a request under way, for minutes on a slow connection.
 */
const takeover = 3000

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
  // An installed app isn't loaded again when it is opened: the phone shows the page it put away,
  // days later too. So it asks each time, and takes a version that waits as it is put away.
  let asked = Date.now()
  const ask = () => {
    asked = Date.now()
    void r.update().then(look, () => {})
  }
  onWake(
    () => {
      untouched = true
      ask()
    },
    () => {
      if (Date.now() - asked > lookEvery) ask()
    }
  )
  for (const type of ["pointerdown", "keydown"])
    window.addEventListener(type, () => (untouched = false), { capture: true })
  document.addEventListener("visibilitychange", () => {
    if (document.visibilityState === "hidden") look()
  })
  // Studio restarts for an update, and the socket opens again then.
  let first = true
  listen({
    open: () => {
      if (!first) ask()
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

/** Nobody did anything on the page since it came back in view. */
let untouched = false

/**
 * A new version waits to take over. The page takes it by itself only where nobody notices: out of
 * view, or just back in view, with nothing half done, and as the only page, as another one would
 * lose its files. Else it says so, and the user reloads.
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
  const take = () => {
    const reload = () => {
      if (!reloading) window.location.reload()
      reloading = true
    }
    navigator.serviceWorker.addEventListener("controllerchange", reload)
    ;(r.waiting ?? next).postMessage({ type: "studio-activate" })
    // Another tab may have let it take over already.
    if (!r.waiting) reload()
    // The page itself comes from Studio, so it is the new version's either way.
    else setTimeout(reload, takeover)
  }
  const unseen = document.visibilityState === "hidden" || untouched
  if (unseen && pages === 1 && !halfDone()) return take()
  toast(updated, {
    id: "studio-updated",
    duration: Infinity,
    action: { label: "Reload", onClick: take },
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
