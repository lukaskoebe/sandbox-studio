import { useEffect, useRef, useState } from "react"
import { ArrowUpIcon } from "@phosphor-icons/react"
import { toast } from "sonner"
import { Button } from "@/components/ui/button"
import {
  MessageScrollerButton,
  useMessageScroller,
  useMessageScrollerScrollable,
} from "@/components/ui/message-scroller"
import { errorMessage } from "@/lib/api/client"
import { holdPlace } from "@/lib/hold-place"
import { cn } from "@/lib/utils"

/** Room over the message a jump lands on; one that close to the top is where the reader is. */
const margin = 12

/**
 * The buttons over a thread scrolled up from its end: to the closest message of the user's above
 * the view, and to the end. Each click goes one message of theirs further up; past the first
 * loaded one it loads the turns before it, until one of theirs is among them.
 */
export function ScrollButtons({
  earlier,
  onLoadEarlier,
}: {
  /** How many turns before the first one here aren't loaded. */
  earlier: number
  onLoadEarlier: () => Promise<void>
}) {
  const ref = useRef<HTMLButtonElement>(null)
  const { scrollToMessage } = useMessageScroller()
  const scrollable = useMessageScrollerScrollable()
  const [above, setAbove] = useState(false)
  const [loading, setLoading] = useState(false)
  // As the last render has them: loading turns changes both.
  const latest = useRef({ earlier, onLoadEarlier })
  useEffect(() => {
    latest.current = { earlier, onLoadEarlier }
  })

  useEffect(() => {
    const viewport = viewportOf(ref.current)
    if (!viewport) return
    let frame = 0
    const look = () => {
      cancelAnimationFrame(frame)
      frame = requestAnimationFrame(() => setAbove(!!ownAbove(viewport)))
    }
    look()
    viewport.addEventListener("scroll", look, { passive: true })
    return () => {
      cancelAnimationFrame(frame)
      viewport.removeEventListener("scroll", look)
    }
  }, [])

  const jump = () => {
    const viewport = viewportOf(ref.current)
    const target = viewport && ownAbove(viewport)
    if (!viewport || !target?.dataset.messageId) return false
    scrollToMessage(target.dataset.messageId, {
      align: "start",
      behavior: "auto",
      scrollMargin: margin,
    })
    holdPlace(viewport, target)
    return true
  }
  const back = async () => {
    if (jump() || earlier === 0) return
    setLoading(true)
    try {
      for (;;) {
        const { earlier: left, onLoadEarlier: load } = latest.current
        const viewport = viewportOf(ref.current)
        if (viewport) holdPlace(viewport)
        await load()
        // The turns are on the page, and the reading place kept, after the next paint, or later on
        // a busy machine.
        for (
          let i = 0;
          i < 60 && (i < 2 || latest.current.earlier >= left);
          i++
        )
          await new Promise((done) => requestAnimationFrame(done))
        const now = latest.current.earlier
        // None came when the thread was closed.
        if (!ref.current || jump() || now === 0 || now >= left) return
      }
    } catch (err) {
      toast.error(errorMessage(err))
    } finally {
      setLoading(false)
    }
  }

  const active = scrollable.end && (above || earlier > 0)
  return (
    <>
      <Button
        ref={ref}
        variant="secondary"
        size="icon-sm"
        data-active={active}
        tabIndex={active ? undefined : -1}
        aria-hidden={!active}
        disabled={loading}
        title="Your message before this"
        className="absolute inset-s-[calc(50%-1.125rem)] bottom-4 -translate-x-1/2 border-border bg-background text-foreground transition-[translate,scale,opacity] duration-200 hover:bg-muted hover:text-foreground data-[active=false]:pointer-events-none data-[active=false]:translate-y-full data-[active=false]:scale-95 data-[active=false]:opacity-0 max-md:inset-s-[calc(50%-1.5rem)] max-md:size-9 rtl:translate-x-1/2"
        onClick={() => void back()}
      >
        <ArrowUpIcon />
        <span className="sr-only">Your message before this</span>
      </Button>
      <MessageScrollerButton
        title="To the end"
        className={cn(
          "max-md:size-9",
          active &&
            "inset-s-[calc(50%+1.125rem)] max-md:inset-s-[calc(50%+1.5rem)]"
        )}
      />
    </>
  )
}

const viewportOf = (el: HTMLElement | null) =>
  el?.parentElement?.querySelector<HTMLElement>(
    '[data-slot="message-scroller-viewport"]'
  )

/** The closest message of the user's that starts above the view. */
function ownAbove(viewport: HTMLElement) {
  const top = viewport.getBoundingClientRect().top
  return [
    ...viewport.querySelectorAll<HTMLElement>("[data-message-id][data-own]"),
  ]
    .filter((m) => m.getBoundingClientRect().top < top)
    .at(-1)
}
