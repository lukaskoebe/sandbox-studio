import { useState } from "react"
import { Link } from "@tanstack/react-router"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import { CloudArrowUpIcon, WarningIcon } from "@phosphor-icons/react"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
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
import { SettingRow } from "@/components/setting-row"
import { $api, errorMessage, type Forge } from "@/lib/api/client"
import type { components } from "@/lib/api/schema.gen"
import { canListRepositories, forgeHasAPI } from "@/lib/forges"
import { useOnDevice } from "@/lib/remote"
import { ago } from "@/lib/time"

const copyPath = "/api/environments/{env}/settings/repository/copy" as const

type Branch = components["schemas"]["CopyBranch"]

/**
 * The copy of the environment's repository and its teammates' on a forge of the user's: one
 * private repository, a branch each, pushed one way within a minute or two of a change. Where
 * it goes is this computer's to say.
 */
export function RepositoryCopySection({ env }: { env: string }) {
  const queryClient = useQueryClient()
  const onDevice = useOnDevice()
  const [open, setOpen] = useState(false)
  const params = { path: { env } }
  const copy = $api.useQuery(
    "get",
    copyPath,
    { params },
    {
      refetchInterval: 15_000,
    }
  )
  const refresh = () =>
    queryClient.invalidateQueries({ queryKey: ["get", copyPath] })
  const push = $api.useMutation(
    "post",
    "/api/environments/{env}/settings/repository/copy/push",
    {
      onSuccess: (s) => {
        const failed = s.repositories.filter((r) => r.error).length
        if (failed === 0) toast.success("The copy is up to date")
      },
      onError: (err) =>
        toast.error("Could not copy", { description: errorMessage(err) }),
      onSettled: refresh,
    }
  )
  const stop = $api.useMutation("delete", copyPath, {
    onSuccess: () =>
      toast.success("Stopped. What was copied stays where it is."),
    onError: (err) =>
      toast.error("Could not stop the copy", {
        description: errorMessage(err),
      }),
    onSettled: refresh,
  })
  const on = !!copy.data?.forgeId
  const repositories = copy.data?.repositories ?? []
  return (
    <SettingRow
      icon={CloudArrowUpIcon}
      title="A copy elsewhere"
      description={
        on
          ? "Studio pushes each repository to a branch of this one, within a minute or two of a change. It never overwrites what it didn't push itself."
          : "The Studio repositories, the environment's and each teammate's, are on this computer's disk only. Studio can keep a copy in a private repository on one of your forges."
      }
      control={
        <Button
          size="sm"
          variant="outline"
          disabled={onDevice || !copy.data || stop.isPending}
          title={onDevice ? "Only on this computer" : undefined}
          onClick={() => (on ? stop.mutate({ params }) : setOpen(true))}
        >
          {stop.isPending && <Spinner />}
          {on ? "Stop copying" : "Set up…"}
        </Button>
      }
    >
      {on && (
        <div className="grid min-w-0 gap-2 text-xs">
          <p className="min-w-0">
            To{" "}
            <span className="font-mono wrap-anywhere">
              {copy.data?.forge}/{copy.data?.repository}
            </span>
          </p>
          {repositories.length === 0 && (
            <p className="text-muted-foreground">
              Nothing to copy yet: no teammate keeps a Studio repository, and
              the environment&apos;s settings aren&apos;t in one.
            </p>
          )}
          <ul aria-label="Copied repositories" className="grid min-w-0 gap-1.5">
            {repositories.map((r) => (
              <CopyLine key={r.branch ?? r.teammateId ?? ""} r={r} />
            ))}
          </ul>
          <Button
            size="sm"
            variant="outline"
            className="justify-self-start"
            disabled={push.isPending || repositories.length === 0}
            onClick={() => push.mutate({ params })}
          >
            {push.isPending && <Spinner />}
            Copy now
          </Button>
        </div>
      )}
      {open && (
        <CopyDialog
          env={env}
          repositories={repositories}
          onClose={() => setOpen(false)}
          onSaved={refresh}
        />
      )}
    </SettingRow>
  )
}

/** One repository of the copy: its branch, and when it was copied or why it wasn't. */
function CopyLine({ r }: { r: Branch }) {
  return (
    <li className="grid min-w-0 gap-0.5">
      <div className="flex min-w-0 flex-wrap items-baseline gap-x-2">
        <span className="min-w-0 truncate font-medium">
          {r.setup
            ? "What sets it up again"
            : r.teammateId
              ? r.name
              : `${r.name} (settings)`}
        </span>
        {r.branch && (
          <span className="min-w-0 truncate font-mono text-caption text-muted-foreground">
            {r.branch}
          </span>
        )}
        <span className="text-caption text-muted-foreground">
          {r.pushedAt ? `copied ${ago(r.pushedAt)}` : "not copied yet"}
          {r.pushedAt && r.pending && !r.error && ", changed since"}
        </span>
      </div>
      {r.error && (
        <p className="flex min-w-0 items-start gap-1.5">
          <WarningIcon className="size-4 shrink-0 text-amber-700 dark:text-amber-400" />
          <span className="min-w-0 break-words">
            Not copied
            {r.failingSince && ` since ${ago(r.failingSince)}`}: {r.error}
          </span>
        </p>
      )}
    </li>
  )
}

/** The forge and the repository a copy is in, as the user picks them. */
export function useCopyPlace(env: string) {
  const forges = $api.useQuery("get", "/api/environments/{env}/forges", {
    params: { path: { env } },
  })
  const [picked, setPicked] = useState("")
  const [repository, setRepository] = useState("")
  const list = forges.data ?? []
  const forge: Forge | undefined =
    list.find((f) => f.id === picked) ??
    (list.length === 1 ? list[0] : undefined)
  const known = $api.useQuery(
    "get",
    "/api/environments/{env}/forges/{id}/repositories",
    { params: { path: { env, id: forge?.id ?? "" } } },
    {
      enabled: !!forge && canListRepositories(forge),
      staleTime: 60_000,
      retry: false,
    }
  )
  const choices = (known.data ?? []).filter(
    (r) => r.private || forge?.kind === "local"
  )
  return { forges, list, forge, setPicked, repository, setRepository, choices }
}

/** The two fields of useCopyPlace. */
export function CopyPlaceFields({
  place,
  onChange,
  onForge,
}: {
  place: ReturnType<typeof useCopyPlace>
  onChange: () => void
  onForge?: () => void
}) {
  const { list, forge, setPicked, repository, setRepository, choices } = place
  const items = Object.fromEntries(list.map((f) => [f.id, f.name]))
  return (
    <>
      <label className="grid min-w-0 gap-1">
        <span className="text-xs text-muted-foreground">Forge</span>
        <Select
          value={forge?.id ?? ""}
          items={items}
          onValueChange={(v) => {
            if (typeof v !== "string") return
            setPicked(v)
            onForge?.()
            onChange()
          }}
        >
          <SelectTrigger
            size="sm"
            aria-label="Forge"
            className="w-full min-w-0"
          >
            <SelectValue placeholder="Pick a forge" />
          </SelectTrigger>
          <SelectContent>
            {list.map((f) => (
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
          list="copy-repositories"
          autoComplete="off"
          spellCheck={false}
          className="font-mono"
          placeholder="owner/studio-copy"
          value={repository}
          onChange={(e) => {
            setRepository(e.target.value)
            onChange()
          }}
        />
        <datalist id="copy-repositories">
          {choices.map((r) => (
            <option key={r.path} value={r.path} />
          ))}
        </datalist>
      </label>
    </>
  )
}

/** Where the copy goes, after what it holds was said. */
function CopyDialog({
  env,
  repositories,
  onClose,
  onSaved,
}: {
  env: string
  repositories: Branch[]
  onClose: () => void
  onSaved: () => void
}) {
  const place = useCopyPlace(env)
  const { forge, repository, list, forges } = place
  const [mine, setMine] = useState(false)
  // Studio asks a forge with an API who may read the repository; the others take the user's word.
  const asks = !!forge && !forgeHasAPI(forge) && forge.kind !== "local"
  const save = $api.useMutation("put", copyPath, {
    onSuccess: () => {
      toast.success("Studio copies the repositories from now on")
      onSaved()
      onClose()
    },
  })
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Keep a copy of the Studio repositories</DialogTitle>
          <DialogDescription>
            Make an empty private repository on your forge, and name it here.
          </DialogDescription>
        </DialogHeader>
        <form
          className="grid min-w-0 gap-3 text-sm"
          onSubmit={(e) => {
            e.preventDefault()
            if (!forge) return
            save.mutate({
              params: { path: { env } },
              body: {
                forgeId: forge.id,
                repository: repository.trim(),
                private: asks && mine,
              },
            })
          }}
        >
          <div className="grid gap-1 rounded-md border p-2 text-xs">
            <p className="font-medium">What goes there</p>
            <p className="text-muted-foreground">
              Everything on the main branch of{" "}
              {repositories.length > 0
                ? repositories
                    .map((r) => (r.teammateId ? r.name : "the environment"))
                    .join(", ")
                : "the environment and each teammate that keeps a repository"}
              , later ones too: memory, notes, projects and reports, tasks,
              settings, network rules with their hosts, and the activity log,
              and what sets it all up again, such as the names of your providers
              and secrets. No secret&apos;s value: Studio&apos;s checks keep
              those out of the repositories. Your teammates&apos; computers
              can&apos;t reach the copy through Studio.
            </p>
          </div>
          {forges.data && list.length === 0 && (
            <p className="text-xs">
              This environment has no forge yet.{" "}
              <Link
                to="/e/$env/settings/forges"
                params={{ env }}
                className="underline"
              >
                Add one
              </Link>{" "}
              whose credential may push.
            </p>
          )}
          {list.length > 0 && (
            <>
              <CopyPlaceFields
                place={place}
                onChange={() => save.reset()}
                onForge={() => setMine(false)}
              />
              {asks && (
                <label className="flex items-start gap-2 text-xs">
                  <Checkbox
                    checked={mine}
                    onCheckedChange={(on) => setMine(on)}
                  />
                  <span>
                    It is private: nobody else reads it. Studio can&apos;t ask{" "}
                    {forge.name}.
                  </span>
                </label>
              )}
              {forge?.auth === "agent" && (
                <p className="text-xs text-muted-foreground">
                  {forge.name} signs with your SSH agent. If it asks you to
                  confirm each use, it will ask for every copy.
                </p>
              )}
            </>
          )}
          {save.isError && (
            <p role="alert" className="text-xs break-words text-destructive">
              {errorMessage(save.error)}
            </p>
          )}
          <DialogFooter>
            <Button type="button" variant="outline" onClick={onClose}>
              Cancel
            </Button>
            <Button
              type="submit"
              disabled={
                !forge ||
                !repository.trim() ||
                (asks && !mine) ||
                save.isPending
              }
            >
              {save.isPending && <Spinner />}
              Start copying
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
