import assert from "node:assert/strict"
import { createHash, webcrypto } from "node:crypto"
import { readFileSync } from "node:fs"
import { test } from "node:test"
import { createContext, runInContext } from "node:vm"

// public/sw.js as the build leaves it, in a worker's surroundings of our own.
const source = readFileSync(
  new URL("../../../public/sw.js", import.meta.url),
  "utf8"
)
const line = 'const SHELL = { version: "", index: "", files: [] }'
const origin = "https://studio.lan:7881"
const index = "<html>one</html>"
const sha = (s: string) => createHash("sha256").update(s).digest("hex")

type Answer = { request: object; answer?: Promise<Response> }
type Handler = (event: object) => void
type Store = Map<string, Response>

/** A worker of a version, over the caches and the network given. */
function worker(
  shell: { version: string; index: string; files: string[] },
  stores: Map<string, Store>,
  network: (path: string) => Promise<Response>
) {
  const handlers = new Map<string, Handler>()
  const pathOf = (r: string | { url: string }) =>
    new URL(typeof r === "string" ? r : r.url, origin).pathname
  const cache = (s: Store) => ({
    match: (r: string | { url: string }) =>
      Promise.resolve(s.get(pathOf(r))?.clone()),
    put: (r: string, res: Response) => Promise.resolve(void s.set(r, res)),
  })
  const caches = {
    open: (n: string) => {
      const s = stores.get(n) ?? new Map<string, Response>()
      stores.set(n, s)
      return Promise.resolve(cache(s))
    },
    match: async (r: string, o?: { cacheName: string }) => {
      for (const [n, s] of stores)
        if (!o || o.cacheName === n) {
          const hit = await cache(s).match(r)
          if (hit) return hit
        }
    },
    keys: () => Promise.resolve([...stores.keys()]),
    delete: (n: string) => Promise.resolve(stores.delete(n)),
  }
  assert.ok(source.includes(line))
  runInContext(
    source.replace(line, `const SHELL = ${JSON.stringify(shell)}`),
    createContext({
      self: {
        location: { origin },
        addEventListener: (t: string, h: Handler) => handlers.set(t, h),
        clients: { claim: () => Promise.resolve() },
      },
      caches,
      fetch: (r: string | { url: string }) => network(pathOf(r)),
      crypto: webcrypto,
      URL,
      Date,
      Headers,
      Response,
      Set,
      Promise,
      Uint8Array,
      // Three seconds are a moment here.
      setTimeout: (f: () => void, ms: number) => setTimeout(f, ms / 100),
    })
  )
  /** Sends an event, and waits for what it asks the worker to stay for. */
  const send = async (type: string, event: object = {}) => {
    const waits: Promise<unknown>[] = []
    handlers.get(type)!({
      ...event,
      waitUntil: (p: Promise<unknown>) => waits.push(p),
    })
    await Promise.all(waits)
  }
  const get = (path: string, over: object = {}): Answer => {
    const out: Answer = {
      request: { url: origin + path, method: "GET", mode: "cors", ...over },
    }
    handlers.get("fetch")!({
      request: out.request,
      respondWith: (p: Promise<Response>) => (out.answer = p),
      waitUntil: () => {},
    })
    return out
  }
  return { send, get }
}

const one = { version: "one", index: sha(index), files: ["/assets/a-1.js"] }
const studio = (path: string) =>
  Promise.resolve(new Response(path === "/" ? index : `file ${path}`))
const down = () => Promise.reject(new TypeError("no network"))
const navigate = { mode: "navigate" }

test("a page opens from the network, and from the cache when Studio is down or slow", async () => {
  const stores = new Map<string, Store>()
  const up = worker(one, stores, studio)
  await up.send("install")
  assert.deepEqual(
    [...stores.get("studio-shell-one")!.keys()],
    ["/assets/a-1.js", "/"]
  )
  const page = await up.get("/e/x/chats", navigate).answer!
  assert.equal(await page.text(), "file /e/x/chats")

  const off = worker(one, stores, down)
  const shell = await off.get("/e/x/chats", navigate).answer!
  assert.equal(await shell.text(), index)
  const script = await off.get("/assets/a-1.js").answer!
  assert.equal(await script.text(), "file /assets/a-1.js")

  const slow = worker(one, stores, () => new Promise(() => {}))
  assert.equal(await (await slow.get("/", navigate).answer!).text(), index)
})

test("only pages and the build's files go through it", async () => {
  const w = worker(one, new Map(), studio)
  await w.send("install")
  for (const path of [
    "/api/environments",
    "/api/live",
    "/assets/other.js",
    "/assets/a-1.js?ticket=x",
    "/git/x/info/refs",
  ])
    assert.equal(w.get(path).answer, undefined, path)
  for (const path of [
    "/api/environments/x/export",
    "/a/one-time/page.html",
    "/git/x",
    "/ca.crt",
    "/ca.mobileconfig",
    "/oauth/mcp/callback?code=x",
  ])
    assert.equal(w.get(path, navigate).answer, undefined, path)
  assert.equal(w.get("/assets/a-1.js", { method: "POST" }).answer, undefined)
  assert.equal(
    w.get("", { ...navigate, url: "https://elsewhere.example/" }).answer,
    undefined
  )
})

test("a version keeps nothing half, and takes the old one's place once it is whole", async () => {
  const stores = new Map<string, Store>()
  await worker(one, stores, studio).send("install")
  const next = "<html>two</html>"
  const two = {
    version: "two",
    index: sha(next),
    files: ["/assets/a-1.js", "/assets/b-2.js"],
  }
  // Studio answers with another version's index: nothing is kept, and the old one stays.
  const early = worker(two, stores, studio)
  await early.send("install")
  await early.send("activate")
  assert.equal(stores.get("studio-shell-two")!.size, 0)
  assert.ok(stores.has("studio-shell-one"))

  const asked: string[] = []
  const later = worker(two, stores, (path) => {
    asked.push(path)
    return Promise.resolve(new Response(path === "/" ? next : "file"))
  })
  await later.send("install")
  // The file both have isn't fetched again.
  assert.deepEqual(asked, ["/", "/assets/b-2.js"])
  assert.ok(stores.has("studio-shell-one"))
  await later.send("activate")
  assert.deepEqual([...stores.keys()], ["studio-shell-two"])
})

test("what another app shares waits in its own cache for the page that asks where it goes", async () => {
  const stores = new Map<string, Store>()
  // The dev server's worker, which keeps no files of the app, takes it too.
  const w = worker({ version: "", index: "", files: [] }, stores, down)
  const share = (form: FormData) =>
    w.get("/share", {
      ...navigate,
      method: "POST",
      formData: () => Promise.resolve(form),
    }).answer!
  const first = new FormData()
  first.append("files", new File(["old"], "old.txt"))
  first.append("files", new File(["old"], "old-2.txt"))
  await share(first)
  const form = new FormData()
  form.set("title", "Bug")
  form.append("files", new File(["png"], "Über 1.png", { type: "image/png" }))
  const res = await share(form)
  assert.equal(res.status, 303)
  assert.equal(res.headers.get("Location"), `${origin}/share`)

  const kept = stores.get("studio-shared")!
  assert.deepEqual([...kept.keys()], ["/__shared/0", "/__shared/info"])
  const file = kept.get("/__shared/0")!
  assert.equal(file.headers.get("Content-Type"), "image/png")
  assert.equal(decodeURIComponent(file.headers.get("X-Name")!), "Über 1.png")
  assert.equal(await file.text(), "png")
  const info = (await kept.get("/__shared/info")!.json()) as object
  assert.deepEqual(
    { ...info, at: 0 },
    { title: "Bug", text: "", url: "", files: 1, at: 0 }
  )

  // An update of the app leaves it.
  const next = worker(one, stores, studio)
  await next.send("install")
  await next.send("activate")
  assert.ok(stores.has("studio-shared"))
  // Nothing else that is posted goes through it.
  assert.equal(
    w.get("/api/x", { ...navigate, method: "POST" }).answer,
    undefined
  )
})
