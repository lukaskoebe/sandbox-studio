import {
  useRef,
  useState,
  type ClipboardEvent,
  type KeyboardEvent,
} from "react"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import { EyeIcon, EyeSlashIcon, XIcon } from "@phosphor-icons/react"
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
  Field,
  FieldDescription,
  FieldError,
  FieldLabel,
} from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { Spinner } from "@/components/ui/spinner"
import { useSecretKinds } from "@/components/secret-parts"
import {
  $api,
  errorMessage,
  fetchClient,
  type Sandbox,
  type Secret,
} from "@/lib/api/client"

/** Host patterns are separated by commas, spaces or newlines. */
const separators = /[\s,]+/

function splitHosts(text: string): string[] {
  return text.split(separators).filter(Boolean)
}

function unique(list: string[]): string[] {
  return [...new Set(list)]
}

/** A Go duration such as 1h0m0s as people say it: an hour, 15 minutes. */
function duration(d: string) {
  const m = /^(?:(\d+)h)?(?:(\d+)m)?(?:0s)?$/.exec(d)
  if (!m) return d
  const [, h, min] = m as (string | undefined)[]
  const hours = Number(h ?? 0)
  const minutes = Number(min ?? 0)
  if (hours === 1 && minutes === 0) return "an hour"
  if (minutes === 0) return `${hours} hours`
  if (hours === 0) return `${minutes} minutes`
  return d
}

/** What a scope means for the sandboxes that see the secret. */
function scopeHelp(scope: string, teammates: number) {
  if (scope === "environment")
    return "Every computer sees it, unless a narrower secret has the same name."
  if (scope === "teammates")
    return teammates === 0
      ? "Pick the teammates whose computers see it."
      : `Every computer ${teammates > 1 ? "these teammates own" : "this teammate owns"} sees it, unless a narrower secret has the same name.`
  return "Only this computer sees it."
}

/**
 * The scope the form starts with: "environment", "teammates" with the teammates picked, or a
 * sandbox ID.
 */
function startingScope(secret?: Secret, initial?: string) {
  if (secret?.sandboxId) return { scope: secret.sandboxId, picked: [] }
  if (secret?.teammateIds?.length)
    return { scope: "teammates", picked: secret.teammateIds }
  if (secret) return { scope: "environment", picked: [] }
  if (initial?.startsWith("teammate:"))
    return {
      scope: "teammates",
      picked: initial.slice("teammate:".length).split(",").filter(Boolean),
    }
  return { scope: initial ?? "environment", picked: [] as string[] }
}

const sameSet = (a: string[], b: string[]) =>
  a.length === b.length && a.every((x) => b.includes(x))

export function SecretDialog({
  env,
  secret,
  scope,
  sandboxes,
  open,
  onOpenChange,
}: {
  env: string
  /** The secret to edit; absent for a new one. */
  secret?: Secret
  /**
   * The scope a new secret starts with: "environment", a sandbox ID, or "teammate:" and
   * teammate IDs, separated by commas. Absent means the environment.
   */
  scope?: string
  sandboxes: Sandbox[]
  open: boolean
  onOpenChange: (open: boolean) => void
}) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-xl lg:max-w-2xl">
        {/* The form, including a typed value, exists only while the dialog is open. */}
        <SecretForm
          key={secret?.id ?? `new:${scope ?? ""}`}
          env={env}
          secret={secret}
          initialScope={scope}
          sandboxes={sandboxes}
          onDone={() => onOpenChange(false)}
        />
      </DialogContent>
    </Dialog>
  )
}

function SecretForm({
  env,
  secret,
  initialScope,
  sandboxes,
  onDone,
}: {
  env: string
  secret?: Secret
  initialScope?: string
  sandboxes: Sandbox[]
  onDone: () => void
}) {
  const queryClient = useQueryClient()
  const hostInput = useRef<HTMLInputElement>(null)
  const [name, setName] = useState(secret?.name ?? "")
  const [start] = useState(() => startingScope(secret, initialScope))
  // "environment", "teammates", or a sandbox ID.
  const [scope, setScope] = useState(start.scope)
  // The teammates of the teammates scope.
  const [picked, setPicked] = useState<string[]>(start.picked)
  const teammates = $api.useQuery("get", "/api/environments/{env}/teammates", {
    params: { path: { env } },
  })
  const teammateList = teammates.data ?? []
  const scopeLabels: Record<string, string> = {
    environment: "Environment",
    teammates: "Teammates",
    ...Object.fromEntries(sandboxes.map((sb) => [sb.id, sb.name])),
  }
  const kinds = useSecretKinds().data ?? []
  // "" is a plain secret, swapped in for its placeholder; a kind's name is issued credentials.
  const [kindName, setKindName] = useState(secret?.kind ?? "")
  const kind = kinds.find((k) => k.name === kindName)
  const [fields, setFields] = useState<Record<string, string>>(
    secret?.fields ?? {}
  )
  const secretField = kind?.fields?.find((f) => f.secret)
  const otherFields = kind?.fields?.filter((f) => !f.secret) ?? []
  const kindLabels: Record<string, string> = {
    "": "Value",
    ...Object.fromEntries(kinds.map((k) => [k.name, k.title])),
  }
  const [value, setValue] = useState("")
  const [showValue, setShowValue] = useState(false)
  const [hosts, setHosts] = useState<string[]>(secret?.hosts ?? [])
  const [draft, setDraft] = useState("")
  const [note, setNote] = useState(secret?.note ?? "")
  const [serverError, setServerError] = useState<string>()
  const [saving, setSaving] = useState(false)

  // A host still being typed counts as entered when saving. A kind's secret is for its hosts.
  const allHosts = kind
    ? (kind.hosts ?? [])
    : unique([...hosts, ...splitHosts(draft)])
  const canSave =
    name.trim() !== "" &&
    allHosts.length > 0 &&
    (scope !== "teammates" || picked.length > 0) &&
    (secret !== undefined || value !== "") &&
    otherFields.every((f) => f.optional || (fields[f.name] ?? "").trim())
  const kindFields = kind
    ? Object.fromEntries(
        otherFields.map((f) => [f.name, (fields[f.name] ?? "").trim()])
      )
    : undefined

  const addHosts = (words: string[]) =>
    setHosts((prev) => unique([...prev, ...words]))

  const onHostChange = (text: string) => {
    // The text after the last separator is still being typed.
    const parts = text.split(separators)
    const typing = parts.pop() ?? ""
    if (parts.length) addHosts(parts.filter(Boolean))
    setDraft(typing)
  }
  const confirmDraft = () => {
    if (draft.trim()) addHosts(splitHosts(draft))
    setDraft("")
  }
  const onHostKey = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.key === "Enter") {
      // Enter confirms the host; it must not submit the form.
      e.preventDefault()
      confirmDraft()
    } else if (e.key === "Backspace" && draft === "" && hosts.length > 0) {
      setHosts((prev) => prev.slice(0, -1))
    }
  }
  const onHostPaste = (e: ClipboardEvent<HTMLInputElement>) => {
    const text = e.clipboardData.getData("text")
    // A single host pastes like any text; a list is split into hosts.
    if (!separators.test(text.trim())) return
    e.preventDefault()
    addHosts(splitHosts(`${draft} ${text}`))
    setDraft("")
  }

  const save = async () => {
    if (!canSave || saving) return
    setSaving(true)
    setServerError(undefined)
    try {
      const sandboxId =
        scope === "environment" || scope === "teammates" ? undefined : scope
      const teammateIds = scope === "teammates" ? picked : undefined
      const moved =
        scope !== start.scope ||
        (scope === "teammates" && !sameSet(picked, start.picked))
      // Sent directly rather than through a mutation: a mutation cache would keep the value after the dialog closes.
      const result = secret
        ? await fetchClient.PUT("/api/environments/{env}/secrets/{id}", {
            params: { path: { env, id: secret.id } },
            body: {
              hosts: allHosts,
              note: note.trim(),
              value: value || undefined,
              fields: kindFields,
              name: name !== secret.name ? name : undefined,
              ...(moved && {
                scope: sandboxId
                  ? ("sandbox" as const)
                  : teammateIds
                    ? ("teammates" as const)
                    : ("environment" as const),
                sandboxId,
                teammateIds,
              }),
            },
          })
        : await fetchClient.POST("/api/environments/{env}/secrets", {
            params: { path: { env } },
            body: {
              name,
              value,
              hosts: allHosts,
              sandboxId,
              teammateIds,
              note: note.trim() || undefined,
              kind: kind?.name,
              fields: kindFields,
            },
          })
      if (!result.error) {
        queryClient.invalidateQueries({
          queryKey: ["get", "/api/environments/{env}/secrets"],
        })
        onDone()
        return
      }
      if (result.response.status === 409 || result.response.status === 422) {
        setServerError(errorMessage(result.error))
      } else {
        toast.error("Could not save the secret", {
          description: errorMessage(result.error),
        })
      }
    } catch (err) {
      toast.error("Could not save the secret", {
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
      <DialogHeader>
        <DialogTitle>{secret ? "Edit secret" : "Add secret"}</DialogTitle>
        <DialogDescription>
          {kind
            ? kind.description
            : "Computers only see the placeholder. Studio sends the real value over HTTPS to these hosts."}
        </DialogDescription>
      </DialogHeader>
      {(kinds.length > 0 || secret?.kind) && (
        <Field>
          <FieldLabel htmlFor="secret-kind">Kind</FieldLabel>
          {secret ? (
            <Input
              id="secret-kind"
              value={kindLabels[kindName] ?? kindName}
              readOnly
            />
          ) : (
            <Select
              value={kindName}
              onValueChange={(v) => setKindName(v ?? "")}
              items={kindLabels}
            >
              <SelectTrigger id="secret-kind" className="w-full">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="">Value</SelectItem>
                {kinds.map((k) => (
                  <SelectItem key={k.name} value={k.name}>
                    {k.title}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          )}
          <FieldDescription>
            {kind
              ? `Computers get credentials made from it, for ${duration(kind.lifetime)} at a time, through their tools' own helpers, and no placeholder.`
              : "Computers get a placeholder that Studio swaps for the value. Pick a kind for keys that tools sign with, such as AWS's."}
          </FieldDescription>
        </Field>
      )}
      <Field>
        <FieldLabel htmlFor="secret-name">Name</FieldLabel>
        <Input
          id="secret-name"
          className="font-mono"
          autoFocus={!secret}
          autoComplete="off"
          autoCapitalize="characters"
          spellCheck={false}
          value={name}
          onChange={(e) => setName(e.target.value.toUpperCase())}
        />
        {/* A long name breaks anywhere: unbroken, it would widen the form past a phone's screen. */}
        <FieldDescription className="wrap-anywhere">
          {secret && name !== secret.name
            ? `Computers see ${name || "the new name"} in programs started after you save; ones running keep ${secret.name}.`
            : kind
              ? "Letters, digits and _; e.g. AWS_PROD"
              : "Letters, digits and _; e.g. OPENAI_API_KEY"}
        </FieldDescription>
      </Field>
      {otherFields.map((f) => (
        <Field key={f.name}>
          <FieldLabel htmlFor={`secret-field-${f.name}`}>{f.title}</FieldLabel>
          <Input
            id={`secret-field-${f.name}`}
            className="font-mono"
            autoComplete="off"
            spellCheck={false}
            placeholder={f.optional ? "Optional" : undefined}
            value={fields[f.name] ?? ""}
            onChange={(e) =>
              setFields((prev) => ({ ...prev, [f.name]: e.target.value }))
            }
          />
          {f.hint && <FieldDescription>{f.hint}</FieldDescription>}
        </Field>
      ))}
      <Field>
        <FieldLabel htmlFor="secret-value">
          {secretField?.title ?? "Value"}
        </FieldLabel>
        <div className="relative">
          <Input
            id="secret-value"
            type={showValue ? "text" : "password"}
            className="pr-8 font-mono"
            autoComplete="off"
            autoFocus={secret !== undefined}
            data-1p-ignore
            data-lpignore="true"
            spellCheck={false}
            placeholder={
              secret ? "Leave empty to keep the current value" : undefined
            }
            value={value}
            onChange={(e) => setValue(e.target.value)}
          />
          <Button
            type="button"
            variant="ghost"
            size="icon-xs"
            className="absolute top-1/2 right-1 -translate-y-1/2"
            aria-label={showValue ? "Hide value" : "Show value"}
            onClick={() => setShowValue(!showValue)}
          >
            {showValue ? <EyeSlashIcon /> : <EyeIcon />}
          </Button>
        </div>
        <FieldDescription>
          Sealed on arrival and never shown again.
        </FieldDescription>
      </Field>
      {!kind && (
        <Field>
          <FieldLabel htmlFor="secret-hosts">Hosts</FieldLabel>
          <div
            className="flex min-h-7 flex-wrap items-center gap-1 rounded-md border border-input bg-input/20 px-1 py-0.5 focus-within:border-ring focus-within:ring-2 focus-within:ring-ring/30 dark:bg-input/30"
            onClick={() => hostInput.current?.focus()}
          >
            {hosts.map((host) => (
              <Badge
                key={host}
                variant="secondary"
                className="gap-0.5 pr-0.5 font-mono"
              >
                {host}
                <button
                  type="button"
                  aria-label={`Remove ${host}`}
                  className="rounded-sm p-0.5 hover:bg-foreground/10"
                  onClick={() =>
                    setHosts((prev) => prev.filter((h) => h !== host))
                  }
                >
                  <XIcon className="size-2.5" />
                </button>
              </Badge>
            ))}
            <input
              id="secret-hosts"
              ref={hostInput}
              value={draft}
              autoComplete="off"
              autoCapitalize="none"
              spellCheck={false}
              placeholder={hosts.length ? undefined : "Add a host"}
              className="h-6 min-w-32 flex-1 bg-transparent px-1 font-mono text-xs outline-none placeholder:text-muted-foreground"
              onChange={(e) => onHostChange(e.target.value)}
              onKeyDown={onHostKey}
              onPaste={onHostPaste}
              onBlur={confirmDraft}
            />
          </div>
          <FieldDescription>
            e.g. api.openai.com or *.example.com
          </FieldDescription>
        </Field>
      )}
      <Field>
        <FieldLabel htmlFor="secret-scope">Scope</FieldLabel>
        <Select
          value={scope}
          onValueChange={(v) => setScope(v ?? "environment")}
          items={scopeLabels}
        >
          <SelectTrigger id="secret-scope" className="w-full">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="environment">Environment</SelectItem>
            {teammateList.length > 0 && (
              <SelectItem value="teammates">Teammates</SelectItem>
            )}
            {sandboxes.map((sb) => (
              <SelectItem key={sb.id} value={sb.id}>
                {sb.name}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        {scope === "teammates" && (
          <div
            role="group"
            aria-label="Teammates who see it"
            className="flex flex-wrap gap-x-4 gap-y-2 rounded-md border border-input px-2.5 py-2"
          >
            {teammateList.map((p) => (
              <label
                key={p.id}
                className="flex cursor-pointer items-center gap-1.5 text-xs"
              >
                <Checkbox
                  checked={picked.includes(p.id)}
                  onCheckedChange={(on) =>
                    setPicked((prev) =>
                      on ? [...prev, p.id] : prev.filter((id) => id !== p.id)
                    )
                  }
                />
                {p.name}
              </label>
            ))}
          </div>
        )}
        <FieldDescription>{scopeHelp(scope, picked.length)}</FieldDescription>
      </Field>
      <Field>
        <FieldLabel htmlFor="secret-note">Note</FieldLabel>
        <Input
          id="secret-note"
          autoComplete="off"
          maxLength={500}
          placeholder="Optional"
          value={note}
          onChange={(e) => setNote(e.target.value)}
        />
      </Field>
      {serverError && <FieldError>{serverError}</FieldError>}
      <DialogFooter>
        <Button type="submit" disabled={!canSave || saving}>
          {saving && <Spinner />}
          {secret ? "Save" : "Add secret"}
        </Button>
      </DialogFooter>
    </form>
  )
}
