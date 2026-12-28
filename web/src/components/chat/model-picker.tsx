import { CaretDownIcon } from "@phosphor-icons/react"
import { Field, FieldDescription, FieldLabel } from "@/components/ui/field"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import { $api } from "@/lib/api/client"
import type { components } from "@/lib/api/schema.gen"
import { effortLabels, type Effort } from "@/lib/effort"
import { harnessLabels } from "@/lib/teammates"

type Teammate = components["schemas"]["Teammate"]

/** Whether a teammate offers models in chats besides its default. */
export function offersModels(t: Teammate | undefined): boolean {
  return (t?.models?.length ?? 0) > 0
}

/** How a thread on model ("" for the teammate's default) names it. */
export function modelLabel(t: Teammate, model: string): string {
  return model || t.model || "Default model"
}

/** What a thread runs on: one of the teammate's harnesses, "" for its default, and a model of it. */
export type ModelChoice = { harnessId: string; model: string }

/** The teammate's default and what it also runs on, alike; the default's id is "". */
export function runsOn(t: Teammate) {
  return [
    {
      id: "",
      harness: t.harness,
      providerId: t.providerId,
      model: t.model,
      models: t.models ?? [],
    },
    ...(t.harnesses ?? []).map((h) => ({ ...h, models: h.models ?? [] })),
  ]
}

/**
 * Picks a thread's model among the teammate's default and the ones it also offers, grouped by
 * agent when it runs on several, and how long it thinks. "" is the teammate's choice for both; a
 * switch applies from the next message.
 */
export function ModelPicker({
  teammate,
  value,
  onChange,
  harness,
  effort,
  onEffort,
  disabled,
}: {
  teammate: Teammate
  value: ModelChoice
  onChange: (choice: ModelChoice) => void
  /** The agent the thread is on. One its teammate no longer runs waits for another to be picked. */
  harness?: string
  effort: Effort | ""
  onEffort: (effort: Effort | "") => void
  disabled?: boolean
}) {
  const providers = $api.useQuery(
    "get",
    "/api/environments/{env}/providers",
    { params: { path: { env: teammate.environmentId } } },
    { enabled: (teammate.harnesses?.length ?? 0) > 0 }
  ).data
  const all = runsOn(teammate)
  const picked = all.find((g) => g.id === value.harnessId) ?? all[0]
  const on = !harness || picked.harness === harness ? picked : undefined
  const current = on?.models.includes(value.model) ? value.model : ""
  // An account is named where the agent alone doesn't tell the groups apart.
  const nameOf = (g: (typeof all)[number]) =>
    all.filter((x) => x.harness === g.harness).length > 1
      ? `${harnessLabels[g.harness]} · ${providers?.find((p) => p.id === g.providerId)?.name ?? "…"}`
      : harnessLabels[g.harness]
  const label = on ? current || on.model || "Default model" : "Pick a model"
  const agent = all.length > 1 && on ? nameOf(on) : ""
  const thinking = effort || teammate.effort
  return (
    <DropdownMenu modal={false}>
      <DropdownMenuTrigger
        aria-label={`Model: ${label}${agent && ` on ${agent}`}${thinking ? `, thinking ${effortLabels[thinking].toLowerCase()}` : ""}`}
        disabled={disabled}
        className="inline-flex h-6 max-w-48 min-w-0 shrink items-center gap-1 rounded-md px-1.5 text-foreground hover:bg-muted disabled:opacity-50 data-popup-open:bg-muted"
      >
        <span className="truncate font-mono text-caption">{label}</span>
        {on?.id && (
          <span className="max-w-24 shrink-0 truncate text-caption text-muted-foreground">
            {harnessLabels[on.harness]}
          </span>
        )}
        {thinking && (
          <span className="shrink-0 text-caption text-muted-foreground">
            {effortLabels[thinking]}
          </span>
        )}
        <CaretDownIcon className="size-2.5 shrink-0 text-muted-foreground" />
      </DropdownMenuTrigger>
      <DropdownMenuContent side="top" align="start" className="w-64">
        <DropdownMenuGroup>
          <DropdownMenuLabel>Model for this thread</DropdownMenuLabel>
          <DropdownMenuRadioGroup
            value={on ? `${on.id}/${current}` : ""}
            onValueChange={(v: string) => {
              const at = v.indexOf("/")
              onChange({ harnessId: v.slice(0, at), model: v.slice(at + 1) })
            }}
          >
            {all.map((g) => (
              <div key={g.id} role="group" aria-label={nameOf(g)}>
                {all.length > 1 && (
                  <div className="truncate px-2 pt-1.5 pb-0.5 text-caption text-muted-foreground">
                    {nameOf(g)}
                  </div>
                )}
                {["", ...g.models].map((m) => (
                  <DropdownMenuRadioItem
                    key={m || "default"}
                    value={`${g.id}/${m}`}
                    closeOnClick
                  >
                    <span className="min-w-0 flex-1 truncate font-mono">
                      {m || g.model || "Default model"}
                    </span>
                    {m === "" && g.id === "" && <DefaultMark />}
                  </DropdownMenuRadioItem>
                ))}
              </div>
            ))}
          </DropdownMenuRadioGroup>
        </DropdownMenuGroup>
        <DropdownMenuSeparator />
        <DropdownMenuGroup>
          <DropdownMenuLabel>Thinking in this thread</DropdownMenuLabel>
          <DropdownMenuRadioGroup
            value={effort === teammate.effort ? "" : effort}
            onValueChange={(v: Effort | "") => onEffort(v)}
          >
            {!teammate.effort && (
              <DropdownMenuRadioItem value="" closeOnClick>
                <span className="min-w-0 flex-1 truncate">
                  The model&apos;s own
                </span>
                <DefaultMark />
              </DropdownMenuRadioItem>
            )}
            {/* In the levels' order, the teammate's own marked among them. */}
            {(Object.keys(effortLabels) as Effort[]).map((e) => (
              <DropdownMenuRadioItem
                key={e}
                value={e === teammate.effort ? "" : e}
                closeOnClick
              >
                <span className="min-w-0 flex-1 truncate">
                  {effortLabels[e]}
                </span>
                {e === teammate.effort && <DefaultMark />}
              </DropdownMenuRadioItem>
            ))}
          </DropdownMenuRadioGroup>
        </DropdownMenuGroup>
      </DropdownMenuContent>
    </DropdownMenu>
  )
}

function DefaultMark() {
  return <span className="text-caption text-muted-foreground">default</span>
}

/** RunModelField's value for the teammate's default, which the API sends as "". */
const defaultRun = ":default"

/**
 * The model a teammate's check-ins or a task's scheduled runs start on: "" for its default, or
 * one it also offers in chats. It shows only when the teammate offers some, or value is set: a
 * model it no longer offers is kept, marked, and runs on the default.
 */
export function RunModelField({
  id,
  teammate,
  value,
  onChange,
  description,
}: {
  id: string
  teammate: Teammate | undefined
  value: string
  onChange: (model: string) => void
  description?: string
}) {
  if (!teammate || (!offersModels(teammate) && !value)) return null
  const offered = teammate.models ?? []
  const items: Record<string, string> = {
    [defaultRun]: `${modelLabel(teammate, "")} (default)`,
    ...Object.fromEntries(offered.map((m) => [m, m])),
  }
  if (value && value !== teammate.model && !offered.includes(value))
    items[value] = `${value} (no longer offered: runs on the default)`
  return (
    <Field>
      <FieldLabel htmlFor={id}>Model</FieldLabel>
      <Select
        value={value && value !== teammate.model ? value : defaultRun}
        onValueChange={(v) => {
          if (v) onChange(v === defaultRun ? "" : v)
        }}
        items={items}
      >
        <SelectTrigger id={id} className="w-full font-mono">
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          {Object.entries(items).map(([v, label]) => (
            <SelectItem key={v} value={v} className="font-mono">
              {label}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
      {description && <FieldDescription>{description}</FieldDescription>}
    </Field>
  )
}
