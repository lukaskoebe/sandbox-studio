import { useState } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import { CopyIcon, GitBranchIcon, WarningIcon } from "@phosphor-icons/react"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Spinner } from "@/components/ui/spinner"
import { Textarea } from "@/components/ui/textarea"
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog"
import { SettingRow } from "@/components/setting-row"
import { $api, errorMessage, fetchClient } from "@/lib/api/client"
import { useOnDevice } from "@/lib/remote"
import { ago } from "@/lib/time"

const statusPath = "/api/environments/{env}/settings/repository" as const
const storagePath = "/api/environments/{env}/settings/storage" as const
const treePath = "/api/environments/{env}/settings/repository/tree" as const
const filePath = "/api/environments/{env}/settings/repository/file" as const
const logPath = "/api/environments/{env}/settings/repository/log" as const
const planPath = "/api/environments/{env}/settings/repository/plan" as const

/**
 * The environment's settings in a repository of their own (an experiment): network/, mcp/,
 * forges.yaml, secrets.yaml, notify.yaml, templates/ and pricing.yaml, which Studio applies as
 * they change on main (a template's change marks it as needing a build). A
 * change on a settings page is then the user's commit, and the user's clone on this computer
 * may push. Moving it, and the clone's address, are this computer's alone.
 */
export function EnvironmentRepositorySection({ env }: { env: string }) {
  const queryClient = useQueryClient()
  const onDevice = useOnDevice()
  const [back, setBack] = useState(false)
  const status = $api.useQuery("get", statusPath, {
    params: { path: { env } },
  })
  const inRepo = status.data?.storage === "repository"
  const pending = status.data?.applied.pending ?? []
  const move = $api.useMutation("put", storagePath, {
    onSuccess: (e) =>
      toast.success(
        e.settingsStorage === "repository"
          ? "The environment's settings are files of its repository now"
          : "The environment's settings are back in the database"
      ),
    onError: (err) =>
      toast.error("Could not move the settings", {
        description: errorMessage(err),
      }),
    onSettled: () => queryClient.invalidateQueries(),
  })
  const to = (storage: "repository" | "database") =>
    move.mutate({ params: { path: { env } }, body: { storage } })
  return (
    <SettingRow
      icon={GitBranchIcon}
      title="Settings in a repository"
      description={
        inRepo
          ? "An experiment. The network settings and rules, MCP servers, forges, secret names, notifications, saved templates and model prices are files of the environment's own repository: Studio runs what main says, a change here is a commit by you, and no computer reaches it."
          : "An experiment: keep the network settings and rules, MCP servers, forges, secret names, notifications, saved templates and model prices as files of the environment's own repository, which you clone and push on this computer. No computer reaches it."
      }
      control={
        inRepo ? (
          <Button
            size="sm"
            variant="outline"
            disabled={move.isPending || onDevice}
            title={onDevice ? "Only on this computer" : undefined}
            onClick={() => setBack(true)}
          >
            Move back…
          </Button>
        ) : (
          <Button
            size="sm"
            variant="outline"
            disabled={move.isPending || onDevice || !status.data}
            title={onDevice ? "Only on this computer" : undefined}
            onClick={() => to("repository")}
          >
            {move.isPending && <Spinner />}
            Move into a repository
          </Button>
        )
      }
    >
      {inRepo && (
        <div className="grid min-w-0 gap-3 text-xs">
          {pending.length > 0 && (
            <div
              role="status"
              aria-label="Not applied"
              className="grid min-w-0 gap-1 rounded-md border p-2"
            >
              <p className="flex items-start gap-1.5 font-medium">
                <WarningIcon className="size-4 shrink-0 text-amber-700 dark:text-amber-400" />
                <span className="min-w-0">
                  Not applied:{" "}
                  <span className="font-mono wrap-anywhere">
                    {pending.join(", ")}
                  </span>
                </span>
              </p>
              {status.data?.applied.problem && (
                <p className="text-caption break-words text-muted-foreground">
                  {status.data.applied.problem}
                </p>
              )}
              <p className="text-caption text-muted-foreground">
                Studio runs these as they were before and tries again with every
                change of main.
              </p>
            </div>
          )}
          {!onDevice && <CloneCommand env={env} />}
          <EnvironmentFiles env={env} />
          <EnvironmentHistory env={env} />
        </div>
      )}
      <AlertDialog open={back} onOpenChange={setBack}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Move the settings back?</AlertDialogTitle>
            <AlertDialogDescription>
              Studio keeps the environment&apos;s settings as main&apos;s files
              say them now, in its database again. The files stay in the
              repository as notes, and a change to them no longer changes
              anything.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Keep them in the repository</AlertDialogCancel>
            <AlertDialogAction
              onClick={() => {
                setBack(false)
                to("database")
              }}
            >
              Move them back
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </SettingRow>
  )
}

/** The clone's address, with its password: shown on this computer alone. */
function CloneCommand({ env }: { env: string }) {
  const [command, setCommand] = useState<string>()
  const [loading, setLoading] = useState(false)
  const show = async () => {
    setLoading(true)
    const res = await fetchClient.GET(
      "/api/environments/{env}/settings/repository/remote",
      { params: { path: { env } } }
    )
    setLoading(false)
    if (res.error) {
      toast.error("Could not get the clone's address", {
        description: errorMessage(res.error),
      })
      return
    }
    setCommand(res.data.command)
  }
  const rotate = async () => {
    setLoading(true)
    const res = await fetchClient.POST(
      "/api/environments/{env}/settings/repository/remote/password",
      { params: { path: { env } } }
    )
    setLoading(false)
    if (res.error) {
      toast.error("Could not change the password", {
        description: errorMessage(res.error),
      })
      return
    }
    setCommand(res.data.command)
    toast.success("The clone has a new password", {
      description:
        "Clones with Studio's credential helper take it by themselves.",
    })
  }
  if (!command) {
    return (
      <div>
        <Button size="sm" variant="outline" disabled={loading} onClick={show}>
          {loading && <Spinner />}
          Clone on this computer…
        </Button>
      </div>
    )
  }
  return (
    <div className="grid gap-1">
      <div className="flex min-w-0 gap-2">
        <Input
          readOnly
          aria-label="Clone command"
          value={command}
          className="min-w-0 font-mono"
          onFocus={(e) => e.currentTarget.select()}
        />
        <Button
          size="sm"
          variant="outline"
          aria-label="Copy the clone command"
          onClick={() =>
            navigator.clipboard
              .writeText(command)
              .then(() => toast.success("Copied"))
          }
        >
          <CopyIcon />
        </Button>
      </div>
      <p className="text-caption text-muted-foreground">
        The clone asks Studio&apos;s credential helper for its password, which
        stays in Studio&apos;s data folder. Clone it outside the folders you
        share with computers: a computer that can write to a clone can change
        what it runs. A push is checked, answered with its plan, and applied.
      </p>
      <div>
        <Button size="sm" variant="ghost" disabled={loading} onClick={rotate}>
          {loading && <Spinner />}
          New password
        </Button>
      </div>
    </div>
  )
}

/** The repository's files: pick one to read, edit and commit. */
function EnvironmentFiles({ env }: { env: string }) {
  const tree = $api.useQuery("get", treePath, { params: { path: { env } } })
  const [open, setOpen] = useState<string>()
  const files = (tree.data?.files ?? []).filter(
    (f) => !f.path.startsWith(".studio/") && !f.path.endsWith("README.md")
  )
  return (
    <section aria-label="Environment files" className="grid gap-1">
      <h4 className="font-medium">Files</h4>
      <ul className="flex flex-wrap gap-1">
        {files.map((f) => (
          <li key={f.path}>
            <Button
              size="sm"
              variant={open === f.path ? "secondary" : "ghost"}
              className="font-mono"
              aria-pressed={open === f.path}
              onClick={() => setOpen(open === f.path ? undefined : f.path)}
            >
              {f.path}
            </Button>
          </li>
        ))}
      </ul>
      {open && <EnvironmentFile key={open} env={env} path={open} />}
    </section>
  )
}

/** A file of the repository, edited in place: its plan first, then the commit. */
function EnvironmentFile({ env, path }: { env: string; path: string }) {
  const queryClient = useQueryClient()
  const file = $api.useQuery("get", filePath, {
    params: { path: { env }, query: { path } },
  })
  const [draft, setDraft] = useState<string>()
  const text = draft ?? file.data?.text ?? ""
  const changed = draft !== undefined && draft !== file.data?.text
  const plan = $api.useMutation("post", planPath)
  const save = $api.useMutation("put", filePath, {
    onSuccess: (out) => {
      setDraft(undefined)
      plan.reset()
      if (!out.commit) {
        toast.info("Nothing changed")
      } else if ((out.applied.pending ?? []).length > 0) {
        toast.warning("Committed, not all applied", {
          description: out.applied.problem,
        })
      } else {
        toast.success("Committed and applied")
      }
    },
    onError: (err) =>
      toast.error("Could not commit the file", {
        description: errorMessage(err),
      }),
    onSettled: () => queryClient.invalidateQueries(),
  })
  if (file.isPending) return <Spinner />
  const problems = plan.data?.problems ?? []
  return (
    <div className="grid min-w-0 gap-2 rounded-md border p-2">
      <Textarea
        aria-label={path}
        spellCheck={false}
        className="max-h-96 min-h-32 font-mono text-xs"
        value={text}
        onChange={(e) => {
          setDraft(e.target.value)
          plan.reset()
        }}
      />
      {plan.data && (
        <div role="status" aria-label="Plan" className="grid gap-1">
          {problems.map((p, i) => (
            <p key={i} className="text-destructive">
              {p.line ? `Line ${p.line}: ` : ""}
              {p.message}
            </p>
          ))}
          {(plan.data.items ?? []).length === 0 && problems.length === 0 && (
            <p className="text-muted-foreground">Nothing changes in Studio.</p>
          )}
          {(plan.data.items ?? []).map((it, i) => (
            <p key={i} className="flex flex-wrap items-center gap-1.5">
              <span>{it.text}</span>
              {it.relaxes && <Badge variant="outline">lets more through</Badge>}
            </p>
          ))}
        </div>
      )}
      <div className="flex flex-wrap gap-2">
        <Button
          size="sm"
          variant="outline"
          disabled={!changed || plan.isPending}
          onClick={() =>
            plan.mutate({ params: { path: { env } }, body: { path, text } })
          }
        >
          {plan.isPending && <Spinner />}
          Show the plan
        </Button>
        <Button
          size="sm"
          disabled={
            !changed ||
            !plan.data ||
            problems.some((p) => p.severity === "error") ||
            save.isPending
          }
          onClick={() =>
            save.mutate({
              params: { path: { env } },
              body: { path, text, base: file.data?.blob ?? "" },
            })
          }
        >
          {save.isPending && <Spinner />}
          Commit and apply
        </Button>
        {changed && (
          <Button
            size="sm"
            variant="ghost"
            onClick={() => {
              setDraft(undefined)
              plan.reset()
            }}
          >
            Discard
          </Button>
        )}
      </div>
    </div>
  )
}

/** The repository's last commits, with who made each. */
function EnvironmentHistory({ env }: { env: string }) {
  const log = $api.useQuery("get", logPath, {
    params: { path: { env }, query: { limit: 5 } },
  })
  const commits = log.data?.commits ?? []
  if (commits.length === 0) return null
  return (
    <section aria-label="Environment history" className="grid gap-1">
      <h4 className="font-medium">Last changes</h4>
      <ul className="grid gap-0.5">
        {commits.map((c) => (
          <li key={c.hash} className="flex min-w-0 items-baseline gap-2">
            <span className="min-w-0 truncate">{c.subject}</span>
            <span className="shrink-0 text-caption text-muted-foreground">
              {c.by === "you"
                ? "you"
                : c.by === "studio"
                  ? "Studio"
                  : c.authorName}
              , {ago(c.when)}
            </span>
          </li>
        ))}
      </ul>
    </section>
  )
}
