import { useCallback, useEffect, useRef, useState } from "react"
import { createPortal } from "react-dom"
import { FindBar } from "@/components/find-bar"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import { errorMessage } from "@/lib/api/client"
import {
  findText,
  moreOf,
  viewFor,
  type Finding,
  type FindView,
  type Query,
} from "@/lib/find"
import { nothing, type Found } from "@/lib/find-text"
import { hasModKey, ownKeys } from "@/lib/keys"

/** How long an answer may take before the bar says it is looking, in ms. */
const patience = 300

type Open = {
  el: HTMLElement
  view: FindView
  finding: Finding
  /** Where the keys were, to give them back. */
  from: Element | null
}

/**
 * Ctrl+F (⌘F on a Mac) in every view: the desktop app has no find of its own, and a browser's
 * finds neither what a long diff hasn't drawn nor what the agents' browser shows. The bar sits in
 * the corner of the view that has the keys, or was clicked last. Pressed again in the bar, the
 * keys go to the browser's own find.
 */
export function FindHost() {
  const [open, setOpen] = useState<Open>()
  const [query, setQuery] = useState<Query>({ text: "", matchCase: false })
  const [found, setFound] = useState<Found>(nothing)
  const [status, setStatus] = useState<string>()
  const [loading, setLoading] = useState(false)
  const [place, setPlace] = useState<{
    top: number
    right: number
    width: number
  }>()
  const input = useRef<HTMLInputElement>(null)
  const clicked = useRef<Element>(undefined)
  const asked = useRef(0)
  const now = useRef<Open>(undefined)

  /** Shows what a find comes to, unless another was asked meanwhile. */
  const run = useCallback((ask: () => Found | Promise<Found>) => {
    const nth = ++asked.current
    const answer = ask()
    if (!(answer instanceof Promise)) {
      setStatus(undefined)
      setFound(answer)
      return
    }
    const slow = setTimeout(() => {
      if (nth === asked.current) setStatus("Looking…")
    }, patience)
    answer
      .then(
        (f) => {
          if (nth !== asked.current) return
          setStatus(undefined)
          setFound(f)
        },
        (err: unknown) => {
          if (nth !== asked.current) return
          setStatus(errorMessage(err))
          setFound(nothing)
        }
      )
      .finally(() => clearTimeout(slow))
  }, [])

  const close = useCallback((focus = true) => {
    const was = now.current
    if (!was) return
    now.current = undefined
    asked.current++
    was.finding.end()
    setOpen(undefined)
    setPlace(undefined)
    setStatus(undefined)
    setFound(nothing)
    if (focus && was.from instanceof HTMLElement && was.from.isConnected)
      was.from.focus({ preventScroll: true })
  }, [])

  const begin = useRef<(from: Element | null | undefined) => boolean>(undefined)
  begin.current = (from) => {
    let to = viewFor(from)
    if (to && "open" in to.view) {
      if (to.view.open()) {
        close(false)
        return true
      }
      to = { el: to.el, view: findText("Find in Files") }
    }
    if (!to) {
      const main = document.querySelector("main")
      if (!main) return false
      to = { el: main, view: findText("Find on this page") }
    }
    const { el, view } = to
    if ("open" in view) return false
    if (now.current?.el !== el) {
      const active = document.activeElement
      close(false)
      const next: Open = {
        el,
        view,
        finding: view.start(el, setFound),
        from: active === document.body ? null : active,
      }
      now.current = next
      setOpen(next)
      if (query.text) run(() => next.finding.look(query))
    }
    requestAnimationFrame(() => input.current?.select())
    return true
  }

  useEffect(() => {
    const onDown = (e: PointerEvent) => {
      const t = e.target
      if (t instanceof Element && !t.closest("[data-find-bar]"))
        clicked.current = t
    }
    const onKey = (e: KeyboardEvent) => {
      if (e.defaultPrevented || !hasModKey(e) || e.key.toLowerCase() !== "f")
        return
      const t = e.target instanceof Element ? e.target : null
      // A terminal, a page the user drives and a dialog have the keys to themselves; in the bar
      // they are for the browser's own find.
      if (
        ownKeys(t) ||
        t?.closest("[role='dialog'], [role='alertdialog'], [role='search']")
      )
        return
      const last = clicked.current?.isConnected ? clicked.current : undefined
      if (begin.current?.(t && t !== document.body ? t : last))
        e.preventDefault()
    }
    const onAsk = (e: Event) => {
      begin.current?.((e as CustomEvent<Element | null>).detail)
      // A menu that asked gives the keys back to its button as it closes.
      setTimeout(() => input.current?.select(), 200)
    }
    window.addEventListener("pointerdown", onDown, true)
    window.addEventListener("keydown", onKey)
    window.addEventListener("studio-find", onAsk)
    return () => {
      window.removeEventListener("pointerdown", onDown, true)
      window.removeEventListener("keydown", onKey)
      window.removeEventListener("studio-find", onAsk)
      now.current?.finding.end()
    }
  }, [])

  // In the view's corner, and gone with the view: behind another tab, or left for another page.
  useEffect(() => {
    if (!open) return
    const put = () => {
      const r = open.el.getBoundingClientRect()
      if (!open.el.isConnected || !r.width || !r.height) return close(false)
      setPlace({
        top: Math.max(r.top, 0) + 8,
        right: Math.max(window.innerWidth - r.right, 0) + 12,
        width: Math.min(r.width, window.innerWidth) - 24,
      })
    }
    put()
    const watch = new ResizeObserver(put)
    watch.observe(open.el)
    window.addEventListener("resize", put)
    return () => {
      watch.disconnect()
      window.removeEventListener("resize", put)
    }
  }, [open, close])

  if (!open || !place) return null
  const more = moreOf(open.el)
  const loadMore = async () => {
    setLoading(true)
    try {
      // Until all of it is there, or the bar is closed.
      for (let i = 0; i < 200 && now.current === open; i++) {
        const next = moreOf(open.el)
        if (!next) break
        await next.load()
        await new Promise((done) => requestAnimationFrame(done))
      }
      if (now.current === open && query.text)
        run(() => open.finding.look(query))
    } catch (err) {
      setStatus(errorMessage(err))
    } finally {
      setLoading(false)
    }
  }
  return createPortal(
    <div
      data-find-bar
      style={{ top: place.top, right: place.right, maxWidth: place.width }}
      className="fixed z-40 w-96 border bg-popover p-1.5 text-popover-foreground shadow-md"
    >
      <FindBar
        input={input}
        label={open.view.label}
        query={query}
        found={found}
        status={status}
        most={open.view.most}
        onQuery={(q) => {
          setQuery(q)
          run(() => open.finding.look(q))
        }}
        onStep={(by) => run(() => open.finding.step(by))}
        onClose={() => close()}
      >
        {more && (
          <p className="flex min-w-0 items-center gap-2 pl-1 text-caption text-muted-foreground">
            <span className="min-w-0 flex-1 truncate">{more.label}</span>
            <Button
              variant="outline"
              size="xs"
              disabled={loading}
              onClick={() => void loadMore()}
            >
              {loading && <Spinner />}
              Search them too
            </Button>
          </p>
        )}
      </FindBar>
    </div>,
    document.body
  )
}
