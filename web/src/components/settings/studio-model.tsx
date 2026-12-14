import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import { CpuIcon } from "@phosphor-icons/react"
import { SectionHeader } from "@/components/section-header"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { $api, errorMessage, type Provider } from "@/lib/api/client"
import { isTerminalOnly, kindLabels } from "@/lib/teammates"

const studioModelPath = "/api/environments/{env}/studio-model" as const

/** Whether Studio's own model is set, for the places that need it, such as memory's learning. */
export function useStudioModel(env: string) {
  return $api.useQuery("get", studioModelPath, { params: { path: { env } } })
}

/**
 * Settings → AI providers → Studio's own model: the provider whose small model does Studio's own
 * work (memory's learning and tidying, the Assisted reviewer, the Lead's day summary, MCP tools'
 * sentences). Automatic takes the oldest teammate's, as before; Off turns that work off. A Claude
 * subscription that signs in on its computer can't be it: Studio can't call it.
 */
export function StudioModelSetting({
  env,
  providers,
}: {
  env: string
  providers: Provider[]
}) {
  const queryClient = useQueryClient()
  const current = useStudioModel(env)
  const save = $api.useMutation("put", studioModelPath, {
    onError: (err) =>
      toast.error("Could not choose Studio's own model", {
        description: errorMessage(err),
      }),
    onSettled: () => queryClient.invalidateQueries({ queryKey: ["get"] }),
  })
  const callable = providers.filter((p) => !isTerminalOnly(p.kind))
  const choices: Record<string, string> = {
    auto: "Automatic",
    off: "Off",
    ...Object.fromEntries(
      callable.map((p) => [p.id, `${p.name} · ${kindLabels[p.kind]}`])
    ),
  }
  const choice = current.data?.choice ?? "auto"
  const using = current.data?.using
  return (
    <section
      id="studio-model"
      aria-label="Studio's own model"
      className="grid max-w-2xl scroll-mt-4 gap-2"
    >
      <SectionHeader title="Studio's own model" icon={CpuIcon} />
      <p className="text-xs/relaxed text-muted-foreground">
        A small model for Studio&apos;s own work: memory&apos;s learning and
        tidying, the Assisted network reviewer, the Lead&apos;s day summary and
        MCP tools&apos; sentences. A Claude subscription can&apos;t be it: it
        signs in on the computer, where Studio can&apos;t call it.
      </p>
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5">
        <Select
          value={choice in choices ? choice : "auto"}
          disabled={!current.data || save.isPending}
          onValueChange={(v) => {
            if (typeof v === "string")
              save.mutate({ params: { path: { env } }, body: { choice: v } })
          }}
          items={choices}
        >
          <SelectTrigger
            aria-label="Studio's own model"
            className="w-full sm:w-72"
          >
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {Object.entries(choices).map(([value, label]) => (
              <SelectItem key={value} value={value}>
                {label}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        <span className="text-xs text-muted-foreground">
          {using
            ? `Uses ${using.model} on ${using.providerName}.`
            : choice === "off"
              ? "Off: memory recalls but doesn't learn, and Assisted asks like Guarded."
              : "None yet: no teammate's provider has a small model. Choose a provider to use one."}
        </span>
      </div>
    </section>
  )
}
