import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import { Field, FieldDescription, FieldLabel } from "@/components/ui/field"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { $api, errorMessage, type Teammate } from "@/lib/api/client"
import { effortLabels, type Effort } from "@/lib/effort"

/** The select's value for the model's own level, which the API has as "". */
const own = "default"

/** How long a teammate's agents think before they answer; saved as it is picked. */
export function TeammateEffort({
  env,
  teammate,
}: {
  env: string
  teammate: Teammate
}) {
  const queryClient = useQueryClient()
  const set = $api.useMutation(
    "put",
    "/api/environments/{env}/teammates/{id}/effort",
    {
      onSuccess: () =>
        queryClient.invalidateQueries({
          queryKey: ["get", "/api/environments/{env}/teammates"],
        }),
      onError: (err) =>
        toast.error("Could not change the thinking level", {
          description: errorMessage(err),
        }),
    }
  )
  const value = set.isPending ? set.variables.body.effort : teammate.effort
  const id = `teammate-effort-${teammate.id}`
  return (
    <Field>
      <FieldLabel htmlFor={id}>Thinking level</FieldLabel>
      <Select
        value={value || own}
        disabled={set.isPending}
        onValueChange={(v) => {
          if (v)
            set.mutate({
              params: { path: { env, id: teammate.id } },
              body: { effort: v === own ? "" : (v as Effort) },
            })
        }}
        items={{ [own]: "The model's own", ...effortLabels }}
      >
        <SelectTrigger id={id} className="w-full">
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          <SelectItem value={own}>The model&apos;s own</SelectItem>
          {Object.entries(effortLabels).map(([v, label]) => (
            <SelectItem key={v} value={v}>
              {label}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
      <FieldDescription>
        Higher levels think longer before they answer, and use more tokens. A
        model without the level takes the nearest lower one. A thread can have
        its own.
      </FieldDescription>
    </Field>
  )
}
