import { useCallback, useEffect, useRef, useState } from "react"
import { isMac } from "@/lib/keys"
import { toast } from "sonner"
import { ClipboardTextIcon, CopyIcon, XIcon } from "@phosphor-icons/react"
import { Terminal as XTerm, type ILink } from "@xterm/xterm"
import { FitAddon } from "@xterm/addon-fit"
import { WebLinksAddon } from "@xterm/addon-web-links"
import { ClipboardAddon, type IClipboardProvider } from "@xterm/addon-clipboard"
import { WebglAddon } from "@xterm/addon-webgl"
import "@xterm/xterm/css/xterm.css"
import { TerminalControls } from "@/components/terminal-controls"
import { TerminalSelection } from "@/components/terminal-selection"
import {
  ContextMenu,
  ContextMenuCheckboxItem,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuSeparator,
  ContextMenuShortcut,
  ContextMenuTrigger,
} from "@/components/ui/context-menu"
import { Button } from "@/components/ui/button"
import { errorMessage } from "@/lib/api/client"
import { clipboardImages, copyText, pastedFiles } from "@/lib/clipboard"
import { inApp, openExternal } from "@/lib/desktop"
import {
  setTerminalsDark,
  useTerminalsDark,
  useTerminalTheme,
  useTextSize,
} from "@/lib/theme"
import { pictureRefs, type OpenPicture } from "@/lib/terminal-pictures"
import { askWait, onWake, SocketCheck, wokeWait } from "@/lib/socket-check"
import type { Shared } from "@/lib/shared"
import { FingerSelection, type Selected } from "@/lib/terminal-select"
import { TouchScroll } from "@/lib/touch-scroll"
import { takeTouchTyping } from "@/lib/touch-typing"
import { cn } from "@/lib/utils"

// The TUI's terminal palette, so a sandbox's terminal looks the same in the browser and in
// `studio tui`.
const dark = {
  background: "#15171b",
  foreground: "#d7dade",
  cursor: "#58b8c8",
  cursorAccent: "#15171b",
  selectionBackground: "#353a41",
  black: "#23272c",
  red: "#fa6863",
  green: "#47c86e",
  yellow: "#f0c551",
  blue: "#6aa8ff",
  magenta: "#b09de9",
  cyan: "#58b8c8",
  white: "#d7dade",
  brightBlack: "#858b94",
  brightRed: "#ff8a85",
  brightGreen: "#6fdc8f",
  brightYellow: "#f6d77f",
  brightBlue: "#8fbfff",
  brightMagenta: "#c8b9f2",
  brightCyan: "#7fd0dc",
  brightWhite: "#f2f4f5",
}

// The light theme's: the page's light background and text, the primary teal for the cursor,
// and the ANSI colors darkened to read on it.
const light = {
  background: "#fbfcfc",
  foreground: "#172024",
  cursor: "#0f7686",
  cursorAccent: "#fbfcfc",
  selectionBackground: "#cde3e7",
  black: "#172024",
  red: "#c22f2a",
  green: "#1b7a3b",
  yellow: "#8a6100",
  blue: "#215fc2",
  magenta: "#7a4bbb",
  cyan: "#0f7686",
  white: "#c5ccd0",
  brightBlack: "#56636b",
  brightRed: "#d6423c",
  brightGreen: "#22894a",
  brightYellow: "#9b6e00",
  brightBlue: "#2e6dd3",
  brightMagenta: "#8858c9",
  brightCyan: "#18879a",
  brightWhite: "#e3e8ea",
}

const palettes = { light, dark }

const controlArrowKeys: Record<string, string> = {
  "\x1b[A": "\x1b[1;5A",
  "\x1b[B": "\x1b[1;5B",
  "\x1b[C": "\x1b[1;5C",
  "\x1b[D": "\x1b[1;5D",
  "\x1bOA": "\x1b[1;5A",
  "\x1bOB": "\x1b[1;5B",
  "\x1bOC": "\x1b[1;5C",
  "\x1bOD": "\x1b[1;5D",
}

const controlCharacters: Record<string, string> = {
  " ": "\x00",
  "@": "\x00",
  "2": "\x00",
  "3": "\x1b",
  "4": "\x1c",
  "5": "\x1d",
  "6": "\x1e",
  "7": "\x1f",
  "8": "\x7f",
  "[": "\x1b",
  "\\": "\x1c",
  "]": "\x1d",
  "^": "\x1e",
  _: "\x1f",
  "?": "\x7f",
}

function applyControlKey(data: string): string | null {
  if (Object.prototype.hasOwnProperty.call(controlArrowKeys, data)) {
    return controlArrowKeys[data]
  }

  const keys = Array.from(data)
  if (keys.length !== 1) return null

  const key = keys[0]
  const code = key.codePointAt(0)
  if (code === undefined) return null
  if (code <= 0x1f || code === 0x7f) return data

  if (Object.prototype.hasOwnProperty.call(controlCharacters, key)) {
    return controlCharacters[key]
  }
  if (/^[a-z]$/i.test(key)) return String.fromCharCode(code & 0x1f)

  // A single non-ASCII character is still one user key. It has no standard
  // terminal Ctrl representation, so pass it through and disarm Ctrl.
  return data
}

/** How far a wrapped line is followed up and down from a row, to find a name that runs over. */
const wrappedRows = 8

/**
 * The links to pictures in a row of the terminal, counted from 1: the text that names one, over
 * the cells it takes. open is what a click on such a text does, or undefined where it is no link.
 */
function pictureLinks(
  term: XTerm,
  row: number,
  open: (ref: string) => (() => void) | undefined
): ILink[] {
  const buffer = term.buffer.active
  // A path that runs over the edge goes on in the next rows: the whole of it is the name.
  let first = row - 1
  while (first > row - 1 - wrappedRows && buffer.getLine(first)?.isWrapped)
    first--
  let text = ""
  const cells: { x: number; y: number }[] = [] // where each character of text is
  for (let y = first; y < first + 2 * wrappedRows; y++) {
    const line = buffer.getLine(y)
    if (!line || (y > first && !line.isWrapped)) break
    for (let x = 0; x < line.length; x++) {
      const cell = line.getCell(x)
      if (!cell || cell.getWidth() === 0) continue // the second half of a wide one
      const chars = cell.getChars() || " "
      cells.push(
        ...Array.from({ length: chars.length }, () => ({ x: x + 1, y: y + 1 }))
      )
      text += chars
    }
  }
  return [...text.matchAll(pictureRefs)].flatMap((m) => {
    const start = cells[m.index]
    const end = cells[m.index + m[0].length - 1]
    if (start.y > row || end.y < row) return []
    const activate = open(m[0])
    if (!activate) return []
    return {
      text: m[0],
      range: { start, end },
      activate: (event) => {
        event.preventDefault()
        activate()
      },
    }
  })
}

/** How long after the user's own input a program in the terminal may write the clipboard. */
const clipboardWriteWindowMs = 2000

/**
 * The terminal sequence with which a program asks to have a page opened: the computer's xdg-open
 * writes "7470;open;<address>" (agentproto.OpenURLOSC), as there is no browser in there.
 */
const openURLOsc = 7470

/** How long a page a program just asked for can't be opened yet: a click may be for another. */
const openDelayMs = 600

/** The address of an openURLOsc sequence, if it is a web page's. */
function askedPage(data: string): URL | undefined {
  const address = data.startsWith("open;") ? data.slice("open;".length) : ""
  if (!URL.canParse(address)) return undefined
  const url = new URL(address)
  // A name before the host makes another host look like the page's.
  if (!/^https?:$/.test(url.protocol) || url.username) return undefined
  return url
}

/**
 * A page a program in the terminal wants opened, as after a click on a link of a program that
 * takes the mouse itself. Only the user's click opens it: the sandbox could otherwise send what
 * it knows to any address through the user's browser.
 */
function AskedPage({
  url,
  onOpen,
  onClose,
}: {
  url: URL
  onOpen: (url: string) => void
  onClose: () => void
}) {
  const [ready, setReady] = useState(false)
  useEffect(() => {
    const t = setTimeout(() => setReady(true), openDelayMs)
    return () => clearTimeout(t)
  }, [])
  return (
    <div
      role="group"
      aria-label="Open a page"
      className="absolute inset-x-3 top-3 z-10 flex items-center gap-2 rounded-md border bg-popover px-3 py-2 text-xs text-popover-foreground shadow-md sm:left-auto sm:max-w-md"
    >
      <span className="min-w-0 flex-1 truncate" title={url.href}>
        Open <span className="font-semibold">{url.host}</span>
        <span className="text-muted-foreground">
          {url.href.slice(url.origin.length)}
        </span>
        ?
      </span>
      <Button
        size="sm"
        disabled={!ready}
        onClick={() => {
          onOpen(url.href)
          onClose()
        }}
      >
        Open
      </Button>
      <Button
        size="icon-sm"
        variant="ghost"
        aria-label="Dismiss"
        onClick={onClose}
      >
        <XIcon />
      </Button>
    </div>
  )
}

/** A terminal's size in character cells. */
export type TerminalSize = { cols: number; rows: number }

/** How small minSize may make the terminal's text, in pixels. */
const minFontSize = 6
const terminalFont =
  '"JetBrains Mono", ui-monospace, SFMono-Regular, Menlo, monospace'
/** How many lines of a finger's way make one turn of the wheel, which moves tmux by five. */
const wheelLines = 3

/**
 * The terminal's side of OSC 52. tmux copies a mouse selection with an empty clipboard name
 * ("52;;…"), which xterm treats as the clipboard, so every name copies. A write goes through
 * only right after the user's input, as a selection or a yank is: a program acting alone must
 * not replace what the user is about to paste. Reads are refused: a program in the sandbox must
 * not read the host's clipboard.
 */
function terminalClipboard(
  sinceInput: () => number,
  onCopied: () => void
): IClipboardProvider {
  return {
    readText: () => "",
    writeText(_selection, text) {
      if (!text) return undefined
      if (sinceInput() > clipboardWriteWindowMs) {
        toast("A program in the terminal tried to copy to your clipboard", {
          id: "terminal-clipboard-refused",
          description: "Only right after you type or click in the terminal.",
        })
        return undefined
      }
      // Best effort: a denied browser clipboard write must not surface as a terminal error.
      return copyText(text).then(onCopied, () => undefined)
    },
  }
}

/**
 * One tmux session in the guest, attached over a websocket. Binary messages carry terminal
 * bytes; text messages are control messages. The connection is retried until the session
 * ends, so a Studio restart or a sandbox reboot only shows a short notice. While the sandbox
 * is suspended the terminal parks instead of retrying, and reattaches on resume.
 */
export function Terminal({
  url,
  active,
  suspended = false,
  onExit,
  onPasteFile,
  takeShared,
  onLink,
  pictureOf,
  onPicture,
  minSize,
  className,
}: {
  url: string
  active: boolean
  suspended?: boolean
  onExit: () => void
  /**
   * Puts a file pasted or dropped into the terminal where the program in it can read it, and
   * returns its path there, which the terminal pastes. Without it a pasted file does nothing.
   */
  onPasteFile?: (file: File) => Promise<string>
  /** What another app shared for this terminal, once: it is pasted when the terminal shows. */
  takeShared?: () => Shared | undefined
  /**
   * Opens a link clicked in the terminal and returns true, or returns false to leave it to the
   * system browser. A sandbox's terminal opens its localhost links as previews.
   */
  onLink?: (uri: string) => boolean
  /** The picture that text in the terminal means, "[Image #1]" or a file's name: a link to it. */
  pictureOf?: (ref: string) => OpenPicture | undefined
  onPicture?: (picture: OpenPicture) => void
  /**
   * The columns and rows that must fit, as for a QR code a program draws in block characters:
   * where the box is too small for them at the usual size, the text gets smaller.
   */
  minSize?: TerminalSize
  className?: string
}) {
  const container = useRef<HTMLDivElement>(null)
  const fitRef = useRef<FitAddon>(null)
  const termRef = useRef<XTerm>(null)
  // Puts the WebGL renderer back after it lost its context, see the terminal's creation.
  const webglRef = useRef<() => void>(null)
  // Has tmux size the session to this terminal, see the terminal's creation.
  const claimRef = useRef<() => void>(null)
  // The terminal follows the page's light or dark theme, unless this browser keeps it dark.
  const palette = palettes[useTerminalTheme()]
  const keptDark = useTerminalsDark()
  const paletteRef = useRef(palette)
  paletteRef.current = palette
  // The terminal's text scales with the page's, which sets it in rem rather than in pixels.
  const fontSize = Math.round((13 * useTextSize()) / 100)
  const fontSizeRef = useRef(fontSize)
  fontSizeRef.current = fontSize
  const minSizeRef = useRef(minSize)
  minSizeRef.current = minSize
  // Fits the terminal to its box, at the page's text size, or smaller where minSize needs it.
  const refit = useCallback(() => {
    const term = termRef.current
    const fit = fitRef.current
    if (!term || !fit) return
    const base = fontSizeRef.current
    const min = minSizeRef.current
    if (term.options.fontSize !== base) term.options.fontSize = base
    const short = () => {
      const d = fit.proposeDimensions()
      return d && min && (d.cols < min.cols || d.rows < min.rows) ? d : null
    }
    const d = short()
    if (d && min) {
      // A first guess from the ratio, then a pixel less until it fits: cells round.
      let size = Math.max(
        minFontSize,
        Math.floor(base * Math.min(d.cols / min.cols, d.rows / min.rows))
      )
      term.options.fontSize = size
      while (size > minFontSize && short()) term.options.fontSize = --size
    }
    fit.fit()
  }, [])
  const [connected, setConnected] = useState(false)
  const [ctrlArmed, setCtrlArmed] = useState(false)
  const connectedRef = useRef(false)
  const ctrlArmedRef = useRef(false)
  const pasteEventPendingRef = useRef(false)
  const onExitRef = useRef(onExit)
  onExitRef.current = onExit
  const onPasteFileRef = useRef(onPasteFile)
  onPasteFileRef.current = onPasteFile
  const onLinkRef = useRef(onLink)
  onLinkRef.current = onLink
  const pictureOfRef = useRef(pictureOf)
  pictureOfRef.current = pictureOf
  const onPictureRef = useRef(onPicture)
  onPictureRef.current = onPicture
  const [pasting, setPasting] = useState(false)
  const suspendedRef = useRef(suspended)
  const parkRef = useRef<(suspended: boolean) => void>(null)
  // What the right-click menu acts on: xterm's own selection when it opened (Shift-drag, or
  // Option-drag on a Mac; a plain drag selects in tmux, which copies on release).
  const [menuSelection, setMenuSelection] = useState("")
  // What fingers selected, which has a bar of its own.
  const [selected, setSelected] = useState<Selected>()
  const fingersRef = useRef<FingerSelection>(null)
  // Has a phone's keyboard start over, see the terminal's creation.
  const typingRef = useRef<() => void>(null)
  const [copied, setCopied] = useState(false)
  // The key tells one request from the next, also for the same page.
  const [asked, setAsked] = useState<{ url: URL; key: number }>()
  const openLink = useCallback((uri: string) => {
    if (onLinkRef.current?.(uri)) return
    if (inApp) openExternal(uri)
    else window.open(uri, "_blank", "noopener,noreferrer")
  }, [])
  const copiedTimer = useRef<ReturnType<typeof setTimeout>>(undefined)
  const showCopied = useCallback(() => {
    setCopied(true)
    clearTimeout(copiedTimer.current)
    copiedTimer.current = setTimeout(() => setCopied(false), 1500)
  }, [])
  useEffect(() => () => clearTimeout(copiedTimer.current), [])

  const copy = useCallback(
    (text: string) => {
      if (!text) return false
      copyText(text).then(showCopied, () =>
        toast.error("Could not copy", {
          description: "The browser did not allow access to the clipboard.",
        })
      )
      return true
    },
    [showCopied]
  )
  const copySelection = useCallback(
    () => copy(termRef.current?.getSelection() ?? ""),
    [copy]
  )

  // Pasted and dropped files go into the sandbox, and their paths into the terminal: an agent
  // such as Claude Code reads an image from its path, as it can't reach this machine's clipboard.
  const pasteFiles = useCallback(async (files: File[]) => {
    const upload = onPasteFileRef.current
    if (!upload || !connectedRef.current || suspendedRef.current) return
    setPasting(true)
    try {
      const paths = await Promise.all(files.map(upload))
      termRef.current?.paste(paths.join(" "))
    } catch (err) {
      toast.error(
        files.length === 1
          ? "Could not paste the file"
          : "Could not paste the files",
        { description: errorMessage(err) }
      )
    } finally {
      setPasting(false)
      termRef.current?.focus()
    }
  }, [])

  const pasteClipboard = useCallback(async () => {
    const term = termRef.current
    if (!term || !connectedRef.current || suspendedRef.current) return
    try {
      const clipboard = (navigator as Partial<Navigator>).clipboard
      // An image on the clipboard goes in as a file; reading it may be refused, and then
      // the clipboard's text still goes in.
      if (onPasteFileRef.current && typeof clipboard?.read === "function") {
        const images = await clipboardImages(clipboard).catch(() => [])
        if (images.length > 0) return await pasteFiles(images)
      }
      if (typeof clipboard?.readText !== "function") throw new Error()
      const text = await clipboard.readText()
      if (text) term.paste(text)
      term.focus()
    } catch {
      // Reading the clipboard needs permission and a secure page; the paste key always works.
      toast("Paste with the keyboard", {
        description: `The browser did not allow reading the clipboard here. Press ${isMac ? "⌘V" : "Ctrl+V"} in the terminal instead.`,
      })
      term.focus()
    }
  }, [pasteFiles])

  const consumeCtrl = useCallback((data: string) => {
    if (!ctrlArmedRef.current || pasteEventPendingRef.current) return data
    const controlledData = applyControlKey(data)
    if (controlledData === null) return data
    ctrlArmedRef.current = false
    setCtrlArmed(false)
    return controlledData
  }, [])

  const sendTerminalInput = useCallback((data: string) => {
    if (!connectedRef.current || suspendedRef.current) return
    const term = termRef.current
    if (!term) return
    const arrow =
      data.length === 3 && data.startsWith("\x1b[") && "ABCD".includes(data[2])
    typingRef.current?.()
    // Match xterm's physical arrow-key output when the shell enabled DECCKM.
    term.input(
      arrow && term.modes.applicationCursorKeysMode ? `\x1bO${data[2]}` : data,
      true
    )
  }, [])

  const focusTerminal = useCallback(() => {
    if (!connectedRef.current || suspendedRef.current) return
    termRef.current?.focus()
  }, [])

  const toggleCtrl = useCallback(() => {
    const next = !ctrlArmedRef.current
    ctrlArmedRef.current = next
    setCtrlArmed(next)
  }, [])

  useEffect(() => {
    const el = container.current
    if (!el) return
    connectedRef.current = false
    setConnected(false)
    ctrlArmedRef.current = false
    setCtrlArmed(false)
    const term = new XTerm({
      fontFamily: terminalFont,
      fontSize: fontSizeRef.current,
      cursorBlink: true,
      theme: paletteRef.current,
      allowProposedApi: true,
      macOptionClickForcesSelection: true,
    })
    const fit = new FitAddon()
    term.loadAddon(fit)
    // The addon's own handler opens a blank window first and then sets its address, which the
    // app's window.open refuses, as it gets no address: a click did nothing there.
    term.loadAddon(
      new WebLinksAddon((event, uri) => {
        event.preventDefault()
        openLink(uri)
      })
    )
    term.registerLinkProvider({
      provideLinks: (row, found) => {
        const of = pictureOfRef.current
        found(
          of &&
            pictureLinks(term, row, (ref) => {
              const picture = of(ref)
              return picture && (() => onPictureRef.current?.(picture))
            })
        )
      },
    })
    const offerPage = (url: URL) =>
      setAsked((a) => ({ url, key: (a?.key ?? 0) + 1 }))
    term.parser.registerOscHandler(openURLOsc, (data) => {
      const page = askedPage(data)
      if (page) offerPage(page)
      return true
    })
    // From the page's own events, not xterm's onData, which also carries the terminal's answers
    // to a program's queries, so a program could make them to look like input.
    let lastInput = -Infinity
    let pressed = false
    const markInput = (e: Event) => {
      if (e.isTrusted) lastInput = performance.now()
    }
    const markPress = (e: Event) => {
      pressed = true
      markInput(e)
    }
    // A selection can end outside the terminal.
    const markRelease = (e: Event) => {
      if (pressed) markInput(e)
      pressed = false
    }
    el.addEventListener("keydown", markInput, true)
    el.addEventListener("input", markInput, true)
    el.addEventListener("pointerdown", markPress, true)
    window.addEventListener("pointerup", markRelease, true)
    term.loadAddon(
      new ClipboardAddon(
        undefined,
        terminalClipboard(() => performance.now() - lastInput, showCopied)
      )
    )
    // Ctrl+Shift+C copies xterm's selection, as in desktop terminals; Ctrl+C stays the
    // interrupt. On a Mac, ⌘C copies through the browser's copy event, which xterm handles.
    term.attachCustomKeyEventHandler((e) => {
      if (
        e.type === "keydown" &&
        !isMac &&
        e.ctrlKey &&
        e.shiftKey &&
        e.code === "KeyC"
      ) {
        e.preventDefault()
        copySelection()
        return false
      }
      return true
    })
    term.open(el)
    // The browser can take the WebGL context away, as after sleep or a GPU restart, or for
    // another canvas when too many are open; one it gives back has lost the glyphs drawn
    // before, so most text showed in the background's color. The DOM renderer takes over
    // instead, and the next time the terminal is shown it tries WebGL again.
    let webgl: WebglAddon | undefined
    const loadWebgl = () => {
      if (webgl || disposed) return
      try {
        const addon = new WebglAddon()
        addon.onContextLoss(() => {
          if (webgl === addon) webgl = undefined
          addon.dispose()
        })
        term.loadAddon(addon)
        webgl = addon
      } catch {
        // The DOM renderer is fine where WebGL is unavailable.
      }
    }
    termRef.current = term
    fitRef.current = fit

    const encoder = new TextEncoder()
    let ws: WebSocket | null = null
    let disposed = false
    loadWebgl()
    webglRef.current = loadWebgl
    let retry: ReturnType<typeof setTimeout> | undefined
    let attempts = 0
    let parked = false
    let started = false
    // The shell ended: nothing is left to connect to.
    let ended = false
    const check = new SocketCheck(
      () => send(JSON.stringify({ type: "ping" })),
      () => reconnect()
    )

    const park = () => {
      if (parked) return
      parked = true
      clearTimeout(retry)
      connectedRef.current = false
      setConnected(false)
      ctrlArmedRef.current = false
      setCtrlArmed(false)
      term.write("\r\n\x1b[2m[Computer suspended]\x1b[0m\r\n")
    }

    const send = (data: string | Uint8Array<ArrayBuffer>) => {
      if (ws?.readyState === WebSocket.OPEN) ws.send(data)
    }
    const sendSize = () =>
      send(JSON.stringify({ type: "resize", cols: term.cols, rows: term.rows }))
    // tmux sizes a session to the terminal used last, of all the windows and devices it shows
    // in, and in the others lines are cut off. Its size sent again makes this one the last.
    claimRef.current = () => {
      if (el.offsetWidth > 0 && document.visibilityState === "visible")
        sendSize()
    }
    const claim = () => claimRef.current?.()
    window.addEventListener("focus", claim)
    // Puts another socket in the place of one that says nothing more. tmux draws the screen again
    // for it, so nothing is missing.
    const reconnect = () => {
      if (disposed || parked || !started || ended) return
      const old = ws
      ws = null
      old?.close()
      connectedRef.current = false
      setConnected(false)
      connect()
    }
    // A phone cuts the page's connections while another app is in front, and says nothing.
    const stopWaking = onWake(
      () => {
        claim()
        if (ws?.readyState === WebSocket.OPEN) check.ask(wokeWait)
        else {
          attempts = 0
          reconnect()
        }
        // What was drawn may be gone too.
        if (el.offsetWidth === 0) return
        loadWebgl()
        term.refresh(0, term.rows - 1)
      },
      () => {
        if (ws?.readyState === WebSocket.OPEN) check.ask(askWait)
      }
    )
    const connect = () => {
      clearTimeout(retry)
      if (suspendedRef.current) return park()
      const proto = window.location.protocol === "https:" ? "wss:" : "ws:"
      const sock = new WebSocket(
        `${proto}//${window.location.host}${url}?cols=${term.cols}&rows=${term.rows}`
      )
      ws = sock
      sock.binaryType = "arraybuffer"
      sock.onopen = () => {
        if (disposed || ws !== sock || suspendedRef.current) {
          sock.close()
          return
        }
        attempts = 0
        check.heard()
        connectedRef.current = true
        setConnected(true)
        // The box may have changed while the socket connected, as when a phone turns.
        sendSize()
      }
      sock.onmessage = (e: MessageEvent<ArrayBuffer | string>) => {
        if (ws !== sock) return
        check.heard()
        // A text message is the answer to a ping.
        if (typeof e.data !== "string") term.write(new Uint8Array(e.data))
      }
      sock.onclose = (e) => {
        // A socket closed by park() may report after resume opened its successor.
        if (disposed || ws !== sock) return
        check.heard()
        connectedRef.current = false
        setConnected(false)
        ctrlArmedRef.current = false
        setCtrlArmed(false)
        if (e.code === 1000 && e.reason === "exited") {
          ended = true
          onExitRef.current()
          return
        }
        if (suspendedRef.current) return park()
        if (attempts === 0)
          term.write("\r\n\x1b[2m[connection lost, reconnecting…]\x1b[0m\r\n")
        attempts++
        retry = setTimeout(connect, Math.min(500 * attempts, 5000))
      }
    }

    const subs = [
      term.onData((d) => {
        fingersRef.current?.typed(d)
        send(encoder.encode(consumeCtrl(d)))
      }),
      term.onBinary((d) => send(Uint8Array.from(d, (c) => c.charCodeAt(0)))),
      term.onResize(sendSize),
    ]
    const terminalTextarea = el.querySelector("textarea")
    // A phone's keyboard edits text rather than press keys, and xterm types its suggestions as a
    // second copy. A computer's own keyboard stays xterm's, other scripts included.
    const typing: ReturnType<typeof takeTouchTyping> | undefined =
      terminalTextarea && window.matchMedia("(pointer: coarse)").matches
        ? takeTouchTyping(el, terminalTextarea, (keys) => {
            const ctrl = ctrlArmedRef.current
            term.input(keys, true)
            if (ctrl) typing?.reset()
          })
        : undefined
    typingRef.current = () => typing?.reset()
    const markTerminalPaste = (event: ClipboardEvent) => {
      if (event.target !== terminalTextarea) return
      // A pasted file, such as a screenshot, never reaches xterm, which would paste the
      // text that may come with it instead.
      const files = onPasteFileRef.current ? pastedFiles(event) : undefined
      if (files) {
        event.preventDefault()
        event.stopImmediatePropagation()
        void Promise.resolve(files).then((f) => {
          if (f.length > 0) void pasteFiles(f)
        })
        return
      }
      typing?.reset()
      pasteEventPendingRef.current = true
      // xterm emits pasted data synchronously from its paste handler. Clear the
      // guard if the browser had no paste payload and therefore emitted no data.
      queueMicrotask(() => {
        pasteEventPendingRef.current = false
      })
    }
    document.addEventListener("paste", markTerminalPaste, true)
    const dragOver = (event: DragEvent) => {
      if (onPasteFileRef.current && event.dataTransfer?.types.includes("Files"))
        event.preventDefault()
    }
    const drop = (event: DragEvent) => {
      const files = [...(event.dataTransfer?.files ?? [])]
      if (files.length === 0 || !onPasteFileRef.current) return
      event.preventDefault()
      void pasteFiles(files)
    }
    el.addEventListener("dragover", dragOver)
    el.addEventListener("drop", drop)
    // The right button opens Studio's menu, not tmux's: tmux would draw a menu of its own
    // under the browser's.
    const keepRightButton = (event: MouseEvent) => {
      if (event.button === 2) event.stopPropagation()
    }
    el.addEventListener("mousedown", keepRightButton, true)
    el.addEventListener("mouseup", keepRightButton, true)
    // xterm.js takes no touches: a finger scrolls as the wheel does, which tmux and full-screen
    // programs handle themselves. They move several lines for each turn of it.
    const touch = new TouchScroll()
    // A finger that rests selects, or on a blank opens the menu, and never tmux's own.
    // The box's size of before a selection, while the terminal keeps it.
    let kept = false
    const fingers = new FingerSelection(term, el, (s) => {
      setSelected(s)
      if (s || !kept) return
      kept = false
      // After the event that ended it, which may be the terminal's own change of size.
      setTimeout(() => {
        if (!disposed && el.offsetWidth > 0) refit()
      })
    })
    fingersRef.current = fingers
    let touched = -Infinity
    const menuAt = (x: number, y: number) => {
      touch.stop()
      el.dispatchEvent(
        new MouseEvent("contextmenu", {
          clientX: x,
          clientY: y,
          button: 2,
          bubbles: true,
          cancelable: true,
        })
      )
    }
    const keepLongPress = (e: Event) => {
      // The browser's own long press comes a little later than Studio's.
      if (!e.isTrusted || performance.now() - touched > 1500) return
      e.preventDefault()
      e.stopPropagation()
    }
    const keepTouchClick = (e: Event) => {
      if (!fingers.quiet) return
      e.preventDefault()
      e.stopPropagation()
    }
    // The menu times a touch by itself, and would open over a selection.
    const keepTouchStart = (e: Event) => e.stopPropagation()
    el.addEventListener("contextmenu", keepLongPress, true)
    el.addEventListener("touchstart", keepTouchStart, { passive: true })
    // Chrome on Android makes a mouse move of a long press too.
    const touchClicks = ["mousemove", "mousedown", "mouseup", "click"]
    for (const type of touchClicks)
      el.addEventListener(type, keepTouchClick, true)
    let frame = 0
    const scroll = (lines: number, x: number, y: number) => {
      if (lines === 0) return
      if (
        term.modes.mouseTrackingMode === "none" &&
        term.buffer.active.type === "normal"
      ) {
        term.scrollLines(lines * wheelLines)
        return
      }
      for (let i = 0; i < Math.abs(lines); i++)
        term.element?.dispatchEvent(
          new WheelEvent("wheel", {
            deltaY: Math.sign(lines),
            deltaMode: WheelEvent.DOM_DELTA_LINE,
            clientX: x,
            clientY: y,
            bubbles: true,
            cancelable: true,
          })
        )
    }
    const step = () => (el.offsetHeight / term.rows) * wheelLines
    const touchDown = (e: PointerEvent) => {
      if (e.pointerType !== "touch") return
      cancelAnimationFrame(frame)
      touched = performance.now()
      touch.down(e.pointerId, e.clientY, e.timeStamp)
      // Two fingers select nothing.
      if (e.isPrimary)
        fingers.down(e.clientX, e.clientY, () => menuAt(e.clientX, e.clientY))
      else fingers.up()
    }
    const touchMove = (e: PointerEvent) => {
      if (e.pointerType !== "touch") return
      if (e.isPrimary) {
        touched = performance.now()
        fingers.move(e.clientX, e.clientY)
      }
      if (fingers.dragging) return touch.stop()
      scroll(
        touch.move(e.pointerId, e.clientY, e.timeStamp, step()),
        e.clientX,
        e.clientY
      )
    }
    const touchUp = (e: PointerEvent) => {
      if (e.pointerType !== "touch") return
      if (e.isPrimary) {
        // xterm looks a link up as the mouse moves over it, and a finger doesn't: a tap may find
        // the one that stood there before.
        const link = fingers.tapped(e.clientX, e.clientY)
        fingers.up()
        if (link?.joined) offerPage(new URL(link.url))
        else if (link) openLink(link.url)
      }
      touch.up(e.pointerId, e.timeStamp)
      const { clientX, clientY } = e
      const glide = (now: number) => {
        scroll(touch.glide(now, step()), clientX, clientY)
        if (touch.going) frame = requestAnimationFrame(glide)
      }
      if (touch.going) frame = requestAnimationFrame(glide)
    }
    const touchCancel = () => {
      fingers.up()
      touch.stop()
    }
    el.addEventListener("pointerdown", touchDown)
    el.addEventListener("pointermove", touchMove)
    el.addEventListener("pointerup", touchUp)
    el.addEventListener("pointercancel", touchCancel)
    // Text measured before the terminal's font arrived would keep the other font's width.
    const font = `${term.options.fontSize}px "JetBrains Mono"`
    if (!document.fonts.check(font))
      void document.fonts.load(font).then(
        () => {
          if (disposed) return
          term.options.fontFamily = `${terminalFont}, monospace`
          webgl?.clearTextureAtlas()
          if (el.offsetWidth > 0) refit()
        },
        () => {}
      )
    // Attach once the terminal is visible and sized: the shell starts at the size we send,
    // and tabs that are never shown never connect.
    let width = 0
    const observer = new ResizeObserver(() => {
      if (el.offsetWidth === 0 || el.offsetHeight === 0) return
      // The phone's keyboard comes or goes: with other rows the program would draw everything anew,
      // and the selection would lie on other text. The terminal follows once it ended.
      if (fingers.active && el.offsetWidth === width) {
        kept = true
        return
      }
      width = el.offsetWidth
      refit()
      if (!started) {
        started = true
        connect()
      }
    })
    observer.observe(el)
    // Other columns put other text where the ends were.
    subs.push(term.onResize(() => fingers.clear()))
    parkRef.current = (on) => {
      if (on) {
        if (!started) return
        park()
        ws?.close()
      } else if (parked) {
        parked = false
        attempts = 0
        connect()
      }
    }

    return () => {
      parkRef.current = null
      webglRef.current = null
      claimRef.current = null
      window.removeEventListener("focus", claim)
      stopWaking()
      check.heard()
      typing?.stop()
      typingRef.current = null
      fingers.dispose()
      fingersRef.current = null
      el.removeEventListener("contextmenu", keepLongPress, true)
      el.removeEventListener("touchstart", keepTouchStart)
      for (const type of touchClicks)
        el.removeEventListener(type, keepTouchClick, true)
      cancelAnimationFrame(frame)
      el.removeEventListener("pointerdown", touchDown)
      el.removeEventListener("pointermove", touchMove)
      el.removeEventListener("pointerup", touchUp)
      el.removeEventListener("pointercancel", touchCancel)
      disposed = true
      clearTimeout(retry)
      observer.disconnect()
      document.removeEventListener("paste", markTerminalPaste, true)
      el.removeEventListener("keydown", markInput, true)
      el.removeEventListener("input", markInput, true)
      el.removeEventListener("pointerdown", markPress, true)
      window.removeEventListener("pointerup", markRelease, true)
      el.removeEventListener("dragover", dragOver)
      el.removeEventListener("drop", drop)
      el.removeEventListener("mousedown", keepRightButton, true)
      el.removeEventListener("mouseup", keepRightButton, true)
      pasteEventPendingRef.current = false
      subs.forEach((s) => s.dispose())
      ws?.close()
      term.dispose()
    }
  }, [consumeCtrl, copySelection, pasteFiles, refit, showCopied, url])

  useEffect(() => {
    suspendedRef.current = suspended
    parkRef.current?.(suspended)
    if (suspended) {
      ctrlArmedRef.current = false
      setCtrlArmed(false)
    }
  }, [suspended])

  useEffect(() => {
    if (termRef.current) termRef.current.options.theme = palette
  }, [palette])

  const takeSharedRef = useRef(takeShared)
  useEffect(() => {
    takeSharedRef.current = takeShared
  })
  useEffect(() => {
    if (!connected || !active) return
    const shared = takeSharedRef.current?.()
    if (!shared) return
    const files = shared.files.length > 0
    // The files' paths follow once they are there.
    if (shared.text) termRef.current?.paste(shared.text + (files ? " " : ""))
    if (files) void pasteFiles(shared.files)
  }, [connected, active, pasteFiles])

  const minCols = minSize?.cols
  const minRows = minSize?.rows
  useEffect(() => {
    if (container.current?.offsetWidth) refit()
  }, [fontSize, minCols, minRows, refit])

  useEffect(() => {
    if (!active) {
      ctrlArmedRef.current = false
      setCtrlArmed(false)
      return
    }
    webglRef.current?.()
    refit()
    claimRef.current?.()
    // A box being typed in elsewhere on the page, such as the chat's, keeps the keys. Another
    // terminal's input doesn't: switching sessions by key leaves it focused, and the keys
    // follow to the session switched to.
    const typing = document.activeElement?.closest(
      "input, textarea, [contenteditable='true']"
    )
    if (
      !typing ||
      typing.classList.contains("xterm-helper-textarea") ||
      container.current?.contains(typing)
    )
      termRef.current?.focus()
  }, [active])

  return (
    // No ScrollArea: xterm.js scrolls its own scrollback.
    <div
      className={cn(
        "relative flex size-full min-h-0 min-w-0 flex-col overflow-hidden p-2",
        !active && "hidden",
        className
      )}
      style={{ background: palette.background }}
    >
      <ContextMenu
        onOpenChange={(open) => {
          if (open) setMenuSelection(termRef.current?.getSelection() ?? "")
          else termRef.current?.focus()
        }}
      >
        <div className="relative flex min-h-0 min-w-0 flex-1">
          <ContextMenuTrigger
            ref={container}
            className="relative min-h-0 min-w-0 flex-1 touch-none"
            aria-label="Terminal"
          />
          {selected && (
            <TerminalSelection
              selected={selected}
              onDrag={(end, x, y) => fingersRef.current?.drag(end, x, y) ?? end}
              onCopy={() => {
                copy(selected.text)
                fingersRef.current?.clear()
              }}
              onPaste={
                connected && !suspended
                  ? () => {
                      fingersRef.current?.clear()
                      void pasteClipboard()
                    }
                  : undefined
              }
              onClose={() => fingersRef.current?.clear()}
            />
          )}
        </div>
        <ContextMenuContent>
          <ContextMenuItem disabled={!menuSelection} onClick={copySelection}>
            <CopyIcon />
            Copy
            {!isMac && <ContextMenuShortcut>Ctrl+Shift+C</ContextMenuShortcut>}
          </ContextMenuItem>
          <ContextMenuItem
            disabled={!connected || suspended}
            onClick={() => void pasteClipboard()}
          >
            <ClipboardTextIcon />
            Paste
            <ContextMenuShortcut>{isMac ? "⌘V" : "Ctrl+V"}</ContextMenuShortcut>
          </ContextMenuItem>
          <ContextMenuSeparator />
          <ContextMenuCheckboxItem
            checked={keptDark}
            onCheckedChange={setTerminalsDark}
          >
            Always dark
          </ContextMenuCheckboxItem>
          <ContextMenuSeparator />
          <p className="max-w-56 px-2 py-1 text-caption text-muted-foreground">
            Drag to select: it is copied when you let go and stays marked until
            you click.
          </p>
        </ContextMenuContent>
      </ContextMenu>
      {asked && (
        <AskedPage
          key={asked.key}
          url={asked.url}
          onOpen={openLink}
          onClose={() => setAsked(undefined)}
        />
      )}
      {(copied || pasting) && (
        <span
          role="status"
          className="pointer-events-none absolute top-3 right-4 rounded-md px-2 py-0.5 text-xs shadow"
          style={{
            background: palette.selectionBackground,
            color: palette.foreground,
          }}
        >
          {pasting ? "Pasting…" : "Copied"}
        </span>
      )}
      <TerminalControls
        disabled={!connected || suspended}
        ctrlArmed={ctrlArmed}
        onToggleCtrl={toggleCtrl}
        onInput={sendTerminalInput}
        onFocus={focusTerminal}
      />
    </div>
  )
}
