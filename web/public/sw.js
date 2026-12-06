// Studio's service worker, registered on the remote origin only (docs/design/remote-access.md).
// It shows the page's notifications, as Chrome on Android shows none without one, and brings
// the page forward when one is tapped. It caches nothing and receives no web push: that would
// need the browser maker's push service.

self.addEventListener("install", () => self.skipWaiting())

self.addEventListener("activate", (event) =>
  event.waitUntil(self.clients.claim())
)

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
