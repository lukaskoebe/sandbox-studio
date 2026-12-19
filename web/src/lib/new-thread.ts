import { useEffect, useRef, useSyncExternalStore, type RefObject } from "react"

/**
 * A new thread with a teammate, asked for from elsewhere (the sidebar's +, ⌘K): its home opens
 * and the composer there, which starts threads, takes the focus. Each ask is its own, so the
 * same teammate twice focuses twice.
 */
let asked: { teammate: string; at: number } | undefined
const listeners = new Set<() => void>()

export function newThreadWith(teammate: string) {
  asked = { teammate, at: Date.now() }
  for (const l of listeners) l()
}

const useAsk = () =>
  useSyncExternalStore(
    (onChange) => {
      listeners.add(onChange)
      return () => listeners.delete(onChange)
    },
    () => asked
  )

/** Focuses the text box in box when a new thread with teammate was asked for. */
export function useNewThreadFocus(
  teammate: string,
  box: RefObject<HTMLElement | null>
) {
  const ask = useAsk()
  useEffect(() => {
    if (ask?.teammate !== teammate) return
    const area = box.current?.querySelector("textarea")
    if (!area) return
    asked = undefined
    area.focus()
  }, [ask, teammate, box])
}

/**
 * Calls start when a new thread with a terminal-only teammate was asked for, once its computer
 * says which sessions run there. Without one the page starts the first by itself, which is the
 * new one. An ask that found no running computer is forgotten after a minute.
 */
export function useNewSessionAsked(
  teammate: string,
  sessions: number | undefined,
  start: () => void
) {
  const ask = useAsk()
  const run = useRef(start)
  useEffect(() => {
    run.current = start
  })
  useEffect(() => {
    if (sessions === undefined || ask?.teammate !== teammate || asked !== ask)
      return
    asked = undefined
    if (sessions > 0 && Date.now() - ask.at < 60_000) run.current()
  }, [ask, sessions, teammate])
}
