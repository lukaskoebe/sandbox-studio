import type { ReactNode } from "react"
import { Badge } from "@/components/ui/badge"
import { $api } from "@/lib/api/client"

/**
 * A page's title row, without a rule under it, as the teammate page's. On a phone the header
 * above it has the title, so the row keeps it for screen readers, and goes when it has nothing
 * else.
 */
export function PageHeader({ children }: { children: ReactNode }) {
  return (
    <header
      data-slot="page-header"
      className="flex h-14 shrink-0 items-center gap-2 px-3 md:px-4 max-md:[&:not(:has(>:not(h1)))]:h-0 max-md:[&>h1]:sr-only"
    >
      {children}
    </header>
  )
}

/** The environment a page applies to, named in its header. */
export function EnvironmentLabel({ env }: { env: string }) {
  const envs = $api.useQuery("get", "/api/environments")
  const name = envs.data?.find((e) => e.id === env)?.name
  return name ? <Badge variant="outline">{name}</Badge> : null
}
