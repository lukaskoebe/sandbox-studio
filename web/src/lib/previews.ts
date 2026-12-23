import { toast } from "sonner"
import { errorMessage, fetchClient } from "@/lib/api/client"
import { inApp, openExternal } from "@/lib/desktop"
import { onDevice } from "@/lib/remote"

/**
 * Preview URLs live on *.localhost, which only resolves on the machine running Studio. Another
 * computer's Studio is at studio-<id>.localhost here, and the Studio of this machine serves its
 * previews too (docs/design/connected-studios.md).
 */
export const onStudioMachine =
  ["localhost", "127.0.0.1", "[::1]"].includes(window.location.hostname) ||
  /^studio-[^.]+\.localhost$/.test(window.location.hostname)

/**
 * How a preview opens. embed makes the preview cookie work inside an iframe. fresh clears the
 * preview's caches and storage first, service workers among them: a worker can keep serving
 * an app that no longer runs on the port. path is the page to land on, such as /login. renew
 * only sets the cookies again, for a preview that is already open: the login shows an empty page.
 */
export type PreviewOpen = {
  embed?: boolean
  fresh?: boolean
  path?: string
  renew?: boolean
}

/**
 * The one-time login URL of a sandbox port's preview; every load needs a new one. The desktop
 * app's webview keeps no cookie for a framed preview, so there a framed one comes on a host
 * that carries the preview's key instead (keyed, docs/app.md).
 */
export async function previewLoginURL(
  env: string,
  id: string,
  port: number,
  { embed = false, fresh = false, path, renew = false }: PreviewOpen = {}
): Promise<string> {
  const keyed = embed && inApp
  const { data, error, response } = await fetchClient.POST(
    "/api/environments/{env}/sandboxes/{id}/previews/{port}/open",
    {
      params: {
        path: { env, id, port },
        query:
          embed || fresh || path || renew
            ? {
                ...(embed && { embed }),
                ...(keyed && { keyed }),
                ...(fresh && { fresh }),
                ...(path && { path }),
                ...(renew && { renew }),
              }
            : undefined,
      },
    }
  )
  if (response.status === 401) {
    throw new Error("Studio login expired. Reconnect, then try again.")
  }
  if (error) throw new Error(errorMessage(error))
  if (!data.url) throw new Error("Studio returned an invalid preview address.")
  const target = new URL(data.url, window.location.origin)
  if (target.protocol !== "http:" && target.protocol !== "https:") {
    throw new Error("Studio returned an invalid preview address.")
  }
  return target.href
}

/** The one-time address at which this paired device opens a preview (docs/design/apps.md). */
async function devicePreviewURL(
  env: string,
  id: string,
  port: number,
  path?: string
): Promise<string> {
  const { data, error } = await fetchClient.POST(
    "/api/environments/{env}/sandboxes/{id}/previews/{port}/device-login",
    { params: { path: { env, id, port }, query: path ? { path } : undefined } }
  )
  if (error) throw new Error(errorMessage(error))
  if (new URL(data.url).protocol !== "https:")
    throw new Error("Studio returned an invalid preview address.")
  return data.url
}

/**
 * Opens a preview in a new tab. The tab opens first, while the click still counts as a
 * user gesture, and goes to the login URL once Studio returns it.
 */
export async function openPreviewTab(
  env: string,
  id: string,
  port: number,
  fresh = false,
  path?: string
) {
  if (inApp) {
    // The app opens no windows of its own; the system browser gets the login link.
    try {
      openExternal(await previewLoginURL(env, id, port, { fresh, path }))
    } catch (error) {
      toast.error("Could not open preview", {
        description: errorMessage(error),
      })
    }
    return
  }
  await openInTab(
    () =>
      onDevice()
        ? devicePreviewURL(env, id, port, path)
        : previewLoginURL(env, id, port, { fresh, path }),
    "Could not open preview"
  )
}

/** Opens a tab on the click that asked for it, and sends it to the address once that is there. */
export async function openInTab(
  address: () => Promise<string>,
  failed: string
) {
  let popup: Window | null = null
  try {
    popup = window.open("about:blank", "_blank")
  } catch {
    popup = null
  }
  if (!popup) {
    toast.error(failed, {
      description: "Allow pop-ups for Studio, then try again.",
    })
    return
  }
  try {
    popup.opener = null
    popup.location.replace(await address())
  } catch (error) {
    try {
      popup.close()
    } catch {
      // The browser may already have closed the blank tab.
    }
    toast.error(failed, {
      description:
        error instanceof TypeError
          ? "Could not reach Studio. Check the connection and try again."
          : errorMessage(error),
    })
  }
}

/** Says what opening a preview fresh does, for its menu items and buttons. */
export const freshPreviewHint =
  "Clears the preview's caches, storage and service workers, then opens it"

/**
 * A link to a server in the sandbox as an agent writes it, such as localhost:5173 or
 * http://127.0.0.1:3000/login: the user's own localhost is not the sandbox, so Studio opens
 * these as previews.
 */
export const sandboxLocalLink =
  /^(?:https?:\/\/)?(?:localhost|127\.0\.0\.1|0\.0\.0\.0|\[::1\]):(\d{1,5})(\/\S*)?$/i

/** The port and path of a link sandboxLocalLink matches, or undefined. */
export function parseSandboxLocalLink(
  text: string
): { port: number; path?: string } | undefined {
  const m = sandboxLocalLink.exec(text.trim())
  const port = Number(m?.[1])
  if (!m || port < 1 || port > 65535) return undefined
  return { port, path: m[2] && m[2] !== "/" ? m[2] : undefined }
}
