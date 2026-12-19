import { useId, useState } from "react"
import { Link } from "@tanstack/react-router"
import {
  CaretDownIcon,
  CaretRightIcon,
  DotsThreeIcon,
  EyeSlashIcon,
} from "@phosphor-icons/react"
import { toast } from "sonner"
import { useDecideApproval } from "@/components/approval-decision"
import { AppChangeView } from "@/components/apps/parts"
import { textareaClass } from "@/components/memory-dialogs"
import { PatchLines, ProposalFoot } from "@/components/proposal"
import { SoulDiff } from "@/components/soul-change"
import { Button } from "@/components/ui/button"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover"
import { Spinner } from "@/components/ui/spinner"
import { errorMessage, errorStatus, type Approval } from "@/lib/api/client"
import type { components } from "@/lib/api/schema.gen"
import { dated } from "@/lib/time"
import { cn } from "@/lib/utils"

type ProposedFile = components["schemas"]["ProposedFile"]
type RuleChange = components["schemas"]["RuleChange"]

/**
 * Answers a studio.proposal card (docs/design/studio-repository.md#proposals): a teammate whose
 * settings live in its Studio repository proposes a change to them as a branch propose/<name>.
 * Each file shows as its type does (a schedule as a sentence and its next runs, the rules as a
 * list, the instructions as a word diff, teammate.yaml as the settings it changes, anything
 * else as a diff), against main as it is now. Merge merges the branch into main as the user,
 * after the checks ran on the merged files, and Studio applies it; Decline leaves the branch.
 * One that changes the title or brief of a task the user made offers Always approve too, which
 * merges it and turns on the teammate's Always approve for such changes
 * (docs/design/studio-repository.md#the-users-tasks); a change that setting let through shows
 * as a card approved at once, which says so.
 */
export function RepoProposalDecision({ approval }: { approval: Approval }) {
  const p = approval.repoProposal
  const files = approval.proposed?.files ?? []
  const decide = useDecideApproval()
  const [note, setNote] = useState("")
  if (!p) return null
  const who = p.teammateName
  const params = { path: { env: approval.environmentId, id: approval.id } }
  const busy = (action: string) =>
    decide.isPending && decide.variables.body.action === action
  const userTasks = (p.userTasks?.length ?? 0) > 0
  const send = (
    action: "allow" | "deny" | "dismiss",
    verb: string,
    always = false
  ) =>
    decide
      .mutateAsync({
        params,
        body: {
          action,
          scope: "environment",
          note: action === "deny" ? note.trim() || undefined : undefined,
          options: always ? { alwaysApproveTasks: true } : undefined,
        },
      })
      .then(
        () => {
          if (action === "allow")
            toast.success(`Merged ${p.branch}`, {
              description: always
                ? `${who}'s change is on main, and from now on its changes to your tasks land without asking you.`
                : `${who}'s change is on main, and Studio applied it.`,
            })
        },
        (err: unknown) => {
          const status = errorStatus(err)
          if (status === 409 || status === 422)
            toast.error(`Not ${verb}`, { description: errorMessage(err) })
        }
      )
  return (
    <div className="grid min-w-0 gap-2 text-xs" data-testid="repo-proposal">
      <p className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-0.5">
        <span>Branch</span>
        <code className="min-w-0 rounded-sm bg-muted px-1.5 font-mono [overflow-wrap:anywhere]">
          {p.branch}
        </code>
        <span className="text-muted-foreground">
          of {who}'s Studio repository
        </span>
      </p>
      {p.reason && (
        <blockquote className="border-l-2 pl-2 break-words whitespace-pre-wrap text-muted-foreground">
          {p.reason}
        </blockquote>
      )}
      {files.map((f) => (
        <FileChange key={f.path} file={f} />
      ))}
      {p.decided === "always" ? (
        <p className="text-muted-foreground" role="note">
          No one was asked: {who}&apos;s Always approve let this change to your
          tasks land on main. Turn it off in{" "}
          <Link
            to="/e/$env/teammates/$id"
            params={{ env: approval.environmentId, id: p.teammateId }}
            search={{ profile: "settings", open: "tasks" }}
            className="underline underline-offset-2 hover:text-foreground"
          >
            {who}&apos;s settings, under Tasks
          </Link>
          .
        </p>
      ) : (
        userTasks &&
        approval.status === "pending" && (
          <p
            className="text-muted-foreground"
            role="note"
            data-testid="proposal-user-tasks"
          >
            It changes the title or brief of a task you made, which {who}{" "}
            changes only with your approval. <strong>Always approve</strong>{" "}
            merges it and lets {who} make such changes without asking from now
            on; each still shows in Activity. You can turn it off in {who}
            &apos;s settings, under Tasks.
          </p>
        )
      )}
      {(p.others?.length ?? 0) > 0 && (
        <p className="text-muted-foreground" role="note">
          The merge also brings{" "}
          {p.others!.length === 1 ? "a file that needs" : "files that need"} no
          approval:{" "}
          {p.others!.map((o, i) => (
            <span key={o}>
              {i > 0 && ", "}
              <code className="font-mono">{o}</code>
            </span>
          ))}
          .
        </p>
      )}
      {approval.status !== "pending" && p.note && (
        <p className="text-muted-foreground">Your note: {p.note}</p>
      )}
      <ProposalFoot
        approval={approval}
        compared
        aside={<>The files stay on the branch whatever you decide</>}
        more={
          <DropdownMenu>
            <DropdownMenuTrigger
              render={
                <Button
                  variant="ghost"
                  size="icon-sm"
                  aria-label="More decisions"
                />
              }
            >
              <DotsThreeIcon weight="bold" />
            </DropdownMenuTrigger>
            <DropdownMenuContent align="start" className="w-64">
              <DropdownMenuItem
                disabled={decide.isPending}
                onClick={() => send("dismiss", "closed")}
              >
                <EyeSlashIcon />
                <span className="grid">
                  Ignore
                  <span className="text-caption text-muted-foreground">
                    Close it without a note
                  </span>
                </span>
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        }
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
                Decline the proposal
              </Button>
            </PopoverContent>
          </Popover>
        }
        apply={
          <>
            {userTasks && (
              <Button
                size="sm"
                variant="outline"
                disabled={decide.isPending}
                title={`Merges it, and from now on ${who}'s changes to the title and brief of your tasks land without asking you`}
                onClick={() => send("allow", "merged", true)}
              >
                {busy("allow") && decide.variables?.body.options && <Spinner />}
                Always approve
              </Button>
            )}
            <Button
              size="sm"
              disabled={decide.isPending}
              title={`Merges ${p.branch} into main as you, after the checks; Studio then applies it`}
              onClick={() => send("allow", "merged")}
            >
              {busy("allow") && !decide.variables?.body.options && <Spinner />}
              Merge
            </Button>
          </>
        }
      />
    </div>
  )
}

const verbs: Record<ProposedFile["verb"], string> = {
  adds: "Adds",
  changes: "Changes",
  removes: "Removes",
}

/** One file of a proposal, as its type shows it, with its diff behind a disclosure. */
function FileChange({ file: f }: { file: ProposedFile }) {
  const [open, setOpen] = useState(false)
  const id = useId()
  const Caret = open ? CaretDownIcon : CaretRightIcon
  const own = f.renderer !== "diff"
  return (
    <section
      aria-label={f.path}
      className="grid min-w-0 gap-1.5 rounded-(--radius) border p-2"
      data-testid="proposal-file"
    >
      <p className="flex min-w-0 flex-wrap items-baseline gap-x-2">
        <span className="font-medium">{f.what}</span>
        <span className="text-muted-foreground">{verbs[f.verb]}</span>
        <code className="min-w-0 font-mono [overflow-wrap:anywhere] text-muted-foreground">
          {f.path}
        </code>
      </p>
      {f.renderer === "schedule" && f.schedule && (
        <ScheduleView s={f.schedule} />
      )}
      {f.renderer === "rules" && <RulesView rules={f.rules ?? []} />}
      {f.renderer === "text" && (
        <SoulDiff from={f.before ?? ""} to={f.after ?? ""} />
      )}
      {f.renderer === "settings" && (
        <SettingsView settings={f.settings ?? []} />
      )}
      {f.renderer === "app" && f.app && <AppChangeView change={f.app} />}
      {!own && f.patch?.length ? (
        <PatchLines lines={f.patch} label={`The change to ${f.path}`} />
      ) : null}
      {own && f.patch?.length ? (
        <>
          <button
            type="button"
            aria-expanded={open}
            aria-controls={id}
            onClick={() => setOpen(!open)}
            className="inline-flex cursor-pointer items-center gap-1 justify-self-start rounded-sm text-muted-foreground outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring"
          >
            <Caret className="size-2.5" aria-hidden />
            As a change to the file
          </button>
          {open && (
            <PatchLines
              id={id}
              lines={f.patch}
              label={`The change to ${f.path}`}
            />
          )}
        </>
      ) : null}
    </section>
  )
}

/** A schedule's change: when it runs now and with the change, and its next runs. */
function ScheduleView({ s }: { s: NonNullable<ProposedFile["schedule"]> }) {
  return (
    <div className="grid min-w-0 gap-1" data-testid="proposal-schedule">
      <p className="text-muted-foreground">
        {s.checkIns ? "Check-ins" : s.task ? `“${s.task}”` : "The task"}
      </p>
      {s.before && (
        <p>
          <span className="text-muted-foreground">Now: </span>
          <del className="text-destructive">{s.before}</del>
        </p>
      )}
      <p>
        <span className="text-muted-foreground">
          {s.before ? "Then: " : "Runs: "}
        </span>
        {s.after ? (
          <span className="font-medium">{s.after}</span>
        ) : (
          <span className="font-medium">no more runs</span>
        )}
        {s.afterCron && (
          <code className="ml-2 rounded-sm bg-muted px-1 font-mono whitespace-nowrap text-muted-foreground">
            {s.afterCron}
          </code>
        )}
      </p>
      {(s.next?.length ?? 0) > 0 && (
        <p className="text-muted-foreground">
          Next: {s.next!.map((t) => dated(t)).join(" · ")}
        </p>
      )}
    </div>
  )
}

const ruleMarks: Record<RuleChange["op"], string> = {
  add: "+",
  del: "−",
  same: " ",
}

/** network/rules.yaml as the list of rules it makes, added and removed ones marked. */
function RulesView({ rules }: { rules: RuleChange[] }) {
  if (!rules.length)
    return <p className="text-muted-foreground">No rules of its own.</p>
  return (
    <ul className="grid min-w-0 gap-0.5" data-testid="proposal-rules">
      {rules.map((r, i) => (
        <li
          key={i}
          data-op={r.op}
          className={cn(
            "grid min-w-0 grid-cols-[2ch_minmax(0,1fr)] rounded-sm px-1",
            r.op === "add" && "bg-emerald-500/15",
            r.op === "del" && "bg-destructive/10 line-through",
            r.op === "same" && "text-muted-foreground"
          )}
        >
          <span aria-hidden className="font-mono">
            {ruleMarks[r.op]}
          </span>
          <span className="min-w-0 break-words">
            <span className="sr-only">
              {r.op === "add"
                ? "Added: "
                : r.op === "del"
                  ? "Removed: "
                  : "Kept: "}
            </span>
            <span className="font-medium capitalize">{r.action}</span>{" "}
            <span className="font-mono">
              {r.host}
              {r.ports !== "any port" && `:${r.ports}`}
            </span>
            {r.method && ` ${r.method}`}
            {r.path && <span className="font-mono"> {r.path}</span>}
            {r.browserOnly && " · the browser only"}
            {r.note && (
              <span className="text-muted-foreground"> · {r.note}</span>
            )}
          </span>
        </li>
      ))}
    </ul>
  )
}

/** teammate.yaml as the settings it changes, before and after. */
function SettingsView({
  settings,
}: {
  settings: components["schemas"]["SettingChange"][]
}) {
  if (!settings.length)
    return (
      <p className="text-muted-foreground">
        No setting changes: only its layout or comments.
      </p>
    )
  return (
    <dl
      className="grid min-w-0 grid-cols-1 gap-x-3 gap-y-0.5 sm:grid-cols-[auto_minmax(0,1fr)]"
      data-testid="proposal-settings"
    >
      {settings.map((c) => (
        <div key={c.key} className="contents">
          <dt className="text-muted-foreground">{c.label}</dt>
          <dd className="min-w-0 break-words">
            {(c.before || c.after) && (
              <>
                <del className="text-destructive">{c.before || "none"}</del>
                {" → "}
                <span className="font-medium">{c.after || "none"}</span>
              </>
            )}
          </dd>
        </div>
      ))}
    </dl>
  )
}
