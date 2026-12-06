import { Field, FieldDescription, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { $api, type Secret } from "@/lib/api/client"
import type { McpField } from "@/lib/mcp"

/** What a secret field's choice of a new value is called in its select. */
export const newValue = "new"

/**
 * The secrets a secret field can take its value from: the environment's own and Studio's,
 * such as a forge's token. A computer's secret would go with the computer, and a browser login
 * or a secret with a kind isn't sent as a header value: those are left out.
 */
export function useFieldSecrets(env: string) {
  const secrets = $api.useQuery("get", "/api/environments/{env}/secrets", {
    params: { path: { env } },
  })
  return (secrets.data ?? [])
    .filter((s) => !s.sandboxId && !s.browserOnly && !s.kind)
    .sort((a, b) => a.name.localeCompare(b.name))
}

/**
 * One field of a server's setup. A secret field takes a new value, which goes into the vault,
 * or one of the environment's secrets; a field with choices is a select.
 */
export function McpFieldInput({
  id,
  field,
  value,
  onValue,
  secretId,
  onSecretId,
  secrets,
  current,
  kept,
}: {
  id: string
  field: McpField
  value: string
  onValue: (v: string) => void
  /** The secret a secret field takes its value from, or newValue for a value typed here. */
  secretId?: string
  onSecretId?: (id: string) => void
  secrets: Secret[]
  /** The secret the field uses now, on a server already set up: empty keeps it. */
  current?: string
  /** Where a secret's value goes, when it isn't only to a remote server. */
  kept?: string
}) {
  const label = (
    <FieldLabel htmlFor={id}>
      <span className="font-mono">{field.name}</span>
      {!field.required && (
        <span className="font-normal text-muted-foreground">(optional)</span>
      )}
    </FieldLabel>
  )
  const description = field.description && (
    <FieldDescription>{field.description}</FieldDescription>
  )
  if (field.secret) {
    const source = secretId ?? newValue
    const items: Record<string, string> = {
      [newValue]: current ? "A new value" : "A value I paste here",
      ...Object.fromEntries(secrets.map((s) => [s.id, s.name])),
    }
    return (
      <Field>
        {label}
        <div className="grid gap-2 sm:grid-cols-[minmax(0,14rem)_minmax(0,1fr)]">
          <Select
            value={source}
            onValueChange={(v) => v && onSecretId?.(v)}
            items={items}
          >
            <SelectTrigger
              aria-label={`Where ${field.name} comes from`}
              className="w-full"
            >
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value={newValue}>{items[newValue]}</SelectItem>
              {secrets.map((s) => (
                <SelectItem key={s.id} value={s.id}>
                  <span className="font-mono">{s.name}</span>
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          {source === newValue && (
            <Input
              id={id}
              type="password"
              className="font-mono"
              autoComplete="off"
              data-1p-ignore
              data-lpignore="true"
              spellCheck={false}
              placeholder={current ? "Leave empty to keep it" : undefined}
              value={value}
              onChange={(e) => onValue(e.target.value)}
            />
          )}
        </div>
        {description}
        <FieldDescription>
          {kept ??
            (source === newValue
              ? "Kept in Studio's vault and sent only to the server. Computers never see it."
              : "Studio sends this secret's value to the server. Computers never see it.")}
        </FieldDescription>
      </Field>
    )
  }
  if (field.choices?.length)
    return (
      <Field>
        {label}
        <Select
          value={value || field.default || ""}
          onValueChange={(v) => onValue(v ?? "")}
          items={Object.fromEntries(field.choices.map((c) => [c, c]))}
        >
          <SelectTrigger id={id} className="w-full">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {field.choices.map((c) => (
              <SelectItem key={c} value={c}>
                {c}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        {description}
      </Field>
    )
  return (
    <Field>
      {label}
      <Input
        id={id}
        type={field.format === "number" ? "number" : "text"}
        autoComplete="off"
        spellCheck={false}
        placeholder={field.default}
        value={value}
        onChange={(e) => onValue(e.target.value)}
      />
      {description}
    </Field>
  )
}
