import { useNavigate } from "@tanstack/react-router"
import { useState, type ReactNode } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import {
  ArrowsLeftRightIcon,
  BrowserIcon,
  CheckSquareIcon,
  ClockIcon,
  CopyIcon,
  FastForwardIcon,
  GitBranchIcon,
  GlobeIcon,
  HourglassMediumIcon,
  KeyIcon,
  ListChecksIcon,
  SparkleIcon,
  TrashIcon,
  type Icon,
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
import { BackToSetup } from "@/components/back-to-setup"
import { BrowserSettings } from "@/components/browser-settings"
import { AlwaysApproveTasks } from "@/components/always-approve-tasks"
import { AutoSave } from "@/components/auto-save"
import { DisclosureGroup, DisclosureRow } from "@/components/disclosure-row"
import {
  TeammateLevelPicker,
  securityLevels,
  useEnvironmentLevel,
} from "@/components/security-level"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import {
  FallbackSummary,
  TeammateFallback,
} from "@/components/teammate-fallback"
import { TeammateForm } from "@/components/teammate-form"
import { TeammateHeartbeat } from "@/components/teammate-heartbeat"
import {
  OnItsOwnSummary,
  TeammateOnItsOwn,
} from "@/components/teammate-on-its-own"
import { TeammateTurns, TurnsSummary } from "@/components/teammate-turns"
import { TeammateSecrets } from "@/components/teammate-secrets"
import {
  CopyTeammate,
  MemorySummary,
  RulesSummary,
  TaskSummary,
  TeammateKnowledge,
  TeammateRepository,
  TeammateRules,
  TeammateTaskList,
} from "@/components/teammate/knowledge"
import { $api, errorMessage, type Teammate } from "@/lib/api/client"
import { heartbeatSentence } from "@/lib/tasks"
import { isTerminalOnly } from "@/lib/teammates"

/**
 * A teammate's settings as rows in the profile card's look, each with its current value, that
 * open one at a time: who it is, which agent it runs, the git identity it commits with, its
 * approvals and soul; what it knows and works on; then its check-ins, what it does about new
 * hosts, the rules it has, its browser and secrets. The open row is in the URL: ?open=checkins.
 */
export function TeammateSettings({
  env,
  id,
  open,
  onOpen: setOpen,
  onView,
  fromSetup,
}: {
  env: string
  id: string
  open?: string
  onOpen: (section: string | undefined) => void
  /** Turns the sheet into the teammate's memory or tasks. */
  onView: (
    view: "memory" | "tasks" | "repository",
    /** The page, group or file to open in it. */
    section?: string,
    /** The settings row its back button returns to; the view's own when none. */
    row?: string
  ) => void
  /** Opened from the setup steps, which it links back to. */
  fromSetup?: boolean
}) {
  const teammates = $api.useQuery("get", "/api/environments/{env}/teammates", {
    params: { path: { env } },
  })
  const providers = $api.useQuery("get", "/api/environments/{env}/providers", {
    params: { path: { env } },
  })
  const row = (
    section: string,
    icon: Icon,
    title: string,
    summary: ReactNode
  ) => ({
    id: `teammate-${section}`,
    icon,
    title,
    summary,
    open: open === section,
    onOpenChange: (on: boolean) => setOpen(on ? section : undefined),
  })

  // The Network group's place for the form's approvals row, which the form's state keeps.
  const [approvalsIn, setApprovalsIn] = useState<HTMLElement | null>(null)

  const teammate = teammates.data?.find((p) => p.id === id)
  if (!teammate || !providers.data) return null
  // A terminal-only teammate gets no turns from Studio (components/terminal-only.tsx).
  const terminal = isTerminalOnly(
    providers.data.find((p) => p.id === teammate.providerId)?.kind
  )

  return (
    // Closing the sheet leaves the settings as going to another page does.
    <AutoSave leaves={(search) => search.profile !== "settings"}>
      <div className="grid max-w-3xl grid-cols-1">
        {fromSetup && <BackToSetup step="teammate" />}
        <DisclosureGroup title="Profile">
          <TeammateForm
            key={teammate.id}
            env={env}
            teammate={teammate}
            providers={providers.data}
            // The settings say Saved themselves.
            onSaved={() => undefined}
            sections={{ open, onOpen: setOpen }}
            approvalsIn={approvalsIn}
          />
        </DisclosureGroup>
        <DisclosureGroup title="Knowledge">
          <DisclosureRow
            {...row(
              "memory",
              SparkleIcon,
              "Memory",
              <MemorySummary env={env} id={id} />
            )}
          >
            <TeammateKnowledge
              env={env}
              teammate={teammate}
              onMemory={() => onView("memory")}
              onFiles={(path) => onView("repository", path, "memory")}
            />
          </DisclosureRow>
          <DisclosureRow
            {...row(
              "tasks",
              CheckSquareIcon,
              "Tasks",
              <TaskSummary env={env} id={id} />
            )}
          >
            <TeammateTaskList
              env={env}
              teammate={teammate}
              onTasks={() => onView("tasks")}
            />
            <AlwaysApproveTasks env={env} teammate={teammate} />
          </DisclosureRow>
          <DisclosureRow
            {...row(
              "repository",
              GitBranchIcon,
              "Studio repository",
              teammate.studioRepo
                ? teammate.memoryStorage === "repository"
                  ? "On, at ~/studio, with its memory"
                  : "On, at ~/studio"
                : "Off"
            )}
          >
            <TeammateRepository
              env={env}
              teammate={teammate}
              onFiles={() => onView("repository")}
            />
          </DisclosureRow>
        </DisclosureGroup>
        <DisclosureGroup title="Network">
          <DisclosureRow
            {...row(
              "network",
              GlobeIcon,
              "New hosts",
              <LevelSummary env={env} teammate={teammate} />
            )}
          >
            <p className="text-xs text-muted-foreground">
              The security level of this teammate's computers: what happens when
              one connects to a host that no rule covers.
            </p>
            <TeammateLevelPicker env={env} teammate={teammate} />
          </DisclosureRow>
          <div ref={setApprovalsIn} className="contents" />
          <DisclosureRow
            {...row(
              "rules",
              ListChecksIcon,
              "Rules",
              <RulesSummary env={env} id={id} />
            )}
          >
            <TeammateRules env={env} id={id} />
          </DisclosureRow>
        </DisclosureGroup>
        <DisclosureGroup title="Routine and access">
          <DisclosureRow
            {...row(
              "checkins",
              ClockIcon,
              "Check-ins",
              terminal
                ? "Not with terminal only"
                : teammate.heartbeat
                  ? heartbeatSentence(teammate.heartbeat)
                  : "Off"
            )}
          >
            {terminal ? (
              <p className="text-xs/relaxed text-muted-foreground">
                {teammate.name} signs in inside its computer, so Studio
                can&apos;t start its turns: no check-ins, scheduled tasks or
                reminders. An Anthropic API key under Model brings them back.
              </p>
            ) : (
              <TeammateHeartbeat env={env} teammate={teammate} />
            )}
          </DisclosureRow>
          {!terminal && (
            <DisclosureRow
              {...row(
                "on-its-own",
                FastForwardIcon,
                "On its own",
                <OnItsOwnSummary env={env} teammate={teammate} />
              )}
            >
              <TeammateOnItsOwn env={env} teammate={teammate} />
            </DisclosureRow>
          )}
          {!terminal && (
            <DisclosureRow
              {...row(
                "fallback",
                ArrowsLeftRightIcon,
                "Fallback",
                <FallbackSummary env={env} id={id} providers={providers.data} />
              )}
            >
              <TeammateFallback
                env={env}
                teammate={teammate}
                providers={providers.data}
              />
            </DisclosureRow>
          )}
          {!terminal && (
            <DisclosureRow
              {...row(
                "turns",
                HourglassMediumIcon,
                "Turns of the day",
                <TurnsSummary env={env} id={id} />
              )}
            >
              <TeammateTurns env={env} teammate={teammate} />
            </DisclosureRow>
          )}
          <DisclosureRow
            {...row(
              "browser",
              BrowserIcon,
              "Browser",
              teammate.browserStealth ? "Stealth mode on" : "Stealth mode off"
            )}
          >
            <BrowserSettings env={env} teammate={teammate} />
          </DisclosureRow>
          <DisclosureRow
            {...row(
              "secrets",
              KeyIcon,
              "Secrets",
              "Its own, its computers' and the environment's"
            )}
          >
            <TeammateSecrets env={env} teammate={teammate} />
          </DisclosureRow>
          <DisclosureRow
            {...row(
              "copy",
              CopyIcon,
              "Copy to another environment",
              "Its profile, without its memory or computers"
            )}
          >
            <CopyTeammate env={env} teammate={teammate} />
          </DisclosureRow>
        </DisclosureGroup>
        <div className="pt-3">
          <DisclosureRow
            {...row(
              "delete",
              TrashIcon,
              `Delete ${teammate.name}`,
              "Its computers must be deleted first"
            )}
            destructive
          >
            <p className="text-xs text-muted-foreground">
              Its tasks, apps, secrets and network rules go with it, and its
              Studio repository with the artifacts in it.
            </p>
            <div>
              <DeleteTeammate env={env} teammate={teammate} />
            </div>
          </DisclosureRow>
        </div>
      </div>
    </AutoSave>
  )
}

/** The teammate's security level, or the environment's it follows. */
export function LevelSummary({
  env,
  teammate,
}: {
  env: string
  teammate: Teammate
}) {
  const environment = useEnvironmentLevel(env)
  const own = securityLevels.find((l) => l.value === teammate.securityLevel)
  const inherited = securityLevels.find((l) => l.value === environment.level)
  if (own) return <>{own.label}</>
  return (
    <>
      {inherited
        ? `${inherited.label}, the environment's`
        : "The environment's level"}
    </>
  )
}

function DeleteTeammate({
  env,
  teammate,
}: {
  env: string
  teammate: Teammate
}) {
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const remove = $api.useMutation(
    "delete",
    "/api/environments/{env}/teammates/{id}",
    {
      onSuccess: () => navigate({ to: "/e/$env/teammates", params: { env } }),
      onSettled: () => {
        queryClient.invalidateQueries({
          queryKey: ["get", "/api/environments/{env}/teammates"],
        })
        queryClient.invalidateQueries({
          queryKey: ["get", "/api/environments/{env}/rules"],
        })
      },
      onError: (err) =>
        toast.error("Could not delete the teammate", {
          description: errorMessage(err),
        }),
    }
  )

  return (
    <AlertDialog>
      <AlertDialogTrigger render={<Button variant="destructive" size="sm" />}>
        <TrashIcon />
        Delete teammate
      </AlertDialogTrigger>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>Delete {teammate.name}?</AlertDialogTitle>
          <AlertDialogDescription>
            Its tasks with their schedules, its apps, the secrets and network
            rules for it alone, and its Studio repository with the artifacts in
            it are deleted too. This can&apos;t be undone. Its computers must be
            deleted first.
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel>Cancel</AlertDialogCancel>
          <AlertDialogAction
            variant="destructive"
            disabled={remove.isPending}
            onClick={() =>
              remove.mutate({ params: { path: { env, id: teammate.id } } })
            }
          >
            {remove.isPending && <Spinner />}
            Delete
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}
