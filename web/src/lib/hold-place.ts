let holding: (() => void) | undefined

/** Ends a hold, as the thread goes somewhere by itself: to a message just sent. */
export function releasePlace() {
  holding?.()
}

/**
 * Keeps a message of a thread where it is for a few seconds, while what is around it renders:
 * being content-visibility auto, the turns off screen start at a guessed height and settle as
 * they come near. The scroller keeps the place only when turns arrive. Without el it is the first
 * message in view. Scrolling, or one of the thread's scroll buttons, ends the hold.
 */
export function holdPlace(viewport: HTMLElement, el = firstInView(viewport)) {
  const content = el?.parentElement
  if (!el || !content) return
  releasePlace()
  const top = () =>
    el.getBoundingClientRect().top - viewport.getBoundingClientRect().top
  const at = top()
  const intents = ["wheel", "touchmove", "keydown", "pointerdown"]
  const around = viewport.parentElement ?? viewport
  const stop = () => {
    keep.disconnect()
    clearTimeout(timer)
    for (const e of intents) around.removeEventListener(e, stop)
    if (holding === stop) holding = undefined
  }
  const keep = new ResizeObserver(() => {
    if (!el.isConnected) return stop()
    const moved = top() - at
    if (Math.abs(moved) > 0.5) viewport.scrollTop += moved
  })
  keep.observe(content)
  for (const e of intents) around.addEventListener(e, stop, { passive: true })
  const timer = setTimeout(stop, 3000)
  holding = stop
}

function firstInView(viewport: HTMLElement) {
  const box = viewport.getBoundingClientRect()
  return [...viewport.querySelectorAll<HTMLElement>("[data-message-id]")].find(
    (m) => {
      const r = m.getBoundingClientRect()
      return r.bottom > box.top && r.top < box.bottom
    }
  )
}
