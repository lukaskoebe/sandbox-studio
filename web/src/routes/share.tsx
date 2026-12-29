import { useEffect, useState, type ReactNode } from "react"
import { Link, createFileRoute, useNavigate } from "@tanstack/react-router"
import {
  ChatCircleIcon,
  FolderIcon,
  TerminalWindowIcon,
} from "@phosphor-icons/react"
import { toast } from "sonner"
import { AttachmentList, useFilePictures } from "@/components/chat/attachments"
import { TeammateAvatar } from "@/components/teammate-avatar"
import { Button } from "@/components/ui/button"
import { ScrollArea } from "@/components/ui/scroll-area"
import { Spinner } from "@/components/ui/spinner"
import { WindowBar } from "@/components/window-bar"
import { $api, errorMessage } from "@/lib/api/client"
import { chatTitle, maxAttachmentBytes } from "@/lib/chats"
import { putInDraft } from "@/lib/drafts"
import { lastEnvironment } from "@/lib/environment"
import {
  dropShared,
  putInTerminal,
  readShared,
  type Shared,
} from "@/lib/shared"
import { isTerminalOnly } from "@/lib/teammates"
import { formatBytes } from "@/lib/utils"
import { uploadWorkspaceFile } from "@/lib/workspace-upload"

// Where the phone's share sheet leads (public/manifest.webmanifest, share_target): the service
// worker kept what was shared, and here the user says where it goes. Nothing is sent by itself: a
// message waits in its box, and a terminal's line for Enter.
export const Route = createFileRoute("/share")({ component: SharePage })

/** The newest threads offered; the others are a tap away in Studio. */
const maxThreads = 8

const row =
  "flex min-h-13 w-full items-center gap-3 border-b px-3 py-2 text-left text-sm outline-none last:border-b-0 focus-visible:ring-2 focus-visible:ring-ring/50 focus-visible:ring-inset active:bg-muted disabled:opacity-50"

const none: File[] = []

function SharePage() {
  const navigate = useNavigate()
  const [shared, setShared] = useState<Shared | null>()
  const [busy, setBusy] = useState<string>()
  const [picked, setPicked] = useState<string>()
  useEffect(() => {
    readShared().then(
      (s) => setShared(s ?? null),
      () => setShared(null)
    )
  }, [])
  const files = shared?.files ?? none
  const pictures = useFilePictures(files)

  const envs = $api.useQuery("get", "/api/environments")
  const env =
    picked ??
    envs.data?.find((e) => e.id === lastEnvironment())?.id ??
    envs.data?.at(0)?.id ??
    ""
  const path = { params: { path: { env } } }
  const on = { enabled: env !== "" }
  const teammates = $api.useQuery(
    "get",
    "/api/environments/{env}/teammates",
    path,
    on
  )
  const providers = $api.useQuery(
    "get",
    "/api/environments/{env}/providers",
    path,
    on
  )
  const chats = $api.useQuery("get", "/api/environments/{env}/chats", path, on)
  const sandboxes = $api.useQuery(
    "get",
    "/api/environments/{env}/sandboxes",
    path,
    on
  )

  if (shared === undefined)
    return (
      <Page>
        <Spinner />
      </Page>
    )
  if (shared === null)
    return (
      <Page>
        <p className="text-sm text-muted-foreground">
          Nothing is waiting here. In another app, share a picture, a file or a
          link, and choose Studio.
        </p>
        <Button render={<Link to="/" />} nativeButton={false}>
          Open Studio
        </Button>
      </Page>
    )

  const size = files.reduce((n, f) => n + f.size, 0)
  const tooLarge = size > maxAttachmentBytes
  const nameOf = (id?: string) => teammates.data?.find((t) => t.id === id)?.name
  const terminalOnly = (id?: string) =>
    isTerminalOnly(
      providers.data?.find(
        (p) => p.id === teammates.data?.find((t) => t.id === id)?.providerId
      )?.kind
    )
  const talks = (teammates.data ?? []).filter((t) => !terminalOnly(t.id))
  const threads = (chats.data ?? [])
    .filter((c) => c.state !== "terminal" && c.state !== "orphaned" && !c.quiet)
    .sort((a, b) => b.updatedAt.localeCompare(a.updatedAt))
    .slice(0, maxThreads)
  const running = (sandboxes.data ?? []).filter((s) => s.status === "running")

  const toChat = (id: string) => {
    putInDraft(`chat:${id}`, shared.text, undefined, files)
    void dropShared()
    void navigate({
      to: "/e/$env/chats/$chat",
      params: { env, chat: id },
      replace: true,
    })
  }
  const toTeammate = (id: string) => {
    putInDraft(`teammate:${id}`, shared.text, undefined, files)
    void dropShared()
    void navigate({
      to: "/e/$env/teammates/$id",
      params: { env, id },
      replace: true,
    })
  }
  const open = (sb: (typeof running)[number], tab: "files" | "terminal") => {
    void dropShared()
    void (sb.teammateId
      ? navigate({
          to: "/e/$env/teammates/$id",
          params: { env, id: sb.teammateId },
          search: { computer: sb.id, tab },
          replace: true,
        })
      : navigate({
          to: "/e/$env/sandboxes/$id",
          params: { env, id: sb.id },
          search: { tab },
          replace: true,
        }))
  }
  const toFiles = async (sb: (typeof running)[number]) => {
    setBusy(sb.id)
    let left = files
    try {
      for (const f of files) {
        await uploadWorkspaceFile(env, sb.id, "", f, "keep", () => {})
        left = left.filter((x) => x !== f)
      }
      toast.success(
        files.length === 1
          ? `Saved ${files[0].name} in /workspace on ${sb.name}`
          : `Saved ${files.length} files in /workspace on ${sb.name}`
      )
      open(sb, "files")
    } catch (err) {
      // Those that arrived don't go again.
      setShared({ ...shared, files: left })
      setBusy(undefined)
      toast.error(`Could not save ${left[0]?.name ?? "the files"}`, {
        description: errorMessage(err),
      })
    }
  }
  const toTerminal = (sb: (typeof running)[number]) => {
    putInTerminal(sb.id, shared)
    open(sb, "terminal")
  }

  return (
    <Page>
      <section aria-label="What you share" className="grid gap-2">
        {files.length > 0 && (
          <AttachmentList
            files={files.map((f, i) => ({
              name: f.name,
              mimeType: f.type,
              size: f.size,
              picture: pictures[i],
            }))}
            onRemove={
              files.length > 1 && !busy
                ? (i) =>
                    setShared({
                      ...shared,
                      files: files.filter((_, n) => n !== i),
                    })
                : undefined
            }
          />
        )}
        {shared.text && (
          <div className="rounded-lg border bg-card p-3">
            <p className="line-clamp-4 text-sm wrap-anywhere whitespace-pre-wrap">
              {shared.text}
            </p>
          </div>
        )}
      </section>
      {(envs.data?.length ?? 0) > 1 && (
        <label className="grid gap-1 text-xs font-medium">
          Environment
          <select
            value={env}
            disabled={!!busy}
            onChange={(e) => setPicked(e.target.value)}
            className="h-11 rounded-md border bg-card px-3 text-base font-normal"
          >
            {envs.data?.map((e) => (
              <option key={e.id} value={e.id}>
                {e.name}
              </option>
            ))}
          </select>
        </label>
      )}
      {tooLarge && (
        <p className="text-xs text-muted-foreground">
          A message takes up to {formatBytes(maxAttachmentBytes)} of files;
          these are {formatBytes(size)}. Save them in a computer's files
          instead.
        </p>
      )}
      <Group label="New thread with">
        {talks.map((t) => (
          <button
            key={t.id}
            type="button"
            className={row}
            disabled={!!busy || tooLarge}
            onClick={() => toTeammate(t.id)}
          >
            <TeammateAvatar name={t.name} avatar={t.avatar} />
            <span className="min-w-0 truncate">{t.name}</span>
          </button>
        ))}
      </Group>
      <Group label="A thread's next message">
        {threads.map((c) => (
          <button
            key={c.id}
            type="button"
            className={row}
            disabled={!!busy || tooLarge}
            onClick={() => toChat(c.id)}
          >
            <ChatCircleIcon className="size-5 shrink-0 text-muted-foreground" />
            <Two title={chatTitle(c)} under={nameOf(c.teammateId)} />
          </button>
        ))}
      </Group>
      {files.length > 0 && (
        <Group label="Files of a computer">
          {running.map((sb) => (
            <button
              key={sb.id}
              type="button"
              className={row}
              disabled={!!busy}
              onClick={() => void toFiles(sb)}
            >
              <FolderIcon className="size-5 shrink-0 text-muted-foreground" />
              <Two title={sb.name} under={nameOf(sb.teammateId)} />
              {busy === sb.id && <Spinner className="ml-auto" />}
            </button>
          ))}
        </Group>
      )}
      <Group label="A terminal's input">
        {running.map((sb) => (
          <button
            key={sb.id}
            type="button"
            className={row}
            disabled={!!busy}
            onClick={() => toTerminal(sb)}
          >
            <TerminalWindowIcon className="size-5 shrink-0 text-muted-foreground" />
            <Two title={sb.name} under={nameOf(sb.teammateId)} />
          </button>
        ))}
      </Group>
      <Button
        variant="ghost"
        disabled={!!busy}
        onClick={() => {
          void dropShared()
          void navigate({ to: "/", replace: true })
        }}
      >
        Don't share
      </Button>
    </Page>
  )
}

function Page({ children }: { children: ReactNode }) {
  return (
    <div className="flex h-svh flex-col">
      <WindowBar />
      <ScrollArea className="min-h-0 flex-1">
        <main className="mx-auto grid w-full max-w-xl gap-5 px-4 py-5">
          <h1 className="text-lg font-medium">Share with Studio</h1>
          {children}
        </main>
      </ScrollArea>
    </div>
  )
}

/** A list of places to put it, or nothing while there is none. */
function Group({ label, children }: { label: string; children: ReactNode[] }) {
  if (children.length === 0) return null
  return (
    <section aria-label={label} className="grid gap-2">
      <h2 className="text-xs font-medium text-muted-foreground">{label}</h2>
      <div className="overflow-hidden rounded-lg border bg-card">
        {children}
      </div>
    </section>
  )
}

function Two({ title, under }: { title: string; under?: string }) {
  return (
    <span className="grid min-w-0">
      <span className="truncate">{title}</span>
      {under && (
        <span className="truncate text-xs text-muted-foreground">{under}</span>
      )}
    </span>
  )
}
