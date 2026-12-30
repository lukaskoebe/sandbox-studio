import { useState, type FormEvent } from "react"
import { Link } from "@tanstack/react-router"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import {
  CloudIcon,
  CopyIcon,
  KeyIcon,
  PlugsConnectedIcon,
  PlusIcon,
  SealCheckIcon,
  TrashIcon,
  WarningIcon,
  XIcon,
} from "@phosphor-icons/react"
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogTrigger,
} from "@/components/ui/alert-dialog"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Field, FieldError, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { Spinner } from "@/components/ui/spinner"
import { Switch } from "@/components/ui/switch"
import {
  stickyEnd,
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table"
import { cn } from "@/lib/utils"
import { Ident } from "@/components/ident"
import {
  APIFields,
  checkRefused,
  ForgeDialog,
  HostKeyCheck,
  PublicKeyNotice,
  SkipCheck,
  type Scanned,
} from "@/components/forge-dialog"
import { GitRulesSettings } from "@/components/settings/git-rules"
import { SettingsPage } from "@/components/settings/page"
import { EmptyState } from "@/components/empty-state"
import { SectionHeader } from "@/components/section-header"
import { SettingRow, SettingsGroup } from "@/components/setting-row"
import {
  $api,
  errorMessage,
  type AgentStatus,
  type Forge,
} from "@/lib/api/client"
import { copyText } from "@/lib/clipboard"
import {
  apiLabels,
  defaultAPIKind,
  defaultAPIURL,
  forgeHasAPI,
  kindLabels,
  remoteHost,
  type APIKind,
  type Auth,
} from "@/lib/forges"

/**
 * Settings → Git forges. addURL opens the Add forge dialog filled in from a repository URL;
 * onAdded is called when that dialog closes.
 */
export function GitSettings({
  env,
  addURL,
  onAdded,
}: {
  env: string
  addURL?: string
  onAdded?: () => void
}) {
  const [adding, setAdding] = useState(addURL !== undefined)
  const forges = $api.useQuery("get", "/api/environments/{env}/forges", {
    params: { path: { env } },
  })
  const list = forges.data ?? []
  const usesAgent = list.some((f) => f.auth === "agent")
  const agent = $api.useQuery("get", "/api/system/ssh-agent", undefined, {
    enabled: usesAgent,
  })

  return (
    <>
      <SettingsPage
        title="Git forges"
        actions={
          // While there are none, the empty list has the one button.
          list.length > 0 && (
            <Button size="sm" onClick={() => setAdding(true)}>
              <PlusIcon />
              Add forge
            </Button>
          )
        }
        intro={
          <>
            Computers reach your forges through Studio, which keeps their
            credentials and holds their pushes for your review.{" "}
            <a
              href="https://lukaskoebe.github.io/sandbox-studio/git-review/"
              target="_blank"
              rel="noreferrer"
              className="underline"
            >
              Learn more
            </a>
          </>
        }
      >
        <section className="space-y-2">
          <SectionHeader
            title="Forges"
            icon={CloudIcon}
            area="git"
            count={forges.data?.length || undefined}
          />
          {forges.isPending ? (
            <Spinner className="mx-auto block" />
          ) : list.length ? (
            <div className="rounded-lg ring-1 ring-foreground/10">
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>Name</TableHead>
                    <TableHead>Forge</TableHead>
                    <TableHead>Remote URL</TableHead>
                    <TableHead className={stickyEnd}>
                      <span className="sr-only">Actions</span>
                    </TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {list.map((f) => (
                    <ForgeRow
                      key={f.id}
                      env={env}
                      forge={f}
                      agent={agent.data}
                    />
                  ))}
                </TableBody>
              </Table>
            </div>
          ) : (
            <EmptyState
              icon={CloudIcon}
              title="No forges yet"
              action={
                <Button size="sm" onClick={() => setAdding(true)}>
                  <PlusIcon />
                  Add forge
                </Button>
              }
            >
              GitHub, a Forgejo instance such as Codeberg, or any git host over
              HTTPS or SSH.
            </EmptyState>
          )}
        </section>

        {list.length > 0 && <GitRulesSettings env={env} forges={list} />}

        <section className="space-y-2">
          <SectionHeader
            title="Commit signing"
            icon={SealCheckIcon}
            area="git"
          />
          <SettingsGroup>
            <CommitSigning env={env} />
          </SettingsGroup>
        </section>

        <p className="text-xs text-muted-foreground">
          The pushes, pull requests and signatures of computers are in{" "}
          <Link
            to="/e/$env/activity"
            params={{ env }}
            search={{ kind: "git" }}
            className="underline underline-offset-4"
          >
            Activity
          </Link>
          .
        </p>
      </SettingsPage>
      <ForgeDialog
        env={env}
        open={adding || addURL !== undefined}
        initialURL={addURL}
        onOpenChange={(open) => {
          setAdding(open)
          if (!open && addURL !== undefined) onAdded?.()
        }}
      />
    </>
  )
}

function ForgeRow({
  env,
  forge,
  agent,
}: {
  env: string
  forge: Forge
  agent?: AgentStatus
}) {
  const remote = `https://${remoteHost}/${forge.name}/<path>.git`
  const invalidate = useInvalidateForges()
  const [testing, setTesting] = useState(false)
  const [replacing, setReplacing] = useState(false)
  const [pinning, setPinning] = useState(false)
  const [settingAPI, setSettingAPI] = useState(false)
  const [keyAdded, setKeyAdded] = useState<Forge>()
  const switchAuth = $api.useMutation(
    "put",
    "/api/environments/{env}/forges/{id}/auth",
    {
      onSuccess: (res) => {
        invalidate()
        if (res.auth === "key") setKeyAdded(res)
      },
      onError: (err) =>
        toast.error("Could not change how Studio signs", {
          description: errorMessage(err),
        }),
    }
  )
  const dismissHint = $api.useMutation(
    "post",
    "/api/environments/{env}/forges/{id}/dismiss-agent-hint",
    { onSuccess: invalidate }
  )
  const switchTo = (auth: Auth) =>
    switchAuth.mutate({
      params: { path: { env, id: forge.id } },
      body: { auth },
    })
  return (
    <TableRow>
      <TableCell className="align-top">
        <Ident>{forge.name}</Ident>
      </TableCell>
      <TableCell className="align-top">
        <Ident>{forge.baseUrl}</Ident>
        <span className="ml-1.5 text-muted-foreground">
          {kindLabels[forge.kind]}
        </span>
        {forge.kind === "https" && forge.username && (
          <span className="ml-1.5 text-muted-foreground">
            as {forge.username}
          </span>
        )}
        {forge.kind === "ssh" && (
          <div className="mt-1 space-y-1 text-muted-foreground">
            <div>
              Host key{" "}
              {forge.hostKeyFingerprint && (
                <Ident copy>{forge.hostKeyFingerprint}</Ident>
              )}
            </div>
            {forge.hostKeyMismatch && (
              <div className="flex items-center gap-1 text-amber-600 dark:text-amber-400">
                <WarningIcon className="size-3 shrink-0" />
                The host offered <Ident>{forge.hostKeyMismatch}</Ident> instead.
                Check with the host&apos;s admin, then re-pin.
              </div>
            )}
            {forge.auth === "agent" ? (
              <>
                <div className="flex flex-wrap items-center gap-x-2">
                  Signs with your SSH agent.
                  <Button
                    variant="link"
                    size="xs"
                    disabled={switchAuth.isPending}
                    onClick={() => switchTo("key")}
                  >
                    Use a Studio key
                  </Button>
                </div>
                {agent && !agent.available && (
                  <div className="flex items-start gap-1 text-amber-600 dark:text-amber-400">
                    <WarningIcon className="mt-0.5 size-3 shrink-0" />
                    <span>{agentProblem(agent)}</span>
                  </div>
                )}
                {forge.agentSlowAt && !forge.agentHintDismissed && (
                  <div className="flex items-start gap-2 rounded-md bg-muted p-2 text-foreground">
                    <span className="min-w-0 flex-1">
                      Your SSH agent asked for confirmation. Set up a dedicated
                      key for Studio so fetches and pushes don&apos;t wait for
                      it.
                    </span>
                    <Button
                      size="xs"
                      disabled={switchAuth.isPending}
                      onClick={() => switchTo("key")}
                    >
                      Set up a Studio key
                    </Button>
                    <Button
                      variant="ghost"
                      size="icon-xs"
                      title="Dismiss"
                      aria-label="Dismiss"
                      disabled={dismissHint.isPending}
                      onClick={() =>
                        dismissHint.mutate({
                          params: { path: { env, id: forge.id } },
                        })
                      }
                    >
                      <XIcon />
                    </Button>
                  </div>
                )}
              </>
            ) : (
              <>
                <div className="flex items-center gap-1">
                  <span className="block max-w-80 truncate font-mono">
                    {forge.publicKey}
                  </span>
                  <Button
                    variant="ghost"
                    size="icon-xs"
                    title="Copy public key"
                    aria-label="Copy public key"
                    onClick={() => copy(forge.publicKey ?? "")}
                  >
                    <CopyIcon />
                  </Button>
                </div>
                <div className="flex flex-wrap items-center gap-x-2">
                  Signs with a Studio key.
                  <Button
                    variant="link"
                    size="xs"
                    disabled={switchAuth.isPending}
                    onClick={() => switchTo("agent")}
                  >
                    Use my SSH agent
                  </Button>
                </div>
              </>
            )}
            <div className="flex flex-wrap items-center gap-x-2">
              {forge.apiKind ? (
                <>
                  <span>
                    Pull requests through the {apiLabels[forge.apiKind]} API at{" "}
                    <Ident>{forge.apiUrl ?? ""}</Ident>.
                  </span>
                  <Button
                    variant="link"
                    size="xs"
                    onClick={() => setSettingAPI(true)}
                  >
                    Change
                  </Button>
                  <RemoveAPI env={env} forge={forge} />
                </>
              ) : (
                <>
                  No pull requests without the forge&apos;s API.
                  <Button
                    variant="link"
                    size="xs"
                    onClick={() => setSettingAPI(true)}
                  >
                    Add an API token
                  </Button>
                </>
              )}
            </div>
          </div>
        )}
      </TableCell>
      {/* Takes the width left and truncates, so the table fits rather than scrolls. */}
      <TableCell className="w-full max-w-0 min-w-40 align-top">
        <div className="flex items-center gap-1">
          <span
            className="block min-w-0 truncate font-mono text-muted-foreground"
            title={remote}
          >
            {remote}
          </span>
          <Button
            variant="ghost"
            size="icon-xs"
            title="Copy remote URL"
            aria-label="Copy remote URL"
            onClick={() => copy(remote)}
          >
            <CopyIcon />
          </Button>
        </div>
      </TableCell>
      <TableCell className={cn(stickyEnd, "align-top")}>
        <div className="flex justify-end gap-0.5">
          {forge.kind === "ssh" ? (
            <Button
              variant={forge.hostKeyMismatch ? "outline" : "ghost"}
              size="sm"
              onClick={() => setPinning(true)}
            >
              Re-pin
            </Button>
          ) : forge.kind === "local" ? null : (
            <Button
              variant="ghost"
              size="icon-sm"
              title="Replace token"
              onClick={() => setReplacing(true)}
            >
              <KeyIcon />
            </Button>
          )}
          <Button
            variant="ghost"
            size="icon-sm"
            title="Test forge"
            onClick={() => setTesting(true)}
          >
            <PlugsConnectedIcon />
          </Button>
          <DeleteForge env={env} forge={forge} />
        </div>
        <Dialog open={testing} onOpenChange={setTesting}>
          <DialogContent className="sm:max-w-xl lg:max-w-2xl">
            {testing && <TestForm env={env} forge={forge} />}
          </DialogContent>
        </Dialog>
        <Dialog open={replacing} onOpenChange={setReplacing}>
          <DialogContent className="sm:max-w-xl lg:max-w-2xl">
            {replacing && (
              <TokenForm
                env={env}
                forge={forge}
                onDone={() => setReplacing(false)}
              />
            )}
          </DialogContent>
        </Dialog>
        <Dialog open={settingAPI} onOpenChange={setSettingAPI}>
          <DialogContent className="sm:max-w-xl lg:max-w-2xl">
            {settingAPI && (
              <APIForm
                env={env}
                forge={forge}
                onDone={() => setSettingAPI(false)}
              />
            )}
          </DialogContent>
        </Dialog>
        <Dialog open={pinning} onOpenChange={setPinning}>
          <DialogContent className="sm:max-w-xl lg:max-w-2xl">
            {pinning && (
              <PinForm
                env={env}
                forge={forge}
                onDone={() => setPinning(false)}
              />
            )}
          </DialogContent>
        </Dialog>
        <Dialog
          open={keyAdded !== undefined}
          onOpenChange={(open) => {
            if (!open) setKeyAdded(undefined)
          }}
        >
          <DialogContent className="sm:max-w-xl lg:max-w-2xl">
            {keyAdded && (
              <PublicKeyNotice
                forge={keyAdded}
                onDone={() => setKeyAdded(undefined)}
              />
            )}
          </DialogContent>
        </Dialog>
      </TableCell>
    </TableRow>
  )
}

/** Why Studio can't use the SSH agent, as a sentence, and how to fix it. */
function agentProblem(st: { message?: string; fix?: string }) {
  const why = st.message ?? ""
  return `${why}${why && !/[.!?]$/.test(why) ? "." : ""} ${st.fix ?? ""}`.trim()
}

/** An SSH key type as ssh-keygen names it: ed25519, ed25519-sk, ecdsa, ecdsa-sk, rsa. */
function keyType(type: string) {
  const sk = type.startsWith("sk-")
  const name = type
    .replace(/^sk-/, "")
    .replace(/^ssh-/, "")
    .replace(/@openssh\.com$/, "")
    .replace(/^ecdsa-sha2-nistp\d+$/, "ecdsa")
  return sk ? `${name}-sk` : name
}

/** A key of the SSH agent as the key menu names it: its comment, else its type and fingerprint. */
function keyLabel(k: { type: string; fingerprint: string; comment?: string }) {
  const fp = `${k.fingerprint.replace(/^SHA256:/, "").slice(0, 12)}…`
  if (!k.type) return k.comment || fp
  return k.comment
    ? `${k.comment} (${keyType(k.type)})`
    : `${keyType(k.type)} ${fp}`
}

/**
 * Commit signing: Studio signs the commits made in your name in computers with a key of your
 * SSH agent, which never enters them. Off until you turn it on.
 */
function CommitSigning({ env }: { env: string }) {
  const queryClient = useQueryClient()
  const signing = $api.useQuery("get", "/api/environments/{env}/git-signing", {
    params: { path: { env } },
  })
  const agent = $api.useQuery("get", "/api/system/ssh-agent")
  const identity = $api.useQuery("get", "/api/system/git-identity")
  const set = $api.useMutation("put", "/api/environments/{env}/git-signing", {
    onSuccess: () =>
      queryClient.invalidateQueries({
        queryKey: ["get", "/api/environments/{env}/git-signing"],
      }),
    onError: (err) =>
      toast.error("Could not change commit signing", {
        description: errorMessage(err),
      }),
  })
  const st = signing.data
  const keys = agent.data?.keys ?? []
  const chosen = st?.fingerprint ?? keys.at(0)?.fingerprint ?? ""
  const held = keys.some((k) => k.fingerprint === chosen)
  // The chosen key stays in the menu when the agent no longer holds it.
  const options: Record<string, string> = Object.fromEntries(
    keys.map((k) => [k.fingerprint, keyLabel(k)])
  )
  if (st?.fingerprint && !held)
    options[st.fingerprint] =
      `${keyLabel({ type: "", fingerprint: st.fingerprint, comment: st.comment })} · not in the agent`
  const change = (enabled: boolean, fingerprint = chosen) =>
    set.mutate({ params: { path: { env } }, body: { enabled, fingerprint } })
  const noEmail = identity.data && !identity.data.email

  return (
    <SettingRow
      icon={SealCheckIcon}
      area="git"
      title="Sign my commits"
      description="Studio signs the commits made in your name, in your own computers and by teammates that commit as you, with a key of your SSH agent on this machine. The key never enters a computer; a hardware key or password manager may ask you to confirm each signature. Add the key to your forge as a signing key, and it shows the commits as verified."
      control={
        <div className="flex items-center gap-2">
          <Select
            value={chosen}
            onValueChange={(v) => v && change(!!st?.enabled, v)}
            items={options}
            disabled={!st || set.isPending || !Object.keys(options).length}
          >
            <SelectTrigger
              size="sm"
              aria-label="Signing key"
              className="w-48 max-w-full"
            >
              <SelectValue placeholder="No key" />
            </SelectTrigger>
            <SelectContent>
              {Object.entries(options).map(([fp, label]) => (
                <SelectItem key={fp} value={fp}>
                  {label}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          <Switch
            aria-label="Sign my commits"
            checked={!!st?.enabled}
            disabled={!st || set.isPending || (!st.enabled && !chosen)}
            onCheckedChange={(enabled) => change(enabled)}
          />
        </div>
      }
    >
      {agent.data && !agent.data.available && (
        <p className="flex items-start gap-1.5 text-amber-600 dark:text-amber-400">
          <WarningIcon className="mt-0.5 size-3.5 shrink-0" />
          <span>{agentProblem(agent.data)}</span>
        </p>
      )}
      {st?.enabled && st.fingerprint && agent.data?.available && !held && (
        <p className="flex items-start gap-1.5 text-amber-600 dark:text-amber-400">
          <WarningIcon className="mt-0.5 size-3.5 shrink-0" />
          <span>
            Your SSH agent no longer holds this key, so commits fail to sign.
            Add it with <code className="font-mono">ssh-add</code>, or choose
            another.
          </span>
        </p>
      )}
      {st?.enabled && noEmail && (
        <p className="flex items-start gap-1.5 text-amber-600 dark:text-amber-400">
          <WarningIcon className="mt-0.5 size-3.5 shrink-0" />
          <span>
            Studio signs only commits in your name, and this machine has none:
            set{" "}
            <code className="font-mono">git config --global user.email</code>.
          </span>
        </p>
      )}
      {st?.enabled && st.publicKey && st.fingerprint && (
        <p className="flex flex-wrap items-center gap-x-2 gap-y-1 text-muted-foreground">
          <span className="min-w-0 break-all">
            Signs as <Ident>{st.fingerprint}</Ident>
          </span>
          <Button
            size="xs"
            variant="outline"
            onClick={() => void copy(st.publicKey ?? "")}
          >
            <CopyIcon />
            Copy public key
          </Button>
        </p>
      )}
    </SettingRow>
  )
}

function useInvalidateForges() {
  const queryClient = useQueryClient()
  return () =>
    queryClient.invalidateQueries({
      queryKey: ["get", "/api/environments/{env}/forges"],
    })
}

function expiry(at: string) {
  const days = Math.floor((new Date(at).getTime() - Date.now()) / 86_400_000)
  const text =
    days < 0
      ? "The token has expired."
      : days === 0
        ? "The token expires today."
        : `The token expires in ${days} ${days === 1 ? "day" : "days"}.`
  return (
    <span
      className={
        days < 14
          ? "text-amber-600 dark:text-amber-400"
          : "text-muted-foreground"
      }
    >
      {text}
    </span>
  )
}

function TestForm({ env, forge }: { env: string; forge: Forge }) {
  const [repo, setRepo] = useState("")
  const test = $api.useMutation(
    "post",
    "/api/environments/{env}/forges/{id}/test",
    {
      onError: (err) =>
        toast.error("Could not test the forge", {
          description: errorMessage(err),
        }),
    }
  )
  const res = test.data
  const local = forge.kind === "local"
  const needsRepo = !forgeHasAPI(forge) && !local
  const submit = (e: FormEvent) => {
    e.preventDefault()
    test.mutate({
      params: { path: { env, id: forge.id } },
      body: { repo: repo.trim() || undefined },
    })
  }
  return (
    <form onSubmit={submit} className="grid gap-4">
      <DialogHeader>
        <DialogTitle>Test {forge.name}</DialogTitle>
        <DialogDescription>
          {local
            ? "Studio checks the folder, and lists the branches of a repository in it if you name one."
            : needsRepo
              ? "Studio lists the branches of a repository with its credential."
              : "Studio asks the forge whose token it has, and lists the branches of a repository if you name one."}
        </DialogDescription>
      </DialogHeader>
      <Field>
        <FieldLabel htmlFor="forge-test-repo">Repository</FieldLabel>
        <Input
          id="forge-test-repo"
          value={repo}
          placeholder={
            local
              ? "repo (optional)"
              : needsRepo
                ? "group/project"
                : "owner/repo (optional)"
          }
          autoComplete="off"
          onChange={(e) => setRepo(e.target.value)}
        />
      </Field>
      {res &&
        (res.ok ? (
          <p className="text-xs/relaxed">
            {forge.name} works.
            {res.user && ` The token belongs to ${res.user}.`}
            {res.repo && (
              <>
                {" "}
                <Ident>{res.repo}</Ident> has {res.branches ?? 0}{" "}
                {res.branches === 1 ? "branch" : "branches"}.
              </>
            )}{" "}
            {res.expiresAt && expiry(res.expiresAt)}
            {res.pushRefused && (
              <span className="mt-1.5 block text-amber-600 dark:text-amber-400">
                Pushes would be refused: {res.pushRefused}
              </span>
            )}
          </p>
        ) : (
          <FieldError>{res.message}</FieldError>
        ))}
      <DialogFooter>
        <Button
          type="submit"
          disabled={test.isPending || (needsRepo && repo.trim() === "")}
        >
          {test.isPending && <Spinner />}
          Test
        </Button>
      </DialogFooter>
    </form>
  )
}

function TokenForm({
  env,
  forge,
  onDone,
}: {
  env: string
  forge: Forge
  onDone: () => void
}) {
  const invalidate = useInvalidateForges()
  const [token, setToken] = useState("")
  const replace = $api.useMutation(
    "put",
    "/api/environments/{env}/forges/{id}/token",
    {
      onSuccess: () => {
        invalidate()
        toast.success(`Replaced the token of ${forge.name}`)
        onDone()
      },
    }
  )
  return (
    <form
      onSubmit={(e) => {
        e.preventDefault()
        replace.mutate({
          params: { path: { env, id: forge.id } },
          body: { token },
        })
      }}
      className="grid gap-4"
    >
      <DialogHeader>
        <DialogTitle>Replace the token of {forge.name}</DialogTitle>
        <DialogDescription>
          Pushes and fetches use the new token from now on.
        </DialogDescription>
      </DialogHeader>
      <Field>
        <FieldLabel htmlFor="forge-new-token">Access token</FieldLabel>
        <Input
          id="forge-new-token"
          type="password"
          value={token}
          autoComplete="off"
          onChange={(e) => setToken(e.target.value)}
        />
      </Field>
      {replace.error && <FieldError>{errorMessage(replace.error)}</FieldError>}
      <DialogFooter>
        <Button type="submit" disabled={token === "" || replace.isPending}>
          {replace.isPending && <Spinner />}
          Replace token
        </Button>
      </DialogFooter>
    </form>
  )
}

/** Gives an SSH forge an API with a token, or changes the one it has. */
function APIForm({
  env,
  forge,
  onDone,
}: {
  env: string
  forge: Forge
  onDone: () => void
}) {
  const invalidate = useInvalidateForges()
  const [kind, setKind] = useState<APIKind | "">(
    forge.apiKind ?? defaultAPIKind(forge.baseUrl)
  )
  const [url, setURL] = useState(forge.apiUrl ?? defaultAPIURL(forge.baseUrl))
  const [token, setToken] = useState("")
  const [skipCheck, setSkipCheck] = useState(false)
  const save = $api.useMutation(
    "put",
    "/api/environments/{env}/forges/{id}/api",
    {
      onSuccess: () => {
        invalidate()
        toast.success(`${forge.name} has pull requests now`)
        onDone()
      },
    }
  )
  return (
    <form
      onSubmit={(e) => {
        e.preventDefault()
        if (kind)
          save.mutate({
            params: { path: { env, id: forge.id } },
            body: {
              kind,
              baseUrl: url.trim(),
              token,
              ...(skipCheck ? { skipCheck } : {}),
            },
          })
      }}
      className="grid gap-4"
    >
      <DialogHeader>
        <DialogTitle>
          {forge.apiKind ? "Change the API" : "Add an API token"} of{" "}
          {forge.name}
        </DialogTitle>
        <DialogDescription>
          git keeps going over SSH. Through the API, Studio lists the
          forge&apos;s repositories, and agents read, review and open pull
          requests, with your approval.
        </DialogDescription>
      </DialogHeader>
      {/* A skipped check is for what the check refused, not for what the user typed since. */}
      <APIFields
        sshAddress={forge.baseUrl}
        kind={kind}
        onKind={(k) => {
          setKind(k)
          setSkipCheck(false)
        }}
        url={url}
        onURL={(u) => {
          setURL(u)
          setSkipCheck(false)
        }}
        token={token}
        onToken={(t) => {
          setToken(t)
          setSkipCheck(false)
        }}
      />
      {save.error && <FieldError>{errorMessage(save.error)}</FieldError>}
      {checkRefused(save.error) && (
        <SkipCheck checked={skipCheck} onCheckedChange={setSkipCheck} />
      )}
      <DialogFooter>
        <Button
          type="submit"
          disabled={
            !kind || url.trim() === "" || token === "" || save.isPending
          }
        >
          {save.isPending && <Spinner />}
          Save
        </Button>
      </DialogFooter>
    </form>
  )
}

function RemoveAPI({ env, forge }: { env: string; forge: Forge }) {
  const invalidate = useInvalidateForges()
  const remove = $api.useMutation(
    "delete",
    "/api/environments/{env}/forges/{id}/api",
    {
      onSuccess: invalidate,
      onError: (err) =>
        toast.error("Could not remove the API", {
          description: errorMessage(err),
        }),
    }
  )
  return (
    <AlertDialog>
      <AlertDialogTrigger render={<Button variant="link" size="xs" />}>
        Remove
      </AlertDialogTrigger>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>Remove the API of {forge.name}?</AlertDialogTitle>
          <AlertDialogDescription>
            Studio forgets its token. git over SSH keeps working; pull requests
            and the list of repositories stop.
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel>Cancel</AlertDialogCancel>
          <AlertDialogAction
            variant="destructive"
            disabled={remove.isPending}
            onClick={() =>
              remove.mutate({ params: { path: { env, id: forge.id } } })
            }
          >
            {remove.isPending && <Spinner />}
            Remove
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}

function PinForm({
  env,
  forge,
  onDone,
}: {
  env: string
  forge: Forge
  onDone: () => void
}) {
  const invalidate = useInvalidateForges()
  const [scanned, setScanned] = useState<Scanned>()
  const [confirmed, setConfirmed] = useState(false)
  const pin = $api.useMutation(
    "put",
    "/api/environments/{env}/forges/{id}/host-key",
    {
      onSuccess: () => {
        invalidate()
        toast.success(`Pinned the host key of ${forge.name}`)
        onDone()
      },
    }
  )
  return (
    <form
      onSubmit={(e) => {
        e.preventDefault()
        if (scanned)
          pin.mutate({
            params: { path: { env, id: forge.id } },
            body: { hostKey: scanned.key },
          })
      }}
      className="grid gap-4"
    >
      <DialogHeader>
        <DialogTitle>Re-pin the host key of {forge.name}</DialogTitle>
        <DialogDescription>
          Pinned now:{" "}
          {forge.hostKeyFingerprint && (
            <Ident>{forge.hostKeyFingerprint}</Ident>
          )}
          . Only re-pin a key the host&apos;s admin confirms: a changed key can
          mean someone is intercepting the connection.
        </DialogDescription>
      </DialogHeader>
      <HostKeyCheck
        env={env}
        baseUrl={forge.baseUrl}
        scanned={scanned}
        onScanned={(s) => {
          setScanned(s)
          setConfirmed(false)
        }}
        confirmed={confirmed}
        onConfirmed={setConfirmed}
      />
      {pin.error && <FieldError>{errorMessage(pin.error)}</FieldError>}
      <DialogFooter>
        <Button type="submit" disabled={!confirmed || pin.isPending}>
          {pin.isPending && <Spinner />}
          Pin host key
        </Button>
      </DialogFooter>
    </form>
  )
}

async function copy(text: string) {
  try {
    await copyText(text)
    toast.success("Copied")
  } catch {
    toast.error("Could not copy")
  }
}

function DeleteForge({ env, forge }: { env: string; forge: Forge }) {
  const queryClient = useQueryClient()
  const remove = $api.useMutation(
    "delete",
    "/api/environments/{env}/forges/{id}",
    {
      onSettled: () => {
        queryClient.invalidateQueries({
          queryKey: ["get", "/api/environments/{env}/forges"],
        })
      },
      onError: (err) =>
        toast.error("Could not remove the forge", {
          description: errorMessage(err),
        }),
    }
  )
  return (
    <AlertDialog>
      <AlertDialogTrigger
        render={<Button variant="ghost" size="icon-sm" title="Remove forge" />}
      >
        <TrashIcon />
      </AlertDialogTrigger>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>Remove {forge.name}?</AlertDialogTitle>
          <AlertDialogDescription>
            Studio forgets its token or key. Pending pushes to it can no longer
            be approved.
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel>Cancel</AlertDialogCancel>
          <AlertDialogAction
            variant="destructive"
            disabled={remove.isPending}
            onClick={() =>
              remove.mutate({ params: { path: { env, id: forge.id } } })
            }
          >
            {remove.isPending && <Spinner />}
            Remove
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}
