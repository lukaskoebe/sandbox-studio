import { useId, useState } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import {
  PencilSimpleIcon,
  PlusIcon,
  TrashIcon,
  XIcon,
} from "@phosphor-icons/react"
import { refreshMcp } from "@/components/mcp/tools"
import { textareaClass } from "@/components/memory-dialogs"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { Spinner } from "@/components/ui/spinner"
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group"
import { $api, errorMessage } from "@/lib/api/client"
import { isRecord, type JsonSchema } from "@/lib/json-patch"
import type { McpTool } from "@/lib/mcp"
import {
  effectHints,
  effectLabels,
  effects,
  opLabels,
  opsFor,
  rowsProblem,
  ruleArgs,
  takesValues,
  toConditions,
  toRows,
  type McpCondition,
  type McpEffect,
  type McpRule,
  type RuleRow,
} from "@/lib/mcp-rules"
import { cn, formatAge } from "@/lib/utils"

/** One argument's condition: what has to hold, and the values it is compared with. */
function ConditionRow({
  row: r,
  effect,
  onChange,
  onRemove,
}: {
  row: RuleRow
  effect: McpEffect
  onChange: (next: Partial<RuleRow>) => void
  onRemove: () => void
}) {
  const ops = opsFor(effect)
  const number = r.op === "atMost" || r.op === "moreThan"
  return (
    <li
      aria-label={r.arg}
      className="grid min-w-0 gap-1.5 rounded-(--radius) border px-2.5 py-2"
    >
      <div className="flex min-w-0 flex-wrap items-center gap-1.5">
        <span className="min-w-0 font-mono font-medium break-all">{r.arg}</span>
        <Select
          value={r.op}
          onValueChange={(v) => v && onChange({ op: v })}
          items={opLabels}
        >
          <SelectTrigger size="sm" aria-label={`What ${r.arg} has to be`}>
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {(ops.includes(r.op) ? ops : [...ops, r.op]).map((op) => (
              <SelectItem key={op} value={op}>
                {opLabels[op]}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        <Button
          type="button"
          variant="ghost"
          size="icon-sm"
          className="ml-auto"
          aria-label={`Remove ${r.arg}`}
          onClick={onRemove}
        >
          <XIcon />
        </Button>
      </div>
      {takesValues(r.op) && (
        <textarea
          aria-label={number ? `Number for ${r.arg}` : `Values for ${r.arg}`}
          placeholder={
            number
              ? "A number"
              : r.op === "matches"
                ? "A pattern a line, such as *@example.com"
                : "A value a line"
          }
          rows={
            number ? 1 : Math.min(6, Math.max(1, r.text.split("\n").length))
          }
          spellCheck={false}
          value={r.text}
          onChange={(e) => onChange({ text: e.target.value })}
          className={cn(textareaClass, "font-mono")}
        />
      )}
      {r.op === "matches" && (
        <p className="text-caption text-muted-foreground">
          {effect === "allow"
            ? "* stands for letters, digits and . _ + -; ** for anything."
            : "* stands for anything. Upper and lower case count as the same."}
        </p>
      )}
      {effect === "allow" && takesValues(r.op) && (
        <label className="flex w-fit items-center gap-2 text-muted-foreground">
          <Checkbox
            checked={r.optional}
            onCheckedChange={(next) => onChange({ optional: next })}
          />
          Or left out
        </label>
      )}
    </li>
  )
}

/**
 * Makes or changes a rule for a tool's calls by their arguments. On a call's card the rule
 * allows, and starts from the call's own arguments; on the server's page the user picks.
 */
export function RuleDialog({
  tool,
  schema,
  start,
  fixedEffect = false,
  title,
  description,
  save,
  pending,
  error,
  onSave,
  onClose,
}: {
  tool: string
  schema: JsonSchema | undefined
  start: { effect: McpEffect; conditions: readonly McpCondition[] }
  /** Whether the effect is settled, as on a card, where the rule allows. */
  fixedEffect?: boolean
  title: string
  description: string
  /** The save button's words. */
  save: string
  pending: boolean
  error?: string
  onSave: (effect: McpEffect, conditions: McpCondition[]) => void
  onClose: () => void
}) {
  const [effect, setEffect] = useState(start.effect)
  const [rows, setRows] = useState(() => toRows(start.conditions, schema))
  const problemId = useId()
  const args = ruleArgs(schema)
  const free = args.filter((a) => !rows.some((r) => r.arg === a))
  const problem = rowsProblem(rows, effect)
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="sm:max-w-xl">
        <DialogHeader>
          <DialogTitle className="pr-8 break-words">{title}</DialogTitle>
          <DialogDescription>{description}</DialogDescription>
        </DialogHeader>
        <form
          className="grid min-w-0 gap-3 text-xs"
          onSubmit={(e) => {
            e.preventDefault()
            // The card's own form is an ancestor in React's tree, if not in the page's.
            e.stopPropagation()
            if (!problem && !pending)
              onSave(effect, toConditions(rows, effect, schema))
          }}
        >
          {!fixedEffect && (
            <div className="grid gap-1.5">
              <ToggleGroup
                aria-label="What happens to these calls"
                variant="outline"
                size="sm"
                spacing={0}
                value={[effect]}
                onValueChange={(v) => {
                  const next = effects.find((e) => e === v[0])
                  if (next) setEffect(next)
                }}
              >
                {effects.map((e) => (
                  <ToggleGroupItem key={e} value={e} title={effectHints[e]}>
                    {effectLabels[e]}
                  </ToggleGroupItem>
                ))}
              </ToggleGroup>
              <p className="text-caption text-muted-foreground">
                {effectHints[effect]}.
              </p>
            </div>
          )}
          <section aria-label="Conditions" className="grid min-w-0 gap-1.5">
            <span className="text-muted-foreground">
              When all of these hold
            </span>
            {rows.length > 0 && (
              <ul className="grid min-w-0 gap-1.5">
                {rows.map((r, i) => (
                  <ConditionRow
                    key={r.arg}
                    row={r}
                    effect={effect}
                    onChange={(next) =>
                      setRows(
                        rows.map((o, j) => (j === i ? { ...o, ...next } : o))
                      )
                    }
                    onRemove={() => setRows(rows.filter((_, j) => j !== i))}
                  />
                ))}
              </ul>
            )}
            {free.length > 0 && (
              <div className="flex min-w-0 flex-wrap items-center gap-1.5">
                <PlusIcon className="text-muted-foreground" />
                {free.map((a) => (
                  <Button
                    key={a}
                    type="button"
                    variant="outline"
                    size="xs"
                    className="max-w-full font-mono break-all"
                    aria-label={`Add a condition for ${a}`}
                    onClick={() =>
                      setRows([
                        ...rows,
                        { arg: a, op: "is", text: "", optional: false },
                      ])
                    }
                  >
                    {a}
                  </Button>
                ))}
              </div>
            )}
          </section>
          {effect === "allow" && (
            <p className="text-muted-foreground">
              A call that gives any other argument still asks you
              {free.length > 0 && free.length <= 8 && (
                <>
                  :{" "}
                  <span className="font-mono break-words">
                    {free.join(", ")}
                  </span>
                </>
              )}
              . So does every call once {tool}&rsquo;s definition changes, until
              you confirm the rule.
            </p>
          )}
          {problem && (
            <p id={problemId} className="text-muted-foreground">
              {problem}
            </p>
          )}
          {error && (
            <p role="alert" className="text-destructive">
              {error}
            </p>
          )}
          <DialogFooter>
            <Button type="button" variant="ghost" onClick={onClose}>
              Cancel
            </Button>
            <Button
              type="submit"
              disabled={!!problem || pending}
              aria-describedby={problem ? problemId : undefined}
            >
              {pending && <Spinner />}
              {save}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

/** A tool's rules on its server's page, with Add, Edit and Remove. */
export function ToolRules({
  env,
  mcpId,
  tool: t,
  rules,
}: {
  env: string
  mcpId: string
  tool: McpTool
  rules: McpRule[]
}) {
  const queryClient = useQueryClient()
  const [editing, setEditing] = useState<McpRule | "new">()
  const done = (words: string) => () => {
    toast.success(words)
    setEditing(undefined)
  }
  const onSettled = () => refreshMcp(queryClient)
  const add = $api.useMutation(
    "post",
    "/api/environments/{env}/mcp/{id}/tools/{name}/rules",
    { onSuccess: done(`Added a rule for ${t.name}`), onSettled }
  )
  const change = $api.useMutation(
    "put",
    "/api/environments/{env}/mcp/{id}/rules/{rule}",
    { onSuccess: done(`Saved the rule for ${t.name}`), onSettled }
  )
  const remove = $api.useMutation(
    "delete",
    "/api/environments/{env}/mcp/{id}/rules/{rule}",
    {
      onSettled,
      onError: (err) =>
        toast.error("Could not remove the rule", {
          description: errorMessage(err),
        }),
    }
  )
  const def = isRecord(t.def) ? t.def : {}
  const schema = isRecord(def.inputSchema) ? def.inputSchema : undefined
  const failed = editing === "new" ? add.error : change.error
  const open = (what: McpRule | "new") => {
    add.reset()
    change.reset()
    setEditing(what)
  }
  return (
    <section
      aria-label={`Rules for ${t.name}`}
      className="grid min-w-0 gap-1.5"
    >
      <div className="flex flex-wrap items-center gap-2">
        <span className="text-xs font-medium">Rules by argument</span>
        {ruleArgs(schema).length > 0 && (
          <Button size="xs" variant="outline" onClick={() => open("new")}>
            <PlusIcon />
            Add a rule
          </Button>
        )}
      </div>
      {rules.length > 0 && (
        <ul className="grid min-w-0 divide-y rounded-(--radius) border text-xs">
          {rules.map((r) => (
            <li
              key={r.id}
              className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 px-2.5 py-1.5"
            >
              <Badge
                variant="outline"
                className={cn(r.effect === "deny" && "border-destructive/50")}
                title={effectHints[r.effect]}
              >
                {effectLabels[r.effect]}
              </Badge>
              <div className="grid min-w-0 flex-1 basis-48">
                <span className="min-w-0 wrap-anywhere">{r.words}</span>
                <span className="text-caption text-muted-foreground">
                  {r.stale &&
                    (r.effect === "allow"
                      ? "Rests: the tool's definition changed since. "
                      : "The tool's definition changed since; the rule still holds. ")}
                  {r.hits === 0
                    ? "No calls yet"
                    : `${r.hits} ${r.hits === 1 ? "call" : "calls"}${r.lastHitAt ? `, last ${formatAge(r.lastHitAt)}` : ""}`}
                </span>
              </div>
              <div className="ml-auto flex shrink-0 items-center gap-1">
                {r.stale && (
                  <Button
                    size="xs"
                    variant="outline"
                    title="Keep the rule for the tool as it is now"
                    disabled={change.isPending}
                    onClick={() =>
                      change.mutate(
                        {
                          params: { path: { env, id: mcpId, rule: r.id } },
                          body: { effect: r.effect, conditions: r.conditions },
                        },
                        {
                          onError: (err) =>
                            toast.error("Could not confirm the rule", {
                              description: errorMessage(err),
                            }),
                        }
                      )
                    }
                  >
                    Confirm
                  </Button>
                )}
                <Button
                  size="icon-sm"
                  variant="ghost"
                  aria-label={`Edit the rule: ${r.words}`}
                  onClick={() => open(r)}
                >
                  <PencilSimpleIcon />
                </Button>
                <Button
                  size="icon-sm"
                  variant="ghost"
                  aria-label={`Remove the rule: ${r.words}`}
                  disabled={remove.isPending}
                  onClick={() =>
                    remove.mutate({
                      params: { path: { env, id: mcpId, rule: r.id } },
                    })
                  }
                >
                  <TrashIcon />
                </Button>
              </div>
            </li>
          ))}
        </ul>
      )}
      <p className="text-caption text-muted-foreground">
        {t.policy === "off"
          ? "The tool is off, so its rules decide nothing."
          : "Rules decide before the switch above: Deny first, then Ask me, then Allow. Calls no rule covers follow the switch."}
      </p>
      {editing && (
        <RuleDialog
          tool={t.name}
          schema={schema}
          start={
            editing === "new"
              ? { effect: "allow", conditions: [] }
              : { effect: editing.effect, conditions: editing.conditions ?? [] }
          }
          title={`${editing === "new" ? "Add a rule" : "Change the rule"} for ${t.name}`}
          description="It decides the calls whose arguments fit, for every agent that has this server."
          save={editing === "new" ? "Add rule" : "Save rule"}
          pending={add.isPending || change.isPending}
          error={failed ? errorMessage(failed) : undefined}
          onSave={(effect, conditions) =>
            editing === "new"
              ? add.mutate({
                  params: { path: { env, id: mcpId, name: t.name } },
                  body: { effect, conditions },
                })
              : change.mutate({
                  params: { path: { env, id: mcpId, rule: editing.id } },
                  body: { effect, conditions },
                })
          }
          onClose={() => setEditing(undefined)}
        />
      )}
    </section>
  )
}
