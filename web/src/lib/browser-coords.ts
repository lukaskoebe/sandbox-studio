import type { RefObject } from "react"

/** The metadata that comes with a screencast frame, as agent-browser relays it. */
export type FrameMetadata = {
  /** The device viewport in DIP, which the whole frame shows. */
  deviceWidth: number
  deviceHeight: number
  /** DIP from the top of the frame to the top of the page, where browser top controls sit. */
  offsetTop: number
  /** Pinch zoom: DIP per CSS pixel. */
  pageScaleFactor: number
  /** How far the page is scrolled, in CSS pixels: a frame scrolled elsewhere shows other elements. */
  scrollOffsetX: number
  scrollOffsetY: number
}

/** A frame as it is painted: its pixel size and the metadata that came with it. */
export type DrawnFrame = {
  width: number
  height: number
  metadata: FrameMetadata
}

/**
 * Maps a pointer position to CSS pixels on the page, for input_mouse.
 *
 * The canvas draws the frame with object-fit: contain, so it is scaled to fit the element and
 * centred; the bars around it are not part of the page. A fraction (u, v) across the drawn frame
 * is the same fraction of the device viewport. The page starts offsetTop DIP down and is zoomed
 * by pageScaleFactor, so the CSS pixel is:
 *   x = u * deviceWidth / pageScaleFactor
 *   y = (v * deviceHeight - offsetTop) / pageScaleFactor
 * A point in the bars or above the page returns null. With `clamp`, it moves to the nearest edge
 * instead, so a drag's moves and release still reach the page when the pointer leaves the frame.
 */
export function pointerToPage(
  pointer: { x: number; y: number },
  box: { left: number; top: number; width: number; height: number },
  frame: DrawnFrame,
  clamp: boolean
): { x: number; y: number } | null {
  const { width, height, metadata: m } = frame
  const zoom = m.pageScaleFactor
  if (
    box.width <= 0 ||
    box.height <= 0 ||
    width <= 0 ||
    height <= 0 ||
    zoom <= 0
  )
    return null
  const fit = Math.min(box.width / width, box.height / height)
  const drawnWidth = width * fit
  const drawnHeight = height * fit
  const left = box.left + (box.width - drawnWidth) / 2
  const top = box.top + (box.height - drawnHeight) / 2
  const u = (pointer.x - left) / drawnWidth
  const v = (pointer.y - top) / drawnHeight
  const x = (u * m.deviceWidth) / zoom
  const y = (v * m.deviceHeight - m.offsetTop) / zoom
  const onPage = u >= 0 && u <= 1 && v >= 0 && v <= 1 && y >= 0
  if (!onPage && !clamp) return null
  const maxX = m.deviceWidth / zoom
  const maxY = (m.deviceHeight - m.offsetTop) / zoom
  return {
    x: Math.round(Math.min(Math.max(x, 0), maxX)),
    y: Math.round(Math.min(Math.max(y, 0), maxY)),
  }
}

/**
 * Maps a point in CSS pixels on the page to fractions (u, v) across and down the frame: the
 * inverse of pointerToPage, for drawing what the page reports, such as an element's box, over
 * the frame.
 */
export function pageToFrame(
  point: { x: number; y: number },
  m: FrameMetadata
): { u: number; v: number } {
  return {
    u: (point.x * m.pageScaleFactor) / m.deviceWidth,
    v: (point.y * m.pageScaleFactor + m.offsetTop) / m.deviceHeight,
  }
}

/**
 * Maps a box in CSS pixels on the page to the client rectangle the canvas draws it in, through
 * the drawn frame and the bars object-fit leaves around it: for placing Studio's own popups
 * over what the page reports, such as a drop-down list's options under the list. Null when
 * nothing is drawn yet.
 */
export function pageBoxToClient(
  rect: { x: number; y: number; width: number; height: number },
  box: { left: number; top: number; width: number; height: number },
  frame: DrawnFrame
): { left: number; top: number; width: number; height: number } | null {
  const { width, height, metadata: m } = frame
  if (
    box.width <= 0 ||
    box.height <= 0 ||
    width <= 0 ||
    height <= 0 ||
    m.deviceWidth <= 0 ||
    m.deviceHeight <= 0
  )
    return null
  const fit = Math.min(box.width / width, box.height / height)
  const drawnWidth = width * fit
  const drawnHeight = height * fit
  const left = box.left + (box.width - drawnWidth) / 2
  const top = box.top + (box.height - drawnHeight) / 2
  const a = pageToFrame({ x: rect.x, y: rect.y }, m)
  const b = pageToFrame({ x: rect.x + rect.width, y: rect.y + rect.height }, m)
  return {
    left: left + a.u * drawnWidth,
    top: top + a.v * drawnHeight,
    width: (b.u - a.u) * drawnWidth,
    height: (b.v - a.v) * drawnHeight,
  }
}

/** A box in CSS pixels on the page, as Studio's script in the page reports one. */
export type PageBox = { x: number; y: number; width: number; height: number }

/** Reads a box the page reported; a box inside a frame comes without one. */
export function parsePageBox(r: unknown): PageBox | undefined {
  if (!r || typeof r !== "object") return
  const { x, y, width, height } = r as Record<string, unknown>
  return typeof x === "number" &&
    typeof y === "number" &&
    typeof width === "number" &&
    typeof height === "number"
    ? { x, y, width, height }
    : undefined
}

/** Something a popup is placed against, as Base UI takes it: a box in client pixels. */
export type FrameAnchor = { getBoundingClientRect: () => DOMRect }

/**
 * What a popup over the live view is placed against: the box the page reported, drawn on the
 * frame, else a point as fractions across and down the canvas, such as the press that brought
 * the popup. Measured each time it is asked, so the popup follows the frame when the view moves
 * or resizes; null until the canvas is there.
 */
export function frameAnchor(
  canvas: RefObject<HTMLCanvasElement | null>,
  frame: RefObject<DrawnFrame | undefined>,
  rect: PageBox | undefined,
  at: { u: number; v: number } | undefined
): FrameAnchor | null {
  const c = canvas.current
  if (!c) return null
  const measure = () => {
    const box = c.getBoundingClientRect()
    const drawn = frame.current
    return (
      (rect && drawn && pageBoxToClient(rect, box, drawn)) ||
      (at
        ? {
            left: box.left + at.u * box.width,
            top: box.top + at.v * box.height,
            width: 0,
            height: 0,
          }
        : null)
    )
  }
  if (!measure()) return null
  return {
    getBoundingClientRect: () => {
      const r = measure() ?? { left: 0, top: 0, width: 0, height: 0 }
      return DOMRect.fromRect({
        x: r.left,
        y: r.top,
        width: r.width,
        height: r.height,
      })
    },
  }
}
