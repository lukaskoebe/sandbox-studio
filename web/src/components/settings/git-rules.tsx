import { useState } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { PlusIcon, SealCheckIcon } from "@phosphor-icons/react"
import { toast } from "sonner"
import { Ident } from "@/components/ident"
import { SectionHeader } from "@/components/section-header"
import { SettingRow, SettingsGroup } from "@/components/setting-row"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Input } from "@/components/ui/input"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { Spinner } from "@/components/ui/spinner"
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group"
import { $api, errorMessage, type Forge } from "@/lib/api/client"
import { canListRepositories } from "@/lib/forges"
import {
  gitActions,
  gitActionWords,
  ruleLabels,
  rulesLine,
  rulesOf,
  ruleValue,
  type GitRuleValue,
} from "@/lib/git-rules"
import { dated } from "@/lib/time"

const rulesPath = "/api/environments/{env}/git-rules"

type Repo = { forgeId: string; forge: string; repository: string }

function useRules(env: string) {
  const queryClient = useQueryClient()
  const params = { params: { path: { env } } }
  const rules = $api.useQuery("get", rulesPath, params)
  // The answer is the rules as they are now, so the switch doesn't jump back meanwhile.
  const options = {
    onSuccess: (now: NonNullable<typeof rules.data>) => {
      queryClient.setQueryData(
        $api.queryOptions("get", rulesPath, params).queryKey,
        now
      )
      void queryClient.invalidateQueries({
        queryKey: ["get", "/api/environments/{env}/grants"],
      })
    },
    onError: (err: unknown) =>
      toast.error("Could not change it", { description: errorMessage(err) }),
  }
  const set = $api.useMutation("put", rulesPath, options)
  const clear = $api.useMutation("delete", rulesPath, options)
  return { rules, set, clear }
}

/** Settings → Git forges: what agents may do on the forges without asking, or not at all. */
export function GitRulesSettings({
  env,
  forges,
}: {
  env: string
  forges: Forge[]
}) {
  const { rules, set, clear } = useRules(env)
  const [editing, setEditing] = useState<Repo>()
  const [adding, setAdding] = useState(false)
  const data = rules.data
  return (
    <section className="space-y-2" aria-label="What agents may do">
      <SectionHeader
        title="What agents may do"
        icon={SealCheckIcon}
        area="git"
      />
      <p className="text-xs text-muted-foreground">
        Ask holds it for your review, Allow lets it through and Deny refuses it.
        What went through without asking is in Activity.
      </p>
      {rules.isPending ? (
        <Spinner className="mx-auto block" />
      ) : rules.isError ? (
        <p className="text-xs text-muted-foreground" role="alert">
          Could not read the rules: {errorMessage(rules.error)}
        </p>
      ) : (
        <>
          <SettingsGroup label="Every repository">
            {gitActions.map((action) => {
              const value = ruleValue(data?.defaults[action])
              const { title, description } = gitActionWords[action]
              return (
                <SettingRow
                  key={action}
                  title={title}
                  description={description}
                  control={
                    <ToggleGroup
                      aria-label={title}
                      variant="outline"
                      size="sm"
                      value={[value]}
                      disabled={set.isPending}
                      onValueChange={(v) => {
                        const next = rulesOf(action).find((r) => r === v[0])
                        if (next && next !== value)
                          set.mutate({
                            params: { path: { env } },
                            body: { action, rule: next },
                          })
                      }}
                    >
                      {rulesOf(action).map((r) => (
                        <ToggleGroupItem key={r} value={r}>
                          {ruleLabels[r]}
                        </ToggleGroupItem>
                      ))}
                    </ToggleGroup>
                  }
                />
              )
            })}
          </SettingsGroup>
          <SettingsGroup
            label="Repositories with their own rules"
            aside={
              <Button
                variant="outline"
                size="xs"
                className="ml-auto"
                onClick={() => setAdding(true)}
              >
                <PlusIcon />
                Add repository
              </Button>
            }
          >
            {data?.repositories.length ? (
              data.repositories.map((r) => {
                return (
                  <div
                    key={`${r.forgeId}/${r.repository}`}
                    data-repository={r.repository}
                    className="flex flex-wrap items-center gap-x-3 gap-y-2 px-4 py-3 text-xs"
                  >
                    <div className="grid min-w-0 flex-1 basis-56 gap-0.5">
                      <Ident className="wrap-anywhere">{`${r.forge}/${r.repository}`}</Ident>
                      <span className="wrap-anywhere text-muted-foreground">
                        {rulesLine(r.rules)}
                      </span>
                      {gitActions
                        .filter((action) => r.until?.[action])
                        .map((action) => (
                          <span key={action} className="text-muted-foreground">
                            {gitActionWords[action].title}: allowed until{" "}
                            {dated(r.until?.[action] ?? "")}
                          </span>
                        ))}
                    </div>
                    <div className="flex items-center gap-1.5">
                      <Button
                        variant="outline"
                        size="sm"
                        aria-label={`Edit the rules of ${r.repository}`}
                        onClick={() => setEditing(r)}
                      >
                        Edit
                      </Button>
                      <Button
                        variant="ghost"
                        size="sm"
                        aria-label={`Remove the rules of ${r.repository}`}
                        disabled={clear.isPending}
                        onClick={() =>
                          clear.mutate({
                            params: {
                              path: { env },
                              query: {
                                forgeId: r.forgeId,
                                repository: r.repository,
                              },
                            },
                          })
                        }
                      >
                        Remove
                      </Button>
                    </div>
                  </div>
                )
              })
            ) : (
              <p className="px-4 py-3 text-xs text-muted-foreground">
                None yet: the rules above hold for every repository.
                &ldquo;Always allow&rdquo; on a request adds one here.
              </p>
            )}
          </SettingsGroup>
        </>
      )}
      {adding && (
        <PickRepository
          env={env}
          forges={forges}
          onClose={() => setAdding(false)}
          onPick={(r) => {
            setAdding(false)
            setEditing(r)
          }}
        />
      )}
      {editing && (
        <RepositoryRules
          env={env}
          repo={editing}
          onClose={() => setEditing(undefined)}
        />
      )}
    </section>
  )
}

/** Names the repository that is to have rules of its own. */
function PickRepository({
  env,
  forges,
  onPick,
  onClose,
}: {
  env: string
  forges: Forge[]
  onPick: (r: Repo) => void
  onClose: () => void
}) {
  const [picked, setPicked] = useState(forges[0]?.id ?? "")
  const [repository, setRepository] = useState("")
  const forge = forges.find((f) => f.id === picked)
  const known = $api.useQuery(
    "get",
    "/api/environments/{env}/forges/{id}/repositories",
    { params: { path: { env, id: picked } } },
    {
      enabled: !!forge && canListRepositories(forge),
      staleTime: 60_000,
      retry: false,
    }
  )
  // As a remote's path is written: without a slash around it, and without .git.
  const name = repository
    .trim()
    .replace(/^\/+|\/+$/g, "")
    .replace(/\.git$/, "")
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Rules for one repository</DialogTitle>
          <DialogDescription>
            Its rules go before those for every repository.
          </DialogDescription>
        </DialogHeader>
        <form
          className="grid min-w-0 gap-3 text-sm"
          onSubmit={(e) => {
            e.preventDefault()
            if (forge && name)
              onPick({ forgeId: forge.id, forge: forge.name, repository: name })
          }}
        >
          <label className="grid min-w-0 gap-1">
            <span className="text-xs text-muted-foreground">Forge</span>
            <Select
              value={picked}
              items={Object.fromEntries(forges.map((f) => [f.id, f.name]))}
              onValueChange={(v) => setPicked(v ?? "")}
            >
              <SelectTrigger
                size="sm"
                aria-label="Forge"
                className="w-full min-w-0"
              >
                <SelectValue placeholder="Pick a forge" />
              </SelectTrigger>
              <SelectContent>
                {forges.map((f) => (
                  <SelectItem key={f.id} value={f.id}>
                    {f.name}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </label>
          <label className="grid min-w-0 gap-1">
            <span className="text-xs text-muted-foreground">Repository</span>
            <Input
              list="rule-repositories"
              autoComplete="off"
              spellCheck={false}
              maxLength={300}
              className="font-mono"
              placeholder="owner/repository"
              value={repository}
              onChange={(e) => setRepository(e.target.value)}
            />
            <datalist id="rule-repositories">
              {(known.data ?? []).map((r) => (
                <option key={r.path} value={r.path} />
              ))}
            </datalist>
          </label>
          <DialogFooter>
            <Button type="button" variant="outline" onClick={onClose}>
              Cancel
            </Button>
            <Button type="submit" disabled={!forge || !name}>
              Choose its rules
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

/** One repository's rules, each its own or the environment's. A choice is saved as it is made. */
function RepositoryRules({
  env,
  repo,
  onClose,
}: {
  env: string
  repo: Repo
  onClose: () => void
}) {
  const { rules, set } = useRules(env)
  const own = rules.data?.repositories.find(
    (r) =>
      r.forgeId === repo.forgeId &&
      r.repository.toLowerCase() === repo.repository.toLowerCase()
  )
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle className="wrap-anywhere">
            Rules of {repo.repository}
          </DialogTitle>
          <DialogDescription>
            On {repo.forge}. Each change is saved at once.
          </DialogDescription>
        </DialogHeader>
        <ul className="grid min-w-0 divide-y text-sm">
          {gitActions.map((action) => {
            const { title } = gitActionWords[action]
            const value = own?.rules[action] ?? "default"
            const items: Record<string, string> = {
              default: `As everywhere: ${ruleLabels[ruleValue(rules.data?.defaults[action])]}`,
            }
            for (const r of rulesOf(action)) items[r] = ruleLabels[r]
            return (
              <li
                key={action}
                className="flex min-w-0 items-center justify-between gap-x-3 gap-y-1 py-2 max-sm:flex-col max-sm:items-stretch"
              >
                <span className="min-w-0">{title}</span>
                <Select
                  value={value}
                  items={items}
                  disabled={set.isPending || rules.isPending}
                  onValueChange={(v) => {
                    if (!v || v === value) return
                    set.mutate({
                      params: { path: { env } },
                      body: {
                        forgeId: repo.forgeId,
                        repository: repo.repository,
                        action,
                        rule: v as GitRuleValue | "default",
                      },
                    })
                  }}
                >
                  <SelectTrigger
                    size="sm"
                    aria-label={title}
                    className="w-full sm:w-44"
                  >
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {Object.entries(items).map(([v, label]) => (
                      <SelectItem key={v} value={v}>
                        {label}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </li>
            )
          })}
        </ul>
        <DialogFooter>
          <Button onClick={onClose}>Done</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
