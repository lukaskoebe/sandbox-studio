import { useState } from "react"
import { Link, useNavigate } from "@tanstack/react-router"
import { useQueryClient } from "@tanstack/react-query"
import { CloudArrowDownIcon } from "@phosphor-icons/react"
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
import { Spinner } from "@/components/ui/spinner"
import { SettingRow } from "@/components/setting-row"
import { ImportReport } from "@/components/settings/import-report"
import {
  CopyPlaceFields,
  useCopyPlace,
} from "@/components/settings/repository-copy"
import { $api, errorMessage } from "@/lib/api/client"
import type { components } from "@/lib/api/schema.gen"
import { useOnDevice } from "@/lib/remote"
import { ago } from "@/lib/time"

type Look = components["schemas"]["CopyLook"]
type SetUp = components["schemas"]["SetUpEnvironment"]

/**
 * A new environment from the copy another Studio keeps on a forge (RepositoryCopySection), such
 * as on a new computer. The copy is read first, and the user sees what it holds.
 */
export function SetUpFromCopySection({ env }: { env: string }) {
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const onDevice = useOnDevice()
  const [open, setOpen] = useState(false)
  const [made, setMade] = useState<SetUp>()
  return (
    <SettingRow
      icon={CloudArrowDownIcon}
      title="Set up from a copy"
      description="On a new computer, or in a second Studio: makes a new environment from the copy a Studio keeps on a forge, with its settings and the teammates, their memory, tasks and work. This environment stays as it is."
      control={
        <Button
          size="sm"
          variant="outline"
          disabled={onDevice}
          title={onDevice ? "Only on this computer" : undefined}
          onClick={() => setOpen(true)}
        >
          Choose a copy…
        </Button>
      }
    >
      {open && (
        <SetUpDialog
          env={env}
          onClose={() => setOpen(false)}
          onMade={(result) => {
            setOpen(false)
            setMade(result)
            void queryClient.invalidateQueries({
              queryKey: ["get", "/api/environments"],
            })
          }}
        />
      )}
      {made && (
        <ImportReport
          from="copy"
          result={made}
          problems={made.problems}
          onOpenChange={(o) => {
            if (!o) setMade(undefined)
          }}
          onOpen={() => {
            setMade(undefined)
            void navigate({
              to: "/e/$env",
              params: { env: made.environment.id },
            })
          }}
        />
      )}
    </SettingRow>
  )
}

function SetUpDialog({
  env,
  onClose,
  onMade,
}: {
  env: string
  onClose: () => void
  onMade: (result: SetUp) => void
}) {
  const place = useCopyPlace(env)
  const [pause, setPause] = useState(true)
  const look = $api.useMutation(
    "post",
    "/api/environments/{env}/settings/repository/setup/look"
  )
  const setUp = $api.useMutation(
    "post",
    "/api/environments/{env}/settings/repository/setup",
    { onSuccess: onMade }
  )
  const where = {
    forgeId: place.forge?.id ?? "",
    repository: place.repository.trim(),
  }
  const failed = setUp.error ?? look.error
  const busy = look.isPending || setUp.isPending
  return (
    <Dialog open onOpenChange={(o) => !o && !setUp.isPending && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Set up from a copy</DialogTitle>
          <DialogDescription>
            Name the private repository a Studio copies to. Use only one that
            nobody else can write to: its network rules and settings apply here.
          </DialogDescription>
        </DialogHeader>
        <form
          className="grid min-w-0 gap-3 text-sm"
          onSubmit={(e) => {
            e.preventDefault()
            if (busy) return
            const params = { path: { env } }
            if (look.data)
              setUp.mutate({
                params,
                body: { ...where, pauseSchedules: pause },
              })
            else look.mutate({ params, body: where })
          }}
        >
          {place.forges.data && place.list.length === 0 && (
            <p className="text-xs">
              This environment has no forge yet.{" "}
              <Link
                to="/e/$env/settings/forges"
                params={{ env }}
                className="underline"
              >
                Add the one
              </Link>{" "}
              the copy is on.
            </p>
          )}
          {place.list.length > 0 && !look.data && (
            <CopyPlaceFields place={place} onChange={() => look.reset()} />
          )}
          {look.data && (
            <Found look={look.data} pause={pause} onPause={setPause} />
          )}
          {failed && (
            <p role="alert" className="text-xs break-words text-destructive">
              {errorMessage(failed)}
            </p>
          )}
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              disabled={setUp.isPending}
              onClick={() => {
                if (!look.data) return onClose()
                look.reset()
                setUp.reset()
              }}
            >
              {look.data ? "Back" : "Cancel"}
            </Button>
            <Button
              type="submit"
              disabled={!where.forgeId || !where.repository || busy}
            >
              {busy && <Spinner />}
              {look.data ? "Set up" : "Look at it"}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

/** What the copy holds, before anything is made. */
function Found({
  look,
  pause,
  onPause,
}: {
  look: Look
  pause: boolean
  onPause: (on: boolean) => void
}) {
  return (
    <>
      <div className="grid min-w-0 gap-2 rounded-md border p-2 text-xs">
        <p className="min-w-0">
          <span className="font-medium">{look.name}</span>
          <span className="text-muted-foreground">
            {" "}
            from{" "}
            <span className="font-mono wrap-anywhere">{look.repository}</span>,
            last changed {ago(look.changedAt)}
          </span>
        </p>
        <ul aria-label="In the copy" className="grid min-w-0 gap-1">
          <li>
            Settings:{" "}
            <span className="text-muted-foreground">
              {look.settings
                ? "network, MCP servers, forges, templates and the names of the secrets"
                : "not in the copy, except providers and lasting rules"}
            </span>
          </li>
          {look.teammates.map((tm) => (
            <li key={tm.name} className="min-w-0">
              <span className="wrap-anywhere">{tm.name}</span>:{" "}
              <span className="text-muted-foreground">
                {tm.memory
                  ? "memory, tasks and work"
                  : tm.repository
                    ? "tasks and work, no memory"
                    : "only its settings"}
              </span>
            </li>
          ))}
        </ul>
        {!look.whole && (
          <p>
            An older Studio made this copy, so it doesn&apos;t say which agent
            and provider each teammate uses. Choose them afterwards.
          </p>
        )}
        <p className="text-muted-foreground">
          Not in a copy: computers, chats, keys, sign-ins and the values of
          secrets. Studio lists what to add.
        </p>
      </div>
      {look.schedules > 0 && (
        <label className="flex items-start gap-2 text-xs">
          <Checkbox checked={pause} onCheckedChange={(on) => onPause(on)} />
          <span>
            Pause the schedules and turn check-ins off ({look.schedules}). Keep
            this on while the other Studio still runs them, or both will.
          </span>
        </label>
      )}
    </>
  )
}
