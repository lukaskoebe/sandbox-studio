/**
 * What another app on the phone shared with Studio: the service worker keeps it (public/sw.js,
 * take), and the page at /share asks where it goes.
 */
export type Shared = { files: File[]; text: string }

const cacheName = "studio-shared"
/** What nobody took is gone after this long. */
const keptFor = 60 * 60 * 1000

/** What was shared as one text: Android puts a page's address in text, and others in url. */
export function sharedText(s: {
  title?: string
  text?: string
  url?: string
}): string {
  const out: string[] = []
  for (const part of [s.text, s.url]) {
    const line = part?.trim()
    if (line && !out.some((o) => o.includes(line))) out.push(line)
  }
  const title = s.title?.trim()
  if (title && !out.some((o) => o.includes(title))) out.unshift(title)
  return out.join("\n")
}

/** What waits to be put somewhere, or undefined. It stays until dropShared. */
export async function readShared(): Promise<Shared | undefined> {
  if (!("caches" in globalThis) || !(await caches.has(cacheName)))
    return undefined
  const cache = await caches.open(cacheName)
  const info = (await (await cache.match("/__shared/info"))?.json()) as
    | { title: string; text: string; url: string; files: number; at: number }
    | undefined
  if (!info || Date.now() - info.at > keptFor) {
    await dropShared()
    return undefined
  }
  const files: File[] = []
  for (let i = 0; i < info.files; i++) {
    const kept = await cache.match(`/__shared/${i}`)
    if (!kept) continue
    const type = kept.headers.get("Content-Type") ?? ""
    const name = decodeURIComponent(kept.headers.get("X-Name") ?? "")
    files.push(new File([await kept.blob()], name || "shared", { type }))
  }
  const text = sharedText(info)
  return files.length > 0 || text ? { files, text } : undefined
}

export async function dropShared(): Promise<void> {
  if ("caches" in globalThis) await caches.delete(cacheName)
}

// What goes into a computer's terminal once that is on the page, by the computer's ID.
const forTerminal = new Map<string, Shared>()

export function putInTerminal(sandboxId: string, s: Shared) {
  forTerminal.set(sandboxId, s)
}

/** What waits for a terminal of the computer: the first one that asks has it. */
export function takeForTerminal(sandboxId: string): Shared | undefined {
  const s = forTerminal.get(sandboxId)
  forTerminal.delete(sandboxId)
  return s
}
