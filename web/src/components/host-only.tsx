import { DesktopIcon } from "@phosphor-icons/react"
import { hostOnly } from "@/lib/remote"
import { cn } from "@/lib/utils"

/**
 * Says, on a paired device, why a page's controls are off: they work only on the computer
 * running Studio (docs/design/remote-access.md).
 */
export function HostOnlyNote({
  children = hostOnly,
  className,
}: {
  children?: string
  className?: string
}) {
  return (
    <p
      role="note"
      className={cn(
        "flex gap-1.5 text-xs/relaxed text-muted-foreground",
        className
      )}
    >
      <DesktopIcon className="mt-0.5 size-3.5 shrink-0" aria-hidden />
      {children}
    </p>
  )
}
