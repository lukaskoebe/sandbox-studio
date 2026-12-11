import { useState, type FormEvent } from "react"
import { ChatCircleDotsIcon } from "@phosphor-icons/react"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import {
  Questionnaire,
  QuestionnaireActions,
  QuestionnaireChoice,
  QuestionnaireChoiceDescription,
  QuestionnaireChoices,
  QuestionnaireDescription,
  QuestionnaireInput,
  QuestionnaireItem,
  QuestionnaireNext,
  QuestionnairePrevious,
  QuestionnaireProgress,
  QuestionnaireSkip,
  QuestionnaireSubmit,
  QuestionnaireTitle,
} from "@/components/ui/questionnaire"
import { Spinner } from "@/components/ui/spinner"
import { errorMessage, fetchClient } from "@/lib/api/client"
import type { ChatItem } from "@/lib/chats"

/** A labelled option of oneOf or anyOf, as the elicitation schema writes one. */
type Option = { const?: unknown; title?: string; description?: string }

/** One property of the question's form, in the JSON Schema subset Studio accepts. */
type Prop = {
  type?: string | string[]
  title?: string
  description?: string
  enum?: unknown[]
  enumNames?: string[]
  oneOf?: Option[]
  anyOf?: Option[]
  format?: string
  items?: Pick<Prop, "enum" | "enumNames" | "oneOf" | "anyOf">
}

/** A choice of a field: its form value, what it says, and the value the schema wants. */
type Choice = {
  value: string
  label: string
  description?: string
  raw: unknown
}

type Field = {
  name: string
  title: string
  description?: string
  required: boolean
  /** How the field is asked: pick one, pick several, a yes/no, a number or text. */
  kind: "one" | "many" | "bool" | "number" | "text"
  choices: Choice[]
  /** The input's type for a text field, after the schema's format. */
  input: "text" | "number" | "email" | "url" | "date" | "datetime-local"
}

function typeOf(p: Prop) {
  const t = Array.isArray(p.type) ? p.type.find((x) => x !== "null") : p.type
  return t ?? "string"
}

/** A property's choices: labelled options (oneOf, anyOf), or an enum with its enumNames. */
function choicesOf(p: Prop | undefined): Choice[] | undefined {
  const labelled = p?.oneOf ?? p?.anyOf
  if (labelled)
    return labelled.map((o) => ({
      value: String(o.const),
      label: o.title || String(o.const),
      description: o.description,
      raw: o.const,
    }))
  if (p?.enum)
    return p.enum.map((e, i) => ({
      value: String(e),
      label: p.enumNames?.[i] || String(e),
      raw: e,
    }))
  return undefined
}

const inputs: Record<string, Field["input"]> = {
  email: "email",
  uri: "url",
  date: "date",
  "date-time": "datetime-local",
}

/** The form's fields; a schema that isn't an object of properties asks nothing. */
export function fields(schema: unknown): Field[] {
  if (!schema || typeof schema !== "object") return []
  const s = schema as { properties?: Record<string, Prop>; required?: unknown }
  const required = Array.isArray(s.required) ? s.required : []
  return Object.entries(s.properties ?? {}).map(([name, p]) => {
    const t = typeOf(p)
    const own = choicesOf(p)
    const kind: Field["kind"] = own
      ? "one"
      : t === "array"
        ? "many"
        : t === "boolean"
          ? "bool"
          : t === "number" || t === "integer"
            ? "number"
            : "text"
    const choices: Choice[] =
      kind === "one"
        ? (own ?? [])
        : kind === "many"
          ? (choicesOf(p.items) ?? [])
          : kind === "bool"
            ? [
                { value: "Yes", label: "Yes", raw: true },
                { value: "No", label: "No", raw: false },
              ]
            : []
    return {
      name,
      title: p.title || name,
      description: p.description,
      required: required.includes(name),
      kind,
      choices,
      input: kind === "number" ? "number" : (inputs[p.format ?? ""] ?? "text"),
    }
  })
}

/** The form's values as the schema wants them; empty optional answers are left out. */
function answer(form: FormData, list: Field[]) {
  const out: Record<string, unknown> = {}
  // A choice's value keeps its JSON type: a number stays a number.
  const raw = (f: Field, v: string) =>
    f.choices.find((c) => c.value === v)?.raw ?? v
  for (const f of list) {
    if (f.kind === "many") {
      out[f.name] = form.getAll(f.name).map((v) => raw(f, String(v)))
      continue
    }
    const v = form.get(f.name)
    if (v === null || v === "") continue
    const text = String(v)
    if (f.kind === "number") out[f.name] = Number(text)
    else if (f.kind === "one" || f.kind === "bool") out[f.name] = raw(f, text)
    else if (f.input === "datetime-local")
      // A date-time is RFC 3339, with its offset; the input gives local time without one.
      out[f.name] = new Date(text).toISOString()
    else out[f.name] = text
  }
  return out
}

const settled: Record<string, string> = {
  answered: "Answered",
  declined: "Skipped",
  cancelled: "No longer needed",
}

/**
 * A question the agent asks (an ACP form): one step per field in shadcn's Questionnaire,
 * sent back as the form's values. Skipping the question declines it.
 */
export function QuestionCard({
  env,
  chatId,
  item,
  teammateName,
}: {
  env: string
  chatId: string
  item: ChatItem
  teammateName: string
}) {
  const q = item.question
  const [sending, setSending] = useState<"accept" | "decline">()
  const [error, setError] = useState<string>()
  if (!q) return null
  const list = fields(q.schema)
  const pending = item.status === "pending"

  const send = async (action: "accept" | "decline", content?: unknown) => {
    setSending(action)
    setError(undefined)
    // Studio unreachable throws rather than answers: the card says so and can send again.
    try {
      const res = await fetchClient.POST(
        "/api/environments/{env}/chats/{chat}/items/{item}/answer",
        {
          params: { path: { env, chat: chatId, item: item.id } },
          body: { action, content },
        }
      )
      if (res.error) setError(errorMessage(res.error))
    } catch (err) {
      setError(errorMessage(err))
    } finally {
      setSending(undefined)
    }
  }
  const submit = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault()
    void send("accept", answer(new FormData(e.currentTarget), list))
  }

  return (
    <div className="grid min-w-0 gap-3 rounded-lg border border-primary/30 bg-card p-3 text-xs">
      <div className="flex items-start gap-2">
        <ChatCircleDotsIcon className="mt-0.5 size-3.5 shrink-0 text-primary" />
        <div className="grid min-w-0 flex-1 gap-0.5">
          <p className="font-medium">{teammateName} has a question</p>
          <p className="wrap-break-word whitespace-pre-wrap">{q.message}</p>
        </div>
        {!pending && (
          <Badge variant="outline" className="shrink-0">
            {settled[item.status ?? ""] ?? item.status}
          </Badge>
        )}
      </div>
      {!pending && q.action === "accept" && q.answer != null && (
        <Answers value={q.answer} list={list} />
      )}
      {pending && list.length > 0 && (
        <Questionnaire
          onSubmit={submit}
          items={list.map((f) => ({
            name: f.name,
            required: f.required,
            choices: f.choices.map((c) => ({ value: c.value })),
          }))}
        >
          {list.length > 1 && <QuestionnaireProgress />}
          {list.map((f) => (
            <QuestionnaireItem
              key={f.name}
              name={f.name}
              required={f.required}
              multiple={f.kind === "many"}
            >
              <QuestionnaireTitle>{f.title}</QuestionnaireTitle>
              {f.description && (
                <QuestionnaireDescription>
                  {f.description}
                </QuestionnaireDescription>
              )}
              {f.choices.length > 0 ? (
                <QuestionnaireChoices>
                  {f.choices.map((c) => (
                    <QuestionnaireChoice key={c.value} value={c.value}>
                      {c.label}
                      {c.description && (
                        <QuestionnaireChoiceDescription>
                          {c.description}
                        </QuestionnaireChoiceDescription>
                      )}
                    </QuestionnaireChoice>
                  ))}
                </QuestionnaireChoices>
              ) : (
                <QuestionnaireInput type={f.input} placeholder="Your answer" />
              )}
            </QuestionnaireItem>
          ))}
          <QuestionnaireActions>
            <QuestionnairePrevious size="sm" />
            <QuestionnaireSkip size="sm" />
            <QuestionnaireNext size="sm" />
            <QuestionnaireSubmit size="sm" disabled={!!sending}>
              {sending === "accept" && <Spinner />}
              Send answer
            </QuestionnaireSubmit>
          </QuestionnaireActions>
        </Questionnaire>
      )}
      {pending && (
        <div className="flex items-center gap-1.5">
          <Button
            variant="ghost"
            size="xs"
            disabled={!!sending}
            onClick={() => void send("decline")}
          >
            {sending === "decline" && <Spinner className="size-3" />}
            Skip this question
          </Button>
          {list.length === 0 && (
            <Button
              size="sm"
              className="ml-auto"
              disabled={!!sending}
              onClick={() => void send("accept", {})}
            >
              {sending === "accept" && <Spinner />}
              OK
            </Button>
          )}
        </div>
      )}
      {error && (
        <p role="alert" className="text-destructive">
          {error}
        </p>
      )}
    </div>
  )
}

function Answers({ value, list }: { value: unknown; list: Field[] }) {
  if (!value || typeof value !== "object") return null
  const v = value as Record<string, unknown>
  // A choice shows as its label, as the form showed it.
  const label = (f: Field | undefined, x: unknown) =>
    f?.choices.find((c) => Object.is(c.raw, x) || c.value === String(x))
      ?.label ?? String(x)
  const show = (f: Field | undefined, x: unknown) =>
    Array.isArray(x)
      ? x.map((y) => label(f, y)).join(", ")
      : typeof x === "boolean"
        ? x
          ? "Yes"
          : "No"
        : label(f, x)
  return (
    <dl className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-1">
      {Object.entries(v).map(([k, x]) => {
        const f = list.find((field) => field.name === k)
        return (
          <div key={k} className="contents">
            <dt className="text-muted-foreground">{f?.title ?? k}</dt>
            <dd className="min-w-0 wrap-break-word">{show(f, x)}</dd>
          </div>
        )
      })}
    </dl>
  )
}
