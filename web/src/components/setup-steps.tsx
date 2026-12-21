import {
  createContext,
  useContext,
  useId,
  useState,
  type ReactNode,
} from "react"
import { createPortal } from "react-dom"
import { Link } from "@tanstack/react-router"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import { PlusIcon } from "@phosphor-icons/react"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
import {
  Field,
  FieldDescription,
  FieldError,
  FieldLabel,
} from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Spinner } from "@/components/ui/spinner"
import { ForgeDialog } from "@/components/forge-dialog"
import {
  SecurityLevelPicker,
  useEnvironmentLevel,
} from "@/components/security-level"
import { HostChecks } from "@/components/runtime-card"
import { DeleteSandboxButton } from "@/components/sandbox-options-menu"
import { SandboxProgress } from "@/components/sandbox-progress"
import { HostLoginOffers, type HostOffer } from "@/components/host-logins"
import { ProviderDialog } from "@/components/provider-dialog"
import {
  AllowClaudeHosts,
  ExceptionNote,
  TerminalOnlyChips,
} from "@/components/terminal-only"
import { StatusBadge } from "@/components/status-badge"
import {
  ModelChoice,
  firstModel,
  type ModelPick,
} from "@/components/model-choice"
import { TeammateAvatar } from "@/components/teammate-avatar"
import { Ident } from "@/components/ident"
import {
  CloneRepositories,
  RepositoryChecklist,
  type RepoChoice,
} from "@/components/clone-repositories"
import {
  $api,
  errorMessage,
  type Provider,
  type Teammate,
} from "@/lib/api/client"
import {
  isSubscription,
  isTerminalOnly,
  kindLabels,
  harnessLabels,
} from "@/lib/teammates"
import type { SetupKey } from "@/lib/setup"

/**
 * Where a step puts its main button: the wizard's row of Back and Skip, so the main button
 * is always last on the right. Without it, the button stays in the step's body.
 */
export const SetupActions = createContext<HTMLElement | null>(null)

/** The body of one step of the guided setup. Each one uses the forms the settings pages use. */
export function SetupStepBody({ step, env }: { step: SetupKey; env: string }) {
  switch (step) {
    case "doctor":
      return (
        <Column>
          <Hint>
            Studio checks the host it runs on. A failed check names its fix;
            skip it to come back later.
          </Hint>
          <HostChecks />
        </Column>
      )
    case "provider":
      return <ProviderStep env={env} />
    case "teammate":
      return <TeammateStep env={env} />
    case "git":
      return <GitStep env={env} />
    case "network":
      return <NetworkLevelStep env={env} />
    case "sandbox":
      return <SandboxStep env={env} />
  }
}

function Column({ children }: { children: ReactNode }) {
  return <div className="grid grid-cols-1 gap-3">{children}</div>
}

function Hint({ children }: { children: ReactNode }) {
  return <p className="text-xs/relaxed text-muted-foreground">{children}</p>
}

/**
 * The network level step: the environment's level, which new environments start at guarded. It
 * can be changed later on the Network page, so going through the step is the step.
 */
function NetworkLevelStep({ env }: { env: string }) {
  const { level, saving, setLevel } = useEnvironmentLevel(env)
  return (
    <Column>
      <Hint>
        Computers reach the internet through Studio. This sets how many hosts
        may connect without asking. Change it later in Network.
      </Hint>
      <SecurityLevelPicker
        env={env}
        value={level}
        onChange={(v) => {
          if (v) setLevel(v)
        }}
        disabled={saving}
      />
      <a
        href="https://lukaskoebe.github.io/sandbox-studio/network/"
        target="_blank"
        rel="noreferrer"
        className="w-fit text-xs underline underline-offset-4"
      >
        Learn more
      </a>
    </Column>
  )
}

function ProviderStep({ env }: { env: string }) {
  const providers = $api.useQuery("get", "/api/environments/{env}/providers", {
    params: { path: { env } },
  })
  // The add dialog: open, and with the kind and name of a login on this computer.
  const [adding, setAdding] = useState<{ offer?: HostOffer } | null>(null)
  const [signingIn, setSigningIn] = useState<Provider>()
  const list = providers.data ?? []
  return (
    <Column>
      <Hint>
        Teammates reach a model through a provider: an API key, or a
        subscription. Keys are sealed on arrival, and computers only ever see a
        placeholder.
      </Hint>
      {!list.length && providers.data && (
        <FirstProviderChoice
          env={env}
          onOther={(offer) => setAdding({ offer })}
        />
      )}
      {list.length ? (
        <ul className="divide-y rounded-md ring-1 ring-foreground/10">
          {list.map((p) => (
            <li key={p.id} className="flex items-center gap-2 p-2.5 text-xs">
              <span className="font-medium">{p.name}</span>
              <span className="text-muted-foreground">
                {kindLabels[p.kind]}
              </span>
              {isSubscription(p.kind) && p.state !== "ready" && (
                <Button
                  size="xs"
                  variant="outline"
                  className="ml-auto"
                  onClick={() => setSigningIn(p)}
                >
                  Sign in
                </Button>
              )}
            </li>
          ))}
        </ul>
      ) : null}
      <HostLoginOffers
        env={env}
        providers={list}
        onUse={(offer) => setAdding({ offer })}
      />
      {list.length > 0 && (
        <div>
          <Button size="sm" variant="outline" onClick={() => setAdding({})}>
            <PlusIcon />
            Add provider
          </Button>
        </div>
      )}
      <ProviderDialog
        env={env}
        offer={adding?.offer}
        open={!!adding}
        onOpenChange={(open) => !open && setAdding(null)}
      />
      <ProviderDialog
        env={env}
        provider={signingIn}
        open={!!signingIn}
        onOpenChange={(open) => !open && setSigningIn(undefined)}
      />
    </Column>
  )
}

/**
 * The first provider's choice (mock A of the Claude subscription plan): a Claude subscription,
 * which runs Claude Code in the computer's terminal and signs in there, an Anthropic API key,
 * or another provider. The subscription is added at once, as it has nothing to type; the others
 * open the provider dialog.
 */
function FirstProviderChoice({
  env,
  onOther,
}: {
  env: string
  onOther: (offer?: HostOffer) => void
}) {
  const queryClient = useQueryClient()
  const actions = useContext(SetupActions)
  const [choice, setChoice] = useState<"claude" | "key" | "other">("claude")
  const add = $api.useMutation("post", "/api/environments/{env}/providers", {
    onSuccess: () => {
      queryClient.invalidateQueries({
        queryKey: ["get", "/api/environments/{env}/providers"],
      })
      queryClient.invalidateQueries({ queryKey: ["get", "/api/setup"] })
    },
    onError: (err) =>
      toast.error("Could not add the provider", {
        description: errorMessage(err),
      }),
  })
  const options = [
    {
      key: "claude" as const,
      title: "Claude subscription",
      plans: "Pro, Max, Team",
      hint: "Runs Claude Code in the computer's terminal. You sign in there, in Claude Code itself; nothing to paste here.",
    },
    {
      key: "key" as const,
      title: "Anthropic API key",
      hint: "Chats and terminal. The key stays on this machine; computers see a placeholder.",
    },
    {
      key: "other" as const,
      title: "Another provider",
      hint: "OpenAI key, ChatGPT subscription, or an OpenAI-compatible endpoint such as a local model.",
    },
  ]
  const button = (
    <Button
      size={actions ? "default" : "sm"}
      disabled={add.isPending}
      onClick={() => {
        if (choice === "claude")
          add.mutate({
            params: { path: { env } },
            body: { name: "Claude", kind: "claude_terminal" },
          })
        else if (choice === "key")
          onOther({ kind: "anthropic_api", name: "Anthropic" })
        else onOther()
      }}
    >
      {add.isPending && <Spinner />}
      {choice === "claude"
        ? "Use my Claude subscription"
        : choice === "key"
          ? "Add an API key…"
          : "Choose a provider…"}
    </Button>
  )
  return (
    <div className="grid gap-2">
      <p className="text-xs">Which AI runs your first teammate?</p>
      <div
        role="radiogroup"
        aria-label="Which AI runs your first teammate"
        className="grid gap-1.5"
      >
        {options.map((o) => (
          <label
            key={o.key}
            className="grid cursor-pointer grid-cols-[auto_1fr] gap-x-2.5 gap-y-1 rounded-(--radius) border bg-muted/30 px-3 py-2 text-xs has-checked:border-primary has-checked:bg-card has-focus-visible:ring-2 has-focus-visible:ring-ring/30"
          >
            <input
              type="radio"
              name="first-provider"
              className="mt-0.5 accent-primary"
              checked={choice === o.key}
              onChange={() => setChoice(o.key)}
            />
            <span className="font-heading font-semibold">
              {o.title}
              {o.plans && (
                <span className="font-normal text-muted-foreground">
                  {" · "}
                  {o.plans}
                </span>
              )}
            </span>
            <span className="col-start-2 text-muted-foreground">{o.hint}</span>
            {o.key === "claude" && (
              <span className="col-start-2">
                <TerminalOnlyChips />
              </span>
            )}
          </label>
        ))}
      </div>
      {choice === "claude" && <ExceptionNote />}
      {actions ? createPortal(button, actions) : <div>{button}</div>}
    </div>
  )
}

function TeammateStep({ env }: { env: string }) {
  const teammates = $api.useQuery("get", "/api/environments/{env}/teammates", {
    params: { path: { env } },
  })
  const providers = $api.useQuery("get", "/api/environments/{env}/providers", {
    params: { path: { env } },
  })
  // Nothing is offered before the list is here: a list still loading isn't fetched again when Iris
  // is added, and its empty answer would keep the offer up.
  if (teammates.isPending || providers.isPending) return <Spinner />
  const first = teammates.data?.[0]
  if (first) return <TeammateRow env={env} teammate={first} />
  if (!providers.data?.length)
    return (
      <Hint>Add a provider first; Studio then suggests a teammate for it.</Hint>
    )
  return <IrisOffer env={env} providers={providers.data} />
}

/**
 * The default teammate, Iris, as Studio would add it: on the first provider's usual model,
 * which Change picks another of. Nothing is added until Add Iris.
 */
function IrisOffer({ env, providers }: { env: string; providers: Provider[] }) {
  const queryClient = useQueryClient()
  const actions = useContext(SetupActions)
  const [picked, setPicked] = useState<ModelPick>()
  const [changing, setChanging] = useState(false)
  const pick = picked ?? firstModel(providers)
  const terminal = isTerminalOnly(
    providers.find((p) => p.id === pick?.providerId)?.kind
  )
  const [allowClaude, setAllowClaude] = useState(true)
  const [repository, setRepository] = useState(false)
  const keep = $api.useMutation(
    "put",
    "/api/environments/{env}/teammates/{id}/repository",
    {
      onSuccess: () =>
        queryClient.invalidateQueries({
          queryKey: ["get", "/api/environments/{env}/teammates"],
        }),
      onError: (err) =>
        toast.error("Could not turn on its Studio repository", {
          description: errorMessage(err),
        }),
    }
  )
  const add = $api.useMutation(
    "post",
    "/api/environments/{env}/teammates/default",
    {
      onSuccess: (iris) => {
        if (repository)
          keep.mutate({
            params: { path: { env, id: iris.id } },
            body: { on: true },
          })
        queryClient.invalidateQueries({
          queryKey: ["get", "/api/environments/{env}/teammates"],
        })
        queryClient.invalidateQueries({ queryKey: ["get", "/api/setup"] })
      },
      onError: (err) =>
        toast.error("Could not add Iris", { description: errorMessage(err) }),
    }
  )
  const button = (
    <Button
      size={actions ? "default" : "sm"}
      disabled={add.isPending}
      onClick={() =>
        add.mutate({
          params: { path: { env } },
          body: pick
            ? {
                providerId: pick.providerId,
                harness: pick.harness,
                model: pick.model || undefined,
                allowClaude: (terminal && allowClaude) || undefined,
              }
            : {},
        })
      }
    >
      {add.isPending && <Spinner />}
      Add Iris
    </Button>
  )
  return (
    <Column>
      <div className="flex items-center gap-3 rounded-md p-2.5 text-xs ring-1 ring-foreground/10">
        <TeammateAvatar name="Iris" className="size-7 shrink-0 text-caption" />
        <div className="grid min-w-0">
          <span className="font-medium">Iris</span>
          <span className="truncate text-muted-foreground">
            Generalist engineer
            {pick && <> · {harnessLabels[pick.harness]}</>}
            {pick?.model && <> · {pick.model}</>}
          </span>
        </div>
        <Button
          size="xs"
          variant="ghost"
          className="ml-auto"
          aria-expanded={changing}
          onClick={() => setChanging(!changing)}
        >
          Change
        </Button>
      </div>
      {changing && (
        <Field>
          <FieldLabel htmlFor="setup-teammate-model">Model</FieldLabel>
          <ModelChoice
            id="setup-teammate-model"
            providers={providers}
            value={pick}
            onChange={setPicked}
          />
        </Field>
      )}
      {terminal && (
        <AllowClaudeHosts checked={allowClaude} onChange={setAllowClaude} />
      )}
      <label className="flex items-start gap-2 text-xs/relaxed">
        <Checkbox
          className="mt-0.5"
          checked={repository}
          onCheckedChange={(on) => setRepository(on === true)}
        />
        <span>
          Keep a Studio repository (recommended)
          <span className="block text-muted-foreground">
            A git repository on this machine for the notes, reports and pages
            Iris makes. You see them in Studio, and they outlive its computers.
          </span>
        </span>
      </label>
      <Hint>
        Studio adds Iris now. Rename it or pick another face later, in its
        settings.
      </Hint>
      {actions ? createPortal(button, actions) : button}
    </Column>
  )
}

function TeammateRow({ env, teammate }: { env: string; teammate: Teammate }) {
  return (
    <Column>
      <Hint>
        {teammate.name} is this environment&apos;s first teammate. Change its
        model or instructions in its settings.
      </Hint>
      <div className="flex items-center gap-3 rounded-md p-2.5 text-xs ring-1 ring-foreground/10">
        <span className="font-medium">{teammate.name}</span>
        <span className="text-muted-foreground">
          {harnessLabels[teammate.harness]}
        </span>
        {teammate.model && <Ident>{teammate.model}</Ident>}
        <Link
          to="/e/$env/teammates/$id"
          params={{ env, id: teammate.id }}
          search={{ profile: "settings", from: "setup" }}
          className="ml-auto underline underline-offset-4"
        >
          Edit
        </Link>
      </div>
    </Column>
  )
}

function GitStep({ env }: { env: string }) {
  const agent = $api.useQuery("get", "/api/system/ssh-agent")
  const forges = $api.useQuery("get", "/api/environments/{env}/forges", {
    params: { path: { env } },
  })
  const [adding, setAdding] = useState(false)
  const status = agent.data
  const keys = status?.keys?.length ?? 0
  return (
    <Column>
      <Hint>
        Computers fetch and push through Studio, which holds the credentials and
        keeps each push for your review. Without a forge, git stays local to the
        computer.
      </Hint>
      {status && (
        <p className="text-xs">
          {status.available ? (
            <>
              The SSH agent is available with {keys}{" "}
              {keys === 1 ? "key" : "keys"}.
            </>
          ) : (
            <>
              <span className="text-muted-foreground">
                {status.message ?? "The SSH agent is not available."}
              </span>{" "}
              {status.fix}
            </>
          )}
        </p>
      )}
      {forges.data?.length ? (
        <ul className="divide-y rounded-md ring-1 ring-foreground/10">
          {forges.data.map((f) => (
            <li key={f.id} className="flex items-center gap-2 p-2.5 text-xs">
              <span className="font-medium">{f.name}</span>
              <Ident>{f.baseUrl}</Ident>
            </li>
          ))}
        </ul>
      ) : (
        <p className="text-xs text-muted-foreground">No forge yet.</p>
      )}
      <div>
        <Button size="sm" variant="outline" onClick={() => setAdding(true)}>
          <PlusIcon />
          Add forge
        </Button>
      </div>
      <ForgeDialog env={env} open={adding} onOpenChange={setAdding} />
    </Column>
  )
}

/** A sandbox's name: lowercase letters, digits and dashes, as the create dialog takes it. */
const sandboxName = /^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$/

function SandboxStep({ env }: { env: string }) {
  const queryClient = useQueryClient()
  const sandboxes = $api.useQuery(
    "get",
    "/api/environments/{env}/sandboxes",
    { params: { path: { env } } },
    { refetchInterval: 3000 }
  )
  const teammates = $api.useQuery("get", "/api/environments/{env}/teammates", {
    params: { path: { env } },
  })
  const [name, setName] = useState("")
  // Repositories picked with the sandbox, cloned once it runs.
  const [repos, setRepos] = useState<RepoChoice[]>([])
  const create = $api.useMutation("post", "/api/environments/{env}/sandboxes", {
    onSuccess: () => {
      queryClient.invalidateQueries({
        queryKey: ["get", "/api/environments/{env}/sandboxes"],
      })
      queryClient.invalidateQueries({ queryKey: ["get", "/api/setup"] })
    },
    onError: (err) =>
      toast.error("Could not create the computer", {
        description: errorMessage(err),
      }),
  })
  const invalid = name !== "" && !sandboxName.test(name)
  const actions = useContext(SetupActions)
  const formId = useId()
  const latest = [...(sandboxes.data ?? [])]
    .sort((a, b) => b.createdAt.localeCompare(a.createdAt))
    .at(0)

  if (latest) {
    const building = latest.status === "creating" || latest.status === "failed"
    return (
      <Column>
        {building ? (
          <SandboxProgress
            sandbox={latest}
            action={
              latest.status === "failed" ? (
                <DeleteSandboxButton env={env} sandbox={latest} />
              ) : undefined
            }
          />
        ) : (
          <div className="flex items-center gap-3 text-xs">
            <Ident>{latest.name}</Ident>
            <StatusBadge sandbox={latest} />
          </div>
        )}
        {!building && (
          <div>
            <Button
              size="sm"
              variant="outline"
              render={
                <Link
                  to="/e/$env/sandboxes/$id"
                  params={{ env, id: latest.id }}
                  search={{ from: "setup" }}
                />
              }
            >
              Open computer
            </Button>
          </div>
        )}
        {!building && (
          <CloneRepositories env={env} sandbox={latest} queued={repos} />
        )}
      </Column>
    )
  }

  const owner = teammates.data?.[0]
  const submit = (
    <Button
      size={actions ? "default" : "sm"}
      type="submit"
      form={formId}
      disabled={!name || invalid || create.isPending}
    >
      {create.isPending && <Spinner />}
      Create computer
    </Button>
  )
  return (
    <form
      id={formId}
      className="grid gap-3"
      onSubmit={(e) => {
        e.preventDefault()
        if (!name || invalid) return
        create.mutate({
          params: { path: { env } },
          body: { name, teammateId: owner?.id },
        })
      }}
    >
      <Hint>
        A Linux VM with Docker and a persistent workspace. Its progress shows
        here, and the workspace opens once it runs.
        {owner && <> It is {owner.name}&apos;s.</>}
      </Hint>
      <Field data-invalid={invalid || undefined}>
        <FieldLabel htmlFor="setup-sandbox-name">Name</FieldLabel>
        <Input
          id="setup-sandbox-name"
          autoComplete="off"
          placeholder="my-project"
          value={name}
          aria-invalid={invalid}
          onChange={(e) => setName(e.target.value.toLowerCase())}
        />
        {invalid ? (
          <FieldError>
            Lowercase letters, digits and dashes; up to 40 characters.
          </FieldError>
        ) : (
          <FieldDescription>
            Also the computer&apos;s hostname.
          </FieldDescription>
        )}
      </Field>
      <RepositoryChecklist
        env={env}
        value={repos}
        onChange={setRepos}
        disabled={create.isPending}
      />
      {actions ? createPortal(submit, actions) : <div>{submit}</div>}
    </form>
  )
}
