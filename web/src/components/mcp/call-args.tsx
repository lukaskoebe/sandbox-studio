import { Fragment, useState } from "react"
import { useParams } from "@tanstack/react-router"
import { CodeBlock } from "@/components/chat/markdown"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { $api } from "@/lib/api/client"
import { cn } from "@/lib/utils"

/**
 * The arguments of a call the user edited on its card before it ran, as a chat's tool card
 * shows them: the ones it ran with, from its approval, and what the agent asked folded away.
 * Until the approval is read, or if it can't be, or if it is of another server's or tool's
 * call, the agent's arguments as args.
 */
export function EditedCallArgs({
  approval,
  server,
  tool,
  args,
  raw,
}: {
  approval: string
  /** The call's server, by its slug, and its tool, which the approval's must be. */
  server: string
  tool: string
  args: unknown
  raw?: string
}) {
  const { env } = useParams({ strict: false })
  const a = $api.useQuery(
    "get",
    "/api/environments/{env}/approvals/{id}",
    { params: { path: { env: env ?? "", id: approval } } },
    { enabled: !!env, staleTime: Infinity }
  )
  const c = a.data?.mcpCall
  if (!c?.edited || c.mcp !== server || c.tool !== tool)
    return <McpCallArgs args={args} raw={raw} />
  const n = c.changes?.length ?? 0
  return (
    <div className="grid min-w-0 gap-1.5">
      <p className="flex flex-wrap items-center gap-1.5 text-muted-foreground">
        <Badge variant="outline" className="border-(--st-waiting)">
          Edited
        </Badge>
        You changed the call before it ran (
        {n === 1 ? "1 change" : `${n} changes`}): these are the arguments it ran
        with.
      </p>
      <McpCallArgs args={c.arguments} />
      <details>
        <summary className="cursor-pointer text-muted-foreground select-none">
          As the agent asked
        </summary>
        <McpCallArgs args={c.asked} raw={raw} className="mt-1" />
      </details>
    </div>
  )
}

/**
 * An MCP call's arguments as a list to read: each name with its value, text as text (a long
 * one cut to a few lines, with Show all), numbers and true or false plain, lists and objects as
 * lists inside. Raw shows what was sent as JSON, or the command a call ran as; that is what a
 * review card shows to say exactly what Allow sends.
 */
export function McpCallArgs({
  args,
  raw,
  className,
}: {
  args: unknown
  /** What Raw shows; the arguments as JSON if not given. */
  raw?: string
  className?: string
}) {
  const [showRaw, setShowRaw] = useState(false)
  return (
    <div className={cn("grid min-w-0 gap-1", className)}>
      <div className="flex items-center gap-2">
        <span className="text-muted-foreground">Arguments</span>
        <Button
          variant="ghost"
          size="xs"
          aria-pressed={showRaw}
          title={showRaw ? "Show them as a list" : "Show them as sent"}
          onClick={() => setShowRaw(!showRaw)}
        >
          Raw
        </Button>
      </div>
      {showRaw ? (
        <CodeBlock
          text={raw ?? JSON.stringify(args ?? {}, null, 2)}
          className="max-h-60 overflow-y-auto break-all whitespace-pre-wrap"
        />
      ) : isEmpty(args) ? (
        <p className="text-muted-foreground">None</p>
      ) : (
        <ArgValue value={args} />
      )}
    </div>
  )
}

function isEmpty(v: unknown) {
  return (
    v === undefined ||
    v === null ||
    (typeof v === "object" && Object.keys(v).length === 0)
  )
}

/** One value: plain for a scalar, a list for a list or an object. */
export function ArgValue({ value }: { value: unknown }) {
  if (typeof value === "string") return <ArgText text={value} />
  if (typeof value === "number" || typeof value === "boolean")
    return <span className="font-mono">{String(value)}</span>
  if (value === null || value === undefined)
    return <span className="text-muted-foreground">none</span>
  if (Array.isArray(value)) {
    if (value.length === 0)
      return <span className="text-muted-foreground">an empty list</span>
    return (
      <ol className="grid min-w-0 gap-1 border-l pl-2">
        {value.map((v, i) => (
          <li key={i} className="flex min-w-0 gap-2">
            <span className="shrink-0 text-muted-foreground tabular-nums">
              {i + 1}.
            </span>
            <div className="min-w-0 flex-1">
              <ArgValue value={v} />
            </div>
          </li>
        ))}
      </ol>
    )
  }
  if (typeof value === "object") {
    const entries = Object.entries(value)
    if (entries.length === 0)
      return <span className="text-muted-foreground">nothing</span>
    return (
      <dl className="grid min-w-0 grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1">
        {entries.map(([k, v]) => (
          <Fragment key={k}>
            <dt className="font-mono break-all text-muted-foreground">{k}</dt>
            <dd className="min-w-0">
              <ArgValue value={v} />
            </dd>
          </Fragment>
        ))}
      </dl>
    )
  }
  return <span>{String(value)}</span>
}

/** How long a text shows whole: more lines or characters get cut, with Show all. */
const clampLines = 4
const clampChars = 280

/** A text value as written, line breaks kept; a long one cut till Show all. */
function ArgText({ text }: { text: string }) {
  const [all, setAll] = useState(false)
  if (text === "")
    return <span className="text-muted-foreground">empty text</span>
  const long = text.length > clampChars || text.split("\n").length > clampLines
  return (
    <div className="grid min-w-0 justify-items-start gap-0.5">
      <span
        className={cn(
          "max-w-full min-w-0 wrap-anywhere whitespace-pre-wrap",
          long && !all && "line-clamp-4"
        )}
      >
        {text}
      </span>
      {long && (
        <Button
          variant="link"
          size="xs"
          className="h-auto px-0"
          aria-expanded={all}
          onClick={() => setAll(!all)}
        >
          {all ? "Show less" : "Show all"}
        </Button>
      )}
    </div>
  )
}
