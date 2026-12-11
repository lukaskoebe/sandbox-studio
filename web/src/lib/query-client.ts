import {
  QueryClient,
  type DefaultError,
  type DefaultedQueryObserverOptions,
  type Query,
  type QueryKey,
  type QueryObserverOptions,
} from "@tanstack/react-query"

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

/** Studio's QueryClient: TanStack's, with every refetchInterval scaled by pollScale. */
export class StudioQueryClient extends QueryClient {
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
    const o = super.defaultQueryOptions(options)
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
