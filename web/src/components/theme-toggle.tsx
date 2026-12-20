import {
  DesktopIcon,
  MoonIcon,
  SunIcon,
  type Icon,
} from "@phosphor-icons/react"
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group"
import {
  setThemeMode,
  useResolvedTheme,
  useThemeMode,
  type ThemeMode,
} from "@/lib/theme"

const modes: { value: ThemeMode; label: string; icon: Icon }[] = [
  { value: "system", label: "System", icon: DesktopIcon },
  { value: "light", label: "Light", icon: SunIcon },
  { value: "dark", label: "Dark", icon: MoonIcon },
]

/**
 * Picks system, light or dark for this browser; lib/theme.ts stores the choice. It sits in the
 * sidebar's footer (docs/design/ui-style.md) and in Settings › Appearance.
 */
export function ThemeToggle({
  className,
  labelled,
}: {
  className?: string
  /** The words beside the icons, as Settings › Appearance shows them. */
  labelled?: boolean
}) {
  const mode = useThemeMode()
  return (
    <ToggleGroup
      aria-label="Theme"
      variant="outline"
      size="sm"
      value={[mode]}
      onValueChange={(v) => {
        const next = modes.find((m) => m.value === v[0])
        if (next) setThemeMode(next.value)
      }}
      className={className}
    >
      {modes.map((m) => (
        <ToggleGroupItem
          key={m.value}
          value={m.value}
          aria-label={m.label}
          title={labelled ? undefined : m.label}
        >
          <m.icon />
          {labelled && m.label}
        </ToggleGroupItem>
      ))}
    </ToggleGroup>
  )
}

/** One button between light and dark, where there is no room for three. */
export function DarkSwitch({ className }: { className?: string }) {
  const dark = useResolvedTheme() === "dark"
  return (
    <button
      type="button"
      aria-label={dark ? "Light colours" : "Dark colours"}
      className={className}
      onClick={() => setThemeMode(dark ? "light" : "dark")}
    >
      {dark ? <SunIcon /> : <MoonIcon />}
    </button>
  )
}
