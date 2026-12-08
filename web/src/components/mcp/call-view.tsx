import { useState, type ReactNode } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import { refreshMcp } from "@/components/mcp/tools"
import { SchemaForm } from "@/components/schema-form"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import { $api, errorMessage } from "@/lib/api/client"
import {
  fillSentence,
  inline,
  leftOver,
  readableDate,
  type CallView,
  type CallViewField,
  type ToolCallView,
} from "@/lib/call-view"
import type { JsonSchema } from "@/lib/json-patch"
import type { CallPayload } from "@/lib/mcp"
import { cn } from "@/lib/utils"

/**
 * The view of a call's tool, when there is one for the definition the call was made against:
 * Studio's template's, else the one the utility model wrote at the tool's first review. Until
 * the model's is there, or when Studio refused it, there is none and the card shows the form;
 * the server's event makes the card look again once it is written.
 */
export function useCallView(env: string, p: CallPayload | undefined) {
  const q = $api.useQuery(
    "get",
    "/api/environments/{env}/mcp/{id}/views",
    { params: { path: { env, id: p?.mcpId ?? "" } } },
    { enabled: !!p?.mcpId, staleTime: 30_000 }
  )
  const list = q.data ?? []
  return p && list.find((v) => v.tool === p.tool && v.hash === p.toolHash)
}

/**
 * A call as its view says it, with the call's values in the sentence, then every argument the
 * sentence doesn't show whole under Other details, open: the sentence can't hide one. The
 * sentence's words and the values are text, whoever wrote them; the tool's real name and who
 * wrote the sentence are always under it.
 */
export function CallSentence({
  tv,
  view,
  tool,
  args,
  schema,
  details,
}: {
  tv: ToolCallView
  view: CallView
  tool: string
  args: unknown
  schema: JsonSchema | undefined
  /** Shows the arguments the sentence leaves out; none when the whole form shows below. */
  details?: (rest: ReturnType<typeof leftOver>) => ReactNode
}) {
  const filled = fillSentence(view, args)
  if (!filled) return null
  const rest = leftOver(view, schema, args, filled.shown)
  return (
    <div className="grid min-w-0 gap-2">
      <figure className="grid min-w-0 gap-1 rounded-md border bg-muted/30 px-2.5 py-2">
        <p
          data-testid="call-sentence"
          className="min-w-0 text-sm/relaxed wrap-break-word"
        >
          {filled.pieces.map((piece, i) =>
            piece.kind === "text" ? (
              <span key={i}>{piece.text}</span>
            ) : (
              <SentenceValue
                key={i}
                path={piece.path}
                value={piece.value}
                field={piece.field}
              />
            )
          )}
        </p>
        <figcaption className="min-w-0 text-caption text-muted-foreground">
          {tv.source === "model" ? (
            <Badge
              variant="outline"
              className="align-middle"
              title={`${tv.model || "The utility model"} wrote this sentence from the tool's name, description and schema, without seeing a call. The values in it are the call's own.`}
            >
              AI-written
            </Badge>
          ) : (
            "Studio’s"
          )}{" "}
          summary of <span className="font-mono wrap-break-word">{tool}</span>
        </figcaption>
      </figure>
      {details && rest.count + propertyCount(rest.details.schema) > 0
        ? details(rest)
        : null}
    </div>
  )
}

function propertyCount(schema: JsonSchema) {
  return Object.keys(
    (schema.properties as Record<string, unknown> | undefined) ?? {}
  ).length
}

/**
 * Other details: the arguments the sentence leaves out, as the form shows them, the technical
 * ones last, all open. Read only: Edit shows the whole form.
 */
export function OtherDetails({
  rest,
  tool,
  source,
  secretNote,
}: {
  rest: ReturnType<typeof leftOver>
  tool: string
  source: string
  secretNote: ReactNode
}) {
  const tech = Object.keys(rest.technical.value).length > 0
  const other =
    Object.keys(rest.details.value).length > 0 ||
    propertyCount(rest.details.schema) > 0
  return (
    <details open className="group/other grid min-w-0 gap-1">
      <summary className="cursor-pointer text-muted-foreground select-none">
        Other details
      </summary>
      <div className="mt-1 grid min-w-0 gap-2">
        {other && (
          <SchemaForm
            label={`Other details of ${tool}`}
            schema={rest.details.schema}
            value={rest.details.value}
            source={source}
            secretNote={secretNote}
          />
        )}
        {tech && (
          <div className="grid min-w-0 gap-1">
            <p className="text-caption text-muted-foreground">Technical</p>
            <SchemaForm
              label={`Technical details of ${tool}`}
              schema={rest.technical.schema}
              value={rest.technical.value}
              secretNote={secretNote}
            />
          </div>
        )}
      </div>
    </details>
  )
}

/** How long a message shows whole in the sentence before Show all. */
const clampChars = 200

/** A value in the sentence, as text in its format; its label or path on hover. */
function SentenceValue({
  path,
  value,
  field,
}: {
  path: string
  value: unknown
  field: CallViewField
}) {
  const name = field.label || path
  const hint = field.label ? `${field.label} (${path})` : path
  if (value === undefined)
    return (
      <span data-arg={path} title={hint} className="text-muted-foreground">
        [no {name}]
      </span>
    )
  if (!inline(value))
    return (
      <span data-arg={path} title={hint} className="text-muted-foreground">
        [{name}, below]
      </span>
    )
  if (field.format === "message" && typeof value === "string")
    return <MessageValue path={path} hint={hint} text={value} />
  let text = Array.isArray(value)
    ? value.map((v) => String(v)).join(", ")
    : String(value)
  let raw: string | undefined
  if (field.format === "date") {
    const d = readableDate(value)
    if (d) {
      raw = typeof value === "string" && value.includes("T") ? value : undefined
      text = d
    }
  }
  if (text === "")
    return (
      <span data-arg={path} title={hint} className="text-muted-foreground">
        [empty {name}]
      </span>
    )
  const mono =
    field.format === "phone" ||
    field.format === "email" ||
    field.format === "number" ||
    typeof value === "number"
  return (
    <span data-arg={path} title={hint}>
      <strong
        className={cn(
          "font-semibold wrap-break-word",
          mono && "font-mono tabular-nums"
        )}
      >
        {text}
      </strong>
      {raw && (
        <span className="font-mono text-caption text-muted-foreground">
          {" "}
          ({raw})
        </span>
      )}
    </span>
  )
}

/** A message's text, in quotes, line breaks kept; a long one cut till Show all. */
function MessageValue({
  path,
  hint,
  text,
}: {
  path: string
  hint: string
  text: string
}) {
  const [all, setAll] = useState(false)
  const cut = text.slice(0, clampChars).split("\n").slice(0, 3).join("\n")
  const long = cut !== text
  const shown = long && !all ? cut.trimEnd() : text
  return (
    <span data-arg={path} title={hint}>
      <em className="whitespace-pre-wrap">
        &ldquo;{shown}
        {long && !all ? "…" : ""}&rdquo;
      </em>
      {long && (
        <Button
          variant="link"
          size="xs"
          className="ml-1 h-auto px-0 align-baseline"
          aria-expanded={all}
          onClick={() => setAll(!all)}
        >
          {all ? "Show less" : "Show all"}
        </Button>
      )}
    </span>
  )
}

/**
 * A tool's sentence on the server's tool list: Studio's own, the one the utility model wrote,
 * or why Studio refused its answer. Reset drops what the model wrote; the tool's next review
 * writes it again.
 */
export function ToolViewLine({
  env,
  mcpId,
  tv,
}: {
  env: string
  mcpId: string
  tv: ToolCallView | undefined
}) {
  const queryClient = useQueryClient()
  const reset = $api.useMutation(
    "delete",
    "/api/environments/{env}/mcp/{id}/tools/{name}/view",
    {
      onSettled: () => refreshMcp(queryClient),
      onError: (err, vars) =>
        toast.error(
          `Could not reset the sentence of ${vars.params.path.name}`,
          { description: errorMessage(err) }
        ),
    }
  )
  if (!tv) return null
  return (
    <div
      data-testid="tool-view"
      className="flex min-w-0 flex-wrap items-center gap-1.5 text-caption text-muted-foreground sm:col-start-1"
    >
      {tv.view ? (
        <>
          {tv.source === "model" ? (
            <Badge
              variant="outline"
              title={tv.model ? `Written by ${tv.model}` : undefined}
            >
              AI-written
            </Badge>
          ) : (
            <span>Studio&rsquo;s </span>
          )}
          <span>card sentence: </span>
          <span className="min-w-0 font-mono wrap-break-word text-foreground">
            {tv.view.sentence}
          </span>
        </>
      ) : tv.writing ? (
        <span>The AI is writing its card&rsquo;s sentence&hellip;</span>
      ) : (
        <span className="min-w-0 wrap-break-word">
          Studio refused the AI&rsquo;s card sentence, so its cards show the
          form: {tv.refused}
        </span>
      )}
      {tv.source === "model" && !tv.writing && (
        <Button
          variant="ghost"
          size="xs"
          aria-label={`Reset the sentence of ${tv.tool}`}
          title="Drop this sentence: the tool's next review writes it again"
          disabled={reset.isPending}
          onClick={() =>
            reset.mutate({
              params: { path: { env, id: mcpId, name: tv.tool } },
            })
          }
        >
          {reset.isPending && <Spinner />}
          Reset
        </Button>
      )}
    </div>
  )
}
