import { useState } from "react"
import {
  ArrowLeftIcon,
  ArrowsOutIcon,
  FolderIcon,
  ImageBrokenIcon,
} from "@phosphor-icons/react"
import { placeOf } from "@/components/chat/files-tree"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogTitle } from "@/components/ui/dialog"
import {
  pictureHow,
  pictureName,
  terminalPictureURL,
  type OpenPicture,
  type TerminalPicture,
} from "@/lib/terminal-pictures"
import { cn } from "@/lib/utils"

/** A picture file of the computer, or a note that it is gone from there. */
function PictureFile({
  env,
  sandboxId,
  picture,
  thumb,
  className,
}: {
  env: string
  sandboxId: string
  picture: OpenPicture
  /** Small in a list, where its name is beside it. */
  thumb?: boolean
  className?: string
}) {
  const url = terminalPictureURL(env, sandboxId, picture)
  const [failed, setFailed] = useState<string>()
  if (failed === url)
    return (
      <span
        className={cn(
          "flex items-center justify-center gap-2 text-muted-foreground",
          thumb ? "aspect-[8/5]" : "min-h-32 p-4 text-center",
          className
        )}
      >
        <ImageBrokenIcon className="size-4 shrink-0" />
        {!thumb &&
          (picture.at
            ? "This picture isn't on the computer any more."
            : "There is no picture at this path on the computer.")}
      </span>
    )
  return (
    <img
      src={url}
      alt={thumb ? "" : pictureName(picture)}
      loading="lazy"
      onError={() => setFailed(url)}
      className={cn(
        thumb ? "aspect-[8/5] w-full object-cover" : "object-contain",
        className
      )}
    />
  )
}

function when(p: OpenPicture) {
  return [
    p.how && pictureHow[p.how],
    p.at &&
      new Date(p.at).toLocaleTimeString(undefined, {
        hour: "2-digit",
        minute: "2-digit",
      }),
  ]
    .filter(Boolean)
    .join(" · ")
}

/** The pictures of a terminal's conversation as a list; a click shows one. */
export function PictureList({
  env,
  sandboxId,
  pictures,
  onOpen,
}: {
  env: string
  sandboxId: string
  pictures: TerminalPicture[]
  onOpen: (p: TerminalPicture) => void
}) {
  if (pictures.length === 0)
    return (
      <p className="text-muted-foreground">
        None yet. Pictures you paste and pictures the agent looks at or makes
        are listed here.
      </p>
    )
  return (
    <ul className="grid gap-1">
      {pictures.map((p) => (
        <li key={p.path}>
          <button
            type="button"
            onClick={() => onOpen(p)}
            title={p.path}
            className="grid w-full grid-cols-[5.25rem_minmax(0,1fr)] items-center gap-2.5 rounded-md p-1 text-left outline-none hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring/50"
          >
            <span className="overflow-hidden rounded-sm border bg-muted/30">
              <PictureFile env={env} sandboxId={sandboxId} picture={p} thumb />
            </span>
            <span className="min-w-0">
              <span className="block truncate font-mono">{pictureName(p)}</span>
              <span className="block text-muted-foreground">{when(p)}</span>
            </span>
          </button>
        </li>
      ))}
    </ul>
  )
}

/** One picture of a terminal's conversation, with the ways on from it. */
export function PictureDetail({
  env,
  sandboxId,
  picture,
  onList,
  onLarge,
  onFiles,
}: {
  env: string
  sandboxId: string
  picture: OpenPicture
  /** Back to the list of them all. */
  onList?: () => void
  onLarge?: () => void
  onFiles: (file: string) => void
}) {
  return (
    <section aria-label={pictureName(picture)} className="grid gap-2.5">
      {onList && (
        <button
          type="button"
          onClick={onList}
          className="flex items-center gap-1.5 justify-self-start rounded-sm font-control text-muted-foreground outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring/50 max-md:h-11"
        >
          <ArrowLeftIcon className="size-3.5" />
          All pictures
        </button>
      )}
      <span className="overflow-hidden rounded-md border bg-muted/30">
        <PictureFile
          env={env}
          sandboxId={sandboxId}
          picture={picture}
          className="max-h-[55dvh] w-full"
        />
      </span>
      <span className="min-w-0">
        <span className="block font-mono break-all">
          {pictureName(picture)}
        </span>
        <span className="block text-muted-foreground">{when(picture)}</span>
      </span>
      <span className="flex flex-wrap gap-2">
        {onLarge && (
          <Button
            variant="outline"
            size="sm"
            className="max-md:h-11 max-md:flex-1"
            onClick={onLarge}
          >
            <ArrowsOutIcon />
            Open large
          </Button>
        )}
        <Button
          variant="outline"
          size="sm"
          className="max-md:h-11 max-md:flex-1"
          onClick={() => onFiles(placeOf(picture.path))}
        >
          <FolderIcon />
          Show in Files
        </Button>
      </span>
    </section>
  )
}

/** A picture over the page, as large as it fits. */
export function PictureDialog({
  env,
  sandboxId,
  picture,
  onClose,
}: {
  env: string
  sandboxId: string
  picture?: OpenPicture
  onClose: () => void
}) {
  return (
    <Dialog open={!!picture} onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="w-fit max-w-[calc(100%-2rem)] sm:max-w-[min(72rem,calc(100%-4rem))]">
        {picture && (
          <>
            <DialogTitle className="pr-8 font-mono text-xs break-all">
              {picture.path}
            </DialogTitle>
            <PictureFile
              env={env}
              sandboxId={sandboxId}
              picture={picture}
              className="max-h-[calc(100dvh-8rem)] min-w-48"
            />
          </>
        )}
      </DialogContent>
    </Dialog>
  )
}
