/** How long an answer may take right after the page came back, before the user has read far. */
export const wokeWait = 2500
/** How often a socket in view is asked, and how long an answer may take then. */
export const askEvery = 25_000
export const askWait = 10_000

/**
 * Tells whether a socket still answers. A phone cuts the connections of a page it put away, and one
 * that changes networks leaves them behind: the browser may not notice for many minutes, in which
 * the socket stays open and says nothing.
 */
export class SocketCheck {
  private readonly ping: () => void
  private readonly dead: () => void
  private timer: ReturnType<typeof setTimeout> | undefined
  private until = Infinity

  constructor(ping: () => void, dead: () => void) {
    this.ping = ping
    this.dead = dead
  }

  /** Asks, and calls dead unless something is heard within ms, or sooner if asked for sooner. */
  ask(ms: number) {
    const until = Date.now() + ms
    if (this.timer !== undefined && this.until <= until) return
    clearTimeout(this.timer)
    this.until = until
    this.timer = setTimeout(() => {
      this.timer = undefined
      this.dead()
    }, ms)
    this.ping()
  }

  /** Anything the socket said shows that it lives. */
  heard() {
    clearTimeout(this.timer)
    this.timer = undefined
  }
}

/**
 * Calls woke when the page is in view again or the network is back, and tick now and then while it
 * is in view. Returns what stops it.
 */
export function onWake(woke: () => void, tick: () => void): () => void {
  const seen = () => {
    if (document.visibilityState === "visible") woke()
  }
  const every = setInterval(() => {
    if (document.visibilityState === "visible") tick()
  }, askEvery)
  document.addEventListener("visibilitychange", seen)
  // Not as the page loads: a page the browser froze whole, and shows again.
  const thawed = (e: PageTransitionEvent) => {
    if (e.persisted) seen()
  }
  window.addEventListener("pageshow", thawed)
  window.addEventListener("online", seen)
  return () => {
    clearInterval(every)
    document.removeEventListener("visibilitychange", seen)
    window.removeEventListener("pageshow", thawed)
    window.removeEventListener("online", seen)
  }
}
