import assert from "node:assert/strict"
import { readFileSync } from "node:fs"
import { test } from "node:test"
import { QueryClient } from "@tanstack/react-query"
import type { PersistedQuery } from "@tanstack/query-persist-client-core"
import { keptQueries } from "./kept-queries.ts"
import { keepQueries, restoreQueries } from "./query-copies.ts"

type Operation = { "x-studio-tier"?: string }
const api = JSON.parse(
  readFileSync(new URL("../../../openapi.json", import.meta.url), "utf8")
) as { paths: Record<string, { get?: Operation }> }

/** Storage as the browser's database, in a map. */
function storage() {
  const map = new Map<string, PersistedQuery>()
  return {
    map,
    getItem: (k: string) => Promise.resolve(map.get(k)),
    setItem: (k: string, v: PersistedQuery) => Promise.resolve(map.set(k, v)),
    removeItem: (k: string) => Promise.resolve(void map.delete(k)),
    entries: () => Promise.resolve([...map]),
  }
}

const path = { env: "e1", id: "i1", chat: "c1" }
const ask = (client: QueryClient, url: string, init: object, data: unknown) =>
  client.fetchQuery({
    queryKey: ["get", url, init],
    queryFn: () => Promise.resolve(data),
  })

test("of every read in the API, only the kept ones reach the disk", async () => {
  const client = new QueryClient()
  const disk = storage()
  const keep = keepQueries(client, disk)
  let asked = 0
  for (const [url, ops] of Object.entries(api.paths)) {
    if (!ops.get) continue
    asked++
    await ask(client, url, { params: { path } }, [{ id: "x" }])
    await ask(client, url, { params: { path, query: { status: "pending" } } }, [
      { id: "x" },
    ])
  }
  await keep.write()
  keep.stop()
  client.clear()
  assert.ok(asked > 100)
  const paths = new Set([...disk.map.values()].map((q) => q.queryKey[1]))
  assert.deepEqual([...paths].sort(), Object.keys(keptQueries).sort())
  // This list is on purpose a second one: adding a path to the first is a decision about what
  // lies unencrypted on a phone (docs/design/remote-access.md, "Offline on a device").
  assert.deepEqual([...paths].sort(), [
    "/api/approvals",
    "/api/environments",
    "/api/environments/{env}/chats",
    "/api/environments/{env}/lead",
    "/api/environments/{env}/sandboxes",
    "/api/environments/{env}/sessions",
    "/api/environments/{env}/teammates",
    "/api/environments/{env}/teammates/{id}/artifacts",
    "/api/environments/{env}/teammates/{id}/timeline",
  ])
})

test("each kept query is in the read tier", () => {
  for (const url of [
    ...Object.keys(keptQueries),
    // Kept by itself (chats.ts).
    "/api/environments/{env}/chats/{chat}",
  ])
    assert.equal(api.paths[url].get?.["x-studio-tier"], "read", url)
})

test("a decided approval, a page's own data and a sign-in's code stay out", async () => {
  const client = new QueryClient()
  const disk = storage()
  const keep = keepQueries(client, disk)
  await ask(
    client,
    "/api/approvals",
    { params: { query: { status: "all" } } },
    []
  )
  client.setQueryData(["get", "/api/environments", {}], [{ id: "made up" }])
  await ask(
    client,
    "/api/approvals",
    { params: { query: { status: "pending" } } },
    [
      {
        id: "a1",
        mcpLogin: { name: "m", broker: { device: { code: "SECRET" } } },
      },
    ]
  )
  await keep.write()
  keep.stop()
  client.clear()
  const kept = [...disk.map.values()]
  assert.equal(kept.length, 1)
  assert.deepEqual(kept[0].state.data, [{ id: "a1", mcpLogin: { name: "m" } }])
})

test("answers are written together, not one by one", async () => {
  const client = new QueryClient()
  const disk = storage()
  let writes = 0
  const keep = keepQueries(
    client,
    { ...disk, setItem: (k, v) => (writes++, disk.setItem(k, v)) },
    20
  )
  for (let i = 0; i < 50; i++)
    await ask(client, "/api/environments", {}, [{ id: `e${i}` }])
  await new Promise((r) => setTimeout(r, 60))
  keep.stop()
  client.clear()
  assert.equal(writes, 1)
  assert.deepEqual([...disk.map.values()][0].state.data, [{ id: "e49" }])
})

test("copies come back with their time, unless too old or the page has newer", async () => {
  const disk = storage()
  const copy = (url: string, data: unknown, age: number): PersistedQuery => ({
    buster: "",
    queryKey: ["get", url, {}],
    queryHash: JSON.stringify(["get", url, {}]),
    state: { data, dataUpdatedAt: Date.now() - age } as PersistedQuery["state"],
  })
  disk.map.set("q-1", copy("/api/environments", [{ id: "e1" }], 1000))
  disk.map.set("q-2", copy("/api/environments/{env}/lead", { old: true }, 9000))
  disk.map.set("q-3", copy("/api/environments/{env}/chats", ["kept"], 1000))
  disk.map.set("q-4", copy("/api/environments/{env}/secrets", ["no"], 1000))
  const client = new QueryClient()
  client.setQueryData(["get", "/api/environments/{env}/chats", {}], ["newer"])
  await restoreQueries(client, disk, 5000)
  const get = (url: string) => client.getQueryData(["get", url, {}])
  assert.deepEqual(get("/api/environments"), [{ id: "e1" }])
  assert.equal(get("/api/environments/{env}/lead"), undefined)
  assert.deepEqual(get("/api/environments/{env}/chats"), ["newer"])
  assert.equal(get("/api/environments/{env}/secrets"), undefined)
  client.clear()
})
