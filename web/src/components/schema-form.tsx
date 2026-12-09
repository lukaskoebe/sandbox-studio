import { useState, type ReactNode } from "react"
import {
  ArrowCounterClockwiseIcon,
  LockSimpleIcon,
  PlusIcon,
  XIcon,
} from "@phosphor-icons/react"
import { ArgValue } from "@/components/mcp/call-args"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { Switch } from "@/components/ui/switch"
import { Textarea } from "@/components/ui/textarea"
import {
  isRecord,
  pointer,
  sameJson,
  schemaType,
  secretLike,
  secretSchema,
  setAt,
  valueAt,
  type JsonSchema,
  type Problem,
} from "@/lib/json-patch"
import { cn } from "@/lib/utils"

/**
 * A form made from a JSON Schema, for a value someone else wrote: an MCP call's arguments on
 * its card (docs/mcp.md#editing-a-call), and other cards that show a value to check and maybe
 * change. It shows each member the value has, with its real key, the schema's title and
 * description as plain text, enums with their real values, switches, dates, long text, and
 * lists and groups inside. What the schema says in ways a form can't follow (oneOf, anyOf,
 * $ref, deep nesting) shows as a plain list, read only. Members the value doesn't have are
 * named as not set, never shown as set, and no default is filled in.
 *
 * With onChange it edits: each field changes the value at its path, and a changed field says
 * so, with Undo. A field is locked when its name or schema looks like a secret's, when it is a
 * number too long for JavaScript to hold exactly or a list holding one, or when editable says
 * so; diffPatch then sends only what changed, so a locked or untouched value goes back as it
 * came.
 */
export function SchemaForm({
  schema,
  value,
  base,
  onChange,
  editable,
  problems = [],
  source,
  secretNote,
  label,
  className,
}: {
  /** The value's schema: an object's, with properties. */
  schema: unknown
  value: unknown
  /** The value as it came, for what changed; value itself when not given. */
  base?: unknown
  /** Given, the form edits the value. */
  onChange?: (next: unknown) => void
  /** Whether the field at a path (a JSON Pointer) may change, on top of the form's own locks. */
  editable?: (path: string) => boolean
  /** What checkValue found wrong, shown at the fields. */
  problems?: Problem[]
  /** Whose words the titles and descriptions are, as "Issue tracker". */
  source?: string
  /** What a locked secret field says, as where secrets go instead. */
  secretNote?: ReactNode
  label?: string
  className?: string
}) {
  const root = asSchema(schema)
  const ctx: Ctx = {
    root: value,
    base: base === undefined ? value : base,
    set: onChange
      ? (tokens, next) => onChange(setAt(value, tokens, next))
      : undefined,
    editable: editable ?? (() => true),
    problems,
    secretNote,
  }
  const described = hasWords(root)
  return (
    <div
      role="group"
      aria-label={label}
      className={cn("grid min-w-0 gap-2", className)}
    >
      {source && described && (
        <p className="text-caption text-muted-foreground">
          Titles and descriptions are {source}&rsquo;s own words.
        </p>
      )}
      {isRecord(value) && (!root || schemaType(root) !== "array") ? (
        <Members schema={root} value={value} tokens={[]} depth={0} ctx={ctx} />
      ) : (
        <ArgValue value={value} />
      )}
    </div>
  )
}

/** How deep groups go before the rest shows as a plain list. */
const maxDepth = 3

type Tokens = readonly (string | number)[]

type Ctx = {
  root: unknown
  base: unknown
  set?: (tokens: Tokens, next: unknown) => void
  editable: (path: string) => boolean
  problems: Problem[]
  secretNote?: ReactNode
  /**
   * Inside a list with an item removed: its items no longer stand where they did in base, so
   * their fields show no change of their own (nor Undo); the list shows changed as a whole.
   */
  unmarked?: boolean
}

function asSchema(v: unknown): JsonSchema | undefined {
  return isRecord(v) ? v : undefined
}

/** Whether a schema has words of its server's to attribute: a title or a description. */
function hasWords(schema: JsonSchema | undefined): boolean {
  const props = isRecord(schema?.properties) ? schema.properties : {}
  return Object.values(props).some(
    (p) =>
      isRecord(p) &&
      (typeof p.title === "string" || typeof p.description === "string")
  )
}

/** A schema the form can't follow, which shows as a plain list. */
function tangled(schema: JsonSchema | undefined) {
  return (
    !!schema &&
    ["oneOf", "anyOf", "allOf", "$ref", "not", "if"].some((k) => k in schema)
  )
}

type Kind =
  | "text"
  | "longtext"
  | "enum"
  | "boolean"
  | "number"
  | "date"
  | "list"
  | "items"
  | "group"
  | "none"
  | "plain"

/** The words of a field's name that say its text runs long. */
const longNames =
  /(^|_|-|\b)(body|description|content|text|message|comment|notes?|summary|markdown|prompt)$/i

/** How a field shows: by its schema, or by its value where the schema says nothing. */
function kindOf(
  name: string,
  schema: JsonSchema | undefined,
  value: unknown,
  depth: number
): Kind {
  if (value === null) return "none"
  if (tangled(schema)) return "plain"
  if (Array.isArray(schema?.enum)) {
    const scalars = schema.enum.every(
      (v) => v === null || typeof v !== "object"
    )
    // Unset, it can be added as one of them.
    return scalars &&
      (value === undefined || schema.enum.some((v) => sameJson(v, value)))
      ? "enum"
      : "plain"
  }
  const type = schemaType(schema) ?? typeOfValue(value)
  if (value !== undefined && typeOfValue(value) !== type) {
    const numeric = type === "number" || type === "integer"
    // A whole number where the schema says number is one; text where it says a number is
    // what is being typed, which the check marks, and which stays in its field to be fixed.
    if (!(numeric && ["number", "string"].includes(typeof value)))
      return "plain"
  }
  switch (type) {
    case "string": {
      if (schema?.format === "date") return "date"
      const text = typeof value === "string" ? value : ""
      const max = typeof schema?.maxLength === "number" ? schema.maxLength : 0
      return text.includes("\n") ||
        text.length > 80 ||
        max > 500 ||
        longNames.test(name)
        ? "longtext"
        : "text"
    }
    case "integer":
    case "number":
      return "number"
    case "boolean":
      return "boolean"
    case "array": {
      const items = asSchema(schema?.items)
      const list = Array.isArray(value) ? value : []
      const scalarItems = items
        ? !tangled(items) &&
          ["string", "number", "integer"].includes(schemaType(items) ?? "") &&
          !Array.isArray(items.enum)
        : list.length > 0 && list.every((v) => typeof v === "string")
      if (scalarItems) return "list"
      return depth < maxDepth ? "items" : "plain"
    }
    case "object":
      return depth < maxDepth ? "group" : "plain"
  }
  return "plain"
}

function typeOfValue(v: unknown) {
  if (Array.isArray(v)) return "array"
  if (v === null) return "null"
  if (typeof v === "number") return Number.isInteger(v) ? "integer" : "number"
  return typeof v === "object" ? "object" : typeof v
}

/** A whole number JavaScript can't hold exactly: it shows rounded, and stays as it was sent. */
function unsafeNumber(v: unknown) {
  return (
    typeof v === "number" && Number.isInteger(v) && !Number.isSafeInteger(v)
  )
}

/**
 * Whether a value holds such a number anywhere in it. A list that does is locked as a whole:
 * with an item removed and another added, diffPatch would compare the items in place and send
 * the rounded number where it now stands.
 */
function holdsUnsafeNumber(v: unknown): boolean {
  if (Array.isArray(v)) return v.some(holdsUnsafeNumber)
  if (isRecord(v)) return Object.values(v).some(holdsUnsafeNumber)
  return unsafeNumber(v)
}

/** What a member the value hasn't got starts as, when the form adds it. */
function startValue(kind: Kind, schema: JsonSchema | undefined): unknown {
  switch (kind) {
    case "enum":
      return (schema?.enum as unknown[])[0]
    case "boolean":
      return false
    case "number":
      return typeof schema?.minimum === "number" ? schema.minimum : 0
    case "list":
      return []
    case "group":
      return {}
    default:
      return ""
  }
}

/** The members of an object: those it has as fields, then the declared ones it hasn't. */
function Members({
  schema,
  value,
  tokens,
  depth,
  ctx,
}: {
  schema: JsonSchema | undefined
  value: Record<string, unknown>
  tokens: Tokens
  depth: number
  ctx: Ctx
}) {
  const props = isRecord(schema?.properties) ? schema.properties : {}
  const required = Array.isArray(schema?.required)
    ? (schema.required as string[])
    : []
  // The required ones first, in the schema's order of them (a list, which keeps it, where the
  // properties may have come sorted), then the other declared ones, then any others.
  const declared = [
    ...required.filter((k) => Object.hasOwn(props, k)),
    ...Object.keys(props).filter((k) => !required.includes(k)),
  ]
  const names = [
    ...declared.filter((k) => Object.hasOwn(value, k)),
    ...Object.keys(value).filter((k) => !Object.hasOwn(props, k)),
  ]
  const unset = declared.filter((k) => !Object.hasOwn(value, k))
  const addable = (k: string) => {
    const s = asSchema(props[k])
    const kind = kindOf(k, s, undefined, depth + 1)
    return (
      !!ctx.set &&
      kind !== "plain" &&
      kind !== "items" &&
      !secretLike(k) &&
      !secretSchema(s) &&
      ctx.editable(pointer([...tokens, k]))
    )
  }
  return (
    <div className="grid min-w-0 gap-2.5">
      {names.length === 0 && (
        <p className="text-muted-foreground">Nothing set</p>
      )}
      {names.map((k) => (
        <Field
          key={k}
          name={k}
          schema={asSchema(props[k])}
          value={value[k]}
          tokens={[...tokens, k]}
          depth={depth + 1}
          removable={!required.includes(k)}
          ctx={ctx}
        />
      ))}
      {unset.length > 0 && (
        <div className="flex min-w-0 flex-wrap items-center gap-1 text-muted-foreground">
          <span>Not set:</span>
          {unset.map((k) =>
            addable(k) ? (
              <Button
                key={k}
                variant="outline"
                size="xs"
                className="font-mono"
                title={`Add ${k}`}
                onClick={() => {
                  const s = asSchema(props[k])
                  ctx.set!(
                    [...tokens, k],
                    startValue(kindOf(k, s, undefined, depth + 1), s)
                  )
                }}
              >
                <PlusIcon />
                {k}
              </Button>
            ) : (
              <code key={k} className="font-mono">
                {k}
              </code>
            )
          )}
        </div>
      )}
    </div>
  )
}

/** One member: its key and the schema's words for it, then its value or its control. */
function Field({
  name,
  schema,
  value,
  tokens,
  depth,
  removable,
  ctx,
}: {
  name: string
  schema: JsonSchema | undefined
  value: unknown
  tokens: Tokens
  depth: number
  removable: boolean
  ctx: Ctx
}) {
  const path = pointer(tokens)
  const kind = kindOf(name, schema, value, depth)
  const secret = secretLike(name) || secretSchema(schema)
  const unsafeList = Array.isArray(value) && holdsUnsafeNumber(value)
  const locked =
    !ctx.set ||
    secret ||
    kind === "plain" ||
    kind === "none" ||
    unsafeNumber(value) ||
    unsafeList ||
    !ctx.editable(path)
  const was = valueAt(ctx.base, tokens)
  const changed = !ctx.unmarked && !sameJson(was, value)
  const problems = ctx.problems.filter((p) => p.path === path)
  const title = typeof schema?.title === "string" ? schema.title : undefined
  const description =
    typeof schema?.description === "string" ? schema.description : undefined
  const set = (next: unknown) => ctx.set?.(tokens, next)
  return (
    <div
      role="group"
      aria-label={name}
      data-changed={changed || undefined}
      className={cn(
        "grid min-w-0 gap-1",
        changed && "-ml-2 border-l-2 border-(--st-waiting) pl-1.5"
      )}
    >
      <div className="flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-0.5">
        {title && <span className="font-medium">{title}</span>}
        <code
          className={cn(
            "font-mono break-all",
            title ? "text-muted-foreground" : "font-medium"
          )}
        >
          {name}
        </code>
        {ctx.set && locked && secret && (
          <LockSimpleIcon
            className="size-3 text-muted-foreground"
            aria-label="Not editable here: it looks like a secret"
          />
        )}
        {changed && (
          <Badge variant="outline" className="border-(--st-waiting)">
            {was === undefined ? "Added" : "Changed"}
          </Badge>
        )}
        <span className="ml-auto flex items-center gap-0.5">
          {ctx.set && changed && (
            <Button
              variant="ghost"
              size="icon-xs"
              aria-label={`Undo the change of ${name}`}
              title="Undo the change"
              onClick={() => set(was)}
            >
              <ArrowCounterClockwiseIcon />
            </Button>
          )}
          {ctx.set && removable && !secret && ctx.editable(path) && (
            <Button
              variant="ghost"
              size="icon-xs"
              aria-label={`Remove ${name}`}
              title="Leave it out of the call"
              onClick={() => set(undefined)}
            >
              <XIcon />
            </Button>
          )}
        </span>
      </div>
      {description && (
        <p className="wrap-break-word whitespace-pre-wrap text-muted-foreground">
          {description}
        </p>
      )}
      {locked ? (
        <ReadValue
          kind={kind}
          schema={schema}
          value={value}
          tokens={tokens}
          depth={depth}
          ctx={ctx}
        />
      ) : (
        <Control
          name={name}
          kind={kind}
          schema={schema}
          value={value}
          tokens={tokens}
          depth={depth}
          ctx={ctx}
          invalid={problems.length > 0}
          onChange={set}
        />
      )}
      {ctx.set && secret && ctx.secretNote && (
        <p className="text-caption text-muted-foreground">{ctx.secretNote}</p>
      )}
      {unsafeNumber(value) && (
        <p className="text-caption text-muted-foreground">
          A number too long to show exactly here: it goes as the agent wrote it.
        </p>
      )}
      {unsafeList && (
        <p className="text-caption text-muted-foreground">
          It holds a number too long to show exactly here: the list goes as the
          agent wrote it.
        </p>
      )}
      {problems.map((p) => (
        <p key={p.message} className="text-destructive">
          {p.message}
        </p>
      ))}
    </div>
  )
}

/** A value as it reads, by its kind. */
function ReadValue({
  kind,
  schema,
  value,
  tokens,
  depth,
  ctx,
}: {
  kind: Kind
  schema: JsonSchema | undefined
  value: unknown
  tokens: Tokens
  depth: number
  ctx: Ctx
}) {
  switch (kind) {
    case "none":
      return <span className="text-muted-foreground">none</span>
    case "enum":
      return <span className="font-mono">{String(value)}</span>
    case "boolean":
      return (
        <span>
          {value ? "Yes" : "No"}{" "}
          <span className="font-mono text-muted-foreground">
            {String(value)}
          </span>
        </span>
      )
    case "date":
      return <DateText value={value} />
    case "number":
      return <span className="font-mono tabular-nums">{String(value)}</span>
    case "group":
      return (
        <div className="min-w-0 border-l pl-2">
          <Members
            schema={schema}
            value={value as Record<string, unknown>}
            tokens={tokens}
            depth={depth}
            ctx={{ ...ctx, set: undefined }}
          />
        </div>
      )
    case "items":
      return (
        <Items
          schema={schema}
          value={value as unknown[]}
          tokens={tokens}
          depth={depth}
          ctx={{ ...ctx, set: undefined }}
        />
      )
  }
  return <ArgValue value={value} />
}

/** A date as written, and in words. */
function DateText({ value }: { value: unknown }) {
  const text = String(value)
  const d = /^\d{4}-\d{2}-\d{2}$/.test(text)
    ? new Date(text + "T00:00:00")
    : undefined
  const words =
    d && !Number.isNaN(d.getTime())
      ? d.toLocaleDateString(undefined, {
          weekday: "long",
          day: "numeric",
          month: "long",
          year: "numeric",
        })
      : undefined
  return (
    <span>
      <span className="font-mono">{text}</span>
      {words && <span className="text-muted-foreground"> · {words}</span>}
    </span>
  )
}

/** A field's control, by its kind. */
function Control({
  name,
  kind,
  schema,
  value,
  tokens,
  depth,
  ctx,
  invalid,
  onChange,
}: {
  name: string
  kind: Kind
  schema: JsonSchema | undefined
  value: unknown
  tokens: Tokens
  depth: number
  ctx: Ctx
  invalid: boolean
  onChange: (next: unknown) => void
}) {
  const aria = { "aria-label": name, "aria-invalid": invalid || undefined }
  switch (kind) {
    case "text":
      return (
        <Input
          {...aria}
          value={typeof value === "string" ? value : ""}
          maxLength={
            typeof schema?.maxLength === "number" ? schema.maxLength : undefined
          }
          onChange={(e) => onChange(e.target.value)}
        />
      )
    case "longtext":
      return (
        <Textarea
          {...aria}
          value={typeof value === "string" ? value : ""}
          maxLength={
            typeof schema?.maxLength === "number" ? schema.maxLength : undefined
          }
          className="max-h-60 overflow-y-auto"
          onChange={(e) => onChange(e.target.value)}
        />
      )
    case "date":
      return (
        <Input
          {...aria}
          type="date"
          className="w-auto"
          value={typeof value === "string" ? value : ""}
          onChange={(e) => onChange(e.target.value)}
        />
      )
    case "number":
      return (
        <NumberInput
          aria={aria}
          value={value}
          integer={schemaType(schema) === "integer"}
          onChange={onChange}
        />
      )
    case "boolean":
      return (
        <label className="flex items-center gap-2">
          <Switch
            {...aria}
            checked={value === true}
            onCheckedChange={(on) => onChange(on)}
          />
          <span className="font-mono text-muted-foreground">
            {String(value === true)}
          </span>
        </label>
      )
    case "enum": {
      const choices = (schema?.enum as unknown[]).map((v) => JSON.stringify(v))
      const items = Object.fromEntries(
        (schema?.enum as unknown[]).map((v) => [JSON.stringify(v), String(v)])
      )
      return (
        <Select
          value={JSON.stringify(value)}
          items={items}
          onValueChange={(v) => {
            if (typeof v === "string") onChange(JSON.parse(v))
          }}
        >
          <SelectTrigger
            {...aria}
            size="sm"
            className="w-auto min-w-32 font-mono"
          >
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {choices.map((c) => (
              <SelectItem key={c} value={c} className="font-mono">
                {items[c]}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      )
    }
    case "list":
      return (
        <ListInput
          name={name}
          schema={asSchema(schema?.items)}
          value={Array.isArray(value) ? value : []}
          tokens={tokens}
          ctx={ctx}
          onChange={onChange}
        />
      )
    case "group":
      return (
        <div className="min-w-0 border-l pl-2">
          <Members
            schema={schema}
            value={value as Record<string, unknown>}
            tokens={tokens}
            depth={depth}
            ctx={ctx}
          />
        </div>
      )
    case "items":
      return (
        <Items
          schema={schema}
          value={value as unknown[]}
          tokens={tokens}
          depth={depth}
          ctx={ctx}
        />
      )
  }
  return <ArgValue value={value} />
}

/**
 * A number's field. What is typed stays as typed while it isn't a number yet; the value is
 * then the text, which the form's check says is wrong.
 */
function NumberInput({
  aria,
  value,
  integer,
  onChange,
}: {
  aria: Record<string, unknown>
  value: unknown
  integer: boolean
  onChange: (next: unknown) => void
}) {
  const [text, setText] = useState(value === undefined ? "" : String(value))
  // The text shows only while it still reads as the value: an Undo sets the value from
  // outside, and a removal above hands this field its neighbour's.
  const shown =
    typeof value === "number" && text.trim() !== "" && Number(text) === value
      ? text
      : value === undefined
        ? ""
        : String(value)
  return (
    <Input
      {...aria}
      inputMode={integer ? "numeric" : "decimal"}
      className="w-40 font-mono tabular-nums"
      value={shown}
      onChange={(e) => {
        const t = e.target.value
        setText(t)
        const n = Number(t)
        onChange(t.trim() !== "" && Number.isFinite(n) ? n : t)
      }}
    />
  )
}

/** A list of texts or numbers: a field per item, Remove on each, and Add. */
function ListInput({
  name,
  schema,
  value,
  tokens,
  ctx,
  onChange,
}: {
  name: string
  schema: JsonSchema | undefined
  value: unknown[]
  tokens: Tokens
  ctx: Ctx
  onChange: (next: unknown) => void
}) {
  const number = ["number", "integer"].includes(schemaType(schema) ?? "")
  return (
    <div className="grid min-w-0 gap-1">
      {value.length === 0 && (
        <span className="text-muted-foreground">An empty list</span>
      )}
      {value.map((v, i) => {
        const itemPath = pointer([...tokens, i])
        const invalid = ctx.problems.some((p) => p.path === itemPath)
        const aria = {
          "aria-label": `${name} ${i + 1}`,
          "aria-invalid": invalid || undefined,
        }
        return (
          <div key={i} className="flex min-w-0 items-center gap-1">
            {number ? (
              <NumberInput
                aria={aria}
                value={v}
                integer={schemaType(schema) === "integer"}
                onChange={(n) => onChange(setAt(value, [i], n))}
              />
            ) : (
              <Input
                {...aria}
                value={typeof v === "string" ? v : String(v)}
                onChange={(e) => onChange(setAt(value, [i], e.target.value))}
              />
            )}
            <Button
              variant="ghost"
              size="icon-xs"
              aria-label={`Remove ${name} ${i + 1}`}
              title="Remove this item"
              onClick={() => onChange(value.filter((_, j) => j !== i))}
            >
              <XIcon />
            </Button>
          </div>
        )
      })}
      <Button
        variant="outline"
        size="xs"
        className="justify-self-start"
        onClick={() => onChange([...value, number ? 0 : ""])}
      >
        <PlusIcon />
        Add to {name}
      </Button>
    </div>
  )
}

/** A list of groups or lists: each item in turn, numbered, with Remove when editing. */
function Items({
  schema,
  value,
  tokens,
  depth,
  ctx,
}: {
  schema: JsonSchema | undefined
  value: unknown[]
  tokens: Tokens
  depth: number
  ctx: Ctx
}) {
  const items = asSchema(schema?.items)
  if (value.length === 0)
    return <span className="text-muted-foreground">An empty list</span>
  // Items are only ever removed here, so another length means they moved up.
  const was = valueAt(ctx.base, tokens)
  const moved = !Array.isArray(was) || was.length !== value.length
  const inner = moved ? { ...ctx, unmarked: true } : ctx
  return (
    <ol className="grid min-w-0 gap-2 border-l pl-2">
      {value.map((v, i) => (
        <li key={i} className="flex min-w-0 gap-2">
          <span className="shrink-0 text-muted-foreground tabular-nums">
            {i + 1}.
          </span>
          <div className="min-w-0 flex-1">
            {isRecord(v) && !tangled(items) ? (
              <Members
                schema={items}
                value={v}
                tokens={[...tokens, i]}
                depth={depth + 1}
                ctx={inner}
              />
            ) : (
              <ArgValue value={v} />
            )}
          </div>
          {ctx.set && ctx.editable(pointer([...tokens, i])) && (
            <Button
              variant="ghost"
              size="icon-xs"
              aria-label={`Remove item ${i + 1}`}
              title="Remove this item"
              onClick={() =>
                ctx.set!(
                  tokens,
                  value.filter((_, j) => j !== i)
                )
              }
            >
              <XIcon />
            </Button>
          )}
        </li>
      ))}
    </ol>
  )
}
