import { useSyncExternalStore } from "react"

/** The least a phone's keyboard takes from the visible area, in pixels: more than a hidden toolbar gives. */
const keyboard = 150

const subscribe = (onChange: () => void) => {
  window.visualViewport?.addEventListener("resize", onChange)
  return () => window.visualViewport?.removeEventListener("resize", onChange)
}

/** Whether a phone's keyboard covers the bottom of the page, where the bars for the thumb are. */
export function useKeyboardOpen() {
  return useSyncExternalStore(
    subscribe,
    () => {
      const v = window.visualViewport
      return !!v && v.scale === 1 && window.innerHeight - v.height > keyboard
    },
    () => false
  )
}
