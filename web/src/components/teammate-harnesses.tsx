import { PlusIcon, XIcon } from "@phosphor-icons/react"
import { ModelInput, knownModels } from "@/components/model-input"
import { ModelsInput } from "@/components/models-input"
import { Button } from "@/components/ui/button"
import {
  Field,
  FieldDescription,
  FieldLabel,
  FieldTitle,
} from "@/components/ui/field"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import type { Harness, Provider } from "@/lib/api/client"
import { useProviderModels } from "@/lib/provider-models"
import { harnessLabels, isSubscription, isTerminalOnly } from "@/lib/teammates"

/** Something a teammate also runs on, as its form edits it; id is absent until it is saved. */
export type HarnessDraft = {
  id?: string
  harness: Harness
  providerId: string
  model: string
  models: string[]
}

/** The most a teammate runs on besides its default, as the API takes them. */
const maxHarnesses = 8

/** Whether a provider needs a model named, having no default of its own. */
export function modelNeeded(p: Provider | undefined) {
  return (
    p !== undefined &&
    !isSubscription(p.kind) &&
    !isTerminalOnly(p.kind) &&
    p.kind !== "openai_compatible"
  )
}

/** Whether each entry can be saved: its provider is there, runs its agent and has a model. */
export function harnessesValid(list: HarnessDraft[], providers: Provider[]) {
  return list.every((h) => {
    const p = providers.find((x) => x.id === h.providerId)
    return (
      p?.harnesses?.includes(h.harness) &&
      (!modelNeeded(p) || h.model.trim() !== "")
    )
  })
}

/** What an agent on a provider is called, "Codex · Work". */
const named = (harness: Harness, provider: Provider | undefined) =>
  `${harnessLabels[harness]} · ${provider?.name ?? "a provider that is gone"}`

const keyOf = (h: { harness: Harness; providerId: string }) =>
  `${h.harness}/${h.providerId}`

/**
 * What a teammate also runs on besides its default (docs/teammates.md#also-runs-on): agents, each
 * with a provider and models, which a chat picks in its composer.
 */
export function AlsoRunsOn({
  env,
  providers,
  own,
  value,
  onChange,
}: {
  env: string
  providers: Provider[]
  /** The teammate's default, which isn't offered again. */
  own: { harness?: Harness; providerId: string }
  value: HarnessDraft[]
  onChange: (list: HarnessDraft[]) => void
}) {
  // Every agent on every provider that can run chats.
  const all = providers
    .filter((p) => !isTerminalOnly(p.kind))
    .flatMap((p) =>
      (p.harnesses ?? []).map((harness) => ({ harness, providerId: p.id }))
    )
  const taken = new Set(value.map(keyOf))
  if (own.harness)
    taken.add(keyOf({ harness: own.harness, providerId: own.providerId }))
  const free = all.filter((c) => !taken.has(keyOf(c)))
  // Another agent than those it has is likelier wanted than one more account.
  const next =
    free.find(
      (c) =>
        c.harness !== own.harness && !value.some((h) => h.harness === c.harness)
    ) ?? free.at(0)
  const set = (i: number, h: HarnessDraft) =>
    onChange(value.map((x, j) => (j === i ? h : x)))
  return (
    <Field>
      <FieldTitle>Also runs on</FieldTitle>
      {value.length > 0 && (
        <ul aria-label="Also runs on" className="grid min-w-0 gap-2">
          {value.map((h, i) => (
            <Entry
              key={i}
              id={`teammate-harness-${i}`}
              env={env}
              providers={providers}
              value={h}
              choices={[h, ...free]}
              onChange={(v) => set(i, v)}
              onRemove={() => onChange(value.filter((_, j) => j !== i))}
            />
          ))}
        </ul>
      )}
      {next && value.length < maxHarnesses && (
        <div>
          <Button
            type="button"
            size="sm"
            variant="outline"
            onClick={() =>
              onChange([...value, { ...next, model: "", models: [] }])
            }
          >
            <PlusIcon />
            Add another agent
          </Button>
        </div>
      )}
      <FieldDescription>
        {next || value.length > 0
          ? "A chat picks one of these in its composer. The terminal, check-ins, scheduled tasks and other teammates' questions use the agent above."
          : "Add another provider under Settings to let chats pick another agent."}
      </FieldDescription>
    </Field>
  )
}

function Entry({
  id,
  env,
  providers,
  value,
  choices,
  onChange,
  onRemove,
}: {
  id: string
  env: string
  providers: Provider[]
  value: HarnessDraft
  choices: { harness: Harness; providerId: string }[]
  onChange: (h: HarnessDraft) => void
  onRemove: () => void
}) {
  const find = (p: string) => providers.find((x) => x.id === p)
  const provider = find(value.providerId)
  const compatible =
    provider?.kind === "openai_compatible" && provider.state === "ready"
  const listed = useProviderModels({
    env,
    baseUrl: compatible ? (provider.baseUrl ?? "") : "",
    providerId: compatible ? provider.id : undefined,
  })
  const suggestions = compatible
    ? listed.models
    : knownModels(provider?.kind, value.harness)
  const name = named(value.harness, provider)
  const missing = modelNeeded(provider) && value.model.trim() === ""
  return (
    <li
      aria-label={name}
      className="grid min-w-0 gap-2 rounded-(--radius) border p-2"
    >
      <div className="flex min-w-0 items-center gap-1">
        <Select
          value={keyOf(value)}
          onValueChange={(v) => {
            const c = choices.find((x) => keyOf(x) === v)
            if (!c || v === keyOf(value)) return
            // Another provider has other models.
            const same = c.providerId === value.providerId
            onChange({
              ...value,
              harness: c.harness,
              providerId: c.providerId,
              model: same ? value.model : "",
              models: same ? value.models : [],
            })
          }}
          items={Object.fromEntries(
            choices.map((c) => [keyOf(c), named(c.harness, find(c.providerId))])
          )}
        >
          <SelectTrigger
            aria-label="Agent and provider"
            className="min-w-0 flex-1"
          >
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {choices.map((c) => (
              <SelectItem key={keyOf(c)} value={keyOf(c)}>
                {named(c.harness, find(c.providerId))}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        <Button
          type="button"
          size="icon-sm"
          variant="ghost"
          aria-label={`Remove ${name}`}
          onClick={onRemove}
        >
          <XIcon />
        </Button>
      </div>
      <Field data-invalid={missing || undefined}>
        <FieldLabel htmlFor={`${id}-model`}>Model</FieldLabel>
        <ModelInput
          id={`${id}-model`}
          aria-invalid={missing}
          placeholder={
            provider?.model ||
            (modelNeeded(provider)
              ? (suggestions[0] ?? "The model's id")
              : "The subscription's default")
          }
          suggestions={suggestions}
          value={value.model}
          onChange={(model) => onChange({ ...value, model })}
        />
        {missing && (
          <FieldDescription>
            {provider?.name} needs a model before this is saved.
          </FieldDescription>
        )}
      </Field>
      <Field>
        <FieldLabel htmlFor={`${id}-offered`}>Also offered in chats</FieldLabel>
        <ModelsInput
          id={`${id}-offered`}
          value={value.models}
          onChange={(models) => onChange({ ...value, models })}
          exclude={value.model.trim()}
          suggestions={suggestions}
        />
      </Field>
    </li>
  )
}
