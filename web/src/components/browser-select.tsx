import { useRef, type RefObject } from "react"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
} from "@/components/ui/dropdown-menu"
import { pageBoxToClient, type DrawnFrame } from "@/lib/browser-coords"

/**
 * A drop-down list the page would have opened while the user drives. Chromium draws a list's
 * options apart from the page, out of the screencast, so Studio has the page report them and
 * shows them here instead (docs/browser.md#drop-down-lists).
 */
export type PageList = {
  id: string
  options: { label: string; disabled?: boolean; group?: string }[]
  /** The option the list has, or -1. */
  selected: number
  /** The list's box in CSS pixels on the page; none for a list inside a frame. */
  rect?: { x: number; y: number; width: number; height: number }
  /** Where the press that opened it was, as fractions across and down the canvas. */
  at?: { u: number; v: number }
}

/** Reads a studio_select message of the live view's socket. */
export function parsePageList(
  m: Record<string, unknown>,
  at: PageList["at"]
): PageList | undefined {
  if (typeof m.id !== "string" || !Array.isArray(m.options)) return
  const options: PageList["options"] = []
  for (const o of m.options as unknown[]) {
    if (!o || typeof o !== "object") return
    const { label, disabled, group } = o as Record<string, unknown>
    options.push({
      label: typeof label === "string" ? label : "",
      disabled: disabled === true,
      group: typeof group === "string" && group ? group : undefined,
    })
  }
  const r = m.rect as Record<string, unknown> | undefined
  const rect =
    r &&
    typeof r.x === "number" &&
    typeof r.y === "number" &&
    typeof r.width === "number" &&
    typeof r.height === "number"
      ? { x: r.x, y: r.y, width: r.width, height: r.height }
      : undefined
  return {
    id: m.id,
    options,
    selected: typeof m.selected === "number" ? m.selected : -1,
    rect,
    at,
  }
}

/**
 * The options of a page's drop-down list, under the list on the frame, or at the press that
 * opened it for a list inside a frame. Choosing one, or closing the menu, answers the page;
 * the focus goes back to the frame either way.
 */
export function PageListMenu({
  list,
  canvas,
  frame,
  onAnswer,
}: {
  list: PageList | undefined
  canvas: RefObject<HTMLCanvasElement | null>
  frame: RefObject<DrawnFrame | undefined>
  onAnswer: (id: string, index: number) => void
}) {
  // A menu is answered once: choosing an option closes it, which must not answer it again.
  const answered = useRef<string | undefined>(undefined)
  const answer = (index: number) => {
    if (!list || answered.current === list.id) return
    answered.current = list.id
    onAnswer(list.id, index)
  }
  // Placed from the canvas as it is now, so the menu follows the frame if the view moves.
  const anchor = () => {
    const c = canvas.current
    if (!c || !list) return null
    const box = c.getBoundingClientRect()
    const drawn = frame.current
    const r =
      list.rect && drawn
        ? pageBoxToClient(list.rect, box, drawn)
        : list.at
          ? {
              left: box.left + list.at.u * box.width,
              top: box.top + list.at.v * box.height,
              width: 0,
              height: 0,
            }
          : null
    if (!r) return null
    return {
      getBoundingClientRect: () =>
        DOMRect.fromRect({
          x: r.left,
          y: r.top,
          width: r.width,
          height: r.height,
        }),
    }
  }
  // Consecutive options of one group go under its label, as the page's list shows them.
  const runs: { group?: string; items: number[] }[] = []
  list?.options.forEach((o, i) => {
    const last = runs.at(-1)
    if (last && last.group === o.group) last.items.push(i)
    else runs.push({ group: o.group, items: [i] })
  })
  const item = (i: number) => {
    const o = list!.options[i]
    return (
      <DropdownMenuRadioItem
        key={i}
        value={String(i)}
        disabled={o.disabled}
        closeOnClick
        className={o.group ? "pl-4" : undefined}
      >
        <span className="truncate">{o.label || " "}</span>
      </DropdownMenuRadioItem>
    )
  }
  return (
    <DropdownMenu
      open={!!list}
      onOpenChange={(open) => {
        if (!open) answer(-1)
      }}
    >
      <DropdownMenuContent
        anchor={anchor}
        aria-label="The list's options"
        data-testid="page-list"
        finalFocus={canvas}
        className="max-w-[min(32rem,90vw)]"
        // Keys stay with the menu: the live view's shortcuts around it are not for them.
        onKeyDown={(e) => e.stopPropagation()}
        onContextMenu={(e) => {
          e.preventDefault()
          e.stopPropagation()
        }}
      >
        <DropdownMenuRadioGroup
          value={list && list.selected >= 0 ? String(list.selected) : null}
          onValueChange={(v) => answer(Number(v))}
        >
          {runs.map((run) =>
            run.group ? (
              <DropdownMenuGroup key={`g${run.items[0]}`}>
                <DropdownMenuLabel className="font-medium">
                  {run.group}
                </DropdownMenuLabel>
                {run.items.map(item)}
              </DropdownMenuGroup>
            ) : (
              run.items.map(item)
            )
          )}
        </DropdownMenuRadioGroup>
      </DropdownMenuContent>
    </DropdownMenu>
  )
}
