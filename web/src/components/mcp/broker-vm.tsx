import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import { CpuIcon } from "@phosphor-icons/react"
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
import { refreshMcp } from "@/components/mcp/tools"
import { $api, errorMessage } from "@/lib/api/client"
import type { McpServer } from "@/lib/mcp"
import { dated } from "@/lib/time"

/** The choices of Stop when idle for, in minutes: 0 is the default, 10; -1 never. */
const stopChoices: [number, string][] = [
  [2, "2 minutes"],
  [0, "10 minutes"],
  [30, "30 minutes"],
  [60, "1 hour"],
  [-1, "Never"],
]

function stopLabel(minutes: number): string {
  const choice = stopChoices.find(([m]) => m === minutes)
  if (choice) return choice[1]
  if (minutes % 60 === 0) return `${minutes / 60} hours`
  return `${minutes} minutes`
}

const heldLabels = {
  keep: "Not while a companion set to Keep running runs: it holds the VM up.",
  install: "Not while the install runs.",
  terminal: "Not while a companion's terminal is open.",
} as const

/**
 * A local server's VM: whether it runs, when it stops, how long it may sit idle, and Stop now.
 * It starts at the first call that needs it.
 */
export function BrokerVmSection({
  env,
  server: m,
}: {
  env: string
  server: McpServer
}) {
  const queryClient = useQueryClient()
  const save = $api.useMutation("patch", "/api/environments/{env}/mcp/{id}", {
    onSettled: () => refreshMcp(queryClient),
    onError: (err) =>
      toast.error(`Could not change ${m.title}`, {
        description: errorMessage(err),
      }),
  })
  const stop = $api.useMutation(
    "post",
    "/api/environments/{env}/mcp/{id}/stop",
    {
      onSettled: () => refreshMcp(queryClient),
      onSuccess: () => toast.success(`${m.title}'s VM stopped`),
      onError: (err) =>
        toast.error(`Could not stop ${m.title}'s VM`, {
          description: errorMessage(err),
        }),
    }
  )
  const b = m.broker
  if (!b) return null
  const minutes =
    save.isPending && save.variables.body.stopIdleMinutes !== undefined
      ? save.variables.body.stopIdleMinutes
      : m.stopIdleMinutes
  const choices = stopChoices.some(([v]) => v === minutes)
    ? stopChoices
    : [...stopChoices, [minutes, stopLabel(minutes)] as [number, string]]
  const items = Object.fromEntries(choices.map(([v, l]) => [String(v), l]))
  const running = b.state === "running"
  const stops = !running
    ? "At the next call that needs it."
    : b.heldBy
      ? heldLabels[b.heldBy]
      : minutes === -1
        ? "Never: it keeps running until Studio stops."
        : b.stopsAt
          ? `At ${dated(b.stopsAt)}, unless a call comes first.`
          : `After ${stopLabel(minutes)} without a call.`
  return (
    <section aria-label="VM" className="grid gap-2">
      <SectionHeader
        title="VM"
        icon={CpuIcon}
        actions={
          running && (
            <Button
              size="sm"
              variant="outline"
              disabled={stop.isPending || b.heldBy === "keep"}
              title={
                b.heldBy === "keep"
                  ? "A companion set to Keep running holds the VM up"
                  : "Stop the VM and its processes now: the next call starts it again"
              }
              onClick={() =>
                stop.mutate({ params: { path: { env, id: m.id } } })
              }
            >
              {stop.isPending && <Spinner />}
              Stop now
            </Button>
          )
        }
      />
      <div className="grid min-w-0 gap-3 rounded-(--radius) border bg-card px-4 py-3 text-xs">
        <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-1.5">
          <dt className="text-muted-foreground">State</dt>
          <dd>
            {running
              ? b.processes > 0
                ? `Running, with ${b.processes === 1 ? "1 process" : `${b.processes} processes`} for computers`
                : "Running"
              : "Stopped"}
          </dd>
          <dt className="text-muted-foreground">
            {running ? "Stops" : "Starts"}
          </dt>
          <dd>{stops}</dd>
        </dl>
        <Field>
          <FieldLabel htmlFor={`${m.id}-stop-idle`}>
            Stop when idle for
          </FieldLabel>
          <Select
            value={String(minutes)}
            items={items}
            onValueChange={(v) => {
              if (v === null || Number(v) === minutes) return
              save.mutate({
                params: { path: { env, id: m.id } },
                body: { stopIdleMinutes: Number(v) },
              })
            }}
          >
            <SelectTrigger
              id={`${m.id}-stop-idle`}
              className="w-full sm:w-56"
              disabled={save.isPending}
            >
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {choices.map(([v, l]) => (
                <SelectItem key={v} value={String(v)}>
                  {l}
                  {v === 0 && " (default)"}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          <FieldDescription>
            The server runs in a VM of its own, which starts at the first call
            that needs it. Idle is no call, no install and no companion terminal
            open. A shorter time frees the host's memory sooner; a longer one
            spares the next call the VM's start, a few seconds.
          </FieldDescription>
        </Field>
      </div>
    </section>
  )
}
