import { toast } from "sonner"
import { formatBytes } from "@/lib/utils"

/**
 * Says a download started. Browsers show their own, but the app's web views save to the
 * downloads folder without a word.
 */
export function announceDownload(name: string, size?: number) {
  toast(`Downloading ${name}`, {
    description: `${size === undefined ? "" : `${formatBytes(size)}, `}into your downloads folder`,
  })
}
