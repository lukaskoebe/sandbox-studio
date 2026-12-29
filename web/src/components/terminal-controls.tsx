import { useEffect, useRef } from "react"
import {
  ArrowDownIcon,
  ArrowLeftIcon,
  ArrowRightIcon,
  ArrowUpIcon,
  KeyboardIcon,
} from "@phosphor-icons/react"
import { Button } from "@/components/ui/button"
import { cn } from "@/lib/utils"

// One row of eight, as wide as the screen together.
const keyClassName =
  "h-11 min-w-0 flex-1 touch-manipulation px-0 [&_svg]:size-4"

export function TerminalControls({
  disabled,
  ctrlArmed,
  onToggleCtrl,
  onInput,
  onFocus,
}: {
  disabled: boolean
  ctrlArmed: boolean
  onToggleCtrl: () => void
  onInput: (data: string) => void
  onFocus: () => void
}) {
  return (
    <div
      role="group"
      aria-label="Terminal keys"
      className="flex shrink-0 gap-1 border-t border-[#2a3035] p-1 md:hidden [@media(pointer:coarse)]:!flex"
    >
      <KeyButton
        aria-label="Control key. Applies to the next key."
        aria-pressed={ctrlArmed}
        className={keyClassName}
        disabled={disabled}
        onClick={onToggleCtrl}
        title="Control key (next key)"
        variant={ctrlArmed ? "outline" : "secondary"}
      >
        Ctrl
      </KeyButton>
      <KeyButton
        aria-label="Escape"
        className={keyClassName}
        disabled={disabled}
        onClick={() => onInput("\x1b")}
        title="Escape"
      >
        Esc
      </KeyButton>
      <KeyButton
        aria-label="Tab"
        className={keyClassName}
        disabled={disabled}
        onClick={() => onInput("\t")}
        title="Tab"
      >
        Tab
      </KeyButton>
      <KeyButton
        aria-label="Arrow left"
        className={keyClassName}
        disabled={disabled}
        repeats
        onPress={() => onInput("\x1b[D")}
        title="Arrow left"
      >
        <ArrowLeftIcon />
      </KeyButton>
      <KeyButton
        aria-label="Arrow down"
        className={keyClassName}
        disabled={disabled}
        repeats
        onPress={() => onInput("\x1b[B")}
        title="Arrow down"
      >
        <ArrowDownIcon />
      </KeyButton>
      <KeyButton
        aria-label="Arrow up"
        className={keyClassName}
        disabled={disabled}
        repeats
        onPress={() => onInput("\x1b[A")}
        title="Arrow up"
      >
        <ArrowUpIcon />
      </KeyButton>
      <KeyButton
        aria-label="Arrow right"
        className={keyClassName}
        disabled={disabled}
        repeats
        onPress={() => onInput("\x1b[C")}
        title="Arrow right"
      >
        <ArrowRightIcon />
      </KeyButton>
      <KeyButton
        aria-label="Focus terminal keyboard"
        className={keyClassName}
        disabled={disabled}
        onClick={onFocus}
        title="Show keyboard"
      >
        <KeyboardIcon />
      </KeyButton>
    </div>
  )
}

/** A held arrow goes again after this long, and then this often, as a keyboard's does. */
const repeatAfter = 400
const repeatEvery = 60

/**
 * A key that leaves the focus, and so the phone's keyboard, where it is. One that repeats presses
 * as the finger lands, and again while it stays.
 */
function KeyButton({
  className,
  children,
  repeats = false,
  onPress,
  ...props
}: React.ComponentProps<typeof Button> & {
  repeats?: boolean
  onPress?: () => void
}) {
  const press = useRef(onPress)
  useEffect(() => {
    press.current = onPress
  })
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined)
  // The click that ends a press has been answered already.
  const pressed = useRef(false)
  const stop = () => clearTimeout(timer.current)
  const { disabled } = props
  useEffect(() => {
    if (disabled) clearTimeout(timer.current)
  }, [disabled])
  useEffect(() => {
    // Another app or tab in front never says that the finger went up.
    const away = () => clearTimeout(timer.current)
    window.addEventListener("blur", away)
    document.addEventListener("visibilitychange", away)
    return () => {
      away()
      window.removeEventListener("blur", away)
      document.removeEventListener("visibilitychange", away)
    }
  }, [])
  const hold = () => {
    pressed.current = true
    stop()
    const again = () => {
      press.current?.()
      timer.current = setTimeout(again, repeatEvery)
    }
    press.current?.()
    timer.current = setTimeout(again, repeatAfter)
  }
  return (
    <Button
      type="button"
      variant="secondary"
      size="sm"
      {...props}
      className={cn("select-none [-webkit-touch-callout:none]", className)}
      onPointerDown={(event) => {
        event.preventDefault()
        if (repeats && event.button === 0) hold()
      }}
      onPointerUp={stop}
      onPointerCancel={stop}
      onPointerLeave={stop}
      onMouseDown={(event) => event.preventDefault()}
      // A finger that rests would open the browser's menu.
      onContextMenu={(event) => event.preventDefault()}
      onClick={(event) => {
        props.onClick?.(event)
        // Without a count it is no finger's click, but a key's or a screen reader's.
        if (!pressed.current || event.detail === 0) onPress?.()
        pressed.current = false
      }}
    >
      {children}
    </Button>
  )
}
