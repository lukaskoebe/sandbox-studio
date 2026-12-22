import { expect, test } from "@playwright/test"
import {
  parseBlocks,
  readDefinitions,
  slugOf,
  type Block,
} from "../src/lib/markdown"

// The markdown parser, without a page: what the blocks of a text are. How they look is tested
// where a file and a chat show them (artifacts.spec.ts, chat.spec.ts).

const read = (text: string, file = false) => {
  const d = readDefinitions(text, { file })
  return parseBlocks(d.text, { file })
}

function list(b: Block | undefined) {
  if (b?.kind !== "list") throw new Error(`no list but ${b?.kind}`)
  return b
}

test("a list's boxes are tasks, checked or not", () => {
  const l = list(
    read("- [ ] open\n- [x] done\n- [X] done too\n- no box\n- [ ]\n- [y] no")[0]
  )
  expect(l.items).toEqual([
    { checked: false, text: "open" },
    { checked: true, text: "done" },
    { checked: true, text: "done too" },
    { text: "no box" },
    { text: "[ ]" },
    { text: "[y] no" },
  ])
})

test("lists nest, also by two spaces under a number", () => {
  for (const indent of ["  ", "   ", "    ", "\t"]) {
    const outer = list(
      read(`1. first\n${indent}- [x] inner\n${indent}- other\n2. second`)[0]
    )
    expect(outer.items, JSON.stringify(indent)).toHaveLength(2)
    const inner = parseBlocks(outer.items[0].text)
    expect(inner[0]).toEqual({ kind: "para", text: "first" })
    expect(list(inner[1]).items).toEqual([
      { checked: true, text: "inner" },
      { text: "other" },
    ])
  }
  const deep = list(read("- a\n  - b\n    - c\n- d")[0])
  expect(deep.items.map((i) => i.text)).toEqual(["a\n- b\n  - c", "d"])
})

test("an item holds code and paragraphs, and a blank line sets a list apart", () => {
  const l = list(
    read("1. Run\n\n   ```sh\n   make\n\n     test\n   ```\n\n2. Look")[0]
  )
  expect(l).toMatchObject({ ordered: true, start: 1, loose: true })
  expect(parseBlocks(l.items[0].text)).toEqual([
    { kind: "para", text: "Run" },
    { kind: "code", lang: "sh", text: "make\n\n  test" },
  ])
  expect(list(read("- a\n- b")[0]).loose).toBe(false)
  // What follows without an indent is no longer the list.
  expect(read("- a\n\nafter").map((b) => b.kind)).toEqual(["list", "para"])
  expect(read("3. c\n4. d")[0]).toMatchObject({ start: 3 })
})

test("quotes marked as alerts are alerts", () => {
  expect(read("> [!WARNING]\n> Mind the *gap*\n> twice")).toEqual([
    { kind: "alert", alert: "warning", text: "Mind the *gap*\ntwice" },
  ])
  expect(read("> [!OTHER]\n> text")[0].kind).toBe("quote")
  expect(read("> [!NOTE] same line")[0].kind).toBe("quote")
})

test("details fold, nested ones too", () => {
  expect(
    read(
      "<details>\n<summary>The log</summary>\n\n- one\n\n<details><summary>in</summary>x</details>\n\n</details>\nafter"
    )
  ).toEqual([
    {
      kind: "details",
      open: false,
      summary: "The log",
      text: "\n\n- one\n\n<details><summary>in</summary>x</details>\n\n",
    },
    { kind: "para", text: "after" },
  ])
  // One that nothing closes is text, and holds up nothing.
  expect(read("<details>\n- a").map((b) => b.kind)).toEqual(["para", "list"])
})

test("footnotes and reference links leave the text", () => {
  const { text, defs } = readDefinitions(
    'See [the plan][p] and this[^1].\n\n[p]: https://example.com/plan "Plan"\n[^1]: A note\n    that goes on.\n\nEnd',
    {}
  )
  expect(parseBlocks(text)).toEqual([
    { kind: "para", text: "See [the plan][p] and this[^1]." },
    { kind: "para", text: "End" },
  ])
  expect(defs.links.get("p")).toEqual({
    href: "https://example.com/plan",
    title: "Plan",
  })
  expect(defs.notes.get("1")).toBe("A note\nthat goes on.")
})

test("a definition nothing refers to stays in a chat, and code keeps everything", () => {
  const chat = "[a]: https://example.com\n\n```\n[b]: x [b]\n<!-- c -->\n```"
  expect(read(chat)).toEqual([
    { kind: "para", text: "[a]: https://example.com" },
    { kind: "code", lang: "", text: "[b]: x [b]\n<!-- c -->" },
  ])
})

test("a file is read as a file: comments, front matter, soft lines and underlines", () => {
  const text =
    "---\ntitle: Plan\n---\nPlan\n====\n<!-- not\nshown -->\none `<!-- kept -->`\ntwo<!-- gone -->\n\n    code\n"
  const d = readDefinitions(text, { file: true })
  expect(d.front).toBe("title: Plan")
  expect(parseBlocks(d.text, { file: true })).toEqual([
    { kind: "heading", level: 1, text: "Plan" },
    { kind: "para", text: "one `<!-- kept -->`\ntwo" },
    { kind: "code", lang: "", text: "code" },
  ])
  // A chat hides nothing an agent wrote, and a line under its text stays a line.
  expect(read("a <!-- b -->\n---\nc")).toEqual([
    { kind: "para", text: "a <!-- b -->" },
    { kind: "rule" },
    { kind: "para", text: "c" },
  ])
})

test("a comment nothing closes hides nothing", () => {
  expect(read("a\n\n<!-- b\n\nc", true)).toHaveLength(3)
})

test("sections have GitHub's anchors", () => {
  expect(slugOf("Getting started!")).toBe("getting-started")
  expect(slugOf("What `make check` does & why")).toBe(
    "what-make-check-does--why"
  )
  expect(slugOf("Über uns")).toBe("über-uns")
})

test("long and hostile texts parse in time", () => {
  const start = Date.now()
  for (const text of [
    ">".repeat(20_000),
    "- ".repeat(20_000) + "x",
    "<details>\n".repeat(3_000),
    "[^a]: x\n".repeat(5_000) + "[^a]",
    "<!--".repeat(5_000),
    "[a]: b\n".repeat(5_000),
    "`".repeat(20_000) + "<!--",
    Array.from({ length: 300 }, (_, i) => " ".repeat(i * 2) + "- x").join("\n"),
  ])
    for (const file of [false, true]) read(text, file)
  expect(Date.now() - start).toBeLessThan(5_000)
})
