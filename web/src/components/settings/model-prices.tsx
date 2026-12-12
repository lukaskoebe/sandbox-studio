import { useState } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import { CurrencyDollarIcon, PlusIcon, TrashIcon } from "@phosphor-icons/react"
import { SectionHeader } from "@/components/section-header"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Spinner } from "@/components/ui/spinner"
import { $api, errorMessage } from "@/lib/api/client"

const pricesPath = "/api/environments/{env}/model-prices" as const

type Row = { model: string; input: string; output: string }

/** A price is US dollars per million tokens: at least 0.01 and at most 1000. */
function validPrice(v: string) {
  const n = Number(v)
  return v.trim() !== "" && Number.isFinite(n) && n >= 0.01 && n <= 1000
}

/**
 * The environment's model prices: what Studio's own model calls cost (memory, the network
 * reviewer, Lead), in US dollars per million tokens. A model listed takes its price instead of
 * Studio's own. With the environment's settings in its repository, saving is a commit of
 * pricing.yaml by you.
 */
export function ModelPrices({ env }: { env: string }) {
  const queryClient = useQueryClient()
  const prices = $api.useQuery("get", pricesPath, {
    params: { path: { env } },
  })
  const [draft, setDraft] = useState<Row[]>()
  const saved: Row[] = (prices.data?.prices ?? []).map((p) => ({
    model: p.model,
    input: String(p.input),
    output: String(p.output),
  }))
  const rows = draft ?? saved
  const save = $api.useMutation("put", pricesPath, {
    onSuccess: () => {
      setDraft(undefined)
      toast.success("Model prices saved")
    },
    onError: (err) =>
      toast.error("Could not save the model prices", {
        description: errorMessage(err),
      }),
    onSettled: () => queryClient.invalidateQueries({ queryKey: ["get"] }),
  })
  const edit = (i: number, part: Partial<Row>) =>
    setDraft(rows.map((r, j) => (j === i ? { ...r, ...part } : r)))
  const models = rows.map((r) => r.model.trim())
  // The providers' models a price applies to; a price for another changes nothing.
  const used = prices.data?.models ?? []
  const invalid = rows.some(
    (r, i) =>
      r.model.trim() === "" ||
      /\s/.test(r.model.trim()) ||
      models.indexOf(r.model.trim()) !== i ||
      !validPrice(r.input) ||
      !validPrice(r.output)
  )
  return (
    <section aria-label="Model prices" className="grid gap-2">
      <SectionHeader
        title="Model prices"
        icon={CurrencyDollarIcon}
        count={saved.length || undefined}
        actions={
          <Button
            size="sm"
            variant="ghost"
            onClick={() =>
              setDraft([...rows, { model: "", input: "", output: "" }])
            }
          >
            <PlusIcon />
            Add a price
          </Button>
        }
      />
      <p className="max-w-2xl text-xs text-muted-foreground">
        What Studio&apos;s own model calls cost (memory, the network reviewer,
        Lead), in US dollars per million tokens. A model listed here takes this
        price instead of Studio&apos;s own, and a model Studio knows no price
        for is capped by calls until it has one. Subscriptions stay capped by
        calls.
        {used.length > 0 && (
          <>
            {" "}
            Your providers&apos; models that take a price:{" "}
            <span className="font-mono">{used.join(", ")}</span>.
          </>
        )}
      </p>
      {prices.isPending ? (
        <Spinner />
      ) : (
        rows.length > 0 && (
          <div className="grid max-w-2xl gap-2">
            <div className="hidden grid-cols-[minmax(0,1fr)_7rem_7rem_2rem] gap-2 text-xs text-muted-foreground sm:grid">
              <span>Model</span>
              <span>Input $ / M</span>
              <span>Output $ / M</span>
            </div>
            {rows.map((r, i) => (
              <div
                key={i}
                className="grid grid-cols-[minmax(0,1fr)_minmax(0,1fr)_2rem] gap-2 sm:grid-cols-[minmax(0,1fr)_7rem_7rem_2rem]"
              >
                <Input
                  aria-label="Model"
                  placeholder="claude-haiku-4-5"
                  className="col-span-3 font-mono sm:col-span-1"
                  value={r.model}
                  onChange={(e) => edit(i, { model: e.target.value })}
                />
                <Input
                  aria-label={`Input price of ${r.model || "the model"}`}
                  inputMode="decimal"
                  placeholder="input $/M"
                  value={r.input}
                  aria-invalid={r.input !== "" && !validPrice(r.input)}
                  onChange={(e) => edit(i, { input: e.target.value })}
                />
                <Input
                  aria-label={`Output price of ${r.model || "the model"}`}
                  inputMode="decimal"
                  placeholder="output $/M"
                  value={r.output}
                  aria-invalid={r.output !== "" && !validPrice(r.output)}
                  onChange={(e) => edit(i, { output: e.target.value })}
                />
                <Button
                  size="icon-sm"
                  variant="ghost"
                  className="self-center"
                  aria-label={`Remove the price of ${r.model || "this model"}`}
                  onClick={() => setDraft(rows.filter((_, j) => j !== i))}
                >
                  <TrashIcon />
                </Button>
                {r.model.trim() !== "" && !used.includes(r.model.trim()) && (
                  <p className="col-span-3 -mt-1 text-xs text-muted-foreground sm:col-span-4">
                    Matches no model of a provider, so it changes nothing.
                  </p>
                )}
              </div>
            ))}
          </div>
        )
      )}
      {draft && (
        <div className="flex flex-wrap gap-2">
          <Button
            size="sm"
            disabled={invalid || save.isPending}
            onClick={() =>
              save.mutate({
                params: { path: { env } },
                body: {
                  prices: rows.map((r) => ({
                    model: r.model.trim(),
                    input: Number(r.input),
                    output: Number(r.output),
                  })),
                },
              })
            }
          >
            {save.isPending && <Spinner />}
            Save prices
          </Button>
          <Button size="sm" variant="ghost" onClick={() => setDraft(undefined)}>
            Discard
          </Button>
        </div>
      )}
    </section>
  )
}
