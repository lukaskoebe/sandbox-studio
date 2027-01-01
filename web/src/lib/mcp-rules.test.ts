import assert from "node:assert/strict"
import { test } from "node:test"
import {
  rowsProblem,
  ruleArgs,
  suggestConditions,
  toConditions,
  toRows,
} from "./mcp-rules.ts"

const schema = {
  type: "object",
  required: ["to"],
  properties: {
    subject: { type: "string" },
    to: { type: "array", items: { type: "string" } },
    cc: {
      anyOf: [{ type: "array", items: { type: "string" } }, { type: "null" }],
    },
    amount: { type: "number" },
    loose: {},
  },
}

test("the rule suggested from a call", () => {
  assert.deepEqual(
    suggestConditions({
      to: ["a@example.com", "a@example.com"],
      cc: [],
      reply: null,
      subject: "Hello",
      body: "One\nTwo",
      html: false,
      long: "x".repeat(121),
      api_token: "abc",
    }),
    [
      { arg: "to", op: "is", values: ["a@example.com"] },
      { arg: "cc", op: "empty" },
      { arg: "reply", op: "empty" },
      { arg: "subject", op: "is", values: ["Hello"] },
      { arg: "body", op: "any" },
      { arg: "html", op: "is", values: [false] },
      { arg: "long", op: "any" },
      { arg: "api_token", op: "set" },
    ]
  )
  assert.deepEqual(suggestConditions({}), [])
  assert.deepEqual(
    suggestConditions({ amount: 1, other: 2, to: ["a"] }, schema).map(
      (c) => c.arg
    ),
    ["to", "amount", "other"]
  )
})

test("rows and back", () => {
  const conditions = [
    { arg: "to", op: "is" as const, values: ["a@example.com", "5", "true"] },
    { arg: "cc", op: "matches" as const, values: ["*@b.org"], optional: true },
    { arg: "amount", op: "atMost" as const, values: [100] },
    {
      arg: "loose",
      op: "is" as const,
      values: [5, "5", " x ", "a\nb", '"q"', { a: 1 }],
    },
    { arg: "subject", op: "any" as const },
  ]
  const rows = toRows(conditions, schema)
  assert.equal(rows[0].text, "a@example.com\n5\ntrue")
  assert.deepEqual(toConditions(rows, "allow", schema), conditions)
  // Only an allow covers a call that leaves an argument out.
  assert.equal(toConditions(rows, "deny", schema)[1].optional, undefined)
})

test("what keeps a rule from being saved", () => {
  const row = (op: "is" | "any" | "atMost", text = "") => ({
    arg: "to",
    op,
    text,
    optional: false,
  })
  assert.match(rowsProblem([], "allow") ?? "", /Add a condition/)
  assert.match(rowsProblem([row("is", " \n")], "allow") ?? "", /give a value/)
  assert.match(rowsProblem([row("any")], "allow") ?? "", /Every call/)
  assert.match(rowsProblem([row("any")], "deny") ?? "", /remove it/)
  assert.match(rowsProblem([row("atMost", "x")], "ask") ?? "", /one number/)
  assert.equal(rowsProblem([row("atMost", "5")], "ask"), undefined)
  assert.equal(rowsProblem([row("is", "x"), row("any")], "allow"), undefined)
})

test("a tool's arguments, the required first", () => {
  assert.deepEqual(ruleArgs(schema), ["to", "subject", "cc", "amount", "loose"])
  assert.deepEqual(ruleArgs(undefined), [])
})
