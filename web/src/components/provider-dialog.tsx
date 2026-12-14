import { useState } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import { EyeIcon, EyeSlashIcon } from "@phosphor-icons/react"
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
  Field,
  FieldContent,
  FieldDescription,
  FieldError,
  FieldLabel,
} from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { ModelInput } from "@/components/model-input"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { Spinner } from "@/components/ui/spinner"
import { HostCodexAccount, type HostOffer } from "@/components/host-logins"
import { ProviderLogin } from "@/components/provider-login"
import { StepCount } from "@/components/step-count"
import { TerminalOnlyNote } from "@/components/terminal-only"
import {
  errorMessage,
  fetchClient,
  type Provider,
  type ProviderKind,
} from "@/lib/api/client"
import {
  endpointPlace,
  useProviderModels,
  type EndpointPlace,
} from "@/lib/provider-models"
import {
  isSubscription,
  isTerminalOnly,
  kindLabels,
  providerKinds,
} from "@/lib/teammates"
import { cn } from "@/lib/utils"

// What each kind asks for, so an API key and a subscription sign-in don't look alike.
const kindHints: Record<ProviderKind, string> = {
  anthropic_api:
    "Pay per use with a key from console.anthropic.com. Paste the key below; there is no sign-in.",
  openai_api:
    "Pay per use with a key from platform.openai.com. Paste the key below; there is no sign-in.",
  openai_compatible:
    "Any server that speaks the OpenAI API, with its URL and model, and a key if it takes one: a hosted service, or one on this machine or the local network.",
  claude_subscription:
    "A Claude plan whose sign-in Studio holds. New providers sign in on the computer instead.",
  claude_terminal: "Use your Claude Pro, Max or Team plan.",
  chatgpt_subscription:
    "Use your ChatGPT Plus or Pro plan. You sign in with your ChatGPT account in the browser; there is no key to paste.",
}

// A teammate's first step offers the kinds as cards, subscriptions first, each in a line.
const stepKinds: { kind: ProviderKind; name: string; hint: string }[] = [
  {
    kind: "claude_terminal",
    name: "Claude",
    hint: "Runs Claude Code in the computer's terminal; you sign in there. Terminal only.",
  },
  {
    kind: "anthropic_api",
    name: "Anthropic",
    hint: "Pay per use, with a key from console.anthropic.com.",
  },
  {
    kind: "chatgpt_subscription",
    name: "ChatGPT",
    hint: "Sign in with your ChatGPT account. No key needed.",
  },
  {
    kind: "openai_api",
    name: "OpenAI",
    hint: "Pay per use, with a key from platform.openai.com.",
  },
  {
    kind: "openai_compatible",
    name: "Local model",
    hint: "Any server that speaks the OpenAI API, here or hosted.",
  },
]

// The base URL's hint, by where its server is.
const endpointHints: Record<EndpointPlace | "unknown", string> = {
  unknown:
    "https:// for a hosted service; http:// for a server on this machine, such as http://localhost:11434/v1, or on the local network.",
  public: "A hosted service. The key is only sent there.",
  computer:
    "A server on this machine. Saving opens its port to this environment's computers; each connection still asks for approval until a rule allows it.",
  network:
    "A server on the local network. Saving adds it to the environment's local network list; each connection still asks for approval until a rule allows it.",
}

export function ProviderDialog({
  env,
  provider,
  offer,
  open,
  onOpenChange,
}: {
  env: string
  /** The provider to edit; absent for a new one. */
  provider?: Provider
  /** The kind and name a new provider starts with, from a login on this computer. */
  offer?: HostOffer
  open: boolean
  onOpenChange: (open: boolean) => void
}) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-xl lg:max-w-2xl">
        {/* The form, including a typed key, exists only while the dialog is open. */}
        <ProviderForm
          key={provider?.id ?? offer?.kind ?? "new"}
          env={env}
          provider={provider}
          offer={offer}
          onDone={() => onOpenChange(false)}
        />
      </DialogContent>
    </Dialog>
  )
}

/**
 * Adds or edits a provider. As `step`, it is the first step of adding a teammate to an
 * environment without one: the kinds as cards, the name taken from the kind, and Next where
 * Add provider would be.
 */
export function ProviderForm({
  env,
  provider,
  offer,
  step,
  onDone,
}: {
  env: string
  provider?: Provider
  offer?: HostOffer
  step?: {
    count: string
    onAdded: (provider: Provider) => void
    onCancel: () => void
  }
  onDone: () => void
}) {
  const queryClient = useQueryClient()
  const [typedName, setName] = useState(provider?.name ?? offer?.name ?? "")
  const [kind, setKind] = useState<ProviderKind>(
    provider?.kind ??
      offer?.kind ??
      (step ? "claude_terminal" : "anthropic_api")
  )
  const name = step
    ? (stepKinds.find((k) => k.kind === kind)?.name ?? kindLabels[kind])
    : typedName
  const [apiKey, setApiKey] = useState("")
  const [removeKey, setRemoveKey] = useState(false)
  const [showKey, setShowKey] = useState(false)
  const [baseUrl, setBaseUrl] = useState(provider?.baseUrl ?? "")
  const [model, setModel] = useState(provider?.model ?? "")
  const [images, setImages] = useState(provider?.images ?? false)
  const [contextWindow, setContextWindow] = useState(
    provider?.contextWindow ? String(provider.contextWindow) : ""
  )
  const [serverError, setServerError] = useState<string>()
  const [saving, setSaving] = useState(false)
  // A subscription added in this dialog: its sign-in follows the creation, in the same dialog.
  const [added, setAdded] = useState<Provider>()
  const current = provider ?? added

  const subscription = isSubscription(kind)
  // Signs in inside the computer: nothing to type, nothing for Studio to keep.
  const terminal = isTerminalOnly(kind)
  const compatible = kind === "openai_compatible"
  // A provider that was imported without its key needs one before it can be used.
  const keyMissing = provider?.state === "key_required"
  const place = compatible ? endpointPlace(baseUrl) : undefined
  // A key would cross the local network in plain http://, so a server there takes none.
  const keyless = place === "network"
  const hasKey = !!provider?.secretId
  const dropKey = compatible && hasKey && (removeKey || keyless)
  // The endpoint's models, as suggestions. A saved provider's stored key only lists at its own URL.
  const suggestions = useProviderModels({
    env,
    baseUrl: compatible ? baseUrl : "",
    apiKey: keyless ? undefined : apiKey,
    providerId:
      provider && baseUrl.trim() === provider.baseUrl ? provider.id : undefined,
  })
  // The window typed, else the one the endpoint lists for the model, else unknown (0).
  const listedContext = suggestions.contexts[model.trim()]
  const typedContext = Number.parseInt(contextWindow, 10)
  const context =
    typedContext > 0
      ? Math.min(typedContext, 100_000_000)
      : (listedContext ?? 0)
  const canSave = provider
    ? !subscription && (!keyMissing || apiKey !== "")
    : name.trim() !== "" &&
      (subscription || terminal || compatible || apiKey !== "") &&
      (!compatible || (baseUrl.trim() !== "" && model.trim() !== ""))

  const save = async () => {
    if (!canSave || saving) return
    setSaving(true)
    setServerError(undefined)
    try {
      // Sent directly rather than through a mutation: a mutation cache would keep the key after the dialog closes.
      const result = provider
        ? await fetchClient.PUT("/api/environments/{env}/providers/{id}", {
            params: { path: { env, id: provider.id } },
            body: {
              apiKey: (!keyless && !dropKey && apiKey) || undefined,
              removeKey: dropKey || undefined,
              baseUrl: compatible ? baseUrl.trim() : undefined,
              model: compatible ? model.trim() : undefined,
              images: compatible ? images : undefined,
              contextWindow: compatible ? context : undefined,
            },
          })
        : await fetchClient.POST("/api/environments/{env}/providers", {
            params: { path: { env } },
            body: {
              name: name.trim(),
              kind,
              apiKey:
                subscription || terminal || keyless
                  ? undefined
                  : apiKey || undefined,
              baseUrl: compatible ? baseUrl.trim() : undefined,
              model: compatible ? model.trim() : undefined,
              images: compatible ? images : undefined,
              contextWindow: compatible && context ? context : undefined,
            },
          })
      if (!result.error) {
        queryClient.invalidateQueries({
          queryKey: ["get", "/api/environments/{env}/providers"],
        })
        queryClient.invalidateQueries({
          queryKey: ["get", "/api/environments/{env}/secrets"],
        })
        queryClient.invalidateQueries({ queryKey: ["get", "/api/setup"] })
        if (!provider && subscription) {
          // A subscription has no key to type: its sign-in is the next step.
          setAdded(result.data)
          return
        }
        if (step && !provider) step.onAdded(result.data)
        else onDone()
        return
      }
      if (result.response.status === 409 || result.response.status === 422) {
        setServerError(errorMessage(result.error))
      } else {
        toast.error("Could not save the provider", {
          description: errorMessage(result.error),
        })
      }
    } catch (err) {
      toast.error("Could not save the provider", {
        description: errorMessage(err),
      })
    } finally {
      setSaving(false)
    }
  }

  return (
    <form
      className="contents"
      onSubmit={(e) => {
        e.preventDefault()
        save()
      }}
    >
      {step ? (
        <DialogHeader>
          <DialogTitle>
            Add a teammate
            <StepCount>{step.count}</StepCount>
          </DialogTitle>
          <DialogDescription>
            First, which AI runs it? Studio keeps an API key for every teammate
            in this environment; a Claude subscription signs in on each computer
            instead.
          </DialogDescription>
        </DialogHeader>
      ) : (
        <DialogHeader>
          <DialogTitle>
            {provider && subscription
              ? `Sign in to ${provider.name}`
              : provider
                ? "Edit provider"
                : "Add provider"}
          </DialogTitle>
          <DialogDescription>
            {terminal
              ? "How teammates reach a model. A Claude subscription signs in on each computer, and Studio keeps nothing for it."
              : "How teammates reach a model. API keys and subscription logins are stored as secrets, so computers only ever see a placeholder."}
          </DialogDescription>
        </DialogHeader>
      )}
      {step && !current && (
        <div
          role="radiogroup"
          aria-label="Which AI runs it"
          className="grid gap-1.5"
        >
          {stepKinds.map((k) => (
            <label
              key={k.kind}
              className="grid cursor-pointer gap-0.5 rounded-(--radius) border px-3 py-2 text-xs has-checked:border-primary has-checked:bg-primary/5 has-focus-visible:ring-2 has-focus-visible:ring-ring/30"
            >
              <input
                type="radio"
                name="provider-kind"
                className="sr-only"
                checked={kind === k.kind}
                onChange={() => {
                  setKind(k.kind)
                  setServerError(undefined)
                }}
              />
              <span className="font-medium">{kindLabels[k.kind]}</span>
              <span className="text-muted-foreground">{k.hint}</span>
            </label>
          ))}
        </div>
      )}
      <div
        className={cn(
          "grid items-start gap-4 sm:grid-cols-2",
          step && "hidden"
        )}
      >
        <Field>
          <FieldLabel htmlFor="provider-name">Name</FieldLabel>
          <Input
            id="provider-name"
            autoFocus={!provider}
            autoComplete="off"
            maxLength={64}
            readOnly={!!current}
            placeholder="Anthropic"
            value={name}
            onChange={(e) => setName(e.target.value)}
          />
          {current && (
            <FieldDescription>The name and kind can't change.</FieldDescription>
          )}
        </Field>
        <Field>
          <FieldLabel htmlFor="provider-kind">Kind</FieldLabel>
          <Select
            value={kind}
            disabled={!!current}
            onValueChange={(v) => {
              const next = providerKinds.find((k) => k === v)
              if (next) {
                setKind(next)
                setServerError(undefined)
              }
            }}
            items={kindLabels}
          >
            <SelectTrigger id="provider-kind" className="w-full">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {providerKinds.map((k) => (
                <SelectItem key={k} value={k}>
                  {kindLabels[k]}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          {!current && <FieldDescription>{kindHints[kind]}</FieldDescription>}
        </Field>
      </div>
      {terminal ? (
        <TerminalOnlyNote />
      ) : subscription ? (
        current ? (
          <ProviderLogin env={env} provider={current} />
        ) : (
          <>
            {kind === "chatgpt_subscription" && <HostCodexAccount />}
            <p className="rounded-md bg-muted px-3 py-2 text-xs/relaxed text-muted-foreground">
              Add the provider, then sign in with your subscription in your
              browser. Nothing to paste yet.
            </p>
          </>
        )
      ) : (
        <>
          {compatible && (
            <div className="grid items-start gap-4 sm:grid-cols-2">
              <Field>
                <FieldLabel htmlFor="provider-url">Base URL</FieldLabel>
                <Input
                  id="provider-url"
                  className="font-mono"
                  autoComplete="off"
                  spellCheck={false}
                  maxLength={2048}
                  placeholder="https://llm.example.com/v1"
                  value={baseUrl}
                  onChange={(e) => setBaseUrl(e.target.value)}
                />
                <FieldDescription>
                  {endpointHints[place ?? "unknown"]}
                </FieldDescription>
              </Field>
              <Field>
                <FieldLabel htmlFor="provider-model">Model</FieldLabel>
                <ModelInput
                  id="provider-model"
                  placeholder="qwen3-coder"
                  suggestions={suggestions.models}
                  value={model}
                  onChange={setModel}
                />
                <ModelSuggestions {...suggestions} />
              </Field>
            </div>
          )}
          {compatible && (
            <Field orientation="horizontal">
              <Checkbox
                id="provider-images"
                checked={images}
                onCheckedChange={setImages}
              />
              <FieldContent>
                <FieldLabel htmlFor="provider-images">
                  The model can see images
                </FieldLabel>
                <FieldDescription>
                  Screenshots, such as those of browser notes, then go to the
                  model. Many local models read text only: leave it off for
                  them, and notes go as text alone.
                </FieldDescription>
              </FieldContent>
            </Field>
          )}
          {compatible && (
            <div className="grid items-start gap-4 sm:grid-cols-2">
              <Field>
                <FieldLabel htmlFor="provider-context">
                  Context window
                </FieldLabel>
                <Input
                  id="provider-context"
                  className="font-mono"
                  type="number"
                  inputMode="numeric"
                  min={0}
                  max={100_000_000}
                  step={1024}
                  autoComplete="off"
                  placeholder={
                    listedContext ? String(listedContext) : "Unknown"
                  }
                  value={contextWindow}
                  onChange={(e) => setContextWindow(e.target.value)}
                />
                <FieldDescription>
                  {listedContext && !(typedContext > 0)
                    ? `${listedContext.toLocaleString()} tokens, as the endpoint lists for this model. `
                    : "In tokens. "}
                  The agent compacts a long chat, and shows how full it is, only
                  when it knows the window.
                </FieldDescription>
              </Field>
            </div>
          )}
          {keyless ? (
            <p className="rounded-md bg-muted px-3 py-2 text-xs/relaxed text-muted-foreground">
              No key: a server on the local network is reached over plain
              http://, which would carry it across the network
              {hasKey && ", so saving removes the stored key"}. Serve it over
              https:// on a public name to use a key.
            </p>
          ) : (
            <Field>
              <FieldLabel htmlFor="provider-key">
                {compatible ? "API key (optional)" : "API key"}
              </FieldLabel>
              <div className="relative">
                <Input
                  id="provider-key"
                  type={showKey ? "text" : "password"}
                  className="pr-8 font-mono"
                  autoComplete="off"
                  autoFocus={!!provider}
                  data-1p-ignore
                  data-lpignore="true"
                  spellCheck={false}
                  disabled={dropKey}
                  placeholder={
                    keyMissing
                      ? "Paste the API key"
                      : provider && hasKey
                        ? "Leave empty to keep the current key"
                        : compatible
                          ? "Leave empty if the server takes none"
                          : undefined
                  }
                  value={dropKey ? "" : apiKey}
                  onChange={(e) => setApiKey(e.target.value)}
                />
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-xs"
                  className="absolute top-1/2 right-1 -translate-y-1/2"
                  aria-label={showKey ? "Hide key" : "Show key"}
                  onClick={() => setShowKey(!showKey)}
                >
                  {showKey ? <EyeSlashIcon /> : <EyeIcon />}
                </Button>
              </div>
              <FieldDescription>
                Sealed on arrival and never shown again.
              </FieldDescription>
              {compatible && hasKey && (
                <Field orientation="horizontal">
                  <Checkbox
                    id="provider-remove-key"
                    checked={removeKey}
                    onCheckedChange={setRemoveKey}
                  />
                  <FieldLabel htmlFor="provider-remove-key">
                    Remove the stored key; the server takes none
                  </FieldLabel>
                </Field>
              )}
            </Field>
          )}
        </>
      )}
      {serverError && <FieldError>{serverError}</FieldError>}
      <DialogFooter>
        {step && (
          <Button type="button" variant="outline" onClick={step.onCancel}>
            Cancel
          </Button>
        )}
        {subscription && current ? (
          <Button
            type="button"
            onClick={() => (step ? step.onAdded(current) : onDone())}
          >
            {step ? "Next" : "Done"}
          </Button>
        ) : (
          <Button type="submit" disabled={!canSave || saving}>
            {saving && <Spinner />}
            {step ? "Next" : provider ? "Save" : "Add provider"}
          </Button>
        )}
      </DialogFooter>
    </form>
  )
}

/**
 * A line saying where the models an endpoint lists stand, under a model input that suggests
 * them. Any other model can still be typed.
 */
export function ModelSuggestions({
  models,
  error,
  loading,
}: {
  models: string[]
  error?: string
  loading: boolean
}) {
  return (
    <>
      {loading ? (
        <FieldDescription>Asking the endpoint for its models…</FieldDescription>
      ) : error ? (
        <FieldDescription>Could not list the models: {error}</FieldDescription>
      ) : models.length > 0 ? (
        <FieldDescription>
          {models.length === 1
            ? "The endpoint lists 1 model"
            : `The endpoint lists ${models.length} models`}
          ; pick one or type another.
        </FieldDescription>
      ) : null}
    </>
  )
}
