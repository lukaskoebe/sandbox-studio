import { useId, useState } from "react"
import { FastForwardIcon } from "@phosphor-icons/react"
import { useSavePart } from "@/components/auto-save"
import { useOnItsOwn } from "@/components/next-step"
import { SectionHeader } from "@/components/section-header"
import { Button } from "@/components/ui/button"
import {
  Field,
  FieldDescription,
  FieldError,
  FieldLabel,
} from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Spinner } from "@/components/ui/spinner"
import { $api, type Teammate } from "@/lib/api/client"
import { plural } from "@/lib/approval-kinds"

/** The most own turns a day, as the server checks it. */
const maxOwnTurns = 100

type Level = Teammate["onItsOwn"]

/** What happens at each level, in the words the settings and the teammate's page share. */
const levels: { value: Level; label: string; text: string }[] = [
  {
    value: "",
    label: "Off",
    text: "It starts nothing itself. It can still say in its answer what it would do next.",
  },
  {
    value: "suggests",
    label: "Suggests",
    text: "It may propose the next step of a chat, one at a time. The step waits on Home, marked Proposed, without a notification. Nothing runs until you apply it.",
  },
  {
    value: "acts",
    label: "Acts",
    text: "Its next step starts by itself once the turn before it ended. While it works without you, what you haven't allowed yet is refused at once instead of waiting; Home shows what was refused, and you can allow it there.",
  },
]

export function ownLevelLabel(level: Level) {
  return levels.find((l) => l.value === level)?.label ?? "Off"
}

/** How many steps of its own a teammate started today. */
export function useOwnTurnsUsed(env: string, id: string, enabled = true) {
  const turns = $api.useQuery(
    "get",
    "/api/environments/{env}/teammates/{id}/turns",
    { params: { path: { env, id } } },
    { enabled }
  )
  return turns.data?.kinds.next ?? 0
}

/** The settings row's value: "Off", "Suggests", "Acts · 2 of 6 own turns today". */
export function OnItsOwnSummary({
  env,
  teammate,
}: {
  env: string
  teammate: Teammate
}) {
  const acts = teammate.onItsOwn === "acts"
  const used = useOwnTurnsUsed(env, teammate.id, acts)
  if (!acts) return <>{ownLevelLabel(teammate.onItsOwn)}</>
  return (
    <>
      Acts · {used} of {plural(teammate.ownTurns, "own turn")} today
    </>
  )
}

/**
 * How far a teammate goes without you (docs/teammates.md#on-its-own): off, suggests or acts, and
 * at acts how many turns of its own it starts in a day.
 */
export function TeammateOnItsOwn({
  env,
  teammate,
}: {
  env: string
  teammate: Teammate
}) {
  const name = useId()
  const { pending, set, params, setLevel } = useOnItsOwn(env, teammate)
  const acts = teammate.onItsOwn === "acts"
  const used = useOwnTurnsUsed(env, teammate.id, acts)
  const [draft, setDraft] = useState<string>()
  const text = draft ?? String(teammate.ownTurns)
  const n = Number(text)
  const valid =
    text.trim() !== "" && Number.isInteger(n) && n >= 1 && n <= maxOwnTurns
  const changed = draft !== undefined && n !== teammate.ownTurns
  const save = () =>
    set
      .mutateAsync({ params, body: { turns: n } })
      .then(() => setDraft(undefined))
  const inBar = useSavePart("own-turns", {
    dirty: changed,
    valid,
    signature: text,
    save,
  })
  return (
    <section className="grid gap-4">
      <SectionHeader title="On its own" icon={FastForwardIcon} area="chat" />
      <p className="text-xs text-muted-foreground">
        What {teammate.name} does when a turn ends and it knows what it would do
        next. It never allows itself anything: your rules, reviews and proposals
        stay as they are, and {teammate.name} can&apos;t change this setting
        without you.
      </p>
      <fieldset disabled={pending} className="min-w-0">
        <legend className="sr-only">On its own</legend>
        <div className="divide-y overflow-hidden rounded-(--radius) border bg-card">
          {levels.map((l) => (
            <label
              key={l.value}
              className="grid cursor-pointer grid-cols-[auto_minmax(0,1fr)] gap-x-2 gap-y-1 px-3 py-2.5 text-xs/relaxed transition-colors hover:bg-muted/40 has-checked:bg-primary/5 has-checked:shadow-[inset_2px_0_0_var(--color-primary)] has-focus-visible:outline-2 has-focus-visible:-outline-offset-2 has-focus-visible:outline-ring has-disabled:cursor-default"
            >
              <input
                type="radio"
                name={name}
                value={l.value}
                checked={teammate.onItsOwn === l.value}
                onChange={() => setLevel(l.value)}
                aria-labelledby={`${name}-${l.value}`}
                aria-describedby={`${name}-${l.value}-text`}
                className="mt-[0.1875rem] size-3.5 shrink-0 appearance-none rounded-full border border-input bg-card outline-none checked:border-primary checked:bg-primary checked:shadow-[inset_0_0_0_3px_var(--color-card)] disabled:opacity-50"
              />
              <span
                id={`${name}-${l.value}`}
                className="text-title font-semibold"
              >
                {l.label}
              </span>
              <span
                id={`${name}-${l.value}-text`}
                className="col-start-2 text-muted-foreground"
              >
                {l.text}
              </span>
            </label>
          ))}
        </div>
      </fieldset>
      {acts && (
        <form
          className="grid gap-3"
          onSubmit={(e) => {
            e.preventDefault()
            if (changed && valid && !pending) void save().catch(() => undefined)
          }}
        >
          <Field data-invalid={!valid && text !== "" ? true : undefined}>
            <FieldLabel htmlFor={`own-turns-${teammate.id}`}>
              Own turns a day
            </FieldLabel>
            <Input
              id={`own-turns-${teammate.id}`}
              type="number"
              min={1}
              max={maxOwnTurns}
              className="w-32"
              value={text}
              onChange={(e) => setDraft(e.target.value)}
            />
            {!valid && text !== "" && (
              <FieldError>A whole number from 1 to {maxOwnTurns}.</FieldError>
            )}
            <FieldDescription>
              6 by default. They also count toward its turns of the day. Past
              them, or when a step repeats the one before, it is proposed to you
              instead.
            </FieldDescription>
          </Field>
          <p
            className="text-xs text-muted-foreground"
            aria-label="Own turns today"
          >
            Today: {used} of {plural(teammate.ownTurns, "own turn")}.
          </p>
          {!inBar && (
            <div>
              <Button type="submit" disabled={!changed || !valid || pending}>
                {set.isPending && <Spinner />}
                Save
              </Button>
            </div>
          )}
        </form>
      )}
    </section>
  )
}

/**
 * The line on the teammate's page while it isn't off: what it does on its own, and the click
 * that ends it.
 */
export function OnItsOwnLine({
  env,
  teammate,
}: {
  env: string
  teammate: Teammate
}) {
  const { pending, off } = useOnItsOwn(env, teammate)
  const acts = teammate.onItsOwn === "acts"
  const used = useOwnTurnsUsed(env, teammate.id, acts)
  if (!teammate.onItsOwn) return null
  return (
    <div
      role="group"
      aria-label={`${teammate.name} on its own`}
      className="flex min-w-0 items-center gap-2 rounded-(--radius) border px-3 py-1.5 text-xs"
    >
      <FastForwardIcon
        weight="bold"
        className="size-3.5 shrink-0 text-muted-foreground"
        aria-hidden
      />
      <span className="min-w-0 flex-1">
        {acts
          ? `Starts its next steps itself: ${used} of ${plural(teammate.ownTurns, "own turn")} today`
          : "Proposes its next steps to you"}
      </span>
      <Button
        size="xs"
        variant="outline"
        disabled={pending}
        title="It starts and proposes nothing more; steps that wait are dropped"
        onClick={off}
      >
        {pending && <Spinner />}
        Turn off
      </Button>
    </div>
  )
}
