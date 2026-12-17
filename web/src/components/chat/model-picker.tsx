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
import type { components } from "@/lib/api/schema.gen"
import { effortLabels, type Effort } from "@/lib/effort"

type Teammate = components["schemas"]["Teammate"]

/** Whether a teammate offers models in chats besides its default. */
export function offersModels(t: Teammate | undefined): boolean {
  return (t?.models?.length ?? 0) > 0
}

/** How a thread on model ("" for the teammate's default) names it. */
export function modelLabel(t: Teammate, model: string): string {
  return model || t.model || "Default model"
}

/**
 * Picks a thread's model among the teammate's default and the ones it also offers, and how long
 * it thinks. "" is the teammate's choice for both; a switch applies from the next message.
 */
export function ModelPicker({
  teammate,
  value,
  onChange,
  effort,
  onEffort,
  disabled,
}: {
  teammate: Teammate
  value: string
  onChange: (model: string) => void
  effort: Effort | ""
  onEffort: (effort: Effort | "") => void
  disabled?: boolean
}) {
  const current = value && teammate.models?.includes(value) ? value : ""
  const label = modelLabel(teammate, current)
  const thinking = effort || teammate.effort
  return (
    <DropdownMenu modal={false}>
      <DropdownMenuTrigger
        aria-label={`Model: ${label}${thinking ? `, thinking ${effortLabels[thinking].toLowerCase()}` : ""}`}
        disabled={disabled}
        className="inline-flex h-6 max-w-48 min-w-0 shrink items-center gap-1 rounded-md px-1.5 text-foreground hover:bg-muted disabled:opacity-50 data-popup-open:bg-muted"
      >
        <span className="truncate font-mono text-caption">{label}</span>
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
            value={current}
            onValueChange={(v: string) => onChange(v)}
          >
            {["", ...(teammate.models ?? [])].map((m) => (
              <DropdownMenuRadioItem
                key={m || "default"}
                value={m}
                closeOnClick
              >
                <span className="min-w-0 flex-1 truncate font-mono">
                  {modelLabel(teammate, m)}
                </span>
                {m === "" && <DefaultMark />}
              </DropdownMenuRadioItem>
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
