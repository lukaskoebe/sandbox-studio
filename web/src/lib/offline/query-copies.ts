import type { Query, QueryClient } from "@tanstack/react-query"
import {
  experimental_createQueryPersister,
  type PersistedQuery,
} from "@tanstack/query-persist-client-core"
import { keptRule } from "./kept-queries.ts"

/** Where the copies go: the browser's database (store.ts), or a map in the tests. */
export type CopyStorage = {
  getItem: (key: string) => Promise<PersistedQuery | undefined>
  setItem: (key: string, value: PersistedQuery) => Promise<unknown>
  removeItem: (key: string) => Promise<void>
  entries: () => Promise<[string, PersistedQuery][]>
}

/** Kept answers are written together this long after the first changed, not one by one. */
const writeEvery = 5000

/** An answer longer than this, as JSON, isn't kept: a phone's storage is small. */
const maxCopy = 2_000_000

/**
 * Keeps the answers of the kept queries as they arrive, and nothing else. Only answers Studio
 * gave are written: not what the page put in its cache itself. Returns what writes the waiting
 * ones now, and what stops.
 */
export function keepQueries(
  queryClient: QueryClient,
  storage: CopyStorage,
  every = writeEvery
) {
  const persister = persisterOf(storage)
  const waiting = new Map<string, Query>()
  let timer: ReturnType<typeof setTimeout> | undefined
  const write = async () => {
    clearTimeout(timer)
    timer = undefined
    const list = [...waiting.values()]
    waiting.clear()
    for (const q of list)
      // Storage may be full or off: the page works on without the copy.
      await persister.persistQuery(q).catch(() => {})
  }
  const unsubscribe = queryClient.getQueryCache().subscribe((e) => {
    if (e.type !== "updated" || e.action.type !== "success" || e.action.manual)
      return
    if (!keptRule(e.query.queryKey)) return
    waiting.set(e.query.queryHash, e.query)
    timer ??= setTimeout(() => void write(), every)
  })
  return {
    write,
    stop: () => {
      unsubscribe()
      clearTimeout(timer)
      waiting.clear()
    },
  }
}

/**
 * Puts the copies no older than maxAge in the cache, where it has nothing of its own. Each keeps
 * the time Studio gave it, so it is stale from the start.
 */
export async function restoreQueries(
  queryClient: QueryClient,
  storage: CopyStorage,
  maxAge: number
) {
  const has = new Set(
    queryClient
      .getQueryCache()
      .getAll()
      .filter((q) => q.state.data !== undefined)
      .map((q) => q.queryHash)
  )
  await persisterOf(
    {
      ...storage,
      entries: async () =>
        (await storage.entries()).filter(
          ([, q]) => !has.has(q.queryHash) && keptRule(q.queryKey)
        ),
    },
    maxAge
  ).restoreQueries(queryClient)
}

function persisterOf(storage: CopyStorage, maxAge?: number) {
  return experimental_createQueryPersister<PersistedQuery>({
    storage: {
      ...storage,
      setItem: async (key, value) => {
        // The last word on what is kept, whatever asked for it.
        const rule = keptRule(value.queryKey)
        if (!rule) return
        const data = rule.strip
          ? rule.strip(value.state.data)
          : value.state.data
        if (data === undefined || JSON.stringify(data).length > maxCopy)
          return storage.removeItem(key)
        await storage.setItem(key, {
          buster: value.buster,
          queryHash: value.queryHash,
          queryKey: value.queryKey,
          state: {
            data,
            dataUpdatedAt: value.state.dataUpdatedAt,
          } as PersistedQuery["state"],
        })
      },
    },
    serialize: (q) => q,
    deserialize: (q) => q,
    prefix: "q",
    maxAge,
  })
}
