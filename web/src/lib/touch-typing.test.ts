import assert from "node:assert/strict"
import { test } from "node:test"
import { edits, TouchTyping } from "./touch-typing.ts"

const soft = { key: "Unidentified", keyCode: 229, isComposing: false }

/** A box and a program's line, which the keys edit as a shell's does. */
function terminal() {
  const box = { value: "" }
  let line = ""
  const sent: string[] = []
  const typing = new TouchTyping(box, (keys) => {
    sent.push(keys)
    for (const k of keys) {
      if (k === "\x7f") line = [...line].slice(0, -1).join("")
      else if (k === "\r") line = ""
      else line += k
    }
  })
  /** The keyboard makes the box's text value, as one event. */
  const become = (value: string, type = "insertCompositionText") => {
    typing.keyDown(soft)
    if (typing.beforeInput(type).prevent) return
    box.value = value
    typing.input()
    typing.keyUp()
  }
  return { box, typing, become, sent, line: () => line }
}

test("edits deletes what is gone and types the rest", () => {
  assert.equal(edits("", "ls"), "ls")
  assert.equal(edits("teh", "the "), "\x7f\x7fhe ")
  assert.equal(edits("a👍", "a"), "\x7f")
  assert.equal(edits("a", "a\n"), "\r")
  assert.equal(edits("same", "same"), "")
})

test("a word shows as it is typed, and a suggestion replaces only it", () => {
  const t = terminal()
  t.become("git ")
  t.typing.compositionStart()
  for (const w of ["git s", "git st", "git sta"]) t.become(w)
  assert.equal(t.line(), "git sta")
  t.become("git status ")
  t.typing.compositionEnd()
  assert.equal(t.line(), "git status ")
  // The keyboard takes up a word it finished before, and changes it.
  t.typing.compositionStart()
  t.become("git stash ")
  t.typing.compositionEnd()
  assert.equal(t.line(), "git stash ")
  assert.equal(t.sent.at(-1), "\x7f\x7f\x7f\x7fsh ")
})

test("backspace goes on where the box is empty", () => {
  const t = terminal()
  t.become("ab")
  t.typing.reset()
  t.become("", "deleteContentBackward")
  assert.equal(t.line(), "a")
})

test("Enter from the keyboard, as a key or as text, starts over", () => {
  const t = terminal()
  t.become("ls")
  t.become("", "insertLineBreak")
  assert.equal(t.sent.at(-1), "\r")
  assert.equal(t.box.value, "")
  t.become("pwd\n")
  assert.equal(t.sent.at(-1), "pwd\r")
  assert.equal(t.box.value, "")
  t.become("x")
  assert.equal(t.line(), "x")
})

test("a key with a code of its own is xterm's", () => {
  const t = terminal()
  t.become("ls")
  assert.equal(
    t.typing.keyDown({ key: "ArrowUp", keyCode: 38, isComposing: false }),
    false
  )
  assert.equal(t.box.value, "")
  t.typing.keyUp()
  assert.equal(
    t.typing.keyDown({ key: "a", keyCode: 65, isComposing: false }),
    false
  )
  t.box.value = "a"
  assert.equal(t.typing.input(), false)
  assert.equal(t.line(), "ls")
  t.typing.keyUp()
  // What xterm typed is there for a suggestion to replace.
  t.become("and", "insertReplacementText")
  assert.equal(t.sent.at(-1), "nd")
})

test("characters that are picked go once they are", () => {
  const t = terminal()
  t.typing.compositionStart()
  t.become("に")
  t.become("にほん")
  assert.equal(t.line(), "")
  t.become("日本")
  t.typing.compositionEnd()
  assert.equal(t.line(), "日本")
  assert.deepEqual(t.sent, ["日本"])
})
