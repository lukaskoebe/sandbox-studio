import { useCallback, useEffect, useRef, useState } from "react"

/** A point of the page, in CSS pixels of its viewport. */
export type PagePoint = { x: number; y: number }

/**
 * Asks the page for the cursor it shows at a point: a CSS cursor keyword, or undefined when
 * the page didn't say this time, as when it was busy. It throws when the lookup failed.
 */
export type CursorLookup = (at: PagePoint) => Promise<string | undefined>

// The cursors Studio passes on, as the host does (internal/browser/element.go).
const pageCursors = new Set([
  "default",
  "context-menu",
  "help",
  "pointer",
  "progress",
  "wait",
  "cell",
  "crosshair",
  "text",
  "vertical-text",
  "alias",
  "copy",
  "move",
  "no-drop",
  "not-allowed",
  "grab",
  "grabbing",
  "all-scroll",
  "col-resize",
  "row-resize",
  "n-resize",
  "e-resize",
  "s-resize",
  "w-resize",
  "ne-resize",
  "nw-resize",
  "se-resize",
  "sw-resize",
  "ew-resize",
  "ns-resize",
  "nesw-resize",
  "nwse-resize",
  "zoom-in",
  "zoom-out",
])

/** The cursors all over the page, on a grid, as GET .../browser/cursors answers. */
export type CursorMap = {
  step: number
  columns: number
  scrollX: number
  scrollY: number
  names: string[]
  /** A letter per cell, row by row: A for the first of names, "." for an unknown one. */
  cells: string
}

/** Asks the page for its cursor map: undefined when it was busy. It throws when that failed. */
export type CursorMapLoad = () => Promise<CursorMap | undefined>

/** What the view draws as the mouse moves: how far its page is scrolled, and its frame. */
export type PageView = { scrollX: number; scrollY: number; frame: object }

/**
 * The cursor the map has at a point of a page scrolled as view is: what moved with the page
 * since the map was made is looked up where it was. undefined where the map doesn't say.
 */
export function cursorOnMap(
  map: CursorMap,
  at: PagePoint,
  view: PageView
): string | undefined {
  const col = Math.floor((at.x + view.scrollX - map.scrollX) / map.step)
  const row = Math.floor((at.y + view.scrollY - map.scrollY) / map.step)
  if (col < 0 || col >= map.columns) return undefined
  const cell = (r: number) =>
    r < 0
      ? undefined
      : map.names[map.cells.charCodeAt(r * map.columns + col) - 65]
  // A row a large page had no time for is as the ones around it, when they agree.
  const above = cell(row - 1)
  return cell(row) ?? (above === cell(row + 1) ? above : undefined)
}

/** At most one lookup this often while the mouse moves over what the map doesn't know. */
const cursorEvery = 120
/** On the map, the page is asked for the exact cursor once the mouse rests this long. */
const cursorRests = 80
/** The map is loaded again this long after a click, a key or a scroll, */
const mapSettles = 200
/** and this long after the last one when the page has drawn since, as the mouse moves. */
const mapFor = 3000
/** The map is older than the page when a lookup says otherwise, unless it is this new. */
const mapFresh = 500
/** Within this many pixels of a lookup's point, its answer beats the map's cell. */
const lookupHolds = 4
/** Lookups that fail this many times in a row stop, as on a guest from before them. */
const cursorFailures = 5

/**
 * Follows the cursor the page shows under the mouse, while the user drives: track() each point
 * the mouse moves to, and the view shows cursor. It comes from a map of the page's cursors at
 * once, and from the page itself once the mouse rests, or as it moves where the map doesn't
 * say. The newest point wins, and a page that can't answer keeps the cursor it had. changed()
 * says that the page may show something else now; with another page, also that the map is of
 * the one before.
 */
export function usePageCursor(
  lookup: CursorLookup | undefined,
  loadMap: CursorMapLoad | undefined,
  on: boolean
) {
  const [cursor, setCursor] = useState("default")
  const lookupRef = useRef(lookup)
  const loadMapRef = useRef(loadMap)
  const onRef = useRef(on)
  useEffect(() => {
    lookupRef.current = lookup
    loadMapRef.current = loadMap
    onRef.current = on
  })
  const state = useRef<{
    at?: PagePoint
    busy: boolean
    last: number
    failed: number
    timer?: ReturnType<typeof setTimeout>
    /** What the page last answered, and where. */
    exact?: { at: PagePoint; cursor: string }
    map?: CursorMap
    view?: PageView
    /** The frame that was drawn when the map was asked for. */
    mapFrame?: object
    /** Counts the pages: a map of an earlier one isn't used. */
    page: number
    mapBusy: boolean
    mapLast: number
    mapFailed: number
    mapTimer?: ReturnType<typeof setTimeout>
  }>({
    busy: false,
    last: 0,
    failed: 0,
    page: 0,
    mapBusy: false,
    mapLast: -Infinity,
    mapFailed: 0,
  })
  const ask = useRef(() => {})
  const load = useRef(() => {})
  useEffect(() => {
    const s = state.current
    load.current = () => {
      const get = loadMapRef.current
      if (s.mapBusy || s.mapFailed >= cursorFailures || !get || !onRef.current)
        return
      const page = s.page
      s.mapBusy = true
      s.mapFrame = s.view?.frame
      get()
        .then(
          (m) => {
            s.mapFailed = 0
            if (m && page === s.page) s.map = m
          },
          () => {
            s.mapFailed++
          }
        )
        .finally(() => {
          s.mapBusy = false
          s.mapLast = performance.now()
        })
    }
    ask.current = () => {
      const find = lookupRef.current
      if (
        s.busy ||
        s.failed >= cursorFailures ||
        !s.at ||
        !find ||
        !onRef.current
      )
        return
      const wait = s.last + cursorEvery - performance.now()
      if (wait > 0) {
        s.timer ??= setTimeout(() => {
          s.timer = undefined
          ask.current()
        }, wait)
        return
      }
      const at = s.at
      s.at = undefined
      s.busy = true
      s.last = performance.now()
      find(at)
        .then(
          (c) => {
            s.failed = 0
            // The mouse moved on meanwhile: the map said what is there, or the next one asks.
            if (!c || !pageCursors.has(c) || !onRef.current || s.at) return
            s.exact = { at, cursor: c }
            setCursor(c)
            if (
              s.map &&
              s.view &&
              s.mapFrame !== s.view.frame &&
              performance.now() - s.mapLast > mapFresh &&
              cursorOnMap(s.map, at, s.view) !== c
            )
              load.current()
          },
          () => {
            s.failed++
          }
        )
        .finally(() => {
          s.busy = false
          if (!s.timer) ask.current()
        })
    }
    return () => {
      clearTimeout(s.timer)
      clearTimeout(s.mapTimer)
      s.timer = s.mapTimer = undefined
      ask.current = load.current = () => {}
    }
  }, [])
  const track = useCallback((at: PagePoint, view: PageView) => {
    const s = state.current
    s.at = at
    s.view = view
    const held =
      s.exact &&
      Math.hypot(at.x - s.exact.at.x, at.y - s.exact.at.y) < lookupHolds
    const known = held ? s.exact?.cursor : s.map && cursorOnMap(s.map, at, view)
    if (known && pageCursors.has(known) && onRef.current) {
      setCursor(known)
      // Exactly, once the mouse rests.
      clearTimeout(s.timer)
      s.timer = setTimeout(() => {
        s.timer = undefined
        ask.current()
      }, cursorRests)
    } else ask.current()
    if (
      !s.mapTimer &&
      performance.now() - s.mapLast > mapFor &&
      (!s.map || s.mapFrame !== view.frame)
    )
      load.current()
  }, [])
  const changed = useCallback((anotherPage = false) => {
    const s = state.current
    s.exact = undefined
    if (anotherPage) {
      s.page++
      s.map = undefined
    }
    clearTimeout(s.mapTimer)
    s.mapTimer = setTimeout(() => {
      s.mapTimer = undefined
      load.current()
    }, mapSettles)
  }, [])
  /** The cursor at a point as far as is known without asking the page. */
  const peek = useCallback((at: PagePoint, view: PageView) => {
    const s = state.current
    return s.map && cursorOnMap(s.map, at, view)
  }, [])
  return { cursor: on ? cursor : undefined, track, changed, peek }
}
