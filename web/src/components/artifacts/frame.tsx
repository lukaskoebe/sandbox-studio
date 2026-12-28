import {
  useEffect,
  useRef,
  useState,
  type CSSProperties,
  type IframeHTMLAttributes,
} from "react"
import { ArrowClockwiseIcon, WarningIcon } from "@phosphor-icons/react"
import { Button } from "@/components/ui/button"
import { framePolicy, frameSrc } from "@/lib/artifacts"
import { useResolvedTheme, useStyleName } from "@/lib/theme"
import { cn } from "@/lib/utils"

/** What a page in the frame asks of Studio, after a click in it: a link out, or one of its files. */
export type FrameAsk =
  { type: "link"; url: string } | { type: "file"; path: string }

/** How long after one ask of a kind the frame takes no other of it: a page can't ask in a loop. */
const askGap = 1000

/**
 * An artifact's page or SVG in a sandboxed frame (allow-scripts only) on its opaque origin, with
 * the csp attribute where the browser has it. Studio's frame script says hello as each page
 * loads (watch); a load without one is a page that moved the frame elsewhere, which the frame
 * then doesn't show. onAsk gets what the page asks for, only right after the user used the
 * frame (it has the focus, and the browser counts a recent click or key) and at most once a
 * second; blocked holds them off, as while one is being asked about.
 */
export function SandboxFrame(props: FrameProps) {
  // Another version starts over: what the page before did, such as leaving, isn't its doing.
  return <VersionFrame key={props.src} {...props} />
}

type FrameProps = {
  src: string
  base: string
  title: string
  /** An HTML page, which has Studio's frame script: a load without its hello is a page leaving. */
  watch: boolean
  onAsk?: (ask: FrameAsk) => void
  blocked?: () => boolean
  className?: string
  style?: CSSProperties
  /** Shown, not used: no focus, no clicks. */
  preview?: boolean
}

function VersionFrame({
  src,
  base,
  title,
  watch,
  onAsk,
  blocked,
  className,
  style,
  preview,
}: FrameProps) {
  const theme = useResolvedTheme()
  const look = useStyleName()
  const ref = useRef<HTMLIFrameElement>(null)
  const [shown, setShown] = useState(0)
  const [left, setLeft] = useState(false)
  const loads = useRef(0)
  const hellos = useRef(0)
  const lastAsk = useRef({ link: 0, file: 0 })
  const latest = useRef({ onAsk, blocked })
  useEffect(() => {
    latest.current = { onAsk, blocked }
  })
  useEffect(() => {
    const listen = (e: MessageEvent) => {
      if (!ref.current || e.source !== ref.current.contentWindow) return
      const m = e.data as {
        type?: unknown
        url?: unknown
        path?: unknown
      } | null
      if (m?.type === "studio:hello") {
        hellos.current++
        return
      }
      const { onAsk: ask, blocked: held } = latest.current
      if (!ask || held?.()) return
      const used =
        document.activeElement === ref.current &&
        (!("userActivation" in navigator) || navigator.userActivation.isActive)
      const now = Date.now()
      const last = lastAsk.current
      if (!used) return
      if (m?.type === "studio:open-link" && typeof m.url === "string") {
        if (now - last.link < askGap) return
        last.link = now
        ask({ type: "link", url: m.url })
      } else if (m?.type === "studio:open-file" && typeof m.path === "string") {
        if (now - last.file < askGap) return
        last.file = now
        ask({ type: "file", path: m.path })
      }
    }
    window.addEventListener("message", listen)
    return () => window.removeEventListener("message", listen)
  }, [])
  const onLoad = () => {
    if (!watch) return
    const n = ++loads.current
    // The hello is posted while the page loads; it may land just after the frame's load event.
    setTimeout(() => {
      if (loads.current === n && hellos.current < n) setLeft(true)
    }, 800)
  }
  const again = () => {
    loads.current = 0
    hellos.current = 0
    setLeft(false)
    setShown(shown + 1)
  }
  if (left)
    return (
      <div
        role="status"
        className={cn(
          "grid place-content-center justify-items-center gap-2 bg-muted/40 p-6 text-center text-xs",
          preview ? "absolute inset-0" : className
        )}
        style={preview ? undefined : style}
      >
        <WarningIcon className="size-5 text-(--st-waiting-fg)" />
        <p className="max-w-xs">
          This page tried to leave for another address, so Studio stopped
          showing it. Pages can't reach the internet from Studio.
        </p>
        {!preview && (
          <Button variant="outline" size="sm" onClick={again}>
            <ArrowClockwiseIcon /> Show it again
          </Button>
        )}
      </div>
    )
  // CSP Embedded Enforcement: React passes the attribute through as it is.
  const csp = {
    csp: framePolicy(window.location.origin, base),
  } as IframeHTMLAttributes<HTMLIFrameElement>
  return (
    <iframe
      key={shown}
      ref={ref}
      title={title}
      src={frameSrc(src, theme, look)}
      sandbox="allow-scripts"
      referrerPolicy="no-referrer"
      onLoad={onLoad}
      {...csp}
      {...(preview
        ? { tabIndex: -1, inert: true, loading: "lazy" as const }
        : {})}
      className={cn("w-full border-0 bg-white", className)}
      style={style}
    />
  )
}
