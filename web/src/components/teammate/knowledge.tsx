import { useState } from "react"
import { Link } from "@tanstack/react-router"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import {
  ArrowRightIcon,
  CaretRightIcon,
  CheckCircleIcon,
  GitBranchIcon,
  MoonStarsIcon,
  PlusIcon,
  ScalesIcon,
  WarningIcon,
} from "@phosphor-icons/react"
import { invalidateMemory } from "@/components/memory-dialogs"
import { TaskDialog } from "@/components/task-dialog"
import { CopyTeammateDialog } from "@/components/teammate-options-menu"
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
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/components/ui/collapsible"
import { Input } from "@/components/ui/input"
import { Spinner } from "@/components/ui/spinner"
import { $api, errorMessage, type Teammate } from "@/lib/api/client"
import type { components } from "@/lib/api/schema.gen"
import { cn, formatAge } from "@/lib/utils"

type Rule = components["schemas"]["Rule"]

const week = 7 * 24 * 60 * 60_000

/** What a teammate's memory holds, what needs the user, and when it last dreamt. */
export function useMemorySummary(env: string, teammate: string) {
  const scope = `teammate:${teammate}`
  const scopes = $api.useQuery("get", "/api/environments/{env}/memory/scopes", {
    params: { path: { env } },
  })
  const conflicts = $api.useQuery(
    "get",
    "/api/environments/{env}/memory/conflicts",
    { params: { path: { env }, query: { scope } } }
  )
  const facts = $api.useQuery("get", "/api/environments/{env}/memory/facts", {
    params: { path: { env }, query: { scope, status: "active" } },
  })
  const dreams = $api.useQuery(
    "get",
    "/api/environments/{env}/memory/dreams",
    { params: { path: { env }, query: { scope, limit: 1 } } },
    {
      refetchInterval: (q) =>
        q.state.data?.some((r) => r.status === "running") ? 2000 : false,
    }
  )
  const current = scopes.data?.find((s) => s.scope === scope)
  const since = Date.now() - week
  return {
    scope,
    loaded: !!scopes.data,
    pages: current?.pages ?? 0,
    facts: current?.facts ?? 0,
    needYou: (conflicts.data ?? []).filter((c) => c.status === "open").length,
    thisWeek: (facts.data ?? []).filter(
      (f) => new Date(f.createdAt).getTime() >= since
    ).length,
    lastDream: dreams.data?.[0],
  }
}

/** The Memory row's value: its pages and facts, and what needs the user. */
export function MemorySummary({ env, id }: { env: string; id: string }) {
  const m = useMemorySummary(env, id)
  if (!m.loaded) return null
  return (
    <>
      {m.pages} {m.pages === 1 ? "page" : "pages"} · {m.facts}{" "}
      {m.facts === 1 ? "fact" : "facts"}
      {m.needYou > 0 && (
        <span className="text-amber-700 dark:text-amber-400">
          {" "}
          · {m.needYou} to review
        </span>
      )}
    </>
  )
}

/**
 * The Memory row of a teammate's settings: its counts, the way to its memory, a fact to add,
 * Dream now, and what its memory does on its own.
 */
export function TeammateKnowledge({
  env,
  teammate,
  onMemory,
  onFiles,
}: {
  env: string
  teammate: Teammate
  /** Turns the sheet into the teammate's Memory sheet. */
  onMemory: () => void
  /** Opens a file of the teammate's Studio repository. */
  onFiles?: (path: string) => void
}) {
  const queryClient = useQueryClient()
  const m = useMemorySummary(env, teammate.id)
  const [adding, setAdding] = useState(false)
  const [text, setText] = useState("")
  const add = $api.useMutation("post", "/api/environments/{env}/memory/facts", {
    onSuccess: () => {
      setText("")
      setAdding(false)
      toast.success(`${teammate.name} remembers it`)
      void invalidateMemory(queryClient)
    },
    onError: (err) =>
      toast.error("Could not add the fact", {
        description: errorMessage(err),
      }),
  })
  const dream = $api.useMutation(
    "post",
    "/api/environments/{env}/memory/dream",
    {
      onSettled: () => invalidateMemory(queryClient),
      onError: (err) =>
        toast.error("Could not start the dream", {
          description: errorMessage(err),
        }),
    }
  )
  const set = $api.useMutation(
    "put",
    "/api/environments/{env}/teammates/{id}/memory",
    {
      onSuccess: () =>
        queryClient.invalidateQueries({
          queryKey: ["get", "/api/environments/{env}/teammates"],
        }),
      onError: (err) =>
        toast.error("Could not change it", { description: errorMessage(err) }),
    }
  )
  const dreaming = dream.isPending || m.lastDream?.status === "running"
  const lastDream = m.lastDream?.finishedAt ?? m.lastDream?.startedAt
  const path = { env, id: teammate.id }

  return (
    <>
      <dl className="flex flex-wrap gap-x-4 gap-y-1 text-xs">
        {(
          [
            [m.pages, m.pages === 1 ? "page" : "pages"],
            [m.facts, m.facts === 1 ? "fact" : "facts"],
            [m.thisWeek, "this week"],
          ] as const
        ).map(([n, label]) => (
          <div key={label} className="flex items-baseline gap-1">
            <dt className="sr-only">{label}</dt>
            <dd className="font-medium tabular-nums">{n}</dd>
            <span className="text-muted-foreground">{label}</span>
          </div>
        ))}
        <div className="flex items-baseline gap-1 text-muted-foreground">
          {dreaming ? (
            "dreaming now"
          ) : lastDream ? (
            <>
              dreamt{" "}
              <span className="font-medium text-foreground">
                {formatAge(lastDream)}
              </span>
            </>
          ) : (
            "never dreamt"
          )}
        </div>
      </dl>
      <div className="flex flex-wrap gap-2">
        <Button size="sm" onClick={onMemory}>
          Open {teammate.name}'s memory
          <ArrowRightIcon />
        </Button>
        <Button
          size="sm"
          variant="outline"
          aria-expanded={adding}
          onClick={() => setAdding((a) => !a)}
        >
          <PlusIcon />
          Add a fact
        </Button>
        <Button
          size="sm"
          variant="outline"
          disabled={dreaming}
          title="Merge duplicates, retire outdated facts, find contradictions and compile pages"
          onClick={() =>
            dream.mutate({
              params: { path: { env } },
              body: { scope: m.scope },
            })
          }
        >
          {dreaming ? <Spinner /> : <MoonStarsIcon />}
          {dreaming ? "Tidying…" : "Tidy now"}
        </Button>
      </div>
      {adding && (
        <form
          className="flex gap-2"
          onSubmit={(e) => {
            e.preventDefault()
            if (!text.trim()) return
            add.mutate({
              params: { path: { env } },
              body: { scope: m.scope, kind: "fact", text: text.trim() },
            })
          }}
        >
          <Input
            autoFocus
            aria-label="A fact to remember"
            placeholder={`Something ${teammate.name} should know`}
            value={text}
            onChange={(e) => setText(e.target.value)}
            className="h-8 text-xs"
          />
          <Button
            size="sm"
            type="submit"
            disabled={!text.trim() || add.isPending}
          >
            {add.isPending && <Spinner />}
            Remember
          </Button>
        </form>
      )}
      <div className="grid gap-2.5">
        <label className="flex items-start gap-2 text-xs">
          <Checkbox
            className="mt-0.5"
            checked={teammate.memoryLearn}
            disabled={set.isPending}
            onCheckedChange={(on) =>
              set.mutate({ params: { path }, body: { learn: on } })
            }
          />
          <span>
            Learn from its chats
            <span className="block text-caption text-muted-foreground">
              Facts it picks up in chats and sessions. Off, it still keeps a
              fact it's asked to remember, and the ones you add.
            </span>
          </span>
        </label>
        <label className="flex items-start gap-2 text-xs">
          <Checkbox
            className="mt-0.5"
            checked={teammate.memoryDream}
            disabled={set.isPending}
            onCheckedChange={(on) =>
              set.mutate({ params: { path }, body: { dream: on } })
            }
          />
          <span>
            Tidy every night
            <span className="block text-caption text-muted-foreground">
              Tidies its memory after 3:00, and after 25 new facts. Tidy now
              works either way.
            </span>
          </span>
        </label>
      </div>
      <MemoryStorage env={env} teammate={teammate} onFiles={onFiles} />
    </>
  )
}

const storagePath = "/api/environments/{env}/teammates/{id}/memory/storage"

/**
 * Where the teammate's memory lives: Studio's database, or the memory/ files of its Studio
 * repository. The move checks first that search finds as much in the files, shows both
 * numbers, and moves only when recall holds; the way back flips it.
 */
function MemoryStorage({
  env,
  teammate,
  onFiles,
}: {
  env: string
  teammate: Teammate
  onFiles?: (path: string) => void
}) {
  const queryClient = useQueryClient()
  const [back, setBack] = useState(false)
  const path = { env, id: teammate.id }
  const storage = $api.useQuery(
    "get",
    storagePath,
    { params: { path } },
    { enabled: teammate.studioRepo }
  )
  const refresh = () =>
    Promise.all([
      queryClient.invalidateQueries({ queryKey: ["get", storagePath] }),
      queryClient.invalidateQueries({
        queryKey: ["get", "/api/environments/{env}/teammates"],
      }),
      invalidateMemory(queryClient),
    ])
  const check = $api.useMutation("post", `${storagePath}/check`, {
    onSuccess: () => refresh(),
    onError: (err) =>
      toast.error("Could not check the move", {
        description: errorMessage(err),
      }),
  })
  const move = $api.useMutation("put", storagePath, {
    onSuccess: (d) =>
      toast.success(
        d.storage === "repository"
          ? `${teammate.name}'s memory is in its repository now`
          : `${teammate.name}'s memory is back in the database`
      ),
    onError: (err) =>
      toast.error("Could not move the memory", {
        description: errorMessage(err),
      }),
    onSettled: () => refresh(),
  })
  const inRepo = teammate.memoryStorage === "repository" && teammate.studioRepo
  const last = storage.data?.lastCheck
  const busy = check.isPending || move.isPending

  return (
    <section
      aria-label="Where its memory lives"
      className="grid gap-2 border-t pt-3 text-xs"
    >
      <h4 className="font-medium">Where it lives</h4>
      {!teammate.studioRepo ? (
        <p className="text-caption text-muted-foreground">
          In Studio's database. With a Studio repository (below), its memory can
          live there instead, as markdown files it edits with git.
        </p>
      ) : inRepo ? (
        <>
          <p className="text-caption text-muted-foreground">
            In its Studio repository, as the files of{" "}
            <span className="font-mono">memory/</span>: a page per topic and an
            inbox, at <span className="font-mono">~/studio/memory</span> on its
            computers. Search reads them after every push; what you change in
            its memory is a commit by you.
          </p>
          <div className="flex flex-wrap gap-2">
            {onFiles && (
              <Button
                size="sm"
                variant="outline"
                onClick={() => onFiles("memory/inbox.md")}
              >
                <GitBranchIcon /> Open the files
              </Button>
            )}
            <Button
              size="sm"
              variant="outline"
              disabled={busy}
              onClick={() => setBack(true)}
            >
              Move back to the database…
            </Button>
          </div>
        </>
      ) : (
        <>
          <p className="text-caption text-muted-foreground">
            In Studio's database. Moved into its Studio repository, its memory
            becomes the markdown files of{" "}
            <span className="font-mono">memory/</span>, which it reads and edits
            with git and you edit here. Studio checks first that search finds as
            much in the files as in the database.
          </p>
          {storage.data?.stayed && (
            <p className="text-caption">
              Studio keeps memory in the repository by default, but left this
              one here: {storage.data.stayed}.
            </p>
          )}
          {last && <CheckView result={last} />}
          <div className="flex flex-wrap gap-2">
            <Button
              size="sm"
              variant={last?.holds ? "outline" : "default"}
              disabled={busy}
              onClick={() => check.mutate({ params: { path } })}
            >
              {check.isPending ? <Spinner /> : <ScalesIcon />}
              {check.isPending
                ? "Checking…"
                : last
                  ? "Check again"
                  : "Check the move"}
            </Button>
            {last?.holds && (
              <Button
                size="sm"
                disabled={busy}
                onClick={() =>
                  move.mutate({
                    params: { path },
                    body: { storage: "repository" },
                  })
                }
              >
                {move.isPending && <Spinner />}
                Move memory into the repository
              </Button>
            )}
          </div>
        </>
      )}
      <AlertDialog open={back} onOpenChange={setBack}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Move the memory back?</AlertDialogTitle>
            <AlertDialogDescription>
              {teammate.name}'s memory becomes what the database held when it
              moved into the repository. What it learned since stays in the
              files and their history, not in the database.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Keep it in the repository</AlertDialogCancel>
            <AlertDialogAction
              onClick={() => {
                setBack(false)
                move.mutate({ params: { path }, body: { storage: "database" } })
              }}
            >
              Move it back
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </section>
  )
}

type CheckResult = components["schemas"]["CheckResult"]

/** memrepo.MinEvalQueries: the fewest queries whose scores say something. */
const minQueries = 10

const percent = (v: number) => `${Math.round(v * 1000) / 10}%`

/** A check of the move: recall in the database and in the files, and what is in the way. */
function CheckView({ result: r }: { result: CheckResult }) {
  const problems = r.problems ?? []
  const notes = r.notes ?? []
  const removes = r.removes ?? []
  const misses = r.misses ?? []
  return (
    <div className="grid gap-2 rounded-md border p-3" aria-label="The check">
      <p className="flex items-center gap-1.5 font-medium">
        {r.holds ? (
          <CheckCircleIcon className="size-4 shrink-0 text-emerald-600 dark:text-emerald-400" />
        ) : (
          <WarningIcon className="size-4 shrink-0 text-amber-700 dark:text-amber-400" />
        )}
        {r.tooLittle
          ? r.holds
            ? "Too little memory to compare"
            : "Something is in the way"
          : r.holds
            ? "Recall holds"
            : "Recall doesn't hold"}
        <span className="ml-auto text-caption font-normal text-muted-foreground">
          checked {formatAge(r.checkedAt)}
        </span>
      </p>
      {r.tooLittle ? (
        <p className="text-caption text-muted-foreground">
          {r.queries} {r.queries === 1 ? "query" : "queries"} from its facts and
          pages; recall needs {minQueries} or more to say something. With this
          little there is little to lose, so it can move. The move writes{" "}
          {r.pages} {r.pages === 1 ? "page" : "pages"} and {r.facts}{" "}
          {r.facts === 1 ? "fact" : "facts"} into {(r.files ?? []).length}{" "}
          {(r.files ?? []).length === 1 ? "file" : "files"}.
        </p>
      ) : (
        <>
          <table className="w-full max-w-sm text-left tabular-nums">
            <thead className="text-caption text-muted-foreground">
              <tr>
                <th className="py-0.5 font-normal">Search in</th>
                <th className="py-0.5 font-normal">Recall@5</th>
                <th className="py-0.5 font-normal">MRR</th>
              </tr>
            </thead>
            <tbody>
              <tr>
                <td className="py-0.5">the database</td>
                <td>{percent(r.database.recallAt5)}</td>
                <td>{r.database.mrr.toFixed(3)}</td>
              </tr>
              <tr>
                <td className="py-0.5">the files</td>
                <td>{percent(r.inFiles.recallAt5)}</td>
                <td>{r.inFiles.mrr.toFixed(3)}</td>
              </tr>
            </tbody>
          </table>
          <p className="text-caption text-muted-foreground">
            {r.queries} {r.queries === 1 ? "query" : "queries"} made from its
            own facts and pages, by{" "}
            {r.vectors
              ? "keywords and meaning"
              : r.keywordsWhy
                ? `keywords, as ${r.keywordsWhy}`
                : "keywords"}
            . The files may be at most 1 point lower in recall@5; MRR is shown
            for comparison. The move writes {r.pages}{" "}
            {r.pages === 1 ? "page" : "pages"} and {r.facts}{" "}
            {r.facts === 1 ? "fact" : "facts"} into {(r.files ?? []).length}{" "}
            {(r.files ?? []).length === 1 ? "file" : "files"}.
          </p>
        </>
      )}
      {problems.length > 0 && (
        <ul className="grid gap-0.5 text-caption text-amber-700 dark:text-amber-400">
          {problems.map((p) => (
            <li key={p}>{p}</li>
          ))}
        </ul>
      )}
      {notes.length > 0 && (
        <ul className="grid gap-0.5 text-caption text-muted-foreground">
          {notes.map((n) => (
            <li key={n}>{n}</li>
          ))}
        </ul>
      )}
      {removes.length > 0 && (
        <p className="text-caption text-muted-foreground">
          It removes{" "}
          {removes.map((f, i) => (
            <span key={f}>
              {i > 0 && ", "}
              <span className="font-mono">{f}</span>
            </span>
          ))}{" "}
          from <span className="font-mono">memory/</span>: its memory has no
          page there. Git keeps them.
        </p>
      )}
      {misses.length > 0 && (
        <Collapsible>
          <CollapsibleTrigger className="group flex items-center gap-1 text-caption text-muted-foreground hover:text-foreground">
            <CaretRightIcon className="size-3 transition-transform group-data-[panel-open]:rotate-90" />
            Found worse in the files ({misses.length})
          </CollapsibleTrigger>
          <CollapsibleContent>
            <ul className="mt-1 grid gap-1 text-caption">
              {misses.map((m) => (
                <li key={m.query} className="min-w-0">
                  <span className="font-mono">{m.query}</span>
                  <span className="text-muted-foreground">
                    {" "}
                    → {m.want}: {m.database ? `#${m.database}` : "not found"} in
                    the database, {m.files ? `#${m.files}` : "not found"} in the
                    files
                  </span>
                </li>
              ))}
            </ul>
          </CollapsibleContent>
        </Collapsible>
      )}
    </div>
  )
}

/** The Tasks row's value: its open tasks and its schedules. */
export function useTaskSummary(env: string, id: string) {
  const tasks = $api.useQuery(
    "get",
    "/api/environments/{env}/teammates/{id}/tasks",
    { params: { path: { env, id } } }
  )
  const list = tasks.data ?? []
  const open = list.filter((t) => t.status !== "done")
  const scheduled = list.filter(
    (t) => t.schedule && !t.schedule.paused && t.status !== "done"
  )
  return { loaded: !!tasks.data, open, scheduled }
}

export function TaskSummary({ env, id }: { env: string; id: string }) {
  const t = useTaskSummary(env, id)
  if (!t.loaded) return null
  return (
    <>
      {t.open.length} open
      {t.scheduled.length > 0 && ` · ${t.scheduled.length} scheduled`}
    </>
  )
}

/** The Tasks row: the first open tasks and the way to all of them. */
export function TeammateTaskList({
  env,
  teammate,
  onTasks,
}: {
  env: string
  teammate: Teammate
  onTasks: () => void
}) {
  const t = useTaskSummary(env, teammate.id)
  const [adding, setAdding] = useState(false)
  return (
    <>
      {t.open.length === 0 ? (
        <p className="text-xs text-muted-foreground">Nothing open.</p>
      ) : (
        <ul className="grid gap-1 text-xs">
          {t.open.slice(0, 4).map((task) => (
            <li key={task.id} className="flex min-w-0 items-center gap-2">
              <span className="size-3 shrink-0 rounded-sm border border-foreground/30" />
              <span className="min-w-0 flex-1 truncate">{task.title}</span>
              {task.schedule && (
                <span className="shrink-0 text-caption text-muted-foreground">
                  {task.schedule.paused ? "paused" : "scheduled"}
                </span>
              )}
            </li>
          ))}
          {t.open.length > 4 && (
            <li className="text-caption text-muted-foreground">
              {t.open.length - 4} more
            </li>
          )}
        </ul>
      )}
      <div className="flex flex-wrap gap-2">
        <Button size="sm" variant="outline" onClick={() => setAdding(true)}>
          <PlusIcon />
          New task
        </Button>
        <Button size="sm" variant="outline" onClick={onTasks}>
          Open {teammate.name}'s tasks
          <ArrowRightIcon />
        </Button>
      </div>
      <TaskDialog
        env={env}
        teammateId={teammate.id}
        open={adding}
        onOpenChange={setAdding}
      />
    </>
  )
}

/** The rules that apply to a teammate's computers: its own and its computers', and the environment's. */
function useTeammateRules(env: string, id: string) {
  const rules = $api.useQuery("get", "/api/environments/{env}/rules", {
    params: { path: { env } },
  })
  const sandboxes = $api.useQuery("get", "/api/environments/{env}/sandboxes", {
    params: { path: { env } },
  })
  const mine = new Set(
    (sandboxes.data ?? []).filter((s) => s.teammateId === id).map((s) => s.id)
  )
  const list = rules.data ?? []
  return {
    loaded: !!rules.data,
    own: list.filter(
      (r) => r.teammateId === id || (!!r.sandboxId && mine.has(r.sandboxId))
    ),
    environment: list.filter((r) => !r.teammateId && !r.sandboxId),
  }
}

export function RulesSummary({ env, id }: { env: string; id: string }) {
  const r = useTeammateRules(env, id)
  if (!r.loaded) return null
  return (
    <>
      {r.own.length} its own · {r.environment.length} from the environment
    </>
  )
}

const actionWords: Record<Rule["action"], string> = {
  allow: "Allow",
  proxy: "Proxy",
  caddy: "Caddy",
  deny: "Deny",
}

/** One rule in a line: what it does to which host, and a link to it in the network settings. */
function RuleLine({ env, rule }: { env: string; rule: Rule }) {
  const where = [
    rule.method && rule.method !== "*" ? rule.method : "",
    rule.pathPrefix && rule.pathPrefix !== "/" ? rule.pathPrefix : "",
  ]
    .filter(Boolean)
    .join(" ")
  return (
    <li>
      <Link
        to="/e/$env/network"
        params={{ env }}
        search={{ rule: rule.id }}
        className="flex min-w-0 items-baseline gap-2 rounded-sm px-1.5 py-1 text-xs hover:bg-muted"
      >
        <span
          className={cn(
            "w-10 shrink-0",
            rule.action === "deny" && "text-destructive"
          )}
        >
          {actionWords[rule.action]}
        </span>
        <span className="min-w-0 flex-1 truncate font-mono">
          {rule.host}
          {rule.ports?.length ? `:${rule.ports.join(",")}` : ""}
          {where && <span className="text-muted-foreground"> {where}</span>}
        </span>
        {rule.sandboxId && (
          <span className="shrink-0 text-caption text-muted-foreground">
            one computer
          </span>
        )}
      </Link>
    </li>
  )
}

/** The Rules row under Network: the rules scoped to the teammate, and the environment's in a fold. */
export function TeammateRules({ env, id }: { env: string; id: string }) {
  const r = useTeammateRules(env, id)
  return (
    <>
      <p className="text-xs text-muted-foreground">
        What its computers may reach besides the level for new hosts. Its own
        rules come first; the environment's apply to every teammate.
      </p>
      {r.own.length === 0 ? (
        <p className="text-xs text-muted-foreground">None of its own yet.</p>
      ) : (
        <ul aria-label="Its own rules" className="grid">
          {r.own.map((rule) => (
            <RuleLine key={rule.id} env={env} rule={rule} />
          ))}
        </ul>
      )}
      {r.environment.length > 0 && (
        <Collapsible>
          <CollapsibleTrigger className="group flex items-center gap-1 text-xs text-muted-foreground hover:text-foreground">
            <CaretRightIcon className="size-3 transition-transform group-data-[panel-open]:rotate-90" />
            {r.environment.length} from the environment
          </CollapsibleTrigger>
          <CollapsibleContent>
            <ul aria-label="The environment's rules" className="mt-1 grid">
              {r.environment.map((rule) => (
                <RuleLine key={rule.id} env={env} rule={rule} />
              ))}
            </ul>
          </CollapsibleContent>
        </Collapsible>
      )}
      <div>
        <Button
          size="sm"
          variant="outline"
          render={
            <Link
              to="/e/$env/network"
              params={{ env }}
              search={{ scope: "teammate" }}
            />
          }
        >
          Edit in Network settings
          <ArrowRightIcon />
        </Button>
      </div>
    </>
  )
}

/**
 * The Studio repository row, on by default (internal/gitdefault). On, Studio keeps a git repository
 * for the teammate that its computers clone at ~/studio, and checks every push to it.
 */
export function TeammateRepository({
  env,
  teammate,
  onFiles,
}: {
  env: string
  teammate: Teammate
  /** Opens the repository's files. */
  onFiles?: () => void
}) {
  const queryClient = useQueryClient()
  const set = $api.useMutation(
    "put",
    "/api/environments/{env}/teammates/{id}/repository",
    {
      onSuccess: () =>
        queryClient.invalidateQueries({
          queryKey: ["get", "/api/environments/{env}/teammates"],
        }),
      onError: (err) =>
        toast.error("Could not change it", { description: errorMessage(err) }),
    }
  )
  return (
    <>
      <label className="flex items-start gap-2 text-xs">
        <Checkbox
          className="mt-0.5"
          checked={teammate.studioRepo}
          disabled={set.isPending}
          onCheckedChange={(on) =>
            set.mutate({
              params: { path: { env, id: teammate.id } },
              body: { on: on === true },
            })
          }
        />
        <span>
          Keep a Studio repository
          <span className="block text-caption text-muted-foreground">
            A git repository its computers clone at ~/studio for notes, reports
            and projects. Studio checks every push and says what to fix. Its
            memory and its settings live there too, unless you move them back.
          </span>
        </span>
      </label>
      {teammate.studioRepo && onFiles && (
        <div>
          <Button size="sm" variant="outline" onClick={onFiles}>
            <GitBranchIcon /> Open the files
          </Button>
        </div>
      )}
      {teammate.studioRepo && <SettingsStorage env={env} teammate={teammate} />}
    </>
  )
}

const settingsAppliedPath =
  "/api/environments/{env}/teammates/{id}/settings/applied" as const
const settingsStoragePath =
  "/api/environments/{env}/teammates/{id}/settings/storage"

/**
 * Where the teammate's settings live: Studio's database, or files of its Studio repository
 * (soul.md, teammate.yaml, tasks/, network/rules.yaml) that Studio applies as they change on
 * main. There, an edit here is a commit by the user, and the teammate proposes a change as a
 * branch the user merges. The way back flips it; the files stay.
 */
function SettingsStorage({
  env,
  teammate,
}: {
  env: string
  teammate: Teammate
}) {
  const queryClient = useQueryClient()
  const [back, setBack] = useState(false)
  const inRepo = teammate.settingsStorage === "repository"
  const applied = $api.useQuery(
    "get",
    settingsAppliedPath,
    { params: { path: { env, id: teammate.id } } },
    { enabled: inRepo }
  )
  const pending = applied.data?.pending ?? []
  const move = $api.useMutation("put", settingsStoragePath, {
    onSuccess: (t) =>
      toast.success(
        t.settingsStorage === "repository"
          ? `${teammate.name}'s settings are files of its repository now`
          : `${teammate.name}'s settings are back in the database`
      ),
    onError: (err) =>
      toast.error("Could not move the settings", {
        description: errorMessage(err),
      }),
    onSettled: () =>
      Promise.all([
        queryClient.invalidateQueries({
          queryKey: ["get", "/api/environments/{env}/teammates"],
        }),
        queryClient.invalidateQueries({
          queryKey: ["get", settingsAppliedPath],
        }),
      ]),
  })
  const to = (storage: "repository" | "database") =>
    move.mutate({
      params: { path: { env, id: teammate.id } },
      body: { storage },
    })
  return (
    <section
      aria-label="Where its settings live"
      className="grid gap-2 border-t pt-3 text-xs"
    >
      <h4 className="font-medium">Its settings</h4>
      {inRepo ? (
        <>
          <p className="text-caption text-muted-foreground">
            Files of its repository: <span className="font-mono">soul.md</span>,{" "}
            <span className="font-mono">teammate.yaml</span>, its tasks and
            schedules in <span className="font-mono">tasks/</span>, and its
            rules in <span className="font-mono">network/rules.yaml</span> and{" "}
            <span className="font-mono">browser/rules.yaml</span>. Studio runs
            what main says; a change here is a commit by you, and{" "}
            {teammate.name} proposes one as a branch you merge.
          </p>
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
              {applied.data?.problem && (
                <p className="text-caption break-words text-muted-foreground">
                  {applied.data.problem}
                </p>
              )}
              <p className="text-caption text-muted-foreground">
                Studio runs these as they were before and tries again with every
                change of main. Fix the file on main, or change the setting
                here.
              </p>
            </div>
          )}
          <div>
            <Button
              size="sm"
              variant="outline"
              disabled={move.isPending}
              onClick={() => setBack(true)}
            >
              Move back to the database…
            </Button>
          </div>
        </>
      ) : (
        <>
          <p className="text-caption text-muted-foreground">
            In Studio&apos;s database. Moved into the repository, its
            instructions, settings, tasks, schedules and rules become files it
            reads with git and changes by proposals you merge. Its name, avatar,
            harness and approvals stay here.
          </p>
          <div>
            <Button
              size="sm"
              variant="outline"
              disabled={move.isPending}
              onClick={() => to("repository")}
            >
              {move.isPending && <Spinner />}
              Move settings into the repository
            </Button>
          </div>
        </>
      )}
      <AlertDialog open={back} onOpenChange={setBack}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Move the settings back?</AlertDialogTitle>
            <AlertDialogDescription>
              Studio keeps {teammate.name}'s settings as main&apos;s files say
              them now, in its database again. The files stay in the repository
              as notes, and a change to them no longer changes anything.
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
    </section>
  )
}

/** The Copy row: a copy of the teammate in another environment. */
export function CopyTeammate({
  env,
  teammate,
}: {
  env: string
  teammate: Teammate
}) {
  const [open, setOpen] = useState(false)
  return (
    <>
      <p className="text-xs text-muted-foreground">
        The copy keeps its name, role, avatar, instructions, agent, model, who
        it commits as and its approval setting. Its computers, chats, memory,
        secrets and keys stay here.
        {teammate.onItsOwn === "acts" &&
          ` ${teammate.name} acts on its own here; the copy only suggests its next steps until you turn Acts on there.`}
      </p>
      <div>
        <Button size="sm" variant="outline" onClick={() => setOpen(true)}>
          Copy to another environment…
        </Button>
      </div>
      <CopyTeammateDialog
        env={env}
        teammate={teammate}
        open={open}
        onOpenChange={setOpen}
      />
    </>
  )
}
