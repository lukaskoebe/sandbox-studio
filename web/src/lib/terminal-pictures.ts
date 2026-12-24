import { rawFileURL, placeOf } from "@/components/chat/files-tree"
import { $api } from "@/lib/api/client"
import type { components } from "@/lib/api/schema.gen"

export type TerminalPicture = components["schemas"]["TerminalPicture"]

/** What a click in a terminal opens: a picture of its conversation, or one it only names. */
export type OpenPicture = Pick<TerminalPicture, "path"> &
  Partial<TerminalPicture>

/** The pictures of the conversation in a terminal, the latest first. */
export function useTerminalPictures(
  env: string,
  sandboxId: string,
  term: string | undefined,
  enabled = true
) {
  const pictures = $api.useQuery(
    "get",
    "/api/environments/{env}/sandboxes/{id}/terminals/{name}/pictures",
    { params: { path: { env, id: sandboxId, name: term ?? "" } } },
    { enabled: enabled && !!term }
  )
  return (term && pictures.data) || none
}
const none: TerminalPicture[] = []

/** Where a picture streams from. One written again under its name is fetched again. */
export function terminalPictureURL(
  env: string,
  sandboxId: string,
  picture: OpenPicture,
  download = false
) {
  const url = rawFileURL(env, sandboxId, placeOf(picture.path), download)
  return picture.at ? `${url}&at=${Date.parse(picture.at)}` : url
}

/** What a picture is called: its file's name. */
export function pictureName(p: OpenPicture) {
  return p.path.slice(p.path.lastIndexOf("/") + 1)
}

/** How a picture came into the conversation, said to the user. */
export const pictureHow: Record<TerminalPicture["how"], string> = {
  pasted: "You pasted it",
  read: "The agent looked at it",
  made: "The agent made it",
}

/** "[Image #1]", as Claude Code writes a pasted picture, and names of picture files. */
export const pictureRefs =
  /\[Image #(\d+)\]|[^\s"'`<>()[\]{}|=,;:*?…]+\.(?:png|jpe?g|gif|webp)(?!\w|\.\w)/gi

/**
 * The picture a terminal's text means: a pasted one by its number, one of the conversation by the
 * end of its path, else the file of that path, from the terminal's folder. A bare name that isn't
 * the conversation's is no link: it may be of any folder.
 */
export function pictureOf(
  ref: string,
  pictures: TerminalPicture[],
  cwd?: string
): OpenPicture | undefined {
  const n = /^\[Image #(\d+)\]$/i.exec(ref)?.[1]
  if (n) return pictures.find((p) => p.n === Number(n))
  const path = ref.replace(/^\.\//, "").replace(/^~\//, "/home/agent/")
  const known = pictures.find(
    (p) => p.path === path || p.path.endsWith(`/${path}`)
  )
  if (known) return known
  if (path.startsWith("/")) return { path }
  if (!path.includes("/") || !cwd) return undefined
  return { path: `${cwd.replace(/\/$/, "")}/${path}` }
}
