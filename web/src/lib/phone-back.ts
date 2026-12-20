import { useEffect } from "react"
import { useNavigate, useRouterState } from "@tanstack/react-router"

/** The pages the phone's bar opens, by their routes: the top bar has no Back there. */
type Root = "/e/$env" | "/e/$env/chats" | "/e/$env/computers" | "/e/$env/more"
const roots = new Map<string, Root>([
  ["/e/$env/", "/e/$env"],
  ["/e/$env/chats/", "/e/$env/chats"],
  ["/e/$env/computers", "/e/$env/computers"],
  ["/e/$env/more", "/e/$env/more"],
])

// Where Back leads from a page with no parent: the root page last open, and from a thread the
// last page that was none, such as Home or its teammate's. Kept while the page is loaded.
let root: { env: string; to: Root } | undefined
let page: { env: string; href: string } | undefined

/** Notes where the phone's Back leads, and goes there. */
export function usePhoneBack(env: string, routeId: string, inThread: boolean) {
  const navigate = useNavigate()
  const at = roots.get(routeId)
  const href = useRouterState({ select: (s) => s.location.href })
  useEffect(() => {
    if (at) root = { env, to: at }
    if (!inThread) page = { env, href }
  }, [env, at, inThread, href])
  return {
    isRoot: !!at,
    toRoot: () =>
      void navigate({
        to: root?.env === env ? root.to : "/e/$env/more",
        params: { env },
      }),
    fromThread: () =>
      page?.env === env
        ? void navigate({ href: page.href })
        : void navigate({ to: "/e/$env/chats", params: { env } }),
  }
}
