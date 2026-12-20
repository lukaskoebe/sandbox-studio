import { useEffect } from "react"
import { useNavigate, useRouterState } from "@tanstack/react-router"

/** The pages the phone's bar opens: the top bar has no Back there. */
export const phoneRoots = [
  "/e/$env/",
  "/e/$env/chats/",
  "/e/$env/computers",
  "/e/$env/more",
] as const
type Root = (typeof phoneRoots)[number]

const isRoot = (id: string): id is Root =>
  (phoneRoots as readonly string[]).includes(id)

// Where Back leads from a page with no parent: the root page last open, and from a thread the
// last page that was none, such as Home or its teammate's. Kept while the page is loaded.
let root: { env: string; to: Root } | undefined
let page: { env: string; href: string } | undefined

/** Notes where the phone's Back leads, and goes there. */
export function usePhoneBack(env: string, routeId: string, inThread: boolean) {
  const navigate = useNavigate()
  const href = useRouterState({ select: (s) => s.location.href })
  useEffect(() => {
    if (isRoot(routeId)) root = { env, to: routeId }
    if (!inThread) page = { env, href }
  }, [env, routeId, inThread, href])
  return {
    isRoot: isRoot(routeId),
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
