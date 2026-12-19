import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import { ArrowsClockwiseIcon } from "@phosphor-icons/react"
import { refreshMcp } from "@/components/mcp/tools"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import { $api, errorMessage } from "@/lib/api/client"
import type { McpImage, McpServer } from "@/lib/mcp"
import { formatBytes } from "@/lib/utils"

/** A day, as an image's build date. */
function day(at: string) {
  return new Date(at).toLocaleDateString(undefined, {
    day: "numeric",
    month: "short",
    year: "numeric",
  })
}

/** How big an image is and when it was built: "24 MB to download, built 3 Nov 2026". */
function sizeAndDate(image: McpImage) {
  return [
    image.size > 0 && `${formatBytes(image.size)} to download`,
    image.created && `built ${day(image.created)}`,
  ]
    .filter(Boolean)
    .join(", ")
}

/**
 * The rows of a description list that say what a server's container image is: the digest Studio
 * runs, its size and age, and which of the container's folders stay.
 */
export function ImageRows({ image }: { image: McpImage }) {
  const about = sizeAndDate(image)
  return (
    <>
      <dt className="text-muted-foreground">Digest</dt>
      <dd className="grid gap-0.5">
        <span className="font-mono break-all">
          {image.digest || "Not looked up yet"}
        </span>
        <span className="text-caption text-muted-foreground">
          Studio runs exactly this image, also after the tag moves.
        </span>
      </dd>
      {about && (
        <>
          <dt className="text-muted-foreground">Size</dt>
          <dd>{about}</dd>
        </>
      )}
      <dt className="text-muted-foreground">Keeps</dt>
      <dd>
        {(image.keeps?.length ?? 0) > 0 ? (
          <>
            <span className="font-mono break-all">
              {image.keeps!.join(", ")}
            </span>
            <span className="block text-caption text-muted-foreground">
              All its processes share these folders, and an update keeps them.
              Everything else a process writes goes when it ends.
            </span>
          </>
        ) : (
          "Nothing: what a process writes goes when it ends."
        )}
      </dd>
    </>
  )
}

/** What the setup form says of an image before anything is pulled. */
export function ImageFacts({ image }: { image: McpImage }) {
  return (
    <dl
      aria-label="Container image"
      className="grid min-w-0 grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-1.5 text-xs"
    >
      <ImageRows image={image} />
    </dl>
  )
}

/**
 * Asks the registry what the image's tag means now and, when that is another image, shows the
 * old and the new one with Update. Nothing is looked up before the button is pressed.
 */
export function ImageUpdate({
  env,
  server: m,
}: {
  env: string
  server: McpServer
}) {
  const queryClient = useQueryClient()
  const params = { path: { env, id: m.id } }
  const check = $api.useMutation(
    "post",
    "/api/environments/{env}/mcp/{id}/image/check"
  )
  const update = $api.useMutation(
    "post",
    "/api/environments/{env}/mcp/{id}/image",
    {
      onSuccess: () => {
        check.reset()
        toast.success(`${m.title} gets the newer image`, {
          description: "This page shows how the install goes.",
        })
      },
      onSettled: () => refreshMcp(queryClient),
    }
  )
  const u = check.data
  const error = check.error ?? update.error
  return (
    <div className="grid min-w-0 justify-items-start gap-2">
      <Button
        type="button"
        size="sm"
        variant="outline"
        disabled={check.isPending || update.isPending || m.installing}
        title={
          m.installing
            ? "The install runs now"
            : "Ask the registry what the tag means now"
        }
        onClick={() => {
          update.reset()
          check.mutate({ params })
        }}
      >
        {check.isPending ? <Spinner /> : <ArrowsClockwiseIcon />}
        Check for a newer image
      </Button>
      {error && (
        <p className="text-destructive" role="alert">
          {errorMessage(error)}
        </p>
      )}
      {u && !u.newer && (
        <p role="status">
          No newer image: the tag <span className="font-mono">{u.tag}</span>{" "}
          still means the one this server runs. A newer version under another
          tag is a new setup.
        </p>
      )}
      {u?.newer && (
        <div
          role="group"
          aria-label="Newer image"
          className="grid w-full min-w-0 gap-3 rounded-md border border-primary/40 px-3 py-2.5"
        >
          <p>
            The tag <span className="font-mono">{u.tag}</span> means another
            image now.
          </p>
          <dl className="grid min-w-0 grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-1.5">
            {(
              [
                ["Now", u.current],
                ["New", u.latest],
              ] as const
            ).map(([label, image]) => (
              <div key={label} className="contents">
                <dt className="text-muted-foreground">{label}</dt>
                <dd className="grid gap-0.5">
                  <span className="font-mono break-all">{image.digest}</span>
                  <span className="text-caption text-muted-foreground">
                    {sizeAndDate(image)}
                  </span>
                </dd>
              </div>
            ))}
          </dl>
          <p className="text-muted-foreground">
            Studio replaces the old image and lists the tools again. Tools whose
            definition changed wait for you. If the new image can't be pulled,
            the server keeps the one it has, unless its VM had no room for both.
          </p>
          <Button
            type="button"
            size="sm"
            className="justify-self-start"
            disabled={update.isPending || m.installing}
            onClick={() =>
              update.mutate({ params, body: { digest: u.latest.digest } })
            }
          >
            {update.isPending && <Spinner />}
            Update
          </Button>
        </div>
      )}
    </div>
  )
}
