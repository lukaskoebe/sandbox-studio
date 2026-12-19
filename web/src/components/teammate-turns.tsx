import { useState } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import { HourglassMediumIcon } from "@phosphor-icons/react"
import { useSavePart } from "@/components/auto-save"
import { turnsWords } from "@/components/schedule-proposal"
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
import { $api, errorMessage, type Teammate } from "@/lib/api/client"
import { plural } from "@/lib/approval-kinds"
import { dated } from "@/lib/time"

/** The most turns a day a budget may give, as the server checks it. */
const maxPerDay = 1000

/** A teammate's turn budget, for its settings row: "48 a day", "No limit". */
export function TurnsSummary({ env, id }: { env: string; id: string }) {
  const turns = useTurns(env, id)
  if (!turns.data) return null
  const u = turns.data
  const day =
    u.perDay === 0
      ? `No limit · ${plural(u.used, "turn")} today`
      : `${u.perDay} a day · ${u.used} used today`
  return u.subscription && u.weekShare > 0
    ? `${day} · ${u.weekShare}% of the week`
    : day
}

function useTurns(env: string, id: string) {
  return $api.useQuery("get", "/api/environments/{env}/teammates/{id}/turns", {
    params: { path: { env, id } },
  })
}

/**
 * A teammate's turns of the day: how many turns its agent may start without you, from
 * schedules, reminders, watches, jobs and its own background work, and today's
 * (docs/teammates.md#turns-of-the-day). Past them a card on Home asks for more.
 */
export function TeammateTurns({
  env,
  teammate,
}: {
  env: string
  teammate: Teammate
}) {
  const queryClient = useQueryClient()
  const turns = useTurns(env, teammate.id)
  const saved = turns.data?.perDay
  const [draft, setDraft] = useState<string | undefined>(undefined)
  const text = draft ?? (saved === undefined ? "" : String(saved))
  const n = Number(text)
  const valid =
    text.trim() !== "" && Number.isInteger(n) && n >= 0 && n <= maxPerDay
  const [shareDraft, setShareDraft] = useState<string>()
  const savedShare = turns.data?.weekShare
  const shareText = shareDraft ?? (savedShare ? String(savedShare) : "")
  const share = Number(shareText)
  const shareValid = Number.isInteger(share) && share >= 0 && share <= 100
  const path = { params: { path: { env, id: teammate.id } } }
  const set = $api.useMutation(
    "put",
    "/api/environments/{env}/teammates/{id}/turns",
    {
      onSuccess: (u) => {
        queryClient.setQueryData(
          ["get", "/api/environments/{env}/teammates/{id}/turns", path],
          u
        )
        void queryClient.invalidateQueries({
          queryKey: ["get", "/api/environments/{env}/teammates/{id}/turns"],
        })
        setDraft(undefined)
        setShareDraft(undefined)
      },
      onError: (err) =>
        toast.error("Could not change the turn budget", {
          description: errorMessage(err),
        }),
    }
  )
  const changed =
    saved !== undefined &&
    ((draft !== undefined && n !== saved) ||
      (shareDraft !== undefined && share !== savedShare))
  const dirty = changed && valid && shareValid
  const body = { perDay: n, weekShare: share }
  const inBar = useSavePart("turns", {
    dirty: changed,
    valid: valid && shareValid,
    signature: `${text}/${shareText}`,
    save: () => set.mutateAsync({ ...path, body }),
  })
  const u = turns.data
  const what = u ? turnsWords(u.kinds) : ""

  return (
    <section className="grid gap-4">
      <SectionHeader
        title="Turns of the day"
        icon={HourglassMediumIcon}
        area="chat"
      />
      <p className="text-xs text-muted-foreground">
        The turns {teammate.name}&apos;s agent may start in a day without you:
        runs of scheduled tasks, reminders it set, watch news, job messages,
        next steps it set itself and turns its agent starts by itself. Past
        them, a card on Home asks you for more; until you answer, they wait.
        Your messages, Run now and check-ins don&apos;t count.
      </p>
      <form
        className="grid gap-3"
        onSubmit={(e) => {
          e.preventDefault()
          if (dirty && !set.isPending) set.mutate({ ...path, body })
        }}
      >
        <Field data-invalid={!valid && text !== "" ? true : undefined}>
          <FieldLabel htmlFor={`turns-${teammate.id}`}>Turns a day</FieldLabel>
          <Input
            id={`turns-${teammate.id}`}
            type="number"
            min={0}
            max={maxPerDay}
            className="w-32"
            disabled={saved === undefined}
            value={text}
            onChange={(e) => setDraft(e.target.value)}
          />
          {!valid && text !== "" && (
            <FieldError>A whole number from 0 to {maxPerDay}.</FieldError>
          )}
          <FieldDescription>0 for no limit. 48 by default.</FieldDescription>
        </Field>
        {u && (
          <p className="text-xs text-muted-foreground" aria-label="Today">
            Today: {plural(u.used, "turn")}
            {u.perDay > 0 && ` of ${u.perDay + u.extra}`}
            {what && ` (${what})`}
            {u.extra > 0 && `, with ${u.extra} more you allowed`}.
            {u.card && " A card on Home asks you for more."}
            {u.refused && " You said not today: none start until tomorrow."}
          </p>
        )}
        {u?.subscription && (
          <>
            <Field data-invalid={!shareValid ? true : undefined}>
              <FieldLabel htmlFor={`week-share-${teammate.id}`}>
                Share of the subscription&apos;s week, in percent
              </FieldLabel>
              <Input
                id={`week-share-${teammate.id}`}
                type="number"
                min={0}
                max={100}
                placeholder="No limit"
                className="w-32"
                value={shareText}
                onChange={(e) => setShareDraft(e.target.value)}
              />
              {!shareValid && (
                <FieldError>A whole number from 0 to 100.</FieldError>
              )}
              <FieldDescription>
                Once {teammate.name} has used about this much of the weekly
                allowance, it starts no more turns without you until the week
                ends. Your own messages still go.
              </FieldDescription>
            </Field>
            <p className="text-xs text-muted-foreground" aria-label="This week">
              {u.week
                ? `This week: about ${Math.round(u.week.used)}% used by ${teammate.name}, ${Math.round(u.week.all)}% by everyone on the subscription. Ends ${dated(u.week.resetsAt)}.`
                : "This week: not known until the subscription answers its next message."}
            </p>
          </>
        )}
        {!inBar && (
          <div>
            <Button type="submit" disabled={!dirty || set.isPending}>
              {set.isPending && <Spinner />}
              Save
            </Button>
          </div>
        )}
      </form>
    </section>
  )
}
