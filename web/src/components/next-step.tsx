import { useState } from "react"
import { Link } from "@tanstack/react-router"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import { useDecideApproval } from "@/components/approval-decision"
import { textareaClass } from "@/components/memory-dialogs"
import { setListOpen } from "@/components/needs-you"
import { Button } from "@/components/ui/button"
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover"
import { Spinner } from "@/components/ui/spinner"
import {
  $api,
  errorMessage,
  errorStatus,
  type Approval,
  type Teammate,
} from "@/lib/api/client"

/**
 * A next step an agent proposed with `studio next` (docs/teammates.md#on-its-own): Apply starts
 * it as a turn of its chat, Decline takes a note the agent reads there. Nobody waits on it, so
 * it neither notifies nor counts.
 */

type Level = Teammate["onItsOwn"]

/** Applies or declines a step, saying why when Studio refuses. */
function useStepDecision(a: Approval) {
  const decide = useDecideApproval()
  const busy = (action: string) =>
    decide.isPending && decide.variables.body.action === action
  const send = (action: "allow" | "deny", note?: string) =>
    decide
      .mutateAsync({
        params: { path: { env: a.environmentId, id: a.id } },
        body: { action, scope: "environment", note: note || undefined },
      })
      .then(
        () => {
          if (action === "allow")
            toast.success(`Started: ${a.nextStep?.title ?? a.subject}`)
          return true
        },
        (err: unknown) => {
          // Other errors toast in useDecideApproval.
          if (errorStatus(err) === 409)
            toast.error(action === "allow" ? "Not started" : "Not declined", {
              description: errorMessage(err),
            })
          return false
        }
      )
  return { pending: decide.isPending, busy, send }
}

/** The step's two answers, on its row and its card. */
export function NextStepActions({ approval }: { approval: Approval }) {
  const { pending, busy, send } = useStepDecision(approval)
  const [note, setNote] = useState("")
  const [open, setOpen] = useState(false)
  const who = approval.nextStep?.teammateName || "the agent"
  return (
    <>
      <Popover open={open} onOpenChange={setOpen}>
        <PopoverTrigger
          render={<Button variant="outline" size="sm" disabled={pending} />}
        >
          {busy("deny") && <Spinner />}
          Decline…
        </PopoverTrigger>
        <PopoverContent align="end" className="grid w-80 max-w-[90vw] gap-2">
          <span className="text-xs font-medium">Decline the next step</span>
          <textarea
            aria-label={`Note for ${who}`}
            placeholder={`Why, for ${who} (optional)`}
            rows={3}
            maxLength={4000}
            value={note}
            onChange={(e) => setNote(e.target.value)}
            className={textareaClass}
          />
          <span className="text-caption text-muted-foreground">
            With a note, {who} reads it in the chat, which starts a turn.
            Without one, nothing starts.
          </span>
          <Button
            size="sm"
            variant="destructive"
            className="justify-self-end"
            disabled={pending}
            onClick={() =>
              void send("deny", note.trim()).then((ok) => {
                if (ok) setOpen(false)
              })
            }
          >
            Decline
          </Button>
        </PopoverContent>
      </Popover>
      <Button
        size="sm"
        disabled={pending}
        title="Starts it as a turn in its chat"
        onClick={() => void send("allow")}
      >
        {busy("allow") && <Spinner />}
        Apply
      </Button>
    </>
  )
}

/** The step's card: what it would do, in the agent's words, and why it wasn't started. */
export function NextStepDecision({ approval }: { approval: Approval }) {
  const p = approval.nextStep
  if (!p) return null
  return (
    <div className="grid min-w-0 gap-2 text-xs">
      {p.why && <p className="text-muted-foreground">{p.why}</p>}
      {p.brief && (
        <blockquote className="border-l-2 pl-2 [overflow-wrap:anywhere] whitespace-pre-wrap">
          {p.brief}
        </blockquote>
      )}
      <p className="text-muted-foreground">
        Apply starts it as a turn in{" "}
        <Link
          to="/e/$env/chats/$chat"
          params={{ env: approval.environmentId, chat: p.chatId }}
          onClick={() => setListOpen(false)}
          className="underline underline-offset-2 hover:text-foreground"
        >
          “{p.chatTitle || "New chat"}”
        </Link>
        . Nothing runs until then.
      </p>
      <div className="flex flex-wrap justify-end gap-1.5">
        <NextStepActions approval={approval} />
      </div>
    </div>
  )
}

const onItsOwnPath =
  "/api/environments/{env}/teammates/{id}/on-its-own" as const

/** Sets how far a teammate goes without the user, or turns it off. */
export function useOnItsOwn(env: string, teammate: Teammate) {
  const queryClient = useQueryClient()
  const params = { path: { env, id: teammate.id } }
  const refresh = () => {
    for (const path of [
      "/api/environments/{env}/teammates",
      "/api/environments/{env}/teammates/{id}",
      "/api/approvals",
    ])
      void queryClient.invalidateQueries({ queryKey: ["get", path] })
  }
  const onError = (err: unknown) =>
    toast.error("Could not change what it does on its own", {
      description: errorMessage(err),
    })
  const set = $api.useMutation("put", onItsOwnPath, {
    onSuccess: refresh,
    onError,
  })
  const stop = $api.useMutation("delete", onItsOwnPath, {
    onSuccess: () => {
      refresh()
      toast.success(`${teammate.name} starts nothing on its own any more`, {
        description: "Steps that waited are dropped.",
      })
    },
    onError,
  })
  return {
    pending: set.isPending || stop.isPending,
    set,
    params,
    setLevel: (level: Level) =>
      level === ""
        ? stop.mutate({ params })
        : set.mutate({ params, body: { level } }),
    off: () => stop.mutate({ params }),
  }
}
