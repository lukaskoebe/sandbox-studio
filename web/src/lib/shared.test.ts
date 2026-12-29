import assert from "node:assert/strict"
import { test } from "node:test"
import { putInTerminal, sharedText, takeForTerminal } from "./shared.ts"

test("a shared page is its title and its address, each once", () => {
  assert.equal(
    sharedText({ title: "Docs", text: "https://example.com/a", url: "" }),
    "Docs\nhttps://example.com/a"
  )
  assert.equal(
    sharedText({
      title: "Look",
      text: "Look at https://example.com/a",
      url: "https://example.com/a",
    }),
    "Look at https://example.com/a"
  )
  assert.equal(sharedText({}), "")
})

test("one terminal of the computer gets it", () => {
  putInTerminal("sb", { files: [], text: "hi" })
  assert.equal(takeForTerminal("other"), undefined)
  assert.equal(takeForTerminal("sb")?.text, "hi")
  assert.equal(takeForTerminal("sb"), undefined)
})
