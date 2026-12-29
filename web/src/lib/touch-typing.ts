/** What the key that deletes the character before the cursor sends. */
const del = "\x7f"

/** Scripts whose keyboards turn what is typed into other characters only once a word is picked. */
const picked =
  /[\p{Script=Han}\p{Script=Hiragana}\p{Script=Katakana}\p{Script=Hangul}\p{Script=Bopomofo}]/u

/** The keys that turn from into to, both ending at the cursor. */
export function edits(from: string, to: string): string {
  const a = [...from]
  const b = [...to]
  let same = 0
  while (same < a.length && same < b.length && a[same] === b[same]) same++
  return (
    del.repeat(a.length - same) + b.slice(same).join("").replace(/\r?\n/g, "\r")
  )
}

type Key = Pick<KeyboardEvent, "key" | "keyCode" | "isComposing">
type Box = { value: string }

/**
 * What a phone's keyboard types into a terminal's hidden text box, as keys. Such a keyboard sends
 * no keys: it edits the box's text, and a suggestion replaces words it already has. xterm.js sends
 * the box's whole text again then, so everything stood there twice. This compares the text with
 * what the program got, deletes what is no longer there and types the rest.
 *
 * Each method returns true for an event that is taken here, which xterm must not see.
 */
export class TouchTyping {
  private readonly box: Box
  private readonly send: (keys: string) => void
  /** The box's text as the program has it before its cursor. */
  private sent = ""
  private composing = false
  /** A key with a code of its own went down, which xterm sends. */
  private real = false

  constructor(box: Box, send: (keys: string) => void) {
    this.box = box
    this.send = send
  }

  /**
   * The program's cursor is no longer after the box's text, as after Enter, an arrow or a paste:
   * the keyboard starts over, and doesn't correct what it can't reach.
   */
  reset() {
    this.box.value = ""
    this.sent = ""
  }

  keyDown(e: Key): boolean {
    this.settle()
    this.real = !(e.keyCode === 229 || e.isComposing)
    if (!this.real) return true
    if (e.key.length > 1 && !/^(Shift|Control|Alt|Meta)/.test(e.key))
      this.reset()
    return false
  }

  keyUp(): boolean {
    const mine = !this.real
    this.real = false
    return mine
  }

  /** The box is about to change; prevent says that it shouldn't, as this did it. */
  beforeInput(inputType: string): { prevent: boolean } {
    if (this.real) return { prevent: false }
    this.settle()
    if (inputType === "insertLineBreak" || inputType === "insertParagraph") {
      this.reset()
      this.send("\r")
      return { prevent: true }
    }
    // Nothing is left in the box to delete, but the program may have something.
    if (inputType.startsWith("delete") && this.box.value === "") {
      this.send(del)
      return { prevent: true }
    }
    return { prevent: false }
  }

  input(): boolean {
    if (this.real) {
      this.sent = this.box.value
      return false
    }
    this.type()
    return true
  }

  compositionStart() {
    this.settle()
    this.composing = true
  }

  compositionEnd() {
    this.composing = false
    this.type()
  }

  /** The box lost the focus, which empties it. */
  blur() {
    this.composing = false
    this.sent = ""
  }

  private type() {
    const keys = edits(this.sent, this.box.value)
    // Half a word of these is other characters than the word: it goes once it is picked.
    if (this.composing && picked.test(keys)) return
    this.sent = this.box.value
    if (!keys) return
    this.send(keys)
    if (keys.includes("\r")) this.reset()
  }

  /** xterm empties the box at times, as on Enter. */
  private settle() {
    if (!this.composing) this.sent = this.box.value
  }
}

/** Puts a TouchTyping before xterm's own handling of area, a text box in el. */
export function takeTouchTyping(
  el: HTMLElement,
  area: HTMLTextAreaElement,
  send: (keys: string) => void
): { reset: () => void; stop: () => void } {
  const typing = new TouchTyping(area, send)
  const off = new AbortController()
  const on = <T extends keyof HTMLElementEventMap>(
    type: T,
    fn: (e: HTMLElementEventMap[T]) => boolean
  ) =>
    // On the way down to the text box, so before xterm's handlers there.
    el.addEventListener(
      type,
      (e) => {
        if (e.target === area && fn(e)) e.stopPropagation()
      },
      { capture: true, signal: off.signal }
    )
  on("keydown", (e) => typing.keyDown(e))
  on("keyup", () => typing.keyUp())
  on("beforeinput", (e) => {
    if (typing.beforeInput(e.inputType).prevent) e.preventDefault()
    return false
  })
  on("input", () => typing.input())
  on("compositionstart", () => {
    typing.compositionStart()
    return true
  })
  on("compositionupdate", () => true)
  on("compositionend", () => {
    typing.compositionEnd()
    return true
  })
  on("blur", () => {
    typing.blur()
    return false
  })
  return { reset: () => typing.reset(), stop: () => off.abort() }
}
