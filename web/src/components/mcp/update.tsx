import { useId, useState } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import { ArrowsClockwiseIcon } from "@phosphor-icons/react"
import { sizeAndDate } from "@/components/mcp/image"
import { refreshMcp } from "@/components/mcp/tools"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Spinner } from "@/components/ui/spinner"
import { $api, errorMessage } from "@/lib/api/client"
import type { McpImage, McpServer, McpVersionCheck } from "@/lib/mcp"

const headings: Record<McpVersionCheck["change"], string> = {
  none: "",
  newer: "A newer version is available.",
  older: "This is an older version than the one the server runs.",
  other: "This is another version than the one the server runs.",
  moved: "The tag means a newer image now.",
}

/** A version in the comparison, with an image's digest, size and age. */
function Version({
  label,
  version,
  image,
}: {
  label: string
  version: string
  image?: McpImage
}) {
  return (
    <>
      <dt className="text-muted-foreground">{label}</dt>
      <dd className="grid gap-0.5">
        <span className="font-mono break-all">{version || image?.digest}</span>
        {image && (
          <span className="text-caption break-all text-muted-foreground">
            {[version && image.digest, sizeAndDate(image)]
              .filter(Boolean)
              .join(", ")}
          </span>
        )}
      </dd>
    </>
  )
}

/**
 * Moves a package server to another version, in place. It looks up the newest one, or one the
 * user names, when asked, and shows it beside the one the server runs; Update installs it.
 */
export function VersionUpdate({
  env,
  server: m,
}: {
  env: string
  server: McpServer
}) {
  const queryClient = useQueryClient()
  const params = { path: { env, id: m.id } }
  const field = useId()
  const [choosing, setChoosing] = useState(false)
  const [wanted, setWanted] = useState("")
  const check = $api.useMutation(
    "post",
    "/api/environments/{env}/mcp/{id}/version/check"
  )
  const update = $api.useMutation(
    "post",
    "/api/environments/{env}/mcp/{id}/version",
    {
      onSuccess: (_, { body }) => {
        check.reset()
        setChoosing(false)
        setWanted("")
        toast.success(`${m.title} moves to ${body.version}`, {
          description: "This page shows how the install goes.",
        })
      },
      onSettled: () => refreshMcp(queryClient),
    }
  )
  const look = (version?: string) => {
    update.reset()
    check.mutate({ params, body: version ? { version } : {} })
  }
  const off = m.status === "off"
  const busy = check.isPending || update.isPending || m.installing
  const v = check.data
  const error = check.error ?? update.error
  return (
    <div className="grid min-w-0 justify-items-start gap-2">
      <div className="flex flex-wrap items-center gap-2">
        <Button
          type="button"
          size="sm"
          variant="outline"
          disabled={busy}
          title={
            m.installing
              ? "The install runs now"
              : m.image
                ? "Ask the image's registry for a newer version"
                : `Ask ${m.install?.registry === "pypi" ? "PyPI" : "npm"} for a newer version`
          }
          onClick={() => look()}
        >
          {check.isPending ? <Spinner /> : <ArrowsClockwiseIcon />}
          Check for updates
        </Button>
        {!choosing && (
          <Button
            type="button"
            size="sm"
            variant="ghost"
            disabled={busy}
            onClick={() => setChoosing(true)}
          >
            Choose a version
          </Button>
        )}
      </div>
      {choosing && (
        <form
          className="flex w-full flex-wrap items-center gap-2"
          onSubmit={(e) => {
            e.preventDefault()
            if (wanted.trim()) look(wanted.trim())
          }}
        >
          <label htmlFor={field} className="text-muted-foreground">
            {m.image ? "Tag" : "Version"}
          </label>
          <Input
            id={field}
            autoFocus
            autoComplete="off"
            spellCheck={false}
            maxLength={128}
            className="w-40 font-mono"
            placeholder={m.install?.version || "1.2.3"}
            value={wanted}
            onChange={(e) => setWanted(e.target.value)}
          />
          <Button
            type="submit"
            size="sm"
            variant="outline"
            disabled={busy || !wanted.trim()}
          >
            Look it up
          </Button>
        </form>
      )}
      {error && (
        <p className="text-destructive" role="alert">
          {errorMessage(error)}
        </p>
      )}
      {v?.change === "none" && (
        <p role="status">
          No newer version: the server runs{" "}
          <span className="font-mono">{v.current}</span>. {v.note}
        </p>
      )}
      {v && v.change !== "none" && (
        <div
          role="group"
          aria-label="Update"
          className="grid w-full min-w-0 gap-3 rounded-md border border-primary/40 px-3 py-2.5"
        >
          <p>
            {headings[v.change]} {v.note}
          </p>
          <dl className="grid min-w-0 grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-1.5">
            <Version label="Now" version={v.current} image={v.currentImage} />
            <Version label="New" version={v.version} image={v.image} />
          </dl>
          <p className="text-muted-foreground">
            The server keeps its keys, computers, network rules and tool
            settings. Tools whose definition changed wait for you. If this
            version can't be installed or doesn't start, Studio goes back to the
            one it has now.
          </p>
          {off && (
            <p className="text-muted-foreground">
              The server is off. Turn it on to update it.
            </p>
          )}
          <Button
            type="button"
            size="sm"
            className="justify-self-start"
            disabled={busy || off}
            onClick={() =>
              update.mutate({
                params,
                body: { version: v.version, digest: v.image?.digest },
              })
            }
          >
            {update.isPending && <Spinner />}
            {v.change === "newer" || v.change === "moved"
              ? "Update"
              : `Change to ${v.version}`}
          </Button>
        </div>
      )}
    </div>
  )
}
