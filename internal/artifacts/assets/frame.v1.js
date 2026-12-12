/*
 * Studio adds this to every HTML artifact it serves (docs/design/studio-repository.md#artifacts).
 * It sets the look Studio's viewer asks for on <html>, and in Studio's frame hands link clicks to
 * Studio: a link to another file of the same version opens it in the viewer, any other link asks
 * the user first. The page's own click handlers run before it, and one that prevents the default
 * keeps the click. It says hello as it loads, so Studio notices a page that leaves the frame.
 * Opened as a tab of its own, links work as they always do.
 */
;(function () {
  var me = document.currentScript
  if (!me) return
  var root = document.documentElement
  var theme = me.getAttribute("data-theme")
  var style = me.getAttribute("data-style")
  if (theme) root.setAttribute("data-studio-theme", theme)
  if (style) root.setAttribute("data-studio-style", style)
  if (window.parent === window) return
  var base = me.getAttribute("data-base") || ""
  // Only Studio's page, at this very origin, gets the messages.
  var studio = location.origin
  function tell(message) {
    try {
      window.parent.postMessage(message, studio)
    } catch (e) {
      // A page without a parent to tell: nothing to do.
    }
  }
  // Studio counts a hello for each page its frame loads: a load without one is a page that
  // moved the frame to another address.
  tell({ type: "studio:hello" })
  document.addEventListener("click", function (e) {
    if (e.defaultPrevented || e.button !== 0) return
    var t = e.target
    var a = t && t.closest ? t.closest("a[href]") : null
    if (!a) return
    var href = a.getAttribute("href") || ""
    if (href.charAt(0) === "#") return
    var url
    try {
      url = new URL(a.href, location.href)
    } catch (err) {
      return
    }
    if (url.protocol === "javascript:") return
    if (url.origin === location.origin && url.pathname.indexOf(base) === 0) {
      if (url.pathname === location.pathname && url.hash) return
      e.preventDefault()
      var path = url.pathname.slice(base.length)
      try {
        path = decodeURIComponent(path)
      } catch (err) {
        // As written.
      }
      tell({ type: "studio:open-file", path: path, hash: url.hash })
      return
    }
    e.preventDefault()
    tell({ type: "studio:open-link", url: url.href })
  })
})()
