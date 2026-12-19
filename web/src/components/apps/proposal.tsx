import { useState } from "react"
import { Link } from "@tanstack/react-router"
import { toast } from "sonner"
import { useDecideApproval } from "@/components/approval-decision"
import { AppChangeView } from "@/components/apps/parts"
import { textareaClass } from "@/components/memory-dialogs"
import { ProposalFoot } from "@/components/proposal"
import { Button } from "@/components/ui/button"
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover"
import { Spinner } from "@/components/ui/spinner"
import { errorMessage, errorStatus, type Approval } from "@/lib/api/client"

/**
 * Answers an app.publish card (docs/design/apps.md): a teammate proposes an app it keeps for
 * the user, or a change to one. The card shows what it opens and what it runs. A teammate
 * whose settings live in its Studio repository proposes the app's file instead, as a
 * studio.proposal card.
 */
export function AppProposalDecision({ approval }: { approval: Approval }) {
  const p = approval.appProposal
  const change = approval.proposed?.files?.[0]?.app
  const decide = useDecideApproval()
  const [note, setNote] = useState("")
  if (!p || !change) return null
  const who = p.teammateName
  const isNew = !p.before
  const busy = (action: string) =>
    decide.isPending && decide.variables.body.action === action
  const send = (action: "allow" | "deny", verb: string) =>
    decide
      .mutateAsync({
        params: { path: { env: approval.environmentId, id: approval.id } },
        body: {
          action,
          scope: "environment",
          note: action === "deny" ? note.trim() || undefined : undefined,
        },
      })
      .then(
        () => {
          if (action === "allow")
            toast.success(
              isNew ? `Added ${p.app.title}` : `Changed ${p.app.title}`,
              { description: "It is on the Apps page." }
            )
        },
        (err: unknown) => {
          const status = errorStatus(err)
          if (status === 409 || status === 422)
            toast.error(`Not ${verb}`, { description: errorMessage(err) })
        }
      )
  return (
    <div className="grid min-w-0 gap-2 text-xs" data-testid="app-proposal">
      {p.reason && (
        <blockquote className="border-l-2 pl-2 break-words whitespace-pre-wrap text-muted-foreground">
          {p.reason}
        </blockquote>
      )}
      <section
        aria-label={`The app ${p.app.title}`}
        className="rounded-(--radius) border p-2"
      >
        <AppChangeView change={change} />
      </section>
      {approval.status === "pending" && (
        <p className="text-muted-foreground" role="note">
          {change.after?.page
            ? `${who} changes the page with each push to main. It can't reach the internet from Studio.`
            : `The program runs as ${who} in its computer, with the computer's network rules. ${who} can change the program later without asking.`}
        </p>
      )}
      {approval.status === "approved" && (
        <p>
          <Link
            to="/e/$env/apps"
            params={{ env: approval.environmentId }}
            className="underline underline-offset-2 hover:text-foreground"
          >
            Apps
          </Link>{" "}
          has it.
        </p>
      )}
      {approval.status !== "pending" && p.note && (
        <p className="text-muted-foreground">Your note: {p.note}</p>
      )}
      <ProposalFoot
        approval={approval}
        compared
        aside={<>{who} goes on with its work</>}
        decline={
          <Popover>
            <PopoverTrigger
              render={
                <Button
                  variant="outline"
                  size="sm"
                  disabled={decide.isPending}
                />
              }
            >
              {busy("deny") && <Spinner />}
              Decline…
            </PopoverTrigger>
            <PopoverContent
              align="end"
              className="grid w-80 max-w-[90vw] gap-2"
            >
              <textarea
                aria-label={`Note for ${who}`}
                placeholder={`Why, for ${who} (optional)`}
                rows={3}
                maxLength={4000}
                value={note}
                onChange={(e) => setNote(e.target.value)}
                className={textareaClass}
              />
              <Button
                size="sm"
                variant="destructive"
                className="justify-self-end"
                disabled={decide.isPending}
                onClick={() => send("deny", "declined")}
              >
                Decline the app
              </Button>
            </PopoverContent>
          </Popover>
        }
        apply={
          <Button
            size="sm"
            disabled={decide.isPending}
            onClick={() => send("allow", isNew ? "added" : "changed")}
          >
            {busy("allow") && <Spinner />}
            {isNew ? "Add app" : "Change app"}
          </Button>
        }
      />
    </div>
  )
}
