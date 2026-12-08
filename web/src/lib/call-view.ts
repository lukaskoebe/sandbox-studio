import type { components } from "@/lib/api/schema.gen"
import { isRecord, type JsonSchema } from "@/lib/json-patch"

/**
 * A tool's view (docs/mcp.md#a-sentence-per-call): what a call of it does, in a sentence with
 * the call's values in it, above the arguments on an mcp.call card. The server checks a view
 * before it hands one out (internal/mcp/views.go); the card still reads it as untrusted data:
 * the sentence's words and the values are only ever text, and every argument the sentence
 * doesn't show in full is listed under it.
 */
export type CallView = components["schemas"]["CallView"]
export type CallViewField = components["schemas"]["CallViewField"]
export type ToolCallView = components["schemas"]["ToolCallView"]

/** A piece of a sentence: words, or a placeholder's argument path; group numbers its [ ] part. */
export type SentencePart =
  { text: string; group: number } | { path: string; group: number }

const pathPattern = /^[A-Za-z0-9_$@-]{1,64}(\.[A-Za-z0-9_$@-]{1,64})*$/

/**
 * Splits a sentence as the server does: {path} is a placeholder, [ ] a part left out when an
 * argument in it isn't set. Undefined when it doesn't parse, and the card shows the form.
 */
export function parseSentence(sentence: string): SentencePart[] | undefined {
  const parts: SentencePart[] = []
  let group = 0
  let groups = 0
  let text = ""
  const flush = () => {
    if (text) parts.push({ text, group })
    text = ""
  }
  for (let i = 0; i < sentence.length;) {
    const c = sentence[i]
    if (c === "{") {
      const end = sentence.indexOf("}", i)
      if (end < 0) return undefined
      const path = sentence.slice(i + 1, end)
      if (!pathPattern.test(path)) return undefined
      flush()
      parts.push({ path, group })
      i = end + 1
    } else if (c === "[") {
      if (group) return undefined
      flush()
      group = ++groups
      i++
    } else if (c === "]") {
      if (!group) return undefined
      flush()
      group = 0
      i++
    } else if (c === "}") {
      return undefined
    } else {
      text += c
      i++
    }
  }
  if (group) return undefined
  flush()
  return parts
}

/** The argument at a placeholder's path: property names joined with dots. */
export function argAt(args: unknown, path: string): unknown {
  let at = args
  for (const seg of path.split(".")) {
    if (!isRecord(at) || !Object.hasOwn(at, seg)) return undefined
    at = at[seg]
  }
  return at
}

/** A value the sentence shows whole: text, a number, true or false, null, or a list of those. */
export function inline(v: unknown): boolean {
  const scalar = (x: unknown) => x === null || typeof x !== "object"
  return scalar(v) || (Array.isArray(v) && v.every(scalar))
}

export type SentencePiece =
  | { kind: "text"; text: string }
  | {
      kind: "value"
      path: string
      value: unknown
      field: CallViewField
      /** The agent set it. */
      set: boolean
    }

/**
 * The sentence with the call's values put in, and the arguments it shows whole: those named
 * at the top level by a placeholder whose value it shows. A part in square brackets is left out
 * when an argument in it isn't set. Undefined when the sentence doesn't parse.
 */
export function fillSentence(
  view: CallView,
  args: unknown
): { pieces: SentencePiece[]; shown: Set<string> } | undefined {
  const parts = parseSentence(view.sentence)
  if (!parts) return undefined
  const fields = view.fields ?? {}
  const unsetGroups = new Set(
    parts
      .filter(
        (p) => "path" in p && p.group && argAt(args, p.path) === undefined
      )
      .map((p) => p.group)
  )
  const pieces: SentencePiece[] = []
  const shown = new Set<string>()
  for (const p of parts) {
    if (p.group && unsetGroups.has(p.group)) continue
    if ("text" in p) {
      pieces.push({ kind: "text", text: p.text })
      continue
    }
    const value = argAt(args, p.path)
    const set = value !== undefined
    pieces.push({
      kind: "value",
      path: p.path,
      value,
      field: Object.hasOwn(fields, p.path) ? fields[p.path] : {},
      set,
    })
    if (set && !p.path.includes(".") && inline(value)) shown.add(p.path)
  }
  return { pieces, shown }
}

/** A schema with only the named properties, for a form of some of the arguments. */
function withProperties(
  schema: JsonSchema | undefined,
  keep: (name: string) => boolean
): JsonSchema {
  const props = isRecord(schema?.properties) ? schema.properties : {}
  const required = Array.isArray(schema?.required) ? schema.required : []
  return {
    ...(schema ?? {}),
    type: "object",
    properties: Object.fromEntries(
      Object.entries(props).filter(([k]) => keep(k))
    ),
    required: required.filter((k) => typeof k === "string" && keep(k)),
  }
}

/**
 * The arguments the sentence doesn't show whole, for Other details: the ones a person reads,
 * with the declared ones the agent didn't set, then the technical ones it set. Arguments a
 * placeholder names, set or not, aren't listed again as not set.
 */
export function leftOver(
  view: CallView,
  schema: JsonSchema | undefined,
  args: unknown,
  shown: Set<string>
) {
  const value = isRecord(args) ? args : {}
  const fields = view.fields ?? {}
  const named = new Set(
    (parseSentence(view.sentence) ?? []).flatMap((p) =>
      "path" in p && !p.path.includes(".") ? [p.path] : []
    )
  )
  const technical = (k: string) =>
    Object.hasOwn(fields, k) && !!fields[k].technical
  const rest = Object.entries(value).filter(([k]) => !shown.has(k))
  const details = Object.fromEntries(rest.filter(([k]) => !technical(k)))
  const tech = Object.fromEntries(rest.filter(([k]) => technical(k)))
  return {
    details: {
      value: details,
      schema: withProperties(
        schema,
        (k) =>
          Object.hasOwn(details, k) ||
          (!Object.hasOwn(value, k) && !named.has(k) && !technical(k))
      ),
    },
    technical: {
      value: tech,
      schema: withProperties(schema, (k) => Object.hasOwn(tech, k)),
    },
    count: rest.length,
  }
}

/** A date argument as the reader's calendar says it, or undefined if it isn't one. */
export function readableDate(v: unknown): string | undefined {
  if (typeof v !== "string") return undefined
  const day = /^(\d{4})-(\d{2})-(\d{2})$/.exec(v)
  const d = day
    ? new Date(Number(day[1]), Number(day[2]) - 1, Number(day[3]))
    : /^\d{4}-\d{2}-\d{2}T/.test(v)
      ? new Date(v)
      : undefined
  if (!d || Number.isNaN(d.getTime())) return undefined
  return d.toLocaleDateString(undefined, {
    weekday: "short",
    day: "numeric",
    month: "short",
    year: "numeric",
    ...(day ? {} : { hour: "2-digit", minute: "2-digit" }),
  })
}
