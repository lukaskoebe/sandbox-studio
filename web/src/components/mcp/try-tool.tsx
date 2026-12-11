import { useState } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { PlayIcon, WarningIcon } from "@phosphor-icons/react"
import { CodeBlock } from "@/components/chat/markdown"
import { SchemaForm } from "@/components/schema-form"
import { refreshMcp } from "@/components/mcp/tools"
import { textareaClass } from "@/components/memory-dialogs"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Spinner } from "@/components/ui/spinner"
import { $api, errorMessage } from "@/lib/api/client"
import {
  checkValue,
  isRecord,
  schemaType,
  type JsonSchema,
} from "@/lib/json-patch"
import { resultText, toolDestructive, type McpTool } from "@/lib/mcp"
import { cn } from "@/lib/utils"

/** The tool's input schema, from its definition. */
function inputSchema(def: unknown): JsonSchema | undefined {
  const s = isRecord(def) ? def.inputSchema : undefined
  return isRecord(s) ? s : undefined
}

/** What a required member starts as, so the form shows it to fill in. */
function startValue(schema: unknown): unknown {
  const s = isRecord(schema) ? schema : {}
  if (Array.isArray(s.enum) && s.enum.length > 0) return s.enum[0]
  switch (schemaType(s)) {
    case "boolean":
      return false
    case "integer":
    case "number":
      return typeof s.minimum === "number" ? s.minimum : 0
    case "array":
      return []
    case "object":
      return {}
  }
  return ""
}

/** Arguments with the schema's required members in place, empty. */
export function startArgs(schema: JsonSchema | undefined) {
  const props = isRecord(schema?.properties) ? schema.properties : {}
  const required = Array.isArray(schema?.required)
    ? (schema.required as unknown[]).filter(
        (k): k is string => typeof k === "string"
      )
    : []
  return Object.fromEntries(required.map((k) => [k, startValue(props[k])]))
}

/**
 * Try <tool>: the user runs one call of a tool themselves, from the server's page
 * (docs/mcp.md#trying-a-tool). The arguments are a form made from the tool's input schema, as
 * the review card's Edit shows them, or JSON. Studio runs the call as the user, once, without
 * review or a computer's limits, logs it under Calls as You, and the result shows here as the
 * agents would get it. A tool the server marks destructive asks once more before it runs.
 */
export function TryToolDialog({
  env,
  mcpId,
  server,
  tool,
  open,
  onOpenChange,
}: {
  env: string
  mcpId: string
  server: string
  tool: McpTool
  open: boolean
  onOpenChange: (open: boolean) => void
}) {
  const schema = inputSchema(tool.def)
  const queryClient = useQueryClient()
  const [args, setArgs] = useState<unknown>(() => startArgs(schema))
  const [raw, setRaw] = useState(false)
  const [text, setText] = useState("")
  const [jsonError, setJsonError] = useState<string>()
  const [confirming, setConfirming] = useState(false)
  const [asJson, setAsJson] = useState(false)
  const destructive = toolDestructive(tool.def)
  const run = $api.useMutation(
    "post",
    "/api/environments/{env}/mcp/{id}/tools/{name}/try",
    { onSettled: () => refreshMcp(queryClient) }
  )
  const problems = raw ? [] : checkValue(schema, args)

  /** The JSON text as arguments, or undefined with the reason shown. */
  const parsed = (): unknown => {
    try {
      const v: unknown = JSON.parse(text.trim() || "{}")
      if (!isRecord(v)) {
        setJsonError("The arguments are a JSON object: { … }")
        return undefined
      }
      setJsonError(undefined)
      return v
    } catch (err) {
      setJsonError(`Not JSON: ${(err as Error).message}`)
      return undefined
    }
  }
  const toggleRaw = () => {
    if (!raw) {
      setText(JSON.stringify(args, null, 2))
      setJsonError(undefined)
      setRaw(true)
      return
    }
    const v = parsed()
    if (v === undefined) return
    setArgs(v)
    setRaw(false)
  }
  const send = () => {
    const value = raw ? parsed() : args
    if (value === undefined) return
    setConfirming(false)
    run.mutate({
      params: { path: { env, id: mcpId, name: tool.name } },
      body: { arguments: value },
    })
  }
  const result = run.data
  const shown = result?.result
  const words = shown !== undefined ? resultText(shown) : undefined
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-xl">
        <DialogHeader>
          <DialogTitle className="pr-8 break-all">
            Try <span className="font-mono">{tool.name}</span>
          </DialogTitle>
          <DialogDescription>
            Runs as you, once. Recorded under Calls as &ldquo;You&rdquo;. It
            doesn&rsquo;t count toward a computer&rsquo;s limit.
          </DialogDescription>
        </DialogHeader>
        <form
          className="grid min-w-0 gap-3"
          onSubmit={(e) => {
            e.preventDefault()
            if (destructive && !confirming) setConfirming(true)
            else send()
          }}
        >
          <section aria-label="Arguments" className="grid min-w-0 gap-1.5">
            <div className="flex items-center gap-2">
              <span className="text-muted-foreground">Arguments</span>
              <Button
                type="button"
                variant="ghost"
                size="xs"
                aria-pressed={raw}
                title={raw ? "Fill them in as a form" : "Write them as JSON"}
                onClick={toggleRaw}
              >
                Arguments as JSON
              </Button>
            </div>
            {raw ? (
              <textarea
                aria-label="Arguments as JSON"
                rows={8}
                spellCheck={false}
                value={text}
                onChange={(e) => {
                  setText(e.target.value)
                  setJsonError(undefined)
                }}
                className={cn(textareaClass, "font-mono")}
              />
            ) : (
              <SchemaForm
                label={`Arguments of ${tool.name}`}
                schema={schema}
                value={args}
                base={args}
                onChange={setArgs}
                problems={problems}
                source={server}
                secretNote="A field that looks like a secret is set in Arguments as JSON."
              />
            )}
            {jsonError && (
              <p role="alert" className="text-destructive">
                {jsonError}
              </p>
            )}
          </section>
          {confirming && (
            <div
              role="alert"
              className="grid gap-1 rounded-md border border-destructive/50 px-2.5 py-2"
            >
              <p className="inline-flex items-center gap-1.5 font-medium">
                <WarningIcon className="size-3.5 shrink-0 text-destructive" />
                Run it for real?
              </p>
              <p className="text-muted-foreground">
                {server} marks {tool.name} destructive: it may delete or
                overwrite data. It runs against the real service.
              </p>
            </div>
          )}
          <DialogFooter className="items-center">
            {result && (
              <span className="mr-auto text-muted-foreground tabular-nums">
                {result.ms} ms
              </span>
            )}
            {confirming && (
              <Button
                type="button"
                variant="ghost"
                onClick={() => setConfirming(false)}
              >
                Cancel
              </Button>
            )}
            <Button
              type="submit"
              variant={confirming ? "destructive" : "default"}
              disabled={run.isPending || problems.length > 0}
              title={
                problems.length > 0
                  ? "Some arguments need a fix first"
                  : undefined
              }
            >
              {run.isPending ? <Spinner /> : <PlayIcon />}
              {confirming ? "Run it for real" : "Run"}
            </Button>
          </DialogFooter>
        </form>
        {run.isError && (
          <p role="alert" className="text-destructive">
            {errorMessage(run.error)}
          </p>
        )}
        {result && (
          <section aria-label="Result" className="grid min-w-0 gap-1.5">
            <div className="flex items-center gap-2">
              <span
                className={cn("font-medium", !result.ok && "text-destructive")}
              >
                {result.ok
                  ? "Result"
                  : result.error
                    ? "Failed"
                    : "The tool answered with an error"}
              </span>
              {shown !== undefined && (
                <Button
                  variant="ghost"
                  size="xs"
                  aria-pressed={asJson}
                  onClick={() => setAsJson(!asJson)}
                >
                  As JSON
                </Button>
              )}
            </div>
            {result.error ? (
              <p className="text-destructive">{result.error}</p>
            ) : (
              <CodeBlock
                text={
                  asJson || words === undefined
                    ? JSON.stringify(shown, null, 2)
                    : words
                }
                className="max-h-80 overflow-y-auto break-words whitespace-pre-wrap"
              />
            )}
            {result.removed && (
              <p className="text-caption text-muted-foreground">
                {result.removed}
              </p>
            )}
          </section>
        )}
      </DialogContent>
    </Dialog>
  )
}
