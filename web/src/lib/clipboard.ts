/**
 * Write text to the system clipboard, including on LAN HTTP pages where the
 * async Clipboard API is unavailable.
 */
export async function copyText(text: string): Promise<void> {
  if (typeof navigator !== "undefined") {
    try {
      const clipboard = (navigator as Partial<Navigator>).clipboard
      if (typeof clipboard?.writeText === "function") {
        await clipboard.writeText(text)
        return
      }
    } catch {
      // The Clipboard API can be missing, denied, or unavailable outside a
      // secure context. Try the synchronous browser fallback below.
    }
  }

  copyTextWithExecCommand(text)
}

/**
 * Write text that is still on its way, such as a secret fetched on a click. WebKit takes a
 * write only within the click, so a ClipboardItem that holds the promise starts it there and
 * fills it when the text comes; where that is refused, the text is written once it is here.
 */
export async function copyTextLater(text: Promise<string>): Promise<void> {
  const clipboard =
    typeof navigator !== "undefined"
      ? (navigator as Partial<Navigator>).clipboard
      : undefined
  if (
    typeof ClipboardItem !== "undefined" &&
    typeof clipboard?.write === "function"
  ) {
    try {
      const blob = text.then((t) => new Blob([t], { type: "text/plain" }))
      await clipboard.write([new ClipboardItem({ "text/plain": blob })])
      return
    } catch {
      // The text not coming is the error to show; a refused write tries the other way.
      await text
    }
  }
  await copyText(await text)
}

function copyTextWithExecCommand(text: string): void {
  if (typeof document === "undefined") {
    throw new Error("Clipboard access is unavailable")
  }

  const activeElement = document.activeElement
  const inputSelection = getInputSelection(activeElement)
  const selection = document.getSelection()
  const selectionSnapshot = selection
    ? {
        anchorNode: selection.anchorNode,
        anchorOffset: selection.anchorOffset,
        focusNode: selection.focusNode,
        focusOffset: selection.focusOffset,
        ranges: Array.from({ length: selection.rangeCount }, (_, index) =>
          selection.getRangeAt(index).cloneRange()
        ),
      }
    : null
  const scrollPositions = captureScrollPositions(
    activeElement,
    selectionSnapshot?.anchorNode ?? null,
    selectionSnapshot?.focusNode ?? null
  )
  const windowScroll = { x: window.scrollX, y: window.scrollY }

  const textarea = document.createElement("textarea")
  textarea.value = text
  textarea.readOnly = true
  textarea.tabIndex = -1
  textarea.setAttribute("aria-hidden", "true")
  textarea.style.position = "fixed"
  textarea.style.top = "0"
  textarea.style.left = "-9999px"
  textarea.style.width = "1px"
  textarea.style.height = "1px"
  textarea.style.padding = "0"
  textarea.style.border = "0"
  textarea.style.opacity = "0"
  textarea.style.fontSize = "16px"

  let copied = false
  try {
    document.body.appendChild(textarea)
    textarea.focus({ preventScroll: true })
    textarea.setSelectionRange(0, textarea.value.length)
    copied = document.execCommand("copy")
  } finally {
    textarea.remove()
    try {
      restoreSelection(selectionSnapshot)
    } finally {
      try {
        // DOM selection restoration can reset an input's own selection in Chrome.
        // Restore its focus and range last so typing resumes at the original caret.
        restoreFocus(activeElement, inputSelection)
      } finally {
        restoreScrollPositions(scrollPositions, windowScroll)
      }
    }
  }

  if (!copied) throw new Error("Clipboard access is unavailable")
}

type InputSelection = {
  element: HTMLInputElement | HTMLTextAreaElement
  start: number | null
  end: number | null
  direction: "forward" | "backward" | "none" | null
}

function getInputSelection(element: Element | null): InputSelection | null {
  if (
    !(element instanceof HTMLInputElement) &&
    !(element instanceof HTMLTextAreaElement)
  ) {
    return null
  }

  try {
    return {
      element,
      start: element.selectionStart,
      end: element.selectionEnd,
      direction: element.selectionDirection,
    }
  } catch {
    // Some input types do not support text selection.
    return null
  }
}

function captureScrollPositions(
  activeElement: Element | null,
  anchorNode: Node | null,
  focusNode: Node | null
): Array<{ element: Element; left: number; top: number }> {
  const elements = new Set<Element>()
  const addAncestors = (node: Node | null) => {
    let element = node instanceof Element ? node : node?.parentElement
    while (element) {
      elements.add(element)
      element = element.parentElement
    }
  }

  addAncestors(activeElement)
  addAncestors(anchorNode)
  addAncestors(focusNode)
  elements.add(document.documentElement)
  elements.add(document.body)

  return Array.from(elements, (element) => ({
    element,
    left: element.scrollLeft,
    top: element.scrollTop,
  }))
}

function restoreFocus(
  activeElement: Element | null,
  inputSelection: InputSelection | null
): void {
  if (!(activeElement instanceof HTMLElement) || !activeElement.isConnected) {
    return
  }

  activeElement.focus({ preventScroll: true })
  if (
    inputSelection &&
    inputSelection.element === activeElement &&
    inputSelection.start !== null &&
    inputSelection.end !== null
  ) {
    try {
      inputSelection.element.setSelectionRange(
        inputSelection.start,
        inputSelection.end,
        inputSelection.direction ?? undefined
      )
    } catch {
      // Ignore selection restoration failures for unsupported input types.
    }
  }
}

function restoreSelection(
  snapshot: {
    anchorNode: Node | null
    anchorOffset: number
    focusNode: Node | null
    focusOffset: number
    ranges: Range[]
  } | null
): void {
  const selection = document.getSelection()
  if (!selection || !snapshot) return

  selection.removeAllRanges()
  const { anchorNode, anchorOffset, focusNode, focusOffset, ranges } = snapshot
  if (
    anchorNode?.isConnected &&
    focusNode?.isConnected &&
    typeof selection.setBaseAndExtent === "function"
  ) {
    selection.setBaseAndExtent(anchorNode, anchorOffset, focusNode, focusOffset)
    return
  }

  for (const range of ranges) {
    if (range.startContainer.isConnected && range.endContainer.isConnected) {
      selection.addRange(range)
    }
  }
}

function restoreScrollPositions(
  positions: Array<{ element: Element; left: number; top: number }>,
  windowScroll: { x: number; y: number }
): void {
  for (const { element, left, top } of positions) {
    element.scrollLeft = left
    element.scrollTop = top
  }
  try {
    window.scrollTo(windowScroll.x, windowScroll.y)
  } catch {
    // Retain the element scroll restoration if window scrolling is unavailable.
  }
}

/**
 * Copy the picture at url to the system clipboard as a PNG, the type every app pastes. A
 * web view's own Copy Image puts the picture's address there too, which for a picture of
 * Studio's (a blob: or signed-in URL) no other app can open, and Studio's composer then
 * takes the address instead of the picture.
 */
export async function copyPicture(url: string): Promise<void> {
  const clipboard = (navigator as Partial<Navigator>).clipboard
  if (
    typeof clipboard?.write !== "function" ||
    typeof ClipboardItem === "undefined"
  )
    throw new Error(
      "This browser doesn't let Studio copy pictures here: download it instead."
    )
  // The item takes the picture still to come, so the copy counts as the click's in browsers
  // that allow it only right then (Safari).
  const png = fetch(url)
    .then((r) => {
      if (!r.ok) throw new Error(`Studio answered ${r.status}.`)
      return r.blob()
    })
    .then((b) => (b.type === "image/png" ? b : asPNG(b)))
  await clipboard.write([new ClipboardItem({ "image/png": png })])
}

async function asPNG(picture: Blob): Promise<Blob> {
  const bitmap = await createImageBitmap(picture)
  const canvas = document.createElement("canvas")
  canvas.width = bitmap.width
  canvas.height = bitmap.height
  canvas.getContext("2d")?.drawImage(bitmap, 0, 0)
  bitmap.close()
  return new Promise((resolve, reject) =>
    canvas.toBlob(
      (b) =>
        b
          ? resolve(b)
          : reject(new Error("The picture couldn't be converted.")),
      "image/png"
    )
  )
}

/** The pictures on the clipboard, as files named like a browser names a pasted one. */
export async function clipboardImages(clipboard: Clipboard): Promise<File[]> {
  const files: File[] = []
  for (const item of await clipboard.read()) {
    const type = item.types.find((t) => t.startsWith("image/"))
    if (!type) continue
    const ext = type.slice("image/".length).replace(/\+.*/, "")
    files.push(new File([await item.getType(type)], `image.${ext}`, { type }))
  }
  return files
}

/**
 * Whether a paste's files are only a picture of its text, as a copy from a spreadsheet or a
 * word processor brings its cells or lines as text, as formatted text, and as an image of them.
 * The formatted text, HTML that holds words or RTF, tells it from a file copied in a file
 * manager, which brings its name as plain text only, and from a copied picture, whose HTML is
 * just an <img>.
 */
function pictureOfText(data: DataTransfer) {
  if (!data.getData("text/plain").trim()) return false
  if (data.types.includes("text/rtf")) return true
  const html = data.getData("text/html")
  if (!html) return false
  const doc = new DOMParser().parseFromString(html, "text/html")
  return !!doc.body.textContent?.trim()
}

/**
 * The files a paste brings, or undefined when it brings text instead: a picture of the text,
 * as a spreadsheet adds, isn't a file. WebKit other than Apple's, as in the Linux app, never
 * hands a paste its files (webkit.org/b/271957): a screenshot pastes as neither files nor
 * text. The clipboard API still reads it, allowed by the paste key, so only when asked from
 * inside the paste event; this gives those pictures.
 */
export function pastedFiles(
  event: ClipboardEvent
): File[] | Promise<File[]> | undefined {
  const data = event.clipboardData
  if (!data) return undefined
  const files = [...data.files]
  if (files.length > 0) return pictureOfText(data) ? undefined : files
  if (data.getData("text/plain")) return undefined
  const clipboard = (navigator as Partial<Navigator>).clipboard
  if (typeof clipboard?.read !== "function") return undefined
  return clipboardImages(clipboard).catch(() => [])
}
