import type { ReactNode } from "react"

/**
 * The place for strips that come and go above a page's content, always there. Without it
 * Chromium, on a strip that appears right beside the content, now and then leaves a size
 * container (@container) in it without its children: a blank screen until the page reloads.
 */
export function Strips({ children }: { children: ReactNode }) {
  return <div className="shrink-0">{children}</div>
}
