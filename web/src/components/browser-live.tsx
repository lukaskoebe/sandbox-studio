import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type ReactNode,
  type RefObject,
} from "react"
import { GlobeSimpleIcon } from "@phosphor-icons/react"
import {
  DropOverlay,
  FileRequestCard,
  filesLabel,
  type FileRequest,
  type FilesState,
} from "@/components/browser-files"
import { PasteWarning, pasteAllowed } from "@/components/browser-paste"
import {
  ComputerFilesDialog,
  type ComputerPick,
} from "@/components/browser-computer-files"
import {
  PageListMenu,
  parsePageList,
  type PageList,
} from "@/components/browser-select"
import {
  PointerArrow,
  Trackpad,
  TouchModeSwitch,
  useGestures,
} from "@/components/browser-touch"
import { cn } from "@/lib/utils"
import {
  frameAnchor,
  pageToFrame,
  parsePageBox,
  pointerToPage,
  type DrawnFrame,
  type FrameAnchor,
  type FrameMetadata,
} from "@/lib/browser-coords"
import type { HeldFrame, NoteSpot } from "@/lib/browser-notes"
import { useFitPage, type PageSize } from "@/lib/browser-fit"
import { PasswordCapture, type TypedPassword } from "@/lib/browser-logins"
import {
  usePageCursor,
  type CursorLookup,
  type CursorMapLoad,
} from "@/lib/page-cursor"
import {
  keepOver,
  noZoom,
  zoomView,
  type GestureActions,
  type Point,
  type ViewZoom,
} from "@/lib/touch-gestures"
import { useTouchMode } from "@/lib/touch-mode"
import { openFind } from "@/lib/find"
import { hasModKey } from "@/lib/keys"
import { isNotch, WheelGlide, type WheelDelta } from "@/lib/wheel"

// Chrome accepts CDP char text one Unicode code point at a time.
const mobileInputSentinel = "\u200b"

function splitKeyboardText(text: string) {
  return Array.from(text)
}

/** A short buzz that a finger picked something up, on a phone that has one (not an iPhone). */
const buzz = () => {
  if ("vibrate" in navigator) navigator.vibrate(12)
}

/** A magnified view, and the frame's size on the screen before it was. */
type Zoomed = { view: ViewZoom; size: { width: number; height: number } }

/** The view moved the least that a point of the frame (u, v) shows, a thumb's width from the edge. */
function showAt(
  { view, size }: Zoomed,
  u: number,
  v: number,
  box: { width: number; height: number }
): ViewZoom {
  const margin = 24
  const into = (shift: number, at: number, room: number) =>
    shift + at < margin
      ? margin - at
      : shift + at > room - margin
        ? room - margin - at
        : shift
  return keepOver(
    {
      zoom: view.zoom,
      x: into(view.x, u * size.width * view.zoom, box.width),
      y: into(view.y, v * size.height * view.zoom, box.height),
    },
    size,
    box
  )
}

/** Whether a wheel event is a notch to glide over: not with Ctrl, which zooms the page. */
function smoothWheel(e: WheelEvent) {
  return (
    !e.ctrlKey &&
    isNotch(e) &&
    !window.matchMedia("(prefers-reduced-motion: reduce)").matches
  )
}

/** Matches a phone or a tablet, which shows the keys under the frame without the toggle. */
export const touchDevice = "(pointer: coarse) and (hover: none)"

const mobileKeys = [
  { label: "Esc", key: "Escape", code: "Escape", vk: 27 },
  { label: "Tab", key: "Tab", code: "Tab", vk: 9 },
  { label: "←", key: "ArrowLeft", code: "ArrowLeft", vk: 37 },
  { label: "↑", key: "ArrowUp", code: "ArrowUp", vk: 38 },
  { label: "↓", key: "ArrowDown", code: "ArrowDown", vk: 40 },
  { label: "→", key: "ArrowRight", code: "ArrowRight", vk: 39 },
  { label: "⌫", key: "Backspace", code: "Backspace", vk: 8 },
  { label: "↵", key: "Enter", code: "Enter", vk: 13 },
] as const

const specialMobileKeys = new Set([
  "Backspace",
  "Delete",
  "Enter",
  "Tab",
  "Escape",
  "ArrowLeft",
  "ArrowRight",
  "ArrowUp",
  "ArrowDown",
  "Home",
  "End",
  "PageUp",
  "PageDown",
  "Insert",
])
const modifierKeys = new Set(["Control", "Alt", "Shift", "Meta"])

/**
 * Decodes a frame, a base64 JPEG, off the page's thread: drawing an image element decodes it on
 * that thread, which for a large frame takes longer than the screen has for one.
 */
async function decodeFrame(
  data: string
): Promise<ImageBitmap | HTMLImageElement> {
  if (typeof createImageBitmap === "function") {
    try {
      const text = atob(data)
      const bytes = new Uint8Array(text.length)
      for (let i = 0; i < text.length; i++) bytes[i] = text.charCodeAt(i)
      return await createImageBitmap(new Blob([bytes], { type: "image/jpeg" }))
    } catch {
      // The image element below has the last word on it.
    }
  }
  const img = new Image()
  img.src = `data:image/jpeg;base64,${data}`
  await img.decode()
  return img
}

/** Frees a decoded frame, which the garbage collector would come to late. */
function letGo(img: ImageBitmap | HTMLImageElement) {
  if ("close" in img) img.close()
}

/**
 * The live view of a teammate's browser: agent-browser's screencast, relayed by Studio over
 * a WebSocket, drawn on a canvas. Each frame is {"type":"frame","data":<base64 JPEG>,
 * "metadata":{deviceWidth,deviceHeight,...}}. While `driving`, mouse and keyboard events go
 * back as input_mouse and input_keyboard messages; Studio drops them otherwise.
 */
function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value)
}

// The frame's metadata, with the frame's own size and no offset or zoom where it is missing.
// The height comes from the frame's shape, not the metadata: agent-browser 0.39 reports the
// window size it launched Chromium with (1280x720), while new headless Chromium takes the
// height of its own UI off the window, so the page and its frames are 1280x577. A frame is
// the page scaled evenly, so its width and shape give the page's height in DIP.
function frameMetadata(
  value: unknown,
  width: number,
  height: number
): FrameMetadata {
  const m = isRecord(value) ? value : {}
  const field = (v: unknown, fallback: number, positive = false) =>
    typeof v === "number" && Number.isFinite(v) && (!positive || v > 0)
      ? v
      : fallback
  const deviceWidth = field(m.deviceWidth, width, true)
  return {
    deviceWidth,
    deviceHeight: (deviceWidth * height) / width,
    offsetTop: field(m.offsetTop, 0),
    pageScaleFactor: field(m.pageScaleFactor, 1, true),
    scrollOffsetX: field(m.scrollOffsetX, 0),
    scrollOffsetY: field(m.scrollOffsetY, 0),
  }
}

// Wheel deltas arrive in pixels, lines (16 px each) or pages (one viewport height).
function wheelPixels(delta: number, mode: number) {
  if (mode === WheelEvent.DOM_DELTA_LINE) return delta * 16
  if (mode === WheelEvent.DOM_DELTA_PAGE) return delta * window.innerHeight
  return delta
}

export function BrowserLive({
  url,
  name = "The teammate",
  driving,
  inputEnabled = true,
  pageURL,
  onPageURL,
  frozen = false,
  restore,
  onNote,
  overlay,
  canvasRef,
  controlsOpen = false,
  onControlsOpen,
  fitRoom,
  onFit,
  passwordField,
  onPassword,
  onPasswordField,
  cursorAt,
  cursorMap,
  onFiles,
  computerFiles,
  className,
}: {
  url: string
  /** The teammate whose browser it is, for the warning before a paste. */
  name?: string
  driving: boolean
  inputEnabled?: boolean
  pageURL?: string
  onPageURL?: (url: string) => void
  /** Holds the frame on the canvas, and the input, while the user takes notes on it. */
  frozen?: boolean
  /**
   * The frame the notes are on, to show again when the view mounts frozen, as after Studio
   * showed another tab: the notes stay on what they were made on, not on the page as it is now.
   */
  restore?: HeldFrame
  /** A right-click on the frame: it pins a note there instead of reaching the page. */
  onNote?: (spot: NoteSpot) => void
  /** Drawn over the frame, in a box of the frame's size: the notes' markers. */
  overlay?: ReactNode
  /** Is given the canvas, for a screenshot of the frame it shows. */
  canvasRef?: RefObject<HTMLCanvasElement | null>
  /**
   * Shows the keys the page can't get from a keyboard under the frame, on a computer: a phone
   * or a tablet, whose touch screen is its pointer, always has them. Their toggle is the
   * window's.
   */
  controlsOpen?: boolean
  /** Closes them when the wheel goes or the view disconnects. */
  onControlsOpen?: (open: boolean) => void
  /**
   * The room the view has, to fit the page to: given it, the view asks onFit for a page of its
   * size, less the controls under the frame, so the page shows at one pixel to one.
   */
  fitRoom?: HTMLElement | null
  onFit?: (size: PageSize) => Promise<number | undefined>
  /** Whether the page has a password field at a point, in CSS pixels of its viewport. */
  passwordField?: (at: { x: number; y: number }) => Promise<boolean>
  /**
   * A password the user typed or pasted into a field of the page, once the field is left: the
   * window offers to save it. It stays on this computer until then.
   */
  onPassword?: (typed: TypedPassword) => void
  /**
   * The user, driving, put the focus on a password field of the page: the field's place on
   * the frame, or the press's, for the note on what the teammate sees of it.
   */
  onPasswordField?: (anchor: FrameAnchor) => void
  /** The cursor the page shows at a point, which the frame shows while the user drives. */
  cursorAt?: CursorLookup
  /** Those all over the page, so that the frame shows them without asking at every move. */
  cursorMap?: CursorMapLoad
  /**
   * Puts files of the user's into the browser's VM and returns their paths there, for the page
   * that asks for files or that they are dropped on. Without it the page gets no files.
   */
  onFiles?: (files: File[]) => Promise<string[]>
  /** Files of the environment's computers for the page, copied to the browser's VM: the
   * computer to start on, and the copy, which returns their paths there. */
  computerFiles?: {
    env: string
    teammate: string
    computer?: string
    give: (pick: ComputerPick) => Promise<string[]>
  }
  className?: string
}) {
  const canvas = useRef<HTMLCanvasElement>(null)
  const mobileInput = useRef<HTMLTextAreaElement>(null)
  const mobileBeforeInputHandler = useRef<((event: InputEvent) => void) | null>(
    null
  )
  const socket = useRef<WebSocket | null>(null)
  const activeSocketURL = useRef<string | undefined>(undefined)
  // The frame on the canvas, with its own metadata: clicks map through it, not a newer frame's.
  const drawnFrame = useRef<DrawnFrame | undefined>(undefined)
  // The page the drawn frame shows, for a note on it: the address can move on while frozen.
  const drawnPageURL = useRef<string | undefined>(undefined)
  // The button a press holds: a move while it is held is a drag, and its release names it.
  const heldButton = useRef<string | undefined>(undefined)
  const onPageURLRef = useRef(onPageURL)
  const onControlsOpenRef = useRef(onControlsOpen)
  const activePageURLRef = useRef(pageURL)
  const composing = useRef(false)
  const compositionEcho = useRef("")
  const compositionEchoTimer = useRef<
    ReturnType<typeof setTimeout> | undefined
  >(undefined)
  const handledKeyUps = useRef(new Set<string>())
  const pendingDeletionKeydown = useRef(false)
  const pendingDeletionInput = useRef(0)
  const deletionKeydownTimer = useRef<
    ReturnType<typeof setTimeout> | undefined
  >(undefined)
  const deletionInputTimer = useRef<ReturnType<typeof setTimeout> | undefined>(
    undefined
  )
  const pendingEnterKeydown = useRef(false)
  const pendingEnterInput = useRef(0)
  const enterKeydownTimer = useRef<ReturnType<typeof setTimeout> | undefined>(
    undefined
  )
  const enterInputTimer = useRef<ReturnType<typeof setTimeout> | undefined>(
    undefined
  )
  const controlLatched = useRef(false)
  const capture = useRef(new PasswordCapture())
  const passwordFieldRef = useRef(passwordField)
  const onPasswordRef = useRef(onPassword)
  const onPasswordFieldRef = useRef(onPasswordField)
  useEffect(() => {
    passwordFieldRef.current = passwordField
    onPasswordRef.current = onPassword
    onPasswordFieldRef.current = onPasswordField
  })
  const typed = (p: TypedPassword | undefined) => {
    if (p) onPasswordRef.current?.(p)
  }
  const [state, setState] = useState<"connecting" | "live" | "closed">(
    "connecting"
  )
  const [notice, setNotice] = useState("")
  const [activePageURL, setActivePageURL] = useState(pageURL)
  const [renderedPageURL, setRenderedPageURL] = useState<string>()
  const [hasRenderedFrame, setHasRenderedFrame] = useState(false)
  const [keyboardShown, setKeyboardShown] = useState(false)
  const [controlPressed, setControlPressed] = useState(false)
  const [automaticKeyboardControls, setAutomaticKeyboardControls] =
    useState(false)
  // The height of the controls under the frame, which wrap on a narrow window.
  const [controlsHeight, setControlsHeight] = useState(0)
  // The page's size in CSS pixels, from the frames, and their device pixels per CSS pixel.
  const [frameSize, setFrameSize] = useState<PageSize | undefined>(() =>
    frozen && restore
      ? {
          width: restore.view.deviceWidth,
          height: Math.round(restore.view.deviceHeight),
          scale: restore.image.width / restore.view.deviceWidth,
        }
      : undefined
  )
  const canDrive = driving && inputEnabled && !frozen
  // What a finger does in the page on a touch screen, the trackpad's pointer on the page, and
  // the view as two fingers magnified it, with the frame's size before they did.
  const [touchMode, setTouchMode] = useTouchMode()
  const pointerMode = automaticKeyboardControls && touchMode === "pointer"
  const [pointer, setPointer] = useState<Point>()
  // As it is now: more than one move can come before the next render.
  const pointerNow = useRef<Point>(undefined)
  const [zoomed, setZoomed] = useState<Zoomed>()
  const [zoomedFrame, setZoomedFrame] = useState(frameSize)
  // A page of another size starts unmagnified.
  if (
    zoomedFrame?.width !== frameSize?.width ||
    zoomedFrame?.height !== frameSize?.height
  ) {
    setZoomedFrame(frameSize)
    setZoomed(undefined)
  }
  const arrow =
    pointer && frameSize
      ? { u: pointer.x / frameSize.width, v: pointer.y / frameSize.height }
      : { u: 0.5, v: 0.5 }
  const frameBox = useRef<HTMLDivElement>(null)
  const glide = useRef<number>(undefined)
  const touchHeld = useRef(false)
  // The page's request for files, files on their way to it, and files dragged over the frame.
  const [fileRequest, setFileRequest] = useState<FileRequest>()
  // The request a computer's files answer, while their dialog is open instead of its card.
  const [fromComputer, setFromComputer] = useState<FileRequest>()
  // The page's drop-down list, opened while the user drives, and where the last press was.
  const [pageList, setPageList] = useState<PageList>()
  const lastPress = useRef<PageList["at"]>(undefined)
  // Handed back or frozen, the list is gone: the page no longer waits on the view for it.
  if (pageList && !canDrive) setPageList(undefined)
  const [files, setFiles] = useState<FilesState>()
  const [dragging, setDragging] = useState(false)
  // What the files on their way are called, for Studio's answer.
  const givingLabel = useRef("the files")
  useEffect(() => {
    if (files?.state !== "given") return
    const t = setTimeout(() => setFiles(undefined), 4000)
    return () => clearTimeout(t)
  }, [files])
  // A wheel over the page scrolls the page in the VM, not this one. React's wheel listener
  // is passive and can't keep the event from scrolling the view around it; on a Mac that
  // view, which can't scroll, bounces with every turn of the wheel, and a sideways swipe
  // would go back in its history.
  useEffect(() => {
    const el = canvas.current
    if (!el || !canDrive) return
    const keep = (e: WheelEvent) => e.preventDefault()
    el.addEventListener("wheel", keep, { passive: false })
    return () => el.removeEventListener("wheel", keep)
  }, [canDrive])
  // The cursor the page shows under the mouse, as it moves, scrolls and clicks.
  const pageCursor = usePageCursor(
    cursorAt,
    cursorMap,
    canDrive && state === "live"
  )
  const lastMouse = useRef<{ x: number; y: number } | undefined>(undefined)
  const trackPageCursor = pageCursor.track
  const peekCursor = pageCursor.peek
  const pageChanged = pageCursor.changed
  const trackCursor = useCallback(
    (at: { x: number; y: number }) => {
      const frame = drawnFrame.current
      if (!frame) return
      const { scrollOffsetX, scrollOffsetY } = frame.metadata
      trackPageCursor(at, {
        scrollX: scrollOffsetX,
        scrollY: scrollOffsetY,
        frame,
      })
    },
    [trackPageCursor]
  )
  useEffect(() => {
    // A new page has its own cursor under a mouse that rests.
    pageChanged(true)
    if (lastMouse.current) trackCursor(lastMouse.current)
  }, [activePageURL, trackCursor, pageChanged])
  // Notes hold the frame they were made on, so the page keeps its size while there are any.
  useFitPage({
    room: fitRoom,
    reserved: controlsHeight,
    frame: frameSize,
    // A phone's keyboard takes half the room for a while: the page keeps its size.
    enabled:
      !!fitRoom &&
      !!onFit &&
      state === "live" &&
      !frozen &&
      !(automaticKeyboardControls && keyboardShown),
    onFit: (size) => onFit?.(size) ?? Promise.resolve(undefined),
  })
  // While frozen, frames are still acknowledged, so the screencast keeps coming, but not
  // painted: the notes stay on the frame they were made on. The newest one waits here and is
  // painted when the view thaws, as a page that stopped changing sends no more frames.
  const frozenRef = useRef(frozen)
  const heldFrame = useRef<
    { image: ImageBitmap | HTMLImageElement; paint: () => void } | undefined
  >(undefined)
  // The page the held frame shows, and where it is scrolled to.
  const heldView = useRef<
    { url?: string; metadata: FrameMetadata } | undefined
  >(undefined)
  // Mounted frozen, the view shows the frame the notes are on again until it thaws; the
  // page's frames wait behind it, as they do while frozen.
  const restored = useRef(false)
  useLayoutEffect(() => {
    if (restored.current) return
    restored.current = true
    const c = canvas.current
    const context = c?.getContext("2d")
    if (!frozen || !restore || !c || !context) return
    const { image, view } = restore
    c.width = image.width
    c.height = image.height
    c.style.setProperty("--aspect", String(image.width / image.height))
    context.drawImage(image, 0, 0)
    drawnFrame.current = {
      width: image.width,
      height: image.height,
      metadata: view,
    }
    drawnPageURL.current = restore.url
  }, [frozen, restore])
  useLayoutEffect(() => {
    frozenRef.current = frozen
    if (frozen) return
    const held = heldFrame.current
    heldFrame.current = undefined
    heldView.current = undefined
    held?.paint()
  }, [frozen])
  const measureControls = useCallback((el: HTMLDivElement | null) => {
    if (!el) return
    const observer = new ResizeObserver(() =>
      setControlsHeight(el.getBoundingClientRect().height)
    )
    observer.observe(el)
    return () => {
      observer.disconnect()
      setControlsHeight(0)
    }
  }, [])

  const primeMobileInput = (input: HTMLTextAreaElement | null) => {
    if (!input) return
    input.value = canDrive && state === "live" ? mobileInputSentinel : ""
    input.setSelectionRange(input.value.length, input.value.length)
  }

  const scheduleDeletionKeydownReset = () => {
    if (deletionKeydownTimer.current) clearTimeout(deletionKeydownTimer.current)
    deletionKeydownTimer.current = setTimeout(() => {
      pendingDeletionKeydown.current = false
      deletionKeydownTimer.current = undefined
    }, 50)
  }

  const scheduleDeletionInputReset = () => {
    if (deletionInputTimer.current) clearTimeout(deletionInputTimer.current)
    deletionInputTimer.current = setTimeout(() => {
      pendingDeletionInput.current = 0
      deletionInputTimer.current = undefined
    }, 250)
  }

  const scheduleEnterKeydownReset = () => {
    if (enterKeydownTimer.current) clearTimeout(enterKeydownTimer.current)
    enterKeydownTimer.current = setTimeout(() => {
      pendingEnterKeydown.current = false
      enterKeydownTimer.current = undefined
    }, 50)
  }

  const scheduleEnterInputReset = () => {
    if (enterInputTimer.current) clearTimeout(enterInputTimer.current)
    enterInputTimer.current = setTimeout(() => {
      pendingEnterInput.current = 0
      enterInputTimer.current = undefined
    }, 250)
  }

  const clearMobileBuffer = useCallback(() => {
    if (compositionEchoTimer.current) clearTimeout(compositionEchoTimer.current)
    if (deletionKeydownTimer.current) clearTimeout(deletionKeydownTimer.current)
    if (deletionInputTimer.current) clearTimeout(deletionInputTimer.current)
    if (enterKeydownTimer.current) clearTimeout(enterKeydownTimer.current)
    if (enterInputTimer.current) clearTimeout(enterInputTimer.current)
    compositionEchoTimer.current = undefined
    deletionKeydownTimer.current = undefined
    deletionInputTimer.current = undefined
    enterKeydownTimer.current = undefined
    enterInputTimer.current = undefined
    compositionEcho.current = ""
    composing.current = false
    handledKeyUps.current.clear()
    pendingDeletionKeydown.current = false
    pendingDeletionInput.current = 0
    pendingEnterKeydown.current = false
    pendingEnterInput.current = 0
    if (mobileInput.current) mobileInput.current.value = ""
  }, [])

  useEffect(() => {
    onPageURLRef.current = onPageURL
  }, [onPageURL])

  useEffect(() => {
    onControlsOpenRef.current = onControlsOpen
  }, [onControlsOpen])

  useEffect(() => {
    if (pageURL === activePageURLRef.current) return
    activePageURLRef.current = pageURL
    setActivePageURL(pageURL)
    setRenderedPageURL(undefined)
  }, [pageURL])

  useEffect(() => {
    // A phone or a tablet: its touch screen is its pointer, and nothing hovers. A narrow window
    // or a laptop with a touch screen has a keyboard, so the keys stay behind the toggle there.
    const query = window.matchMedia(touchDevice)
    const update = () => setAutomaticKeyboardControls(query.matches)
    update()
    query.addEventListener("change", update)
    return () => query.removeEventListener("change", update)
  }, [])

  useEffect(() => {
    let stopped = false
    let retry: ReturnType<typeof setTimeout> | undefined
    let activeSocket: WebSocket | null = null
    const updatePageURL = (value: unknown) => {
      if (
        typeof value !== "string" ||
        value.length === 0 ||
        value === activePageURLRef.current
      )
        return
      activePageURLRef.current = value
      setActivePageURL(value)
      setRenderedPageURL(undefined)
      onPageURLRef.current?.(value)
    }
    const connect = () => {
      if (stopped) return
      let frameSerial = 0
      let paintedFrameSerial = 0
      let heldSerial = 0
      let decoding = 0
      const ws = new WebSocket(url.replace(/^http/, "ws"))
      activeSocket = ws
      socket.current = ws
      activeSocketURL.current = url
      setState("connecting")
      setNotice("")
      setRenderedPageURL(undefined)
      setHasRenderedFrame(false)
      // A frozen view keeps its frame through a reconnect: the canvas still shows it.
      if (!frozenRef.current) drawnFrame.current = undefined
      const isCurrent = () =>
        !stopped && activeSocket === ws && socket.current === ws
      ws.onopen = () => {
        if (!isCurrent()) return
        // One frame on the way: agent-browser sends the next only once this view acks the last, so
        // frames never queue on the channel and a frame shows the page as it is now, at as many
        // frames a second as the channel carries, up to 60.
        ws.send(JSON.stringify({ type: "config", maxFps: 60, pacing: "ack" }))
      }
      ws.onmessage = (ev) => {
        if (!isCurrent()) return
        if (typeof ev.data !== "string") return
        let parsed: unknown
        try {
          parsed = JSON.parse(ev.data)
        } catch {
          return
        }
        if (!isRecord(parsed) || typeof parsed.type !== "string") return
        const type = parsed.type
        if (type === "studio_select") {
          setPageList(parsePageList(parsed, lastPress.current))
          return
        }
        if (type === "studio_password_field") {
          // Studio sends it only while the user drives; a field focused by Tab or by the
          // page has no press, and the note goes to the frame's top.
          const anchor = frameAnchor(
            canvas,
            drawnFrame,
            parsePageBox(parsed.rect),
            lastPress.current ?? { u: 0.5, v: 0 }
          )
          if (anchor) onPasswordFieldRef.current?.(anchor)
          return
        }
        if (type === "studio_file_chooser") {
          setFiles(undefined)
          setFileRequest({
            id: typeof parsed.id === "string" ? parsed.id : undefined,
            multiple: parsed.multiple === true,
          })
          return
        }
        if (type === "studio_files") {
          // A cancelled request is answered with no files: nothing to say.
          const given = parsed.given === 0 ? undefined : givingLabel.current
          setFiles(
            given === undefined
              ? undefined
              : parsed.ok === true
                ? {
                    state: "given",
                    text: `${parsed.dropped === true ? "Dropped" : "Gave the page"} ${given}`,
                  }
                : {
                    state: "failed",
                    text:
                      typeof parsed.error === "string"
                        ? parsed.error
                        : "The page didn't get the files",
                  }
          )
          return
        }
        if (type === "url") {
          updatePageURL(parsed.url)
          return
        }
        if (type === "tabs") {
          const tabs = parsed.tabs
          if (!Array.isArray(tabs)) return
          const activeTab = tabs.find(
            (tab) => isRecord(tab) && tab.active === true
          )
          if (isRecord(activeTab)) updatePageURL(activeTab.url)
          return
        }
        const data = parsed.data
        if (type !== "frame" || typeof data !== "string" || !data) return
        const frameNumber = ++frameSerial
        const framePageURL = activePageURLRef.current
        const seq = parsed.seq
        // Acked on arrival, so that the next frame is on its way while this one is decoded, unless
        // the one before still is: a device that decodes slowly gets as many as it can show.
        const ack = () => {
          if (typeof seq === "number" && isCurrent())
            ws.send(JSON.stringify({ type: "ack", seq }))
        }
        const early = decoding === 0
        decoding++
        if (early) ack()
        // The metadata is applied when this frame is painted, not when it arrives.
        const metadataValue = parsed.metadata
        const show = (img: ImageBitmap | HTMLImageElement) => {
          if (!isCurrent() || frameNumber < paintedFrameSerial) return
          const c = canvas.current
          if (!c) return
          if (c.width !== img.width || c.height !== img.height) {
            c.width = img.width
            c.height = img.height
            c.style.setProperty("--aspect", String(img.width / img.height))
          }
          const metadata = frameMetadata(metadataValue, img.width, img.height)
          const page = {
            width: metadata.deviceWidth,
            height: Math.round(metadata.deviceHeight),
            scale: img.width / metadata.deviceWidth,
          }
          setFrameSize((size) =>
            size?.width === page.width &&
            size.height === page.height &&
            size.scale === page.scale
              ? size
              : page
          )
          const context = c.getContext("2d")
          if (!context) return
          context.drawImage(img, 0, 0)
          paintedFrameSerial = frameNumber
          drawnPageURL.current = framePageURL
          drawnFrame.current = {
            width: img.width,
            height: img.height,
            metadata,
          }
          setRenderedPageURL(framePageURL)
          setHasRenderedFrame(true)
          setState("live")
        }
        const decoded = (img: ImageBitmap | HTMLImageElement | undefined) => {
          decoding--
          if (!early) ack()
          if (!img) return
          const paint = () => {
            show(img)
            letGo(img)
          }
          if (!frozenRef.current || !drawnFrame.current) return paint()
          // An older frame that is decoded later doesn't take the place of a newer one.
          if (frameNumber < heldSerial) return letGo(img)
          heldSerial = frameNumber
          if (heldFrame.current) letGo(heldFrame.current.image)
          heldFrame.current = { image: img, paint }
          heldView.current = {
            url: framePageURL,
            metadata: frameMetadata(metadataValue, img.width, img.height),
          }
          if (isCurrent()) setState("live")
        }
        void decodeFrame(data).then(decoded, () => decoded(undefined))
      }
      ws.onclose = (ev) => {
        if (!isCurrent()) return
        activeSocket = null
        socket.current = null
        activeSocketURL.current = undefined
        clearMobileBuffer()
        mobileInput.current?.blur()
        controlLatched.current = false
        heldButton.current = undefined
        setKeyboardShown(false)
        setControlPressed(false)
        onControlsOpenRef.current?.(false)
        setFileRequest(undefined)
        setFromComputer(undefined)
        setPageList(undefined)
        setState("closed")
        setNotice(ev.reason || "The live view disconnected")
        if (!stopped) retry = setTimeout(connect, 3000)
      }
    }
    connect()
    return () => {
      stopped = true
      clearTimeout(retry)
      clearMobileBuffer()
      mobileInput.current?.blur()
      controlLatched.current = false
      heldButton.current = undefined
      const ws = activeSocket
      activeSocket = null
      if (socket.current === ws) {
        socket.current = null
        activeSocketURL.current = undefined
      }
      ws?.close()
    }
  }, [url, clearMobileBuffer])

  useEffect(() => {
    if (canDrive && state === "live") return
    clearMobileBuffer()
    mobileInput.current?.blur()
    controlLatched.current = false
    heldButton.current = undefined
    setKeyboardShown(false)
    setControlPressed(false)
    onControlsOpenRef.current?.(false)
  }, [canDrive, state, clearMobileBuffer])

  // Closing the controls hides the phone keyboard they opened.
  useEffect(() => {
    if (controlsOpen || automaticKeyboardControls) return
    clearMobileBuffer()
    mobileInput.current?.blur()
    setKeyboardShown(false)
  }, [controlsOpen, automaticKeyboardControls, clearMobileBuffer])

  const sendNow = (msg: object) => {
    const ws = socket.current
    if (
      !canDrive ||
      activeSocketURL.current !== url ||
      ws?.readyState !== WebSocket.OPEN
    )
      return false
    ws.send(JSON.stringify(msg))
    return true
  }
  // Moves and wheel turns go out at once, and those that follow at most once an animation frame:
  // the newest move, and the wheel's deltas added up, so a fast drag or a trackpad's burst of
  // wheel events doesn't fill the channel, and the last move is never dropped. A notch of a
  // mouse's wheel is spread over the next frames (lib/wheel.ts). Anything else sends them first,
  // so the page gets the events in order.
  const coalesced = useRef<{
    move?: Record<string, unknown>
    wheel?: Record<string, unknown>
    /** The last notch's message, without its deltas, for the rest of its glide. */
    notch?: Record<string, unknown>
    frame?: number
  }>({})
  const [wheelGlide] = useState(() => new WheelGlide())
  const addWheel = (msg: Record<string, unknown>, by: WheelDelta) => {
    if (by.x === 0 && by.y === 0) return
    const p = coalesced.current
    p.wheel = {
      ...msg,
      deltaX: ((p.wheel?.deltaX as number | undefined) ?? 0) + by.x,
      deltaY: ((p.wheel?.deltaY as number | undefined) ?? 0) + by.y,
    }
  }
  const sendQueued = () => {
    const p = coalesced.current
    const { move, wheel } = p
    p.move = p.wheel = undefined
    if (move) sendNow(move)
    if (wheel) sendNow(wheel)
    return move !== undefined || wheel !== undefined
  }
  const nextInput = (now: number) => {
    const p = coalesced.current
    p.frame = undefined
    if (wheelGlide.going && p.notch) addWheel(p.notch, wheelGlide.step(now))
    if (sendQueued() || wheelGlide.going)
      p.frame = requestAnimationFrame(nextInput)
  }
  const sendSoon = () => {
    const p = coalesced.current
    if (p.frame !== undefined) return true
    sendQueued()
    p.frame = requestAnimationFrame(nextInput)
    return true
  }
  const flushInput = () => {
    const p = coalesced.current
    if (wheelGlide.going && p.notch) addWheel(p.notch, wheelGlide.rest())
    sendQueued()
  }
  const queueInput = (kind: "move" | "wheel", msg: Record<string, unknown>) => {
    if (kind === "move") coalesced.current.move = msg
    else addWheel(msg, { x: msg.deltaX as number, y: msg.deltaY as number })
    return sendSoon()
  }
  const queueNotch = (msg: Record<string, unknown>, by: WheelDelta) => {
    const p = coalesced.current
    p.notch = msg
    const step = wheelGlide.add(by, performance.now())
    addWheel(msg, step)
    return sendSoon()
  }
  const send = (msg: object) => {
    flushInput()
    return sendNow(msg)
  }
  // CDP modifier bits: Alt 1, Control 2, Meta 4, Shift 8.
  const modifiers = (e: React.MouseEvent | React.KeyboardEvent) =>
    (e.altKey ? 1 : 0) |
    (e.ctrlKey ? 2 : 0) |
    (e.metaKey ? 4 : 0) |
    (e.shiftKey ? 8 : 0)
  // The page point under one of the window, through the drawn frame; null when it is not on
  // the page.
  const clientToPage = (at: Point, clamp: boolean) => {
    const frame = drawnFrame.current
    if (!frame || !canvas.current) return null
    return pointerToPage(
      at,
      canvas.current.getBoundingClientRect(),
      frame,
      clamp
    )
  }
  const pagePoint = (e: React.MouseEvent, clamp: boolean) =>
    clientToPage({ x: e.clientX, y: e.clientY }, clamp)
  const buttons = ["left", "middle", "right", "back", "forward"]
  const mouse = (
    eventType: string,
    e: React.MouseEvent,
    button: string,
    clamp = false,
    extra = {}
  ) => {
    const at = pagePoint(e, clamp)
    if (!at || !canDrive) return false
    if (
      eventType !== "mousePressed" &&
      (!("pointerType" in e) || e.pointerType === "mouse")
    ) {
      lastMouse.current = at
      trackCursor(at)
      if (eventType !== "mouseMoved") pageChanged()
    }
    const msg = {
      type: "input_mouse",
      eventType,
      ...at,
      button,
      clickCount: eventType === "mouseMoved" ? 0 : Math.max(1, e.detail),
      modifiers: modifiers(e),
      ...extra,
    }
    if (eventType === "mouseMoved") return queueInput("move", msg)
    if (eventType === "mouseWheel") {
      const native = e.nativeEvent as WheelEvent & {
        wheelDeltaX?: number
        wheelDeltaY?: number
      }
      if (!smoothWheel(native)) return queueInput("wheel", msg)
      const { deltaX, deltaY } = extra as { deltaX: number; deltaY: number }
      return queueNotch(msg, { x: deltaX, y: deltaY })
    }
    return send(msg)
  }
  // Ends a press that was sent. Its release clamps to the frame, so the page is not left pressed
  // when the pointer has been dragged out of the canvas. Returns whether the release was sent.
  const release = (e: React.PointerEvent<HTMLCanvasElement>) => {
    const button = heldButton.current
    if (!e.isPrimary || button === undefined) return false
    heldButton.current = undefined
    return mouse("mouseReleased", e, button, true)
  }
  // A press may land in a password field: what is typed next is followed until the page says.
  const pressed = (at: Point | null) => {
    const look = passwordFieldRef.current
    let host: string | undefined
    try {
      const u = new URL(activePageURLRef.current ?? "")
      if (u.protocol === "https:") host = u.hostname
    } catch {
      // No page: nothing to save a password for.
    }
    const { id, done } = capture.current.press(at && look ? host : undefined)
    typed(done)
    if (!at || !look || !host) return
    look(at).then(
      (password) => capture.current.confirm(id, password),
      () => capture.current.confirm(id, false)
    )
  }
  const keyboardEvent = (
    eventType: "keyDown" | "keyUp",
    key: string,
    code: string,
    windowsVirtualKeyCode: number,
    keyModifiers: number,
    text?: string
  ) =>
    send({
      type: "input_keyboard",
      eventType,
      key,
      code,
      text,
      windowsVirtualKeyCode,
      modifiers: keyModifiers,
    })

  const pressKey = (
    key: string,
    code: string,
    windowsVirtualKeyCode: number,
    keyModifiers = controlLatched.current ? 2 : 0
  ) => {
    track(key, keyModifiers)
    // Native agent-browser forwards text to CDP; Enter uses CR for input fields.
    if (
      !keyboardEvent(
        "keyDown",
        key,
        code,
        windowsVirtualKeyCode,
        keyModifiers,
        key === "Enter" ? "\r" : undefined
      )
    )
      return false
    keyboardEvent("keyUp", key, code, windowsVirtualKeyCode, keyModifiers)
    return true
  }

  // Follows a key the page gets, for a password typed into it (capture).
  const track = (key: string, keyModifiers: number, text?: string) => {
    if (modifierKeys.has(key)) return
    if (key === "Enter" || key === "Tab") typed(capture.current.finish())
    else if (keyModifiers & ~8) capture.current.lose()
    else if (key === "Backspace") capture.current.backspace()
    else if (text) capture.current.type(text)
    else capture.current.lose()
  }

  const key = (eventType: string, e: React.KeyboardEvent) => {
    if (eventType === "keyUp") pageChanged() // it may have scrolled, or opened something
    if (!canDrive) return
    const keyID = e.code || e.key
    // Ctrl+V or ⌘V pastes this computer's clipboard (paste, below), not the remote browser's:
    // the key stays here, so the page gets the paste event.
    if (
      eventType === "keyDown" &&
      e.key.toLowerCase() === "v" &&
      (e.ctrlKey || e.metaKey) &&
      !e.altKey
    ) {
      handledKeyUps.current.add(keyID)
      return
    }
    e.preventDefault()
    if (eventType === "keyUp" && handledKeyUps.current.delete(keyID)) return
    // Ctrl+F or ⌘F finds in the page with Studio's own bar: the remote browser shows none.
    if (
      eventType === "keyDown" &&
      hasModKey(e) &&
      e.key.toLowerCase() === "f"
    ) {
      handledKeyUps.current.add(keyID)
      openFind(canvas.current)
      return
    }
    if (eventType === "keyDown" && controlLatched.current) {
      const sent = pressKey(e.key, e.code, e.keyCode, modifiers(e) | 2)
      if (sent) {
        handledKeyUps.current.add(keyID)
        controlLatched.current = false
        setControlPressed(false)
      }
      return
    }
    const text =
      eventType === "keyDown"
        ? e.key === "Enter"
          ? "\r"
          : e.key.length === 1 && !e.ctrlKey && !e.metaKey && !e.altKey
            ? e.key
            : undefined
        : undefined
    if (eventType === "keyDown")
      track(e.key, modifiers(e), e.key === "Enter" ? undefined : text)
    send({
      type: "input_keyboard",
      eventType,
      key: e.key,
      code: e.code,
      text,
      windowsVirtualKeyCode: e.keyCode,
      modifiers: modifiers(e),
    })
  }

  const consumeControl = () => {
    controlLatched.current = false
    setControlPressed(false)
  }

  const sendDeletion = (backspace: boolean) => {
    const sent = pressKey(
      backspace ? "Backspace" : "Delete",
      backspace ? "Backspace" : "Delete",
      backspace ? 8 : 46
    )
    if (sent && controlLatched.current) consumeControl()
    return sent
  }

  const sendEnter = () => {
    const sent = pressKey("Enter", "Enter", 13)
    if (sent && controlLatched.current) consumeControl()
    return sent
  }

  const sendText = (text: string, allowShortcut = true) => {
    if (!text || !canDrive || state !== "live") return
    if (controlLatched.current) {
      if (allowShortcut) {
        if (/^[a-z]$/i.test(text)) {
          const letter = text.toUpperCase()
          pressKey(text, `Key${letter}`, letter.charCodeAt(0), 2)
        }
        consumeControl()
        return
      }
      consumeControl()
    }
    const characters = splitKeyboardText(text)
    for (let index = 0; index < characters.length; index += 1) {
      const character = characters[index]
      if (character === "\r" || character === "\n") {
        if (character === "\r" && characters[index + 1] === "\n") index += 1
        if (!sendEnter()) return
        continue
      }
      if (
        !send({
          type: "input_keyboard",
          eventType: "char",
          text: character,
          windowsVirtualKeyCode: 0,
          modifiers: 0,
        })
      )
        return
      capture.current.type(character)
    }
  }

  const mobileKeyDown = (e: React.KeyboardEvent<HTMLTextAreaElement>) => {
    if (composing.current || e.nativeEvent.isComposing) return
    if (!canDrive || state !== "live") {
      e.preventDefault()
      clearMobileBuffer()
      return
    }
    if (compositionEchoTimer.current) {
      clearTimeout(compositionEchoTimer.current)
      compositionEchoTimer.current = undefined
      compositionEcho.current = ""
    }

    const keyID = e.code || e.key
    const keyModifiers = modifiers(e) | (controlLatched.current ? 2 : 0)
    if (modifierKeys.has(e.key)) {
      e.preventDefault()
      keyboardEvent("keyDown", e.key, e.code, e.keyCode, keyModifiers)
      return
    }
    const pasteShortcut =
      e.key.toLowerCase() === "v" &&
      (e.ctrlKey || e.metaKey || controlLatched.current)
    if (pasteShortcut) return
    const shortcut =
      e.ctrlKey || e.metaKey || e.altKey || controlLatched.current
    if (specialMobileKeys.has(e.key) || shortcut) {
      e.preventDefault()
      const sent = pressKey(e.key, e.code, e.keyCode, keyModifiers)
      if (sent) {
        handledKeyUps.current.add(keyID)
        if (e.key === "Backspace" || e.key === "Delete") {
          pendingDeletionKeydown.current = true
          scheduleDeletionKeydownReset()
        }
        if (e.key === "Enter") {
          pendingEnterKeydown.current = true
          scheduleEnterKeydownReset()
        }
      }
      if (controlLatched.current) consumeControl()
    }
  }

  const mobileKeyUp = (e: React.KeyboardEvent<HTMLTextAreaElement>) => {
    const keyID = e.code || e.key
    if (handledKeyUps.current.delete(keyID)) {
      e.preventDefault()
      return
    }
    if (modifierKeys.has(e.key)) {
      e.preventDefault()
      keyboardEvent(
        "keyUp",
        e.key,
        e.code,
        e.keyCode,
        modifiers(e) | (controlLatched.current ? 2 : 0)
      )
    }
  }

  const mobileBeforeInput = (nativeEvent: InputEvent) => {
    const input = mobileInput.current
    if (!input) return
    if (composing.current || nativeEvent.isComposing) return
    if (!canDrive || state !== "live") {
      nativeEvent.preventDefault()
      clearMobileBuffer()
      return
    }

    if (
      nativeEvent.inputType === "deleteContentBackward" ||
      nativeEvent.inputType === "deleteContentForward"
    ) {
      nativeEvent.preventDefault()
      const pairedWithKeydown = pendingDeletionKeydown.current
      pendingDeletionKeydown.current = false
      if (!pairedWithKeydown)
        sendDeletion(nativeEvent.inputType === "deleteContentBackward")
      if (!nativeEvent.cancelable) {
        pendingDeletionInput.current += 1
        scheduleDeletionInputReset()
      }
      primeMobileInput(input)
      return
    }

    if (
      nativeEvent.inputType === "insertLineBreak" ||
      nativeEvent.inputType === "insertParagraph"
    ) {
      nativeEvent.preventDefault()
      const pairedWithKeydown = pendingEnterKeydown.current
      pendingEnterKeydown.current = false
      if (!pairedWithKeydown) sendEnter()
      if (!nativeEvent.cancelable) {
        pendingEnterInput.current += 1
        scheduleEnterInputReset()
      }
      primeMobileInput(input)
    }
  }

  const mobileInputChanged = (e: React.FormEvent<HTMLTextAreaElement>) => {
    const input = e.currentTarget
    const nativeEvent = e.nativeEvent as InputEvent
    if (composing.current || nativeEvent.isComposing) return

    const text = input.value.startsWith(mobileInputSentinel)
      ? input.value.slice(mobileInputSentinel.length)
      : input.value
    if (compositionEcho.current) {
      const echo = compositionEcho.current
      compositionEcho.current = ""
      if (text === echo) {
        primeMobileInput(input)
        return
      }
    }

    if (
      nativeEvent.inputType === "deleteContentBackward" ||
      nativeEvent.inputType === "deleteContentForward"
    ) {
      const expected = pendingDeletionInput.current > 0
      if (expected) {
        pendingDeletionInput.current -= 1
        if (!pendingDeletionInput.current && deletionInputTimer.current) {
          clearTimeout(deletionInputTimer.current)
          deletionInputTimer.current = undefined
        }
      }
      const pairedWithKeydown = pendingDeletionKeydown.current
      pendingDeletionKeydown.current = false
      if (!expected && !pairedWithKeydown)
        sendDeletion(nativeEvent.inputType === "deleteContentBackward")
      primeMobileInput(input)
      return
    }
    if (
      nativeEvent.inputType === "insertLineBreak" ||
      nativeEvent.inputType === "insertParagraph"
    ) {
      const expected = pendingEnterInput.current > 0
      if (expected) {
        pendingEnterInput.current -= 1
        if (!pendingEnterInput.current && enterInputTimer.current) {
          clearTimeout(enterInputTimer.current)
          enterInputTimer.current = undefined
        }
      }
      const pairedWithKeydown = pendingEnterKeydown.current
      pendingEnterKeydown.current = false
      if (!expected && !pairedWithKeydown) sendEnter()
      primeMobileInput(input)
      return
    }
    if (text) sendText(text, nativeEvent.inputType !== "insertFromPaste")
    primeMobileInput(input)
  }

  const mobileCompositionEnd = (
    e: React.CompositionEvent<HTMLTextAreaElement>
  ) => {
    composing.current = false
    const value = e.currentTarget.value
    const committed = e.data
      ? e.data
      : value.startsWith(mobileInputSentinel)
        ? value.slice(mobileInputSentinel.length)
        : value
    primeMobileInput(e.currentTarget)
    if (!committed) return
    sendText(committed, false)
    compositionEcho.current = committed
    if (compositionEchoTimer.current) clearTimeout(compositionEchoTimer.current)
    compositionEchoTimer.current = setTimeout(() => {
      compositionEcho.current = ""
      compositionEchoTimer.current = undefined
    }, 250)
  }

  // A paste may be a password: it goes in once the user has read what the teammate sees of it.
  const [pasting, setPasting] = useState<string>()
  const paste = (text: string) => {
    if (!text || !canDrive || state !== "live") return
    if (pasteAllowed()) sendText(text, false)
    else setPasting(text)
  }

  const pasteText = (e: React.ClipboardEvent<HTMLTextAreaElement>) => {
    e.preventDefault()
    const text = e.clipboardData.getData("text/plain")
    primeMobileInput(e.currentTarget)
    paste(text)
  }

  const focusMobileInput = () => {
    if (!canDrive || state !== "live" || activeSocketURL.current !== url) return
    primeMobileInput(mobileInput.current)
    mobileInput.current?.focus({ preventScroll: true })
    setKeyboardShown(true)
  }

  const pressMobileKey = (mobileKey: (typeof mobileKeys)[number]) => {
    if (!canDrive || state !== "live") return
    if (
      pressKey(mobileKey.key, mobileKey.code, mobileKey.vk) &&
      controlLatched.current
    )
      consumeControl()
  }

  // A finger in the page (lib/touch-gestures.ts): its own, or, in Pointer mode, a trackpad's.
  const inputAt = (
    eventType: "mousePressed" | "mouseReleased" | "mouseMoved" | "mouseWheel",
    at: Point,
    button: "none" | "left" | "right" = "none",
    extra: { clickCount?: number; deltaX?: number; deltaY?: number } = {}
  ) => {
    if (!canDrive) return false
    const msg = {
      type: "input_mouse",
      eventType,
      ...at,
      button,
      clickCount: 0,
      modifiers: controlLatched.current ? 2 : 0,
      ...extra,
    }
    if (eventType === "mouseMoved") return queueInput("move", msg)
    if (eventType === "mouseWheel") return queueInput("wheel", msg)
    return send(msg)
  }
  const pressAt = (at: Point, button: "left" | "right", clickCount: number) => {
    const frame = drawnFrame.current
    if (frame) lastPress.current = pageToFrame(at, frame.metadata)
    if (!inputAt("mousePressed", at, button, { clickCount })) return false
    if (button === "left") pressed(at)
    return true
  }
  // The phone's keyboard opens for what takes text, as far as the page's cursor there says,
  // and goes when the tap was elsewhere. Where it isn't known yet it opens, since
  // iOS allows that only during the tap, and goes again if the page says otherwise.
  const typeInto = (at: Point) => {
    const frame = drawnFrame.current
    if (!frame) return
    const { scrollOffsetX, scrollOffsetY } = frame.metadata
    const known = peekCursor(at, {
      scrollX: scrollOffsetX,
      scrollY: scrollOffsetY,
      frame,
    })
    const answer = (cursor?: string) => {
      if (cursor === "text") focusMobileInput()
      else if (cursor) mobileInput.current?.blur()
    }
    if (known) return answer(known)
    focusMobileInput()
    void cursorAt?.(at).then(
      (cursor) => {
        if (cursor && cursor !== "text") mobileInput.current?.blur()
      },
      () => {}
    )
  }
  const clickAt = (
    at: Point,
    button: "left" | "right" = "left",
    clickCount = 1
  ) => {
    inputAt("mouseMoved", at)
    if (!pressAt(at, button, clickCount)) return
    inputAt("mouseReleased", at, button, { clickCount })
    if (controlLatched.current) consumeControl()
    pageChanged()
    if (button === "left") typeInto(at)
  }
  /** How many of the page's pixels one of the window's is. */
  const pagePerClient = () => {
    const width = canvas.current?.getBoundingClientRect().width
    const m = drawnFrame.current?.metadata
    return width && m ? m.deviceWidth / m.pageScaleFactor / width : 1
  }
  const stopGliding = () => {
    if (glide.current !== undefined) cancelAnimationFrame(glide.current)
    glide.current = undefined
  }
  const scrollBy = (by: Point, at: Point) => {
    const k = pagePerClient()
    inputAt("mouseWheel", at, "none", {
      deltaX: -by.x * k,
      deltaY: -by.y * k,
    })
  }
  // A flicked page goes on for a while, slowing down.
  const glideOn = (speed: Point, at: Point) => {
    let last = performance.now()
    const step = (now: number) => {
      const ms = Math.min(50, now - last)
      last = now
      scrollBy({ x: speed.x * ms, y: speed.y * ms }, at)
      const slower = Math.pow(0.996, ms)
      speed = { x: speed.x * slower, y: speed.y * slower }
      glide.current =
        Math.hypot(speed.x, speed.y) > 0.03
          ? requestAnimationFrame(step)
          : undefined
    }
    glide.current = requestAnimationFrame(step)
  }
  // Two fingers magnify and move the view, not the page: a desktop page is small on a phone.
  const magnify = (by: Point, zoom: number, around: Point) => {
    const box = frameBox.current
    const c = canvas.current
    const room = box?.closest("[data-live-room]")
    if (!box || !c || !room) return
    const at = box.getBoundingClientRect()
    setZoomed((now) => {
      const size = now?.size ?? { width: c.offsetWidth, height: c.offsetHeight }
      const view = zoomView(
        now?.view ?? noZoom,
        by,
        zoom,
        { x: around.x - at.left, y: around.y - at.top },
        size,
        {
          width: room.clientWidth,
          height: room.clientHeight - controlsHeight,
        }
      )
      return view.zoom === 1 ? undefined : { view, size }
    })
  }
  const pointerAt = () => {
    const m = drawnFrame.current?.metadata
    return (
      pointerNow.current ??
      (m && {
        x: m.deviceWidth / m.pageScaleFactor / 2,
        y: (m.deviceHeight - m.offsetTop) / m.pageScaleFactor / 2,
      })
    )
  }
  const movePointer = (by: Point, held = false) => {
    const from = pointerAt()
    const m = drawnFrame.current?.metadata
    if (!from || !m) return
    // A quick slide goes further, so the page takes one slide rather than three.
    const k = pagePerClient() * Math.min(2.5, 1 + Math.hypot(by.x, by.y) / 12)
    const within = (at: number, size: number) =>
      Math.round(Math.min(Math.max(at, 0), size - 1))
    const to = {
      x: within(from.x + by.x * k, m.deviceWidth / m.pageScaleFactor),
      y: within(
        from.y + by.y * k,
        (m.deviceHeight - m.offsetTop) / m.pageScaleFactor
      ),
    }
    pointerNow.current = to
    setPointer(to)
    lastMouse.current = to
    trackCursor(to)
    inputAt("mouseMoved", to, held ? "left" : "none")
    const box = frameBox.current
    const { u, v } = pageToFrame(to, m)
    // A magnified view follows its pointer.
    if (!box) return
    const room = { width: box.clientWidth, height: box.clientHeight }
    setZoomed((z) => z && { ...z, view: showAt(z, u, v, room) })
  }
  const asTouch: GestureActions = {
    touch: (at) => {
      stopGliding()
      const p = clientToPage(at, false)
      if (p) trackCursor(p)
    },
    tap: (at, count) => {
      const p = clientToPage(at, false)
      if (p) clickAt(p, "left", count)
    },
    slide: (by, from) => {
      const p = clientToPage(from, true)
      if (p) scrollBy(by, p)
    },
    slideEnd: (speed, from) => {
      const p = clientToPage(from, true)
      if (p && Math.hypot(speed.x, speed.y) > 0.2) glideOn(speed, p)
      pageChanged()
    },
    hold: (at) => {
      const p = clientToPage(at, false)
      if (!p) return
      inputAt("mouseMoved", p)
      touchHeld.current = pressAt(p, "left", 1)
      if (touchHeld.current) buzz()
    },
    drag: (_, at) => {
      const p = clientToPage(at, true)
      if (p && touchHeld.current) inputAt("mouseMoved", p, "left")
    },
    drop: (at) => {
      const p = clientToPage(at, true)
      if (p && touchHeld.current)
        inputAt("mouseReleased", p, "left", { clickCount: 1 })
      touchHeld.current = false
      pageChanged()
    },
    two: magnify,
  }
  const asPointer: GestureActions = {
    tap: (_, count) => {
      const p = pointerAt()
      if (p) clickAt(p, "left", count)
    },
    slide: (by) => movePointer(by),
    hold: () => {
      const p = pointerAt()
      touchHeld.current = !!p && pressAt(p, "left", 1)
      if (touchHeld.current) buzz()
    },
    drag: (by) => touchHeld.current && movePointer(by, true),
    drop: () => {
      const p = pointerAt()
      if (p && touchHeld.current)
        inputAt("mouseReleased", p, "left", { clickCount: 1 })
      touchHeld.current = false
      pageChanged()
    },
    two: magnify,
  }
  const onTrackpad: GestureActions = {
    ...asPointer,
    two: (by) => {
      const p = pointerAt()
      if (p) scrollBy({ x: by.x * 1.5, y: by.y * 1.5 }, p)
    },
  }
  const fingers = useGestures(pointerMode ? asPointer : asTouch)
  // The keyboard leaves the page half the room: a magnified view moves to keep what was
  // tapped in sight, once the room has settled.
  useEffect(() => {
    if (!keyboardShown) return
    const t = setTimeout(() => {
      const box = frameBox.current
      const at = lastPress.current
      if (!box || !at) return
      setZoomed(
        (z) =>
          z && {
            ...z,
            view: showAt(z, at.u, at.v, {
              width: box.clientWidth,
              height: box.clientHeight,
            }),
          }
      )
    }, 400)
    return () => clearTimeout(t)
  }, [keyboardShown])
  useEffect(() => {
    if (canDrive && state === "live") return
    if (glide.current !== undefined) cancelAnimationFrame(glide.current)
    glide.current = undefined
    wheelGlide.rest()
    touchHeld.current = false
  }, [canDrive, state, wheelGlide])
  useEffect(
    () => () => {
      if (glide.current !== undefined) cancelAnimationFrame(glide.current)
    },
    []
  )

  useLayoutEffect(() => {
    mobileBeforeInputHandler.current = mobileBeforeInput
  })

  useLayoutEffect(() => {
    const input = mobileInput.current
    if (!input) return
    const handleBeforeInput = (event: InputEvent) =>
      mobileBeforeInputHandler.current?.(event)
    input.addEventListener("beforeinput", handleBeforeInput)
    return () => input.removeEventListener("beforeinput", handleBeforeInput)
  }, [])
  // Files go to the browser's VM first, then their paths to the page over the live view's
  // socket: for the page's request, or dropped where the pointer let go.
  const giveFiles = async (
    text: string,
    copy: () => Promise<string[]>,
    to: { chooser: string } | { drop: { x: number; y: number } }
  ) => {
    givingLabel.current = text
    setFiles({ state: "sending", text: `Sending ${text}…` })
    try {
      const paths = await copy()
      const ws = socket.current
      if (!ws || ws.readyState !== WebSocket.OPEN)
        throw new Error("The live view disconnected before the files went")
      ws.send(JSON.stringify({ type: "studio_files", ...to, paths }))
    } catch (err) {
      setFiles({
        state: "failed",
        text: err instanceof Error ? err.message : String(err),
      })
    }
  }
  const answerRequest = (chosen: File[]) => {
    const id = fileRequest?.id
    setFileRequest(undefined)
    if (id && onFiles)
      void giveFiles(filesLabel(chosen), () => onFiles(chosen), {
        chooser: id,
      })
  }
  const answerFromComputer = (pick: ComputerPick) => {
    const id = fromComputer?.id
    setFromComputer(undefined)
    if (!id || !computerFiles) return
    const names = pick.places.map((p) => p.slice(p.lastIndexOf("/") + 1))
    void giveFiles(
      names.length === 1 ? names[0] : `${names.length} files`,
      () => computerFiles.give(pick),
      { chooser: id }
    )
  }
  const cancelRequest = () => {
    const id = fileRequest?.id
    setFileRequest(undefined)
    const ws = socket.current
    if (id && ws?.readyState === WebSocket.OPEN)
      ws.send(JSON.stringify({ type: "studio_files", chooser: id, paths: [] }))
  }
  const dragsFiles = (e: React.DragEvent) =>
    !!onFiles && state === "live" && e.dataTransfer.types.includes("Files")
  const dragOver = (e: React.DragEvent) => {
    if (!dragsFiles(e)) return
    // Taken either way: a file dropped on Studio would otherwise open in its tab.
    e.preventDefault()
    e.dataTransfer.dropEffect = canDrive ? "copy" : "none"
    setDragging(true)
  }
  const drop = (e: React.DragEvent) => {
    if (!dragsFiles(e)) return
    e.preventDefault()
    setDragging(false)
    const c = canvas.current
    const frame = drawnFrame.current
    const dropped = [...e.dataTransfer.files]
    if (!canDrive || !c || !frame || !dropped.length) return
    const at = pointerToPage(
      { x: e.clientX, y: e.clientY },
      c.getBoundingClientRect(),
      frame,
      true
    )
    if (at && onFiles)
      void giveFiles(filesLabel(dropped), () => onFiles(dropped), { drop: at })
  }

  // A right-click on the frame pins a note on its spot. The handler is on the frame's box, as
  // the canvas takes no pointer events while the user only watches; the notes' own popups,
  // portaled but inside this tree for React's events, stop theirs.
  const note = (e: React.MouseEvent<HTMLDivElement>) => {
    // While you drive, a finger that rests drags in the page rather than pinning a note.
    if (canDrive && (e.nativeEvent as PointerEvent).pointerType === "touch") {
      e.preventDefault()
      return
    }
    if (!onNote) {
      if (canDrive) e.preventDefault()
      return
    }
    e.preventDefault()
    const c = canvas.current
    const frame = drawnFrame.current
    if (!c || !frame || state !== "live") return
    const box = c.getBoundingClientRect()
    const at = pointerToPage({ x: e.clientX, y: e.clientY }, box, frame, false)
    if (!at) return
    // A newer frame waits behind the held one once the page changed. The page is asked what
    // is under a note as it is now, so only while it still shows what the frame does: the
    // same address, scrolled to the same place.
    const held = heldView.current
    const fresh =
      !held ||
      (held.url === drawnPageURL.current &&
        held.metadata.scrollOffsetX === frame.metadata.scrollOffsetX &&
        held.metadata.scrollOffsetY === frame.metadata.scrollOffsetY)
    onNote({
      u: (e.clientX - box.left) / box.width,
      v: (e.clientY - box.top) / box.height,
      ...at,
      url: drawnPageURL.current,
      view: frame.metadata,
      fresh,
    })
  }

  return (
    <div className={cn("relative bg-muted", className)}>
      {/* The frame keeps its shape and fills the room it has, so the whole page shows without
          scrolling: as wide as the browser window's body (cqw), or as its height (cqh) less
          the controls under the frame allows, and no wider than --live-max. Until the first
          frame, the canvas has the shape of a browser VM's page. */}
      <div
        ref={frameBox}
        className={cn("relative w-fit", zoomed && "overflow-clip")}
        style={
          zoomed && {
            width: `min(100cqw, ${zoomed.size.width * zoomed.view.zoom}px)`,
            height: `min(${zoomed.size.height * zoomed.view.zoom}px, calc(100cqh - ${controlsHeight}px))`,
          }
        }
        onContextMenu={note}
        onDragEnter={dragOver}
        onDragOver={dragOver}
        onDragLeave={(e) => {
          if (!e.currentTarget.contains(e.relatedTarget as Node | null))
            setDragging(false)
        }}
        onDrop={drop}
      >
        <div
          className="relative w-fit origin-top-left"
          style={
            zoomed && {
              transform: `translate(${zoomed.view.x}px, ${zoomed.view.y}px) scale(${zoomed.view.zoom})`,
            }
          }
        >
          <canvas
            ref={(el) => {
              canvas.current = el
              if (canvasRef) canvasRef.current = el
            }}
            width={1280}
            height={577}
            tabIndex={canDrive ? 0 : -1}
            data-own-keys={canDrive || undefined}
            aria-label="Live view of the browser"
            style={
              {
                "--controls": `${controlsHeight}px`,
                cursor: pageCursor.cursor,
                width: zoomed
                  ? `${zoomed.size.width}px`
                  : "min(100cqw, var(--live-max, 100cqw), calc((100cqh - var(--controls)) * var(--aspect, 1280 / 577)))",
              } as React.CSSProperties
            }
            className={cn(
              "block h-auto touch-none outline-none",
              canDrive ? "cursor-default" : "pointer-events-none",
              state !== "live" && "opacity-40"
            )}
            data-cursor={pageCursor.cursor}
            onPointerDown={(e) => {
              if (e.pointerType === "touch") return fingers.down(e)
              // The right button pins a note (the context menu, above), so the page doesn't get it.
              if (!e.isPrimary || (onNote && e.button === 2)) return
              // Capture keeps moves and the release coming when the pointer leaves the canvas.
              e.currentTarget.setPointerCapture(e.pointerId)
              if (e.pointerType === "mouse") e.currentTarget.focus()
              else e.preventDefault()
              const box = e.currentTarget.getBoundingClientRect()
              lastPress.current = {
                u: (e.clientX - box.left) / box.width,
                v: (e.clientY - box.top) / box.height,
              }
              const button = buttons[e.button]
              if (mouse("mousePressed", e, button)) {
                heldButton.current = button
                pressed(pagePoint(e, false))
              }
            }}
            onPointerMove={(e) => {
              if (e.pointerType === "touch") return fingers.move(e)
              if (!e.isPrimary) return
              const held = heldButton.current
              mouse("mouseMoved", e, held ?? "none", held !== undefined)
            }}
            onPointerUp={(e) => {
              if (e.pointerType === "touch") return fingers.up(e)
              // A pen's tap focuses the hidden input once its release is sent: focusing earlier
              // opens the keyboard, which shifts the layout before the release is mapped.
              if (release(e) && e.pointerType !== "mouse") focusMobileInput()
            }}
            onPointerCancel={(e) => {
              if (e.pointerType === "touch") fingers.cancel(e)
              else release(e)
            }}
            onWheel={(e) =>
              mouse("mouseWheel", e, buttons[e.button], false, {
                deltaX: wheelPixels(e.deltaX, e.deltaMode),
                deltaY: wheelPixels(e.deltaY, e.deltaMode),
              })
            }
            onKeyDown={(e) => key("keyDown", e)}
            onKeyUp={(e) => key("keyUp", e)}
            onPaste={(e) => {
              e.preventDefault()
              paste(e.clipboardData.getData("text/plain"))
            }}
          />
          {overlay}
          {canDrive && pointerMode && (
            <PointerArrow {...arrow} zoom={zoomed?.view.zoom ?? 1} />
          )}
        </div>
        {/* Inside the frame, which fills the view: a ring around it would be clipped. */}
        {canDrive && (
          <span
            aria-hidden
            className="pointer-events-none absolute inset-0 ring-2 ring-primary/50 ring-inset"
          />
        )}
        {dragging && <DropOverlay name={name} driving={canDrive} />}
        {canDrive && (
          <FileRequestCard
            name={name}
            request={fileRequest}
            files={files}
            onChoose={answerRequest}
            onComputer={
              computerFiles
                ? () => {
                    setFromComputer(fileRequest)
                    setFileRequest(undefined)
                  }
                : undefined
            }
            onCancel={cancelRequest}
            onDismiss={() => setFiles(undefined)}
          />
        )}
      </div>
      {computerFiles && (
        <ComputerFilesDialog
          open={canDrive && !!fromComputer}
          onOpenChange={(open) => {
            if (open) return
            // Closed without files: the page's request goes back to its card.
            setFileRequest((r) => r ?? fromComputer)
            setFromComputer(undefined)
          }}
          env={computerFiles.env}
          teammate={computerFiles.teammate}
          computer={computerFiles.computer}
          name={name}
          multiple={!!fromComputer?.multiple}
          onChoose={answerFromComputer}
        />
      )}
      {/* Outside the frame's box: its handlers for notes and drops are not for the menu. */}
      <PageListMenu
        list={canDrive ? pageList : undefined}
        canvas={canvas}
        frame={drawnFrame}
        onAnswer={(id, index) => {
          setPageList(undefined)
          const ws = socket.current
          if (ws?.readyState === WebSocket.OPEN)
            ws.send(JSON.stringify({ type: "studio_select", id, index }))
        }}
      />
      <PasteWarning
        name={name}
        text={pasting}
        onPaste={(text) => {
          setPasting(undefined)
          sendText(text, false)
        }}
        onCancel={() => setPasting(undefined)}
      />
      <textarea
        ref={mobileInput}
        aria-label="Type into the remote browser"
        autoCapitalize="off"
        autoComplete="off"
        autoCorrect="off"
        className="pointer-events-none absolute top-0 left-0 h-px w-px resize-none overflow-hidden border-0 bg-transparent p-0 text-base opacity-0"
        disabled={!canDrive || state !== "live"}
        rows={1}
        spellCheck={false}
        tabIndex={-1}
        data-own-keys
        onFocus={() => setKeyboardShown(true)}
        onBlur={() => {
          clearMobileBuffer()
          setKeyboardShown(false)
        }}
        onKeyDown={mobileKeyDown}
        onKeyUp={mobileKeyUp}
        onInput={mobileInputChanged}
        onPaste={pasteText}
        onCompositionStart={() => {
          composing.current = true
          compositionEcho.current = ""
          if (compositionEchoTimer.current)
            clearTimeout(compositionEchoTimer.current)
          compositionEchoTimer.current = undefined
        }}
        onCompositionEnd={mobileCompositionEnd}
      />
      {canDrive &&
        state === "live" &&
        (automaticKeyboardControls || controlsOpen) && (
          <div
            ref={measureControls}
            className="flex flex-wrap items-center gap-2 border-t bg-background p-2"
          >
            {automaticKeyboardControls && (
              <TouchModeSwitch
                mode={touchMode}
                onMode={(m) => {
                  setTouchMode(m)
                  // The trackpad stands where the keyboard is.
                  if (m !== "pointer") return
                  mobileInput.current?.blur()
                  setKeyboardShown(false)
                }}
              />
            )}
            {/* The keyboard takes the trackpad's room; the page itself is one too meanwhile. */}
            {pointerMode && !keyboardShown && (
              <Trackpad
                actions={onTrackpad}
                onClick={(button) => {
                  const p = pointerAt()
                  if (p) clickAt(p, button)
                }}
              />
            )}
            <div
              aria-label="Remote browser keyboard controls"
              className="flex flex-wrap items-center gap-1"
              role="group"
            >
              <button
                type="button"
                aria-pressed={keyboardShown}
                className="min-h-9 rounded-md border border-input px-2 text-xs font-medium hover:bg-muted focus-visible:ring-2 focus-visible:ring-ring"
                onPointerDown={(e) => e.preventDefault()}
                onClick={() => {
                  if (keyboardShown) {
                    mobileInput.current?.blur()
                    clearMobileBuffer()
                    setKeyboardShown(false)
                  } else {
                    focusMobileInput()
                  }
                }}
              >
                {keyboardShown ? "Hide keyboard" : "Keyboard"}
              </button>
              <button
                type="button"
                aria-label="Control modifier"
                aria-pressed={controlPressed}
                className="min-h-9 min-w-9 rounded-md border border-input px-2 text-xs font-medium hover:bg-muted focus-visible:ring-2 focus-visible:ring-ring aria-pressed:bg-primary/10"
                onPointerDown={(e) => e.preventDefault()}
                onClick={() => {
                  const next = !controlLatched.current
                  controlLatched.current = next
                  setControlPressed(next)
                }}
              >
                Ctrl
              </button>
              {mobileKeys.map((mobileKey) => (
                <button
                  key={mobileKey.code}
                  type="button"
                  aria-label={mobileKey.key}
                  className="min-h-9 min-w-9 rounded-md border border-input px-2 text-xs font-medium hover:bg-muted focus-visible:ring-2 focus-visible:ring-ring"
                  onPointerDown={(e) => e.preventDefault()}
                  onClick={() => pressMobileKey(mobileKey)}
                >
                  {mobileKey.label}
                </button>
              ))}
            </div>
          </div>
        )}
      {state !== "live" && (
        <p className="absolute inset-0 flex items-center justify-center p-4 text-center text-sm text-muted-foreground">
          {state === "connecting" ? "Connecting…" : notice}
        </p>
      )}
      {state === "live" &&
        hasRenderedFrame &&
        activePageURL === "about:blank" &&
        renderedPageURL === "about:blank" && (
          <div className="pointer-events-none absolute inset-0 flex items-center justify-center bg-background p-4 text-center">
            <div className="grid max-w-sm justify-items-center gap-1.5">
              <GlobeSimpleIcon className="size-5 text-muted-foreground" />
              <p className="text-sm font-medium">A blank page</p>
              <p className="text-xs text-muted-foreground">
                {driving
                  ? "Type an address above to open a site."
                  : "Type an address above to take the wheel and open a site."}
              </p>
            </div>
          </div>
        )}
    </div>
  )
}
