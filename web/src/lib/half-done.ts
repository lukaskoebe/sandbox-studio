import { draftsHoldFiles } from "@/lib/drafts"

// Uploads and the like that a reload of the page would cut off.
let running = 0

/** Runs work that a reload would cut off. */
export async function untilDone<T>(work: Promise<T>): Promise<T> {
  running++
  try {
    return await work
  } finally {
    running--
  }
}

/** The boxes that hold what the user writes; a terminal's holds nothing of its own. */
const boxes =
  "textarea:not(.xterm-helper-textarea), input:not([type=checkbox], [type=radio], [type=range], [type=button], [type=submit], [type=hidden]), [contenteditable=true]"

/**
 * Whether reloading the page by itself could lose something: work under way, an open dialog, or
 * anything written in a box. It rather says so once too often: the user is asked then.
 */
export function halfDone(): boolean {
  if (running > 0 || draftsHoldFiles()) return true
  if (
    document.querySelector(
      "[role=dialog], [role=alertdialog], [role=menu], [role=listbox]"
    )
  )
    return true
  return [...document.querySelectorAll<HTMLElement>(boxes)].some(
    (el) =>
      el === document.activeElement ||
      ("value" in el ? el.value : el.textContent) !== ""
  )
}
