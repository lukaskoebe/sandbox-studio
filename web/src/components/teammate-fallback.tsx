import { useState } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import { ArrowsLeftRightIcon } from "@phosphor-icons/react"
import { useSavePart } from "@/components/auto-save"
import { ModelInput, knownModels } from "@/components/model-input"
import { SectionHeader } from "@/components/section-header"
import { Button } from "@/components/ui/button"
import { Field, FieldDescription, FieldLabel } from "@/components/ui/field"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { Spinner } from "@/components/ui/spinner"
import {
  $api,
  errorMessage,
  type Provider,
  type Teammate,
} from "@/lib/api/client"
import { useProviderModels } from "@/lib/provider-models"
import { harnessLabels, kindLabels } from "@/lib/teammates"
import { dated } from "@/lib/time"

const none = "none"

function useFallback(env: string, id: string) {
  return $api.useQuery(
    "get",
    "/api/environments/{env}/teammates/{id}/fallback",
    { params: { path: { env, id } } }
  )
}

/** A teammate's fallback, for its settings row: "gpt-6.1-sol", "In use until 15:30", "None". */
export function FallbackSummary({
  env,
  id,
  providers,
}: {
  env: string
  id: string
  providers: Provider[]
}) {
  const f = useFallback(env, id).data
  if (!f) return null
  if (!f.providerId) return "None"
  const p = providers.find((x) => x.id === f.providerId)
  const what = f.model || p?.model || p?.name
  return f.until ? `${what} · in use until ${dated(f.until)}` : what
}

/**
 * The model a teammate's chats go on with while its own AI provider is at a limit or down
 * (docs/teammates.md#fallback): another of the provider's models, or another provider's that
 * runs the same agent. While it is in use, "Use its own model" tries that again at once.
 */
export function TeammateFallback({
  env,
  teammate,
  providers,
}: {
  env: string
  teammate: Teammate
  providers: Provider[]
}) {
  const queryClient = useQueryClient()
  const saved = useFallback(env, teammate.id).data
  const [draft, setDraft] = useState<{ providerId: string; model: string }>()
  const value = draft ?? {
    providerId: saved?.providerId ?? "",
    model: saved?.model ?? "",
  }
  // A chat's session belongs to its agent, so only providers that run the same one can take over.
  const usable = providers.filter(
    (p) =>
      p.harnesses?.includes(teammate.harness) &&
      p.kind !== "claude_terminal" &&
      p.kind !== "claude_subscription"
  )
  const provider = usable.find((p) => p.id === value.providerId)
  const compatible =
    provider?.kind === "openai_compatible" && provider.state === "ready"
  const listed = useProviderModels({
    env,
    baseUrl: compatible ? (provider.baseUrl ?? "") : "",
    providerId: compatible ? provider.id : undefined,
  })
  const model = value.model.trim()
  const same =
    provider?.id === teammate.providerId &&
    (model || provider.model) === (teammate.model || provider.model)
  const valid =
    !provider ||
    (!same && (model !== "" || provider.kind === "openai_compatible"))
  const dirty =
    saved !== undefined &&
    (value.providerId !== saved.providerId ||
      (value.providerId !== "" && model !== saved.model))

  const path = { params: { path: { env, id: teammate.id } } }
  const done = (f: NonNullable<typeof saved>) => {
    queryClient.setQueryData(
      ["get", "/api/environments/{env}/teammates/{id}/fallback", path],
      f
    )
    setDraft(undefined)
  }
  const set = $api.useMutation(
    "put",
    "/api/environments/{env}/teammates/{id}/fallback",
    {
      onSuccess: done,
      onError: (err) =>
        toast.error("Could not change the fallback", {
          description: errorMessage(err),
        }),
    }
  )
  const end = $api.useMutation(
    "delete",
    "/api/environments/{env}/teammates/{id}/fallback/use",
    {
      onSuccess: done,
      onError: (err) =>
        toast.error("Could not switch back", {
          description: errorMessage(err),
        }),
    }
  )
  const body = { providerId: value.providerId, model: provider ? model : "" }
  const inBar = useSavePart("fallback", {
    dirty,
    valid,
    signature: JSON.stringify(body),
    save: () => set.mutateAsync({ ...path, body }),
  })

  return (
    <section className="grid gap-4">
      <SectionHeader title="Fallback" icon={ArrowsLeftRightIcon} area="chat" />
      <p className="text-xs text-muted-foreground">
        When {teammate.name}&apos;s provider reaches its limit or is down, its
        chats go on with this model, and the chat says so. They try its own
        again once the limit resets, or after 10 to 30 minutes. The other
        provider then gets the conversation and is billed for it.
      </p>
      {saved?.until && (
        <div
          role="status"
          className="flex flex-wrap items-center justify-between gap-2 rounded-(--radius) border bg-muted/30 px-3 py-2 text-xs"
        >
          <span>
            In use until {dated(saved.until)}
            {saved.reason && `: ${saved.reason}`}
          </span>
          <Button
            size="sm"
            variant="outline"
            disabled={end.isPending}
            onClick={() => end.mutate(path)}
          >
            {end.isPending && <Spinner />}
            Use its own model
          </Button>
        </div>
      )}
      <form
        className="grid gap-3"
        onSubmit={(e) => {
          e.preventDefault()
          if (dirty && valid && !set.isPending) set.mutate({ ...path, body })
        }}
      >
        <Field>
          <FieldLabel htmlFor={`fallback-provider-${teammate.id}`}>
            Fallback provider
          </FieldLabel>
          <Select
            value={value.providerId || none}
            disabled={!saved}
            onValueChange={(v) =>
              setDraft({ providerId: !v || v === none ? "" : v, model: "" })
            }
            items={{
              [none]: "None",
              ...Object.fromEntries(usable.map((p) => [p.id, p.name])),
            }}
          >
            <SelectTrigger
              id={`fallback-provider-${teammate.id}`}
              className="w-full"
            >
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value={none}>None</SelectItem>
              {usable.map((p) => (
                <SelectItem key={p.id} value={p.id}>
                  {p.name}
                  <span className="text-muted-foreground">
                    {kindLabels[p.kind]}
                  </span>
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          <FieldDescription>
            Providers that run {harnessLabels[teammate.harness]}, so its chats
            go on with the same agent.
          </FieldDescription>
        </Field>
        {provider && (
          <Field data-invalid={same ? true : undefined}>
            <FieldLabel htmlFor={`fallback-model-${teammate.id}`}>
              Fallback model
            </FieldLabel>
            <ModelInput
              id={`fallback-model-${teammate.id}`}
              placeholder={provider.model || "The model's id"}
              suggestions={
                compatible
                  ? listed.models
                  : knownModels(provider.kind, teammate.harness)
              }
              value={value.model}
              onChange={(m) =>
                setDraft({ providerId: value.providerId, model: m })
              }
            />
            {same && (
              <FieldDescription>
                {teammate.name} runs on this model already: choose another.
              </FieldDescription>
            )}
          </Field>
        )}
        {!inBar && (
          <div>
            <Button type="submit" disabled={!dirty || !valid || set.isPending}>
              {set.isPending && <Spinner />}
              Save
            </Button>
          </div>
        )}
      </form>
    </section>
  )
}
