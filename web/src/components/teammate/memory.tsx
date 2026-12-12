import { MemoryPanel } from "@/components/memory-panel"

/** A teammate's own memory, in the profile's Memory sheet. */
export function TeammateMemory({
  env,
  id,
  inRepository,
  open,
  onOpen,
  onFile,
}: {
  env: string
  id: string
  /** Its memory lives in its Studio repository's memory/ files. */
  inRepository?: boolean
  /** The open page or group, in the URL as ?open=. */
  open?: string
  onOpen: (open: string | undefined) => void
  /** Opens a file of its Studio repository. */
  onFile: (path: string) => void
}) {
  // The sheet's title and description already say whose memory it is and who sees it.
  return (
    <MemoryPanel
      env={env}
      scope={`teammate:${id}`}
      open={open}
      onOpen={onOpen}
      files={inRepository ? { onOpen: onFile } : undefined}
    />
  )
}
