import { useState } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { BrainIcon, FileTextIcon } from "@phosphor-icons/react"
import { toast } from "sonner"
import { Notice } from "@/components/notice"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Spinner } from "@/components/ui/spinner"
import { $api, errorMessage } from "@/lib/api/client"
import type { components } from "@/lib/api/schema.gen"
import { ago } from "@/lib/time"

type Warning = components["schemas"]["RemovalWarning"]

const count = (n: number, one: string, many: string) =>
  `${n} ${n === 1 ? one : many}`

/** "12 facts and 2 pages". */
function counts(removed: NonNullable<Warning["removed"]>) {
  const pages = removed.filter((r) => r.kind === "page").length
  const facts = removed.length - pages
  return [
    ...(facts ? [count(facts, "fact", "facts")] : []),
    ...(pages ? [count(pages, "page", "pages")] : []),
  ].join(" and ")
}

/**
 * The warning about each teammate that removed much of its memory (docs/memory.md, "Many
 * memories removed"), on Home and, for one teammate, over its memory: what is gone, with a way
 * to bring it back. It stays until answered.
 */
export function MemoryRemovals({
  env,
  teammate,
}: {
  env: string
  teammate?: string
}) {
  const warnings = $api.useQuery(
    "get",
    "/api/environments/{env}/memory/removals",
    { params: { path: { env } } },
    { refetchInterval: 30000 }
  )
  const teammates = $api.useQuery("get", "/api/environments/{env}/teammates", {
    params: { path: { env } },
  })
  return (
    <>
      {(warnings.data ?? [])
        .filter((w) => !teammate || w.teammateId === teammate)
        .map((w) => (
          <Removed
            key={w.teammateId}
            env={env}
            warning={w}
            name={
              teammates.data?.find((t) => t.id === w.teammateId)?.name ??
              "A teammate"
            }
          />
        ))}
    </>
  )
}

function Removed({
  env,
  warning: w,
  name,
}: {
  env: string
  warning: Warning
  name: string
}) {
  const [open, setOpen] = useState(false)
  const queryClient = useQueryClient()
  const removed = w.removed ?? []
  const answer = $api.useMutation(
    "post",
    "/api/environments/{env}/memory/removals/{teammate}",
    {
      onSuccess: (_, { body }) => {
        if (body.action === "restore")
          toast.success(
            body.ids?.length === 1
              ? "It's back in memory"
              : `${name} has its memories back`
          )
        if (body.ids?.length === removed.length) setOpen(false)
      },
      // Whatever came back shows in every list of memory.
      onSettled: () =>
        void queryClient.invalidateQueries({
          predicate: ({ queryKey: [, path] }) =>
            typeof path === "string" &&
            path.startsWith("/api/environments/{env}/memory"),
        }),
      onError: (err) =>
        toast.error("Could not change its memory", {
          description: errorMessage(err),
        }),
    }
  )
  const act = (action: "restore" | "keep", ids = removed.map((r) => r.id)) =>
    answer.mutate({
      params: { path: { env, teammate: w.teammateId } },
      body: { action, ids },
    })
  const doing = answer.isPending ? answer.variables.body : undefined
  const all = doing && doing.ids?.length === removed.length
  return (
    <Notice
      aria-label={`${name} removed memories`}
      data-testid="memory-removals"
      tone="waiting"
      icon={<BrainIcon />}
      actions={
        <Button size="sm" onClick={() => setOpen(true)}>
          Review
        </Button>
      }
    >
      <b className="font-medium">{name}</b> removed {counts(removed)} from its
      memory{" "}
      <span className="text-muted-foreground">
        {ago(removed[0].at)}.{" "}
        {w.left === 0 ? "Nothing is" : count(w.left, "is", "are")} left.
      </span>
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent
          bare
          className="flex max-h-[min(40rem,90dvh)] flex-col gap-4 p-4 sm:max-w-lg"
        >
          <DialogHeader>
            <DialogTitle>What {name} removed</DialogTitle>
            <DialogDescription>
              {counts(removed)}, gone from its memory. A page comes back with
              its facts and its history.
            </DialogDescription>
          </DialogHeader>
          <ul
            aria-label="Removed memories"
            className="min-h-0 flex-1 divide-y overflow-y-auto rounded-md border text-xs"
          >
            {removed.map((r) => (
              <li key={r.id} className="flex items-start gap-2 px-2.5 py-1.5">
                {r.kind === "page" && (
                  <FileTextIcon
                    aria-label="Page"
                    className="mt-0.5 size-3.5 shrink-0 text-muted-foreground"
                  />
                )}
                <span className="min-w-0 flex-1 leading-relaxed wrap-anywhere">
                  {r.title}
                  {r.kind === "page" && (
                    <span className="block font-mono text-caption text-muted-foreground">
                      {r.item}
                    </span>
                  )}
                </span>
                <Button
                  size="xs"
                  variant="ghost"
                  disabled={answer.isPending}
                  aria-label={`Bring back ${r.title}`}
                  onClick={() => act("restore", [r.id])}
                >
                  {doing && !all && doing.ids?.[0] === r.id && <Spinner />}
                  Bring back
                </Button>
              </li>
            ))}
          </ul>
          <DialogFooter>
            <Button
              variant="outline"
              disabled={answer.isPending}
              onClick={() => act("keep")}
            >
              {all && doing.action === "keep" && <Spinner />}
              Leave them removed
            </Button>
            <Button disabled={answer.isPending} onClick={() => act("restore")}>
              {all && doing.action === "restore" && <Spinner />}
              Bring all back
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </Notice>
  )
}
