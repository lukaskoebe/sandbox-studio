import { diffSequences } from "@/lib/myers"

/**
 * JSON Pointers (RFC 6901), the JSON Patch subset Studio takes (replace, add, remove; RFC 6902)
 * and a light check of a value against a JSON Schema, for forms made from a schema: an MCP
 * call's card (docs/mcp.md#editing-a-call) and, later, a suggestion's. A form edits a copy of
 * the value; diffPatch turns the edit into the few operations that change only what the user
 * changed, so a value the form never touched, such as a 64-bit ID JavaScript can't hold
 * exactly, is never sent back.
 */

export type JsonSchema = { [key: string]: unknown }

export type PatchOp = {
  op: "replace" | "add" | "remove"
  path: string
  value?: unknown
}

/** A path's tokens, escaped as a pointer: ["labels", "0"] is /labels/0. */
export function pointer(tokens: readonly (string | number)[]) {
  return tokens
    .map((t) => "/" + String(t).replace(/~/g, "~0").replace(/\//g, "~1"))
    .join("")
}

export function isRecord(v: unknown): v is Record<string, unknown> {
  return typeof v === "object" && v !== null && !Array.isArray(v)
}

/** The value at tokens in v, or undefined. */
export function valueAt(v: unknown, tokens: readonly (string | number)[]) {
  let at: unknown = v
  for (const t of tokens) {
    if (Array.isArray(at)) at = at[Number(t)]
    else if (isRecord(at)) at = Object.hasOwn(at, t) ? at[t] : undefined
    else return undefined
  }
  return at
}

/**
 * A copy of v with the value at tokens set to next, or removed when next is undefined; the
 * parts of v off the path are shared, not copied.
 */
export function setAt(
  v: unknown,
  tokens: readonly (string | number)[],
  next: unknown
): unknown {
  if (tokens.length === 0) return next
  const [t, ...rest] = tokens
  if (Array.isArray(v)) {
    const i = Number(t)
    const out = v.slice()
    if (rest.length === 0 && next === undefined) out.splice(i, 1)
    else out[i] = setAt(v[i], rest, next)
    return out
  }
  const obj = isRecord(v) ? { ...v } : {}
  if (rest.length === 0 && next === undefined) delete obj[t]
  else obj[t] = setAt(obj[t], rest, next)
  return obj
}

export function sameJson(a: unknown, b: unknown) {
  return stableJson(a) === stableJson(b)
}

/** JSON with an object's members in key order, to compare two values. */
function stableJson(v: unknown): string {
  if (Array.isArray(v)) return "[" + v.map(stableJson).join(",") + "]"
  if (isRecord(v))
    return (
      "{" +
      Object.keys(v)
        .sort()
        .map((k) => JSON.stringify(k) + ":" + stableJson(v[k]))
        .join(",") +
      "}"
    )
  return v === undefined ? "null" : JSON.stringify(v)
}

/**
 * The operations that turn base into edited, at the deepest paths that differ: a changed
 * member is replaced on its own, never its whole object. A list whose length changed is
 * matched item by item (Myers), so removing one item is one remove.
 */
export function diffPatch(
  base: unknown,
  edited: unknown,
  at: readonly (string | number)[] = []
): PatchOp[] {
  if (sameJson(base, edited)) return []
  if (isRecord(base) && isRecord(edited)) {
    const ops: PatchOp[] = []
    for (const k of Object.keys(base))
      if (!Object.hasOwn(edited, k))
        ops.push({ op: "remove", path: pointer([...at, k]) })
    for (const [k, v] of Object.entries(edited)) {
      if (!Object.hasOwn(base, k))
        ops.push({ op: "add", path: pointer([...at, k]), value: v })
      else ops.push(...diffPatch(base[k], v, [...at, k]))
    }
    return ops
  }
  if (Array.isArray(base) && Array.isArray(edited)) {
    if (base.length === edited.length)
      return base.flatMap((v, i) => diffPatch(v, edited[i], [...at, i]))
    return listPatch(base, edited, at)
  }
  return [{ op: "replace", path: pointer(at), value: edited }]
}

/** A list's changes when items were added or removed: removes, adds and, where a removed item
 * and an added one meet, the changes inside it. */
function listPatch(
  base: unknown[],
  edited: unknown[],
  at: readonly (string | number)[]
): PatchOp[] {
  const edits = diffSequences(
    base.map(stableJson),
    edited.map(stableJson),
    1000
  )
  const ops: PatchOp[] = []
  let i = 0 // the index in the list as patched so far
  let b = 0 // in base
  let e = 0 // in edited
  for (let k = 0; k < edits.length; k++) {
    const d = edits[k]
    if (d.op === " ") {
      i++
      b++
      e++
    } else if (d.op === "-" && edits[k + 1]?.op === "+") {
      // An item changed in place: only what changed in it.
      ops.push(...diffPatch(base[b], edited[e], [...at, i]))
      i++
      b++
      e++
      k++
    } else if (d.op === "-") {
      ops.push({ op: "remove", path: pointer([...at, i]) })
      b++
    } else {
      ops.push({ op: "add", path: pointer([...at, i]), value: edited[e] })
      i++
      e++
    }
  }
  return ops
}

/** A schema's type, the first that isn't null when it lists several. */
export function schemaType(schema: JsonSchema | undefined) {
  const t = schema?.type
  if (Array.isArray(t)) return t.find((x) => x !== "null") as string | undefined
  return typeof t === "string" ? t : undefined
}

/** Whether a schema says its value is a secret: format password, or writeOnly. */
export function secretSchema(schema: JsonSchema | undefined) {
  return schema?.format === "password" || schema?.writeOnly === true
}

/**
 * Whether a field's name looks like a secret's: a word of it is key, token, secret or
 * password, as api_key, apiKey, accessToken or client_secret. Studio refuses an edit of such a
 * field too (internal/mcp/edit.go secretLike), so the two must agree.
 */
export function secretLike(name: string) {
  const words = name
    .replace(/([a-z0-9])([A-Z])/g, "$1 $2")
    .replace(/([A-Z]+)([A-Z][a-z])/g, "$1 $2")
    .split(/[^a-zA-Z0-9]+/)
    .filter(Boolean)
    .map((w) => w.toLowerCase())
  return words.some(
    (w) =>
      ["key", "apikey", "privatekey", "secretkey", "accesskey"].includes(w) ||
      w.endsWith("token") ||
      w.includes("secret") ||
      w.includes("password") ||
      w === "passwd" ||
      w === "passphrase"
  )
}

/** A problem with a value, at its path. */
export type Problem = { path: string; message: string }

/**
 * A light check of value against schema, for a form to say what is wrong before it is sent:
 * types, enums, required members, lengths and bounds. The server checks fully.
 */
export function checkValue(
  schema: JsonSchema | undefined,
  value: unknown,
  at: readonly (string | number)[] = []
): Problem[] {
  if (!schema || value === undefined) return []
  const path = pointer(at)
  const out: Problem[] = []
  const problem = (message: string) => out.push({ path, message })
  if (Array.isArray(schema.enum)) {
    if (!schema.enum.some((v) => sameJson(v, value)))
      problem("Not one of the choices")
    return out
  }
  const types = Array.isArray(schema.type)
    ? (schema.type as string[])
    : typeof schema.type === "string"
      ? [schema.type]
      : []
  if (types.length > 0 && !types.some((t) => hasType(value, t))) {
    problem(typeWords[types.find((t) => t !== "null") ?? ""] ?? "Wrong type")
    return out
  }
  if (typeof value === "string") {
    if (typeof schema.minLength === "number" && value.length < schema.minLength)
      problem(
        schema.minLength === 1
          ? "Can't be empty"
          : `At least ${schema.minLength} characters`
      )
    if (typeof schema.maxLength === "number" && value.length > schema.maxLength)
      problem(`At most ${schema.maxLength} characters`)
  }
  if (typeof value === "number") {
    if (typeof schema.minimum === "number" && value < schema.minimum)
      problem(`At least ${schema.minimum}`)
    if (typeof schema.maximum === "number" && value > schema.maximum)
      problem(`At most ${schema.maximum}`)
  }
  if (isRecord(value)) {
    const props = isRecord(schema.properties) ? schema.properties : {}
    for (const r of Array.isArray(schema.required) ? schema.required : [])
      if (typeof r === "string" && !Object.hasOwn(value, r))
        out.push({ path: pointer([...at, r]), message: "Needed" })
    for (const [k, v] of Object.entries(value))
      if (isRecord(props[k]))
        out.push(...checkValue(props[k], v, [...at, k]))
  }
  if (Array.isArray(value)) {
    if (typeof schema.minItems === "number" && value.length < schema.minItems)
      problem(`At least ${schema.minItems} items`)
    if (typeof schema.maxItems === "number" && value.length > schema.maxItems)
      problem(`At most ${schema.maxItems} items`)
    if (isRecord(schema.items))
      value.forEach((v, i) =>
        out.push(...checkValue(schema.items as JsonSchema, v, [...at, i]))
      )
  }
  return out
}

const typeWords: Record<string, string> = {
  string: "Needs text",
  integer: "Needs a whole number",
  number: "Needs a number",
  boolean: "Needs yes or no",
  array: "Needs a list",
  object: "Needs a group of values",
}

function hasType(v: unknown, t: string) {
  switch (t) {
    case "string":
      return typeof v === "string"
    case "integer":
      return typeof v === "number" && Number.isInteger(v)
    case "number":
      return typeof v === "number" && Number.isFinite(v)
    case "boolean":
      return typeof v === "boolean"
    case "null":
      return v === null
    case "array":
      return Array.isArray(v)
    case "object":
      return isRecord(v)
  }
  return true
}
