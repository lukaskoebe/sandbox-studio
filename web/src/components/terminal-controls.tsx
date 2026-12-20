import {
  ArrowDownIcon,
  ArrowLeftIcon,
  ArrowRightIcon,
  ArrowUpIcon,
  KeyboardIcon,
} from "@phosphor-icons/react"
import { Button } from "@/components/ui/button"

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
        onClick={() => onInput("\x1b[D")}
        title="Arrow left"
      >
        <ArrowLeftIcon />
      </KeyButton>
      <KeyButton
        aria-label="Arrow down"
        className={keyClassName}
        disabled={disabled}
        onClick={() => onInput("\x1b[B")}
        title="Arrow down"
      >
        <ArrowDownIcon />
      </KeyButton>
      <KeyButton
        aria-label="Arrow up"
        className={keyClassName}
        disabled={disabled}
        onClick={() => onInput("\x1b[A")}
        title="Arrow up"
      >
        <ArrowUpIcon />
      </KeyButton>
      <KeyButton
        aria-label="Arrow right"
        className={keyClassName}
        disabled={disabled}
        onClick={() => onInput("\x1b[C")}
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

function KeyButton({
  className,
  children,
  ...props
}: React.ComponentProps<typeof Button>) {
  return (
    <Button
      type="button"
      variant="secondary"
      size="sm"
      className={className}
      {...props}
      onPointerDown={(event) => {
        event.preventDefault()
        props.onPointerDown?.(event)
      }}
      onMouseDown={(event) => {
        event.preventDefault()
        props.onMouseDown?.(event)
      }}
    >
      {children}
    </Button>
  )
}
