import { useSyncExternalStore } from "react"

const query = "(max-width: 767px)"

/** Whether the window is a phone's: Tailwind's max-md. */
export const isMobile = () => window.matchMedia(query).matches

export function useIsMobile() {
  return useSyncExternalStore((onChange) => {
    const mql = window.matchMedia(query)
    mql.addEventListener("change", onChange)
    return () => mql.removeEventListener("change", onChange)
  }, isMobile)
}
