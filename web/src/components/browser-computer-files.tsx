import { useState } from "react"
import { FileIcon, XIcon } from "@phosphor-icons/react"
import {
  ancestors,
  FilesTree,
  GoToFile,
  outside,
} from "@/components/chat/files-tree"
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
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { $api } from "@/lib/api/client"
import { cn } from "@/lib/utils"

/** A place of a computer, as Files names it: relative to /workspace, or absolute. */
export type ComputerPick = { sandboxId: string; places: string[] }

const noChanges = new Set<string>()

/**
 * Picks files of one of the environment's computers for a page that asks for files: the
 * workspace's tree, or the whole computer's, and Go to file. The files then go from the
 * computer to the browser's VM, not through this device.
 */
export function ComputerFilesDialog({
  open,
  onOpenChange,
  env,
  name,
  computer,
  teammate,
  multiple,
  onChoose,
}: {
  open: boolean
  onOpenChange: (open: boolean) => void
  env: string
  /** The teammate whose browser the page is in. */
  name: string
  /** The computer to start on: the one the browser shows beside. */
  computer?: string
  teammate: string
  multiple: boolean
  onChoose: (pick: ComputerPick) => void
}) {
  const sandboxes = $api.useQuery(
    "get",
    "/api/environments/{env}/sandboxes",
    { params: { path: { env } } },
    { enabled: open }
  )
  // The teammate's computers first, then the others of the environment.
  const all = [...(sandboxes.data ?? [])].sort(
    (a, b) =>
      Number(b.teammateId === teammate) - Number(a.teammateId === teammate) ||
      a.name.localeCompare(b.name)
  )
  const [chosen, setChosen] = useState<string>()
  const sandboxId =
    (chosen && all.some((s) => s.id === chosen) ? chosen : undefined) ??
    all.find((s) => s.id === computer)?.id ??
    all.find((s) => s.status === "running")?.id ??
    all[0]?.id
  const sandbox = all.find((s) => s.id === sandboxId)
  const [whole, setWhole] = useState(false)
  const [expanded, setExpanded] = useState(new Set<string>())
  const [places, setPlaces] = useState<string[]>([])
  const reset = () => {
    setPlaces([])
    setExpanded(new Set())
  }
  const pick = (place: string) =>
    setPlaces((was) =>
      !multiple
        ? [place]
        : was.includes(place)
          ? was.filter((p) => p !== place)
          : [...was, place].slice(0, 32)
    )
  const toggle = (dir: string, isOpen: boolean) =>
    setExpanded((was) => {
      const next = new Set(was)
      if (isOpen) next.add(dir)
      else next.delete(dir)
      return next
    })
  // The tree marks the last file picked, when it is in the tree shown.
  const last = places.at(-1)
  const place =
    last !== undefined && outside(last) === whole ? last : whole ? "/" : ""
  const what = multiple ? "files" : "a file"
  return (
    <Dialog
      open={open}
      onOpenChange={(o) => {
        onOpenChange(o)
        if (!o) reset()
      }}
    >
      <DialogContent className="grid max-h-[min(40rem,90vh)] grid-rows-[auto_auto_minmax(0,1fr)_auto_auto] sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>Choose {what} from a computer</DialogTitle>
          <DialogDescription>
            For the page in {name}&apos;s browser. The{" "}
            {multiple ? "files go" : "file goes"} from the computer to the
            browser, not through this device.
          </DialogDescription>
        </DialogHeader>
        <div className="flex min-w-0 flex-wrap items-center gap-2">
          <Select
            value={sandbox ? sandbox.id : null}
            onValueChange={(v) => {
              if (!v) return
              setChosen(v)
              reset()
            }}
          >
            <SelectTrigger size="sm" aria-label="Computer">
              <SelectValue placeholder="No computer">
                {sandbox?.name ?? "No computer"}
              </SelectValue>
            </SelectTrigger>
            <SelectContent>
              {all.map((s) => (
                <SelectItem key={s.id} value={s.id}>
                  {s.name}
                  {s.status !== "running" && (
                    <span className="text-muted-foreground"> · {s.status}</span>
                  )}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          <span className="flex rounded-md border p-0.5 text-xs">
            {[false, true].map((w) => (
              <button
                key={String(w)}
                type="button"
                aria-pressed={whole === w}
                onClick={() => setWhole(w)}
                className={cn(
                  "rounded-sm px-2 py-0.5",
                  whole === w
                    ? "bg-muted font-medium"
                    : "text-muted-foreground hover:text-foreground"
                )}
              >
                {w ? "Whole computer" : "Workspace"}
              </button>
            ))}
          </span>
          {sandboxId && !whole && (
            <GoToFile
              env={env}
              sandboxId={sandboxId}
              className="min-w-40 flex-1"
              onOpen={(dir, file) => {
                for (const a of ancestors(dir))
                  setExpanded((was) => new Set(was).add(a))
                if (file) pick(file)
              }}
            />
          )}
        </div>
        <div className="min-h-48 overflow-auto rounded-md border py-1">
          {sandboxId ? (
            <FilesTree
              key={`${sandboxId}:${whole}`}
              env={env}
              sandboxId={sandboxId}
              place={place}
              expanded={expanded}
              onToggle={toggle}
              onOpen={(_dir, file) => {
                if (file) pick(file)
              }}
              changed={noChanges}
            />
          ) : (
            <p className="px-3 py-2 text-xs text-muted-foreground">
              {sandboxes.isPending
                ? "Listing the computers…"
                : "There are no computers in this environment."}
            </p>
          )}
        </div>
        <ul
          aria-label={`Chosen ${what}`}
          className="flex min-w-0 flex-wrap gap-1.5"
        >
          {places.map((p) => (
            <li
              key={p}
              className="flex max-w-full min-w-0 items-center gap-1 rounded-md border bg-muted/40 py-0.5 pr-0.5 pl-1.5 font-mono text-xs"
            >
              <FileIcon className="size-3 shrink-0 text-muted-foreground" />
              <span className="min-w-0 truncate" title={p}>
                {p}
              </span>
              <Button
                size="icon-xs"
                variant="ghost"
                aria-label={`Leave out ${p}`}
                onClick={() => setPlaces((was) => was.filter((x) => x !== p))}
              >
                <XIcon />
              </Button>
            </li>
          ))}
        </ul>
        <DialogFooter>
          <Button variant="ghost" onClick={() => onOpenChange(false)}>
            Cancel
          </Button>
          <Button
            disabled={!sandboxId || places.length === 0}
            onClick={() => {
              if (!sandboxId) return
              onChoose({ sandboxId, places })
              reset()
            }}
          >
            {places.length > 1
              ? `Give the page ${places.length} files`
              : "Give the page the file"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
