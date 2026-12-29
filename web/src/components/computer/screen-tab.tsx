import { useEffect, useState } from "react"
import { AppWindowIcon, StopIcon } from "@phosphor-icons/react"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import { Button } from "@/components/ui/button"
import {
  Empty,
  EmptyContent,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from "@/components/ui/empty"
import { Spinner } from "@/components/ui/spinner"
import { $api, errorMessage } from "@/lib/api/client"
import { previewLoginURL } from "@/lib/previews"

/** As a preview's frame (preview-panel.tsx): anything but navigate Studio's own page. */
const sandbox =
  "allow-scripts allow-same-origin allow-forms allow-modals allow-popups allow-downloads allow-pointer-lock"

/**
 * The computer's screen: a desktop for graphical programs, sent as video. Its page runs in the
 * computer and shows through the preview proxy, on an address of its own.
 */
export function ScreenTab({
  env,
  sandboxId,
}: {
  env: string
  sandboxId: string
}) {
  const client = useQueryClient()
  const params = { path: { env, id: sandboxId } }
  const screen = $api.useQuery(
    "get",
    "/api/environments/{env}/sandboxes/{id}/screen",
    { params },
    {
      refetchInterval: (q) =>
        ["installing", "starting"].includes(q.state.data?.state ?? "")
          ? 1000
          : 5000,
    }
  )
  const settled = {
    onSuccess: (data: NonNullable<typeof screen.data>) =>
      client.setQueryData(
        $api.queryOptions(
          "get",
          "/api/environments/{env}/sandboxes/{id}/screen",
          { params }
        ).queryKey,
        data
      ),
    onError: (error: unknown) =>
      toast.error("The screen didn't answer", {
        description: errorMessage(error),
      }),
  }
  const start = $api.useMutation(
    "post",
    "/api/environments/{env}/sandboxes/{id}/screen/start",
    settled
  )
  const stop = $api.useMutation(
    "post",
    "/api/environments/{env}/sandboxes/{id}/screen/stop",
    settled
  )
  const state = screen.data?.state
  const busy = start.isPending || state === "installing" || state === "starting"

  if (state === "on" && screen.data) {
    return (
      <div className="flex min-h-0 flex-1 flex-col">
        <div className="flex items-center gap-2 border-b px-3 py-1 text-caption text-muted-foreground">
          <span className="min-w-0 flex-1 truncate">
            New terminals open their graphical programs here. Elsewhere, set{" "}
            <code>DISPLAY={screen.data.display}</code>
          </span>
          <Button
            variant="ghost"
            size="sm"
            disabled={stop.isPending}
            onClick={() => stop.mutate({ params })}
          >
            <StopIcon />
            Stop the screen
          </Button>
        </div>
        <ScreenFrame env={env} sandboxId={sandboxId} port={screen.data.port} />
      </div>
    )
  }
  return (
    <Empty>
      <EmptyHeader>
        <EmptyMedia variant="icon">
          {busy || screen.isPending ? <Spinner /> : <AppWindowIcon />}
        </EmptyMedia>
        <EmptyTitle>
          {state === "installing"
            ? "Getting the screen ready"
            : busy
              ? "Starting the screen"
              : state === "failed"
                ? "The screen couldn't start"
                : "A screen for graphical programs"}
        </EmptyTitle>
        <EmptyDescription>
          {screen.isError
            ? errorMessage(screen.error)
            : state === "failed"
              ? screen.data?.message
              : state === "installing"
                ? "The first start downloads about 48 MB from GitHub into the computer's home."
                : "See and use programs with windows that run in this computer. It uses memory and processor time only while it is on."}
        </EmptyDescription>
      </EmptyHeader>
      {!busy && !screen.isPending && !screen.isError && (
        <EmptyContent>
          <Button size="sm" onClick={() => start.mutate({ params })}>
            {state === "failed" ? "Try again" : "Start the screen"}
          </Button>
        </EmptyContent>
      )}
    </Empty>
  )
}

function ScreenFrame({
  env,
  sandboxId,
  port,
}: {
  env: string
  sandboxId: string
  port: number
}) {
  const [src, setSrc] = useState<string>()
  const [error, setError] = useState<string>()
  useEffect(() => {
    let gone = false
    previewLoginURL(env, sandboxId, port, { embed: true }).then(
      (url) => !gone && setSrc(url),
      (e: unknown) => !gone && setError(errorMessage(e))
    )
    return () => {
      gone = true
    }
  }, [env, sandboxId, port])
  if (error)
    return (
      <p className="p-3 text-muted-foreground">
        Can't open the screen: {error}
      </p>
    )
  if (!src) return <Spinner className="m-auto" />
  return (
    <iframe
      src={src}
      title="The computer's screen"
      referrerPolicy="no-referrer"
      sandbox={sandbox}
      allow="clipboard-read; clipboard-write; fullscreen"
      className="min-h-0 w-full flex-1 bg-black"
    />
  )
}
