import type { McpImage } from "@/lib/mcp"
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
export function sizeAndDate(image: McpImage) {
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
