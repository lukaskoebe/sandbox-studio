import { useState, type FormEvent } from "react"
import { useNavigate } from "@tanstack/react-router"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import {
  ArrowClockwiseIcon,
  DesktopTowerIcon,
  PencilSimpleIcon,
  PlusIcon,
  TrashIcon,
  WarningIcon,
} from "@phosphor-icons/react"
import { HostOnlyNote } from "@/components/host-only"
import { SettingsGroup, SettingRow } from "@/components/setting-row"
import { SettingsPage } from "@/components/settings/page"
import { StatusDot } from "@/components/status-dot"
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
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import {
  Field,
  FieldDescription,
  FieldError,
  FieldLabel,
} from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Spinner } from "@/components/ui/spinner"
import { Switch } from "@/components/ui/switch"
import { $api, errorMessage } from "@/lib/api/client"
import { useConnected } from "@/lib/connected"
import {
  useNotificationPermission,
  useStudioNotices,
} from "@/lib/notifications"
import { useOnDevice } from "@/lib/remote"
import { asSentence, studioDot, type Studio } from "@/lib/studios"

function useRefresh() {
  const queryClient = useQueryClient()
  return () =>
    void queryClient.invalidateQueries({ queryKey: ["get", "/api/studios"] })
}

/**
 * Settings → Other Studios (docs/design/connected-studios.md): the Studios on the user's other
 * computers, which this one reaches over SSH and shows in the same browser.
 */
export function StudiosSettings() {
  const device = useOnDevice()
  const there = useConnected()
  const here = !device && !there
  const [adding, setAdding] = useState(false)
  const studios = $api.useQuery("get", "/api/studios", {}, { enabled: here })
  const list = studios.data ?? []
  return (
    <SettingsPage
      title="Other Studios"
      intro="The Studios on your other computers, in this browser over SSH. Their teammates, computers and secrets stay where they are."
    >
      {!here ? (
        <HostOnlyNote>
          {there
            ? `This is ${there.name}. Connect to other Studios from the one on this computer.`
            : undefined}
        </HostOnlyNote>
      ) : studios.isPending ? (
        <div className="grid h-24 place-items-center">
          <Spinner />
        </div>
      ) : studios.isError ? (
        <p role="alert" className="text-xs text-destructive">
          Could not load the other Studios: {errorMessage(studios.error)}
        </p>
      ) : (
        <>
          {list.length > 0 ? (
            <SettingsGroup>
              {list.map((s) => (
                <StudioRow key={s.id} s={s} />
              ))}
            </SettingsGroup>
          ) : (
            <p className="max-w-xl text-xs/relaxed text-muted-foreground">
              None yet. You need a computer that you can reach with ssh without
              typing a password, and Studio running there.
            </p>
          )}
          <Button
            className="justify-self-start"
            variant={list.length > 0 ? "outline" : "default"}
            onClick={() => setAdding(true)}
          >
            <PlusIcon />
            Connect a Studio…
          </Button>
        </>
      )}
      {adding && <AddDialog onClose={() => setAdding(false)} />}
    </SettingsPage>
  )
}

function StudioRow({ s }: { s: Studio }) {
  const refresh = useRefresh()
  const navigate = useNavigate()
  const [renaming, setRenaming] = useState(false)
  const [removing, setRemoving] = useState(false)
  const params = { path: { id: s.id } }
  const connect = $api.useMutation("post", "/api/studios/{id}/connect", {
    onError: (err) =>
      toast.error(`Could not connect to ${s.name}`, {
        description: errorMessage(err),
      }),
    onSettled: refresh,
  })
  const remove = $api.useMutation("delete", "/api/studios/{id}", {
    onSuccess: () => toast.success(`Disconnected from ${s.name}`),
    onError: (err) =>
      toast.error(`Could not disconnect ${s.name}`, {
        description: errorMessage(err),
      }),
    onSettled: refresh,
  })
  const trying = connect.isPending || s.state === "connecting"
  return (
    <SettingRow
      icon={DesktopTowerIcon}
      title={s.name}
      control={
        <>
          {s.state === "connected" ? (
            <Button
              size="sm"
              variant="outline"
              onClick={() =>
                void navigate({ to: "/studios/$id", params: { id: s.id } })
              }
            >
              Open
            </Button>
          ) : (
            <Button
              size="sm"
              variant="outline"
              disabled={trying}
              onClick={() => connect.mutate({ params })}
            >
              {trying ? <Spinner /> : <ArrowClockwiseIcon />}
              {trying ? "Connecting" : "Try again"}
            </Button>
          )}
          <Button
            size="icon-sm"
            variant="ghost"
            aria-label={`Rename ${s.name}`}
            title="Rename"
            onClick={() => setRenaming(true)}
          >
            <PencilSimpleIcon />
          </Button>
          <Button
            size="icon-sm"
            variant="ghost"
            aria-label={`Disconnect ${s.name}`}
            title="Disconnect"
            onClick={() => setRemoving(true)}
          >
            <TrashIcon />
          </Button>
        </>
      }
    >
      <p className="flex min-w-0 flex-wrap items-center gap-x-2 text-muted-foreground">
        <StatusDot {...studioDot(s.state)} />
        <span className="min-w-0 font-mono text-caption wrap-anywhere">
          ssh {s.host}
          {s.port !== 7878 && ` · port ${s.port}`}
        </span>
      </p>
      {s.problem && (
        <p className="flex min-w-0 items-start gap-1.5">
          <WarningIcon
            className="mt-px size-4 shrink-0 text-amber-700 dark:text-amber-400"
            aria-hidden
          />
          <span className="min-w-0 wrap-anywhere">
            {asSentence(s.problem)}{" "}
            {s.waits && "Studio tries again when you ask it to."}
          </span>
        </p>
      )}
      <StudioNotices s={s} />
      {renaming && <RenameDialog s={s} onClose={() => setRenaming(false)} />}
      <AlertDialog open={removing} onOpenChange={setRemoving}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Disconnect {s.name}?</AlertDialogTitle>
            <AlertDialogDescription>
              Its pages close here, and Studio forgets how to reach it. Nothing
              changes on that computer: its teammates go on working.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction
              onClick={() => {
                setRemoving(false)
                remove.mutate({ params })
              }}
            >
              Disconnect
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </SettingRow>
  )
}

/** Whether this browser tells when something waits there; the first asks the browser to let it. */
function StudioNotices({ s }: { s: Studio }) {
  const { permission, request } = useNotificationPermission()
  const notices = useStudioNotices(s.id)
  if (permission === "unsupported") return null
  const blocked = permission === "denied"
  return (
    <label className="flex items-start gap-2">
      <Switch
        checked={notices.on && !blocked}
        disabled={blocked}
        onCheckedChange={(on) => {
          notices.set(on)
          if (on && permission === "default") request()
        }}
        className="mt-0.5"
      />
      <span className="grid gap-0.5">
        <span>Tell me when something there waits for me</span>
        <span className="text-muted-foreground">
          {blocked
            ? "This browser blocks Studio's notifications. Allow them in its site settings, next to the address bar."
            : "In this browser, while Studio's window is not in front."}
        </span>
      </span>
    </label>
  )
}

function RenameDialog({ s, onClose }: { s: Studio; onClose: () => void }) {
  const refresh = useRefresh()
  const [name, setName] = useState(s.name)
  const rename = $api.useMutation("patch", "/api/studios/{id}", {
    onSuccess: onClose,
    onError: (err) =>
      toast.error("Could not rename it", { description: errorMessage(err) }),
    onSettled: refresh,
  })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (name.trim())
      rename.mutate({
        params: { path: { id: s.id } },
        body: { name: name.trim() },
      })
  }
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent>
        <form className="contents" onSubmit={submit}>
          <DialogHeader>
            <DialogTitle>Rename {s.name}</DialogTitle>
            <DialogDescription>
              The name shows here only. Its address stays the same.
            </DialogDescription>
          </DialogHeader>
          <Field>
            <FieldLabel htmlFor="studio-rename">Name</FieldLabel>
            <Input
              id="studio-rename"
              autoFocus
              autoComplete="off"
              maxLength={60}
              value={name}
              onChange={(e) => setName(e.target.value)}
            />
          </Field>
          <DialogFooter>
            <Button type="submit" disabled={!name.trim() || rename.isPending}>
              {rename.isPending && <Spinner />}
              Rename
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

/** Connects first and keeps the Studio only then, so what's wrong shows beside what to change. */
function AddDialog({ onClose }: { onClose: () => void }) {
  const refresh = useRefresh()
  const [host, setHost] = useState("")
  const [name, setName] = useState("")
  const [port, setPort] = useState("")
  const [program, setProgram] = useState("")
  const [more, setMore] = useState(false)
  const add = $api.useMutation("post", "/api/studios", {
    onSuccess: (s) => {
      refresh()
      toast.success(`Connected to ${s.name}`)
      onClose()
    },
    // It isn't found by itself there: its path is the next thing to give.
    onError: (err) => {
      if (errorMessage(err).includes("studio command")) setMore(true)
    },
  })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (!host.trim() || add.isPending) return
    add.mutate({
      body: {
        host: host.trim(),
        name: name.trim() || undefined,
        port: port ? Number(port) : undefined,
        program: program.trim() || undefined,
      },
    })
  }
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent>
        <form className="contents" onSubmit={submit}>
          <DialogHeader>
            <DialogTitle>Connect a Studio</DialogTitle>
            <DialogDescription>
              Studio runs there already, and ssh to that computer works without
              typing a password. Whoever uses this Studio can then do there what
              you can.
            </DialogDescription>
          </DialogHeader>
          <Field>
            <FieldLabel htmlFor="studio-host">SSH name</FieldLabel>
            <Input
              id="studio-host"
              autoFocus
              autoComplete="off"
              autoCapitalize="off"
              spellCheck={false}
              placeholder="nas"
              className="font-mono"
              value={host}
              aria-invalid={add.isError}
              onChange={(e) => setHost(e.target.value)}
            />
            <FieldDescription>
              What you type after ssh: a name from your SSH config, or
              user@computer.
            </FieldDescription>
          </Field>
          <Field>
            <FieldLabel htmlFor="studio-name">Name</FieldLabel>
            <Input
              id="studio-name"
              autoComplete="off"
              maxLength={60}
              placeholder="The same as its SSH name"
              value={name}
              onChange={(e) => setName(e.target.value)}
            />
          </Field>
          {more ? (
            <>
              <Field>
                <FieldLabel htmlFor="studio-program">
                  Studio command there
                </FieldLabel>
                <Input
                  id="studio-program"
                  autoComplete="off"
                  autoCapitalize="off"
                  spellCheck={false}
                  placeholder="~/.local/bin/studio"
                  className="font-mono"
                  value={program}
                  onChange={(e) => setProgram(e.target.value)}
                />
              </Field>
              <Field>
                <FieldLabel htmlFor="studio-port">Port there</FieldLabel>
                <Input
                  id="studio-port"
                  inputMode="numeric"
                  autoComplete="off"
                  placeholder="7878"
                  className="font-mono"
                  value={port}
                  onChange={(e) =>
                    setPort(e.target.value.replace(/\D/g, "").slice(0, 5))
                  }
                />
              </Field>
            </>
          ) : (
            <Button
              type="button"
              variant="link"
              size="sm"
              className="justify-self-start px-0"
              onClick={() => setMore(true)}
            >
              It uses another port or place
            </Button>
          )}
          {add.isError && (
            <FieldError className="wrap-anywhere">
              {asSentence(errorMessage(add.error))}
            </FieldError>
          )}
          <DialogFooter>
            <Button type="submit" disabled={!host.trim() || add.isPending}>
              {add.isPending && <Spinner />}
              {add.isPending ? "Connecting" : "Connect"}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
