import {
  QueryClient,
  type DefaultError,
  type DefaultedQueryObserverOptions,
  type FetchQueryOptions,
  type Query,
  type QueryKey,
  type QueryObserverOptions,
} from "@tanstack/react-query"
import { isOffline } from "@/lib/offline/state"

declare global {
  interface Window {
    /** Set by the e2e tests (e2e/fixtures.ts) before the app loads; see pollScale. */
    __studioPollScale?: number
  }
}

/**
 * How much shorter every query's polling interval is. Users' browsers leave it at 1; the e2e
 * tests make it a tenth, so a test doesn't sit out a page's 5- or 10-second refresh to see what
 * the fake runtime changed.
 */
const pollScale =
  typeof window !== "undefined" && (window.__studioPollScale ?? 0) > 0
    ? window.__studioPollScale!
    : 1

/** A shortened interval is never under this, so that fast polls don't load the tests' host. */
const shortestPoll = 250

function scaled(ms: number | false | undefined) {
  return typeof ms === "number" && ms > 0
    ? Math.max(shortestPoll, Math.round(ms * pollScale))
    : ms
}

type Interval = (
  query: Query<never, never, never, never>
) => number | false | undefined

/** The scaled stand-in of each interval function, so a query's options stay equal between renders. */
const scaledFns = new WeakMap<Interval, Interval>()

/**
 * Studio's QueryClient: TanStack's, with every refetchInterval scaled by pollScale. On a paired
 * device that is offline, what it has stays and isn't fetched, and what it doesn't have says so
 * at once rather than wait for Studio.
 */
export class StudioQueryClient extends QueryClient {
  override fetchQuery<
    TQueryFnData,
    TError = DefaultError,
    TData = TQueryFnData,
    TQueryKey extends QueryKey = QueryKey,
    TPageParam = never,
  >(
    options: FetchQueryOptions<
      TQueryFnData,
      TError,
      TData,
      TQueryKey,
      TPageParam
    >
  ): Promise<TData> {
    // A fetch would wait until Studio is back, and the page that asks for it with it.
    const has = isOffline() && this.getQueryData<TData>(options.queryKey)
    return has ? Promise.resolve(has) : super.fetchQuery(options)
  }

  override defaultQueryOptions<
    TQueryFnData = unknown,
    TError = DefaultError,
    TData = TQueryFnData,
    TQueryData = TQueryFnData,
    TQueryKey extends QueryKey = QueryKey,
    TPageParam = never,
  >(
    options:
      | QueryObserverOptions<
          TQueryFnData,
          TError,
          TData,
          TQueryData,
          TQueryKey,
          TPageParam
        >
      | DefaultedQueryObserverOptions<
          TQueryFnData,
          TError,
          TData,
          TQueryData,
          TQueryKey
        >
  ): DefaultedQueryObserverOptions<
    TQueryFnData,
    TError,
    TData,
    TQueryData,
    TQueryKey
  > {
    let o = super.defaultQueryOptions(options)
    if (isOffline()) {
      const has =
        this.getQueryCache().get(o.queryHash)?.state.data !== undefined
      o = { ...o, gcTime: Infinity, networkMode: has ? "online" : "always" }
    }
    const every = o.refetchInterval
    if (pollScale === 1 || !every) return o
    if (typeof every !== "function")
      return { ...o, refetchInterval: scaled(every) }
    const fn = every as unknown as Interval
    let short = scaledFns.get(fn)
    if (!short) {
      short = (q) => scaled(fn(q))
      scaledFns.set(fn, short)
    }
    return { ...o, refetchInterval: short as unknown as typeof every }
  }
}
