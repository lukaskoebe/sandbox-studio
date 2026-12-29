// Studio's service worker (docs/design/remote-access.md, "Offline on a device"). It keeps the
// app's own files, so that Studio opens while nothing answers, and on a paired device it shows
// the page's notifications, as Chrome on Android shows none without one. It receives no web
// push: that would need the browser maker's push service.
//
// It caches the files listed below and nothing else. What Studio answers never goes through it:
// the API, previews, artifacts and downloads are left to the browser. What another app shares with
// Studio waits in a cache of its own until the user says where it goes (take).

// The build writes this line: its version, the SHA-256 of its index.html and its files
// (web/shell-files.ts). Without a version, as in the dev server, nothing is cached.
const SHELL = { version: "", index: "", files: [] }

const prefix = "studio-shell-"
const cacheName = prefix + SHELL.version
const sharedName = "studio-shared"
const files = new Set(SHELL.files)

/** A page that isn't there yet after this long opens from the cache. */
const slow = 3000

/** Addresses Studio answers itself, with something other than the app. */
const notPages = [
  "/api/",
  "/git/",
  "/a/",
  "/oauth/",
  "/assets/",
  "/_studio/",
  "/__studio/",
  "/ca.crt",
  "/ca.mobileconfig",
]

self.addEventListener("install", (event) => {
  // Without its files the worker still shows notifications, and tries again (page).
  event.waitUntil(fill().catch(() => {}))
})

// A new version waits until no page runs the one before, or the page asks (activate, below).
self.addEventListener("activate", (event) =>
  event.waitUntil(tidy().then(() => self.clients.claim()))
)

self.addEventListener("fetch", (event) => {
  const { request } = event
  if (request.method === "POST" && request.mode === "navigate") {
    const { origin, pathname } = new URL(request.url)
    if (origin === self.location.origin && pathname === "/share")
      event.respondWith(take(request))
    return
  }
  if (!SHELL.version || request.method !== "GET") return
  const url = new URL(request.url)
  if (url.origin !== self.location.origin) return
  if (request.mode === "navigate") {
    if (!notPages.some((p) => url.pathname.startsWith(p)))
      event.respondWith(page(event))
  } else if (files.has(url.pathname) && !url.search)
    event.respondWith(file(request))
})

self.addEventListener("message", (event) => {
  const { type, entry } = event.data ?? {}
  if (type === "studio-activate") self.skipWaiting()
  // Whether the page that asks runs this version already, and how many pages are open.
  if (type === "studio-version")
    event.waitUntil(
      self.clients
        .matchAll({ type: "window", includeUncontrolled: true })
        .then((pages) =>
          event.ports[0]?.postMessage({
            same: files.has(entry),
            pages: pages.length,
          })
        )
    )
})

/**
 * Keeps what another app shared (share_target in manifest.webmanifest) for the page at /share,
 * which asks where it goes (web/src/lib/shared.ts). It never leaves the device by itself. What was
 * shared before and not taken goes.
 */
async function take(request) {
  try {
    const form = await request.formData()
    await caches.delete(sharedName)
    const cache = await caches.open(sharedName)
    const shared = form.getAll("files").filter((f) => typeof f !== "string")
    for (const [i, f] of shared.entries())
      await cache.put(
        `/__shared/${i}`,
        new Response(f, {
          headers: {
            "Content-Type": f.type || "application/octet-stream",
            "X-Name": encodeURIComponent(f.name),
          },
        })
      )
    const word = (name) => String(form.get(name) ?? "")
    await cache.put(
      "/__shared/info",
      new Response(
        JSON.stringify({
          title: word("title"),
          text: word("text"),
          url: word("url"),
          files: shared.length,
          at: Date.now(),
        })
      )
    )
  } catch {
    // The page says that nothing arrived.
  }
  return Response.redirect(new URL("/share", self.location.origin), 303)
}

/** Puts this version's files in its cache, the index last: with it, the cache is whole. */
async function fill() {
  if (!SHELL.version) return
  const cache = await caches.open(cacheName)
  if (await cache.match("/")) return
  const index = await fetch("/", { cache: "no-store" })
  const body = await index.arrayBuffer()
  // Studio may have been updated since it gave this worker out.
  if ((await sha256(body)) !== SHELL.index) throw new Error("another version")
  const left = [...SHELL.files]
  const next = async () => {
    for (let path = left.pop(); path; path = left.pop()) {
      if (await cache.match(path)) continue
      // A file named by its content is the same in every version.
      const had = path.startsWith("/assets/") && (await caches.match(path))
      const response = had || (await fetch(path, { cache: "no-cache" }))
      if (!response.ok) throw new Error(`${path}: ${response.status}`)
      await cache.put(path, response)
    }
  }
  await Promise.all([next(), next(), next(), next()])
  const headers = new Headers(index.headers)
  for (const h of ["Content-Encoding", "Content-Length"]) headers.delete(h)
  await cache.put("/", new Response(body, { headers }))
}

/** Removes the other versions' files, once this one's are all there. */
async function tidy() {
  if (!SHELL.version) return
  const cache = await caches.open(cacheName)
  if (!(await cache.match("/"))) return
  for (const name of await caches.keys())
    if (name.startsWith(prefix) && name !== cacheName) await caches.delete(name)
}

/** A page of the app: from Studio, or the cached one when it fails or takes too long. */
async function page(event) {
  const network = fetch(event.request)
  event.waitUntil(
    network
      .then((r) => r.ok && fill().then(tidy))
      // Offline, or another version by now: the cache stays as it is.
      .catch(() => {})
  )
  const cached = () => caches.match("/", { cacheName })
  const late = new Promise((resolve) => setTimeout(resolve, slow))
  try {
    return (
      (await Promise.race([network, late])) ??
      (await cached()) ??
      (await network)
    )
  } catch (err) {
    const shell = await cached()
    if (shell) return shell
    throw err
  }
}

/** One of this version's files: they don't change, so the cached one will do. */
async function file(request) {
  const { pathname } = new URL(request.url)
  return (await caches.match(pathname, { cacheName })) ?? fetch(request)
}

async function sha256(body) {
  const hash = await crypto.subtle.digest("SHA-256", body)
  return [...new Uint8Array(hash)]
    .map((b) => b.toString(16).padStart(2, "0"))
    .join("")
}

self.addEventListener("notificationclick", (event) => {
  event.notification.close()
  const tag = event.notification.tag
  event.waitUntil(
    self.clients
      .matchAll({ type: "window", includeUncontrolled: true })
      .then((pages) => {
        const page = pages.find((p) => "focus" in p)
        if (!page) return self.clients.openWindow("/")
        page.postMessage({ type: "studio-notification-click", tag })
        return page.focus()
      })
  )
})
