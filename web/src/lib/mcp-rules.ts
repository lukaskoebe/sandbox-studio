import type { components } from "@/lib/api/schema.gen"
import type { JsonSchema } from "@/lib/json-patch"

/**
 * Rules for an MCP tool's calls by their arguments (docs/mcp.md#rules-by-argument): the rule
 * Studio suggests from a call, and the form's rows, whose values are text, one a line.
 */

export type McpRule = components["schemas"]["ToolRule"]
export type McpCondition = components["schemas"]["MCPCondition"]
export type McpEffect = McpRule["effect"]
export type McpOp = McpCondition["op"]

// As json-patch's, which the unit tests can't load.
function isRecord(v: unknown): v is Record<string, unknown> {
  return typeof v === "object" && v !== null && !Array.isArray(v)
}

export const effects: McpEffect[] = ["allow", "ask", "deny"]

export const effectLabels: Record<McpEffect, string> = {
  allow: "Allow",
  ask: "Ask me",
  deny: "Deny",
}

export const effectHints: Record<McpEffect, string> = {
  allow: "These calls run without asking",
  ask: "Each of these calls waits for you on Home, also while the tool is at Allow",
  deny: "These calls are refused. This wins over every other rule",
}

export const opLabels: Record<McpOp, string> = {
  is: "is one of",
  matches: "matches",
  empty: "is empty",
  set: "is set",
  any: "can be anything",
  atMost: "is at most",
  moreThan: "is more than",
}

/** What can be said of an argument in a rule. An allow names those that don't matter, too. */
export function opsFor(effect: McpEffect): McpOp[] {
  const ops: McpOp[] = ["is", "matches", "empty", "set", "atMost", "moreThan"]
  return effect === "allow" ? [...ops, "any"] : ops
}

export const takesValues = (op: McpOp) =>
  op === "is" || op === "matches" || op === "atMost" || op === "moreThan"

/** A condition as the form edits it. */
export type RuleRow = {
  arg: string
  op: McpOp
  /** One value a line. */
  text: string
  optional: boolean
}

/** The arguments a tool takes, by its input schema, the required ones first. */
export function ruleArgs(schema: JsonSchema | undefined): string[] {
  const names = isRecord(schema?.properties)
    ? Object.keys(schema.properties)
    : []
  const required = Array.isArray(schema?.required) ? schema.required : []
  return [
    ...names.filter((n) => required.includes(n)),
    ...names.filter((n) => !required.includes(n)),
  ]
}

/** The JSON types an argument's values have, or a list's items. */
function typesOf(schema: unknown, depth = 0): Set<string> {
  const out = new Set<string>()
  if (!isRecord(schema) || depth > 4) return out
  const add = (from: unknown) =>
    typesOf(from, depth + 1).forEach((t) => out.add(t))
  for (const t of [schema.type].flat())
    if (t === "array") add(schema.items)
    else if (typeof t === "string" && t !== "null") out.add(t)
  for (const key of ["anyOf", "oneOf", "allOf"]) {
    const list = schema[key]
    if (Array.isArray(list)) list.forEach(add)
  }
  return out
}

/** Whether an argument takes text only, so that a line such as 5 is the text "5". */
function textOnly(schema: JsonSchema | undefined, arg: string) {
  const props = isRecord(schema?.properties) ? schema.properties : {}
  const types = typesOf(Object.hasOwn(props, arg) ? props[arg] : undefined)
  return types.size === 1 && types.has("string")
}

function parsed(line: string): { value: unknown } | undefined {
  try {
    return { value: JSON.parse(line) as unknown }
  } catch {
    return undefined
  }
}

/** A value as a line of the form: text as it is, unless it would read as something else. */
function toLine(v: unknown, text: boolean) {
  if (typeof v !== "string") return JSON.stringify(v)
  const plain =
    v !== "" &&
    v === v.trim() &&
    !/[\r\n]/.test(v) &&
    !v.startsWith('"') &&
    (text || !parsed(v))
  return plain ? v : JSON.stringify(v)
}

function fromLine(line: string, text: boolean): unknown {
  const p = parsed(line)
  if (!p) return line
  return text && typeof p.value !== "string" ? line : p.value
}

const lines = (text: string) =>
  text
    .split("\n")
    .map((l) => l.trim())
    .filter(Boolean)

export function toRows(
  conditions: readonly McpCondition[],
  schema: JsonSchema | undefined
): RuleRow[] {
  return conditions.map((c) => ({
    arg: c.arg,
    op: c.op,
    text: (c.values ?? [])
      .map((v) => toLine(v, c.op === "matches" || textOnly(schema, c.arg)))
      .join("\n"),
    optional: !!c.optional,
  }))
}

export function toConditions(
  rows: readonly RuleRow[],
  effect: McpEffect,
  schema: JsonSchema | undefined
): McpCondition[] {
  return rows.map((r) => {
    const c: McpCondition = { arg: r.arg, op: r.op }
    if (!takesValues(r.op)) return c
    const text = r.op === "matches" || textOnly(schema, r.arg)
    c.values = lines(r.text).map((l) =>
      r.op === "atMost" || r.op === "moreThan"
        ? (parsed(l)?.value ?? l)
        : fromLine(l, text)
    )
    if (effect === "allow" && r.optional) c.optional = true
    return c
  })
}

/** What keeps the rows from being saved, or undefined. */
export function rowsProblem(
  rows: readonly RuleRow[],
  effect: McpEffect
): string | undefined {
  if (rows.length === 0) return "Add a condition."
  for (const r of rows) {
    if (r.op === "any" && effect !== "allow")
      return `${r.arg}: remove it instead. Only a rule that allows names arguments that can be anything.`
    if (!takesValues(r.op)) continue
    const values = lines(r.text)
    if (values.length === 0) return `${r.arg}: give a value.`
    if (
      (r.op === "atMost" || r.op === "moreThan") &&
      (values.length > 1 || typeof parsed(values[0])?.value !== "number")
    )
      return `${r.arg}: give one number.`
  }
  if (rows.every((r) => r.op === "any"))
    return "Every call fits this. Narrow an argument, or set the tool to Allow."
  return undefined
}

const longText = 120

/** Names whose values are credentials, as on a call's card (docs/mcp.md#editing-a-call). */
const secretName = /key|token|secret|password/i

/**
 * The conditions of a rule that allows calls like one with these arguments: each argument as
 * the call gives it, long text, such as a message's body, as anything, and a credential as
 * any. The user sees and
 * changes them before they save the rule.
 */
export function suggestConditions(
  args: unknown,
  schema?: JsonSchema
): McpCondition[] {
  if (!isRecord(args)) return []
  const names = Object.keys(args)
  // In the schema's order, as the card's form has them, then any it doesn't declare.
  const declared = ruleArgs(schema).filter((n) => names.includes(n))
  return [...new Set([...declared, ...names])].map((arg): McpCondition => {
    const v = args[arg]
    const size = JSON.stringify(v).length
    if (v === null || v === "" || (typeof v === "object" && size === 2))
      return { arg, op: "empty" }
    // A rule is shown and kept as text: a credential stays out of it.
    if (secretName.test(arg)) return { arg, op: "set" }
    if (typeof v === "string" && (v.length > longText || v.includes("\n")))
      return { arg, op: "any" }
    const values = Array.isArray(v)
      ? [...new Map(v.map((i: unknown) => [JSON.stringify(i), i])).values()]
      : [v]
    if (size > 2000 || values.length > 100 || values.includes(null))
      return { arg, op: "any" }
    return { arg, op: "is", values }
  })
}
