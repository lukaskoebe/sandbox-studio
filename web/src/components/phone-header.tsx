import { useState, type ReactNode } from "react"
import {
  ArrowLeftIcon,
  CaretDownIcon,
  CheckIcon,
  MagnifyingGlassIcon,
} from "@phosphor-icons/react"
import { ApprovalsButton } from "@/components/approval-stack"
import type { MenuEntry } from "@/components/breadcrumbs"
import { EnvironmentSwitcher } from "@/components/environment-switcher"
import { DarkSwitch } from "@/components/theme-toggle"
import { TopBarSlot } from "@/components/top-bar-slot"
import {
  Sheet,
  SheetContent,
  SheetGrip,
  SheetTitle,
} from "@/components/ui/sheet"
import { openPalette } from "@/lib/palette"
import { cn } from "@/lib/utils"

/** A button of the phone's header: 44px, for a finger. */
const headerButton =
  "grid size-11 shrink-0 place-items-center rounded-md outline-none focus-visible:ring-2 focus-visible:ring-ring/50 focus-visible:ring-inset active:bg-accent [&>svg]:size-5"

/**
 * The row above a page on a phone (docs/frontend.md#on-a-phone): Back, where you are, what it
 * belongs to under it, and what needs you. A tap on the title opens its options and neighbours
 * in a sheet, which are the menus of the wide window's breadcrumbs. A page of the bar below has
 * no Back; More's title switches the environment.
 */
export function PhoneHeader({
  env,
  more,
  title,
  mono,
  sub,
  options,
  entries,
  head,
  onBack,
  search,
}: {
  env: string
  /** The More page, whose title is the environment. */
  more?: boolean
  title: string
  mono?: boolean
  /** The second line; the page's own status follows it. */
  sub?: ReactNode
  /** What the sheet holds, as its name says: "Thread options". */
  options: string
  entries: MenuEntry[]
  /** The sheet's first row, such as the thread's teammate. */
  head?: (close: () => void) => ReactNode
  onBack?: () => void
  /** Whether the row has Search: a thread and a computer need the room. */
  search: boolean
}) {
  const [open, setOpen] = useState(false)
  const close = () => setOpen(false)
  const text = "block min-w-0 truncate text-base leading-tight font-semibold"
  return (
    <nav
      aria-label="Where you are"
      data-slot="breadcrumbs"
      className="flex h-15 shrink-0 items-center border-b px-1"
    >
      {onBack && (
        <button
          type="button"
          aria-label="Back"
          className={headerButton}
          onClick={onBack}
        >
          <ArrowLeftIcon />
        </button>
      )}
      {more ? (
        <div className="min-w-0 flex-1 px-1">
          <EnvironmentSwitcher
            env={env}
            className="h-11 gap-2.5 text-sm [&>span:first-child]:size-7 [&>span:first-child]:text-xs"
          />
        </div>
      ) : (
        <div
          className={cn(
            "relative flex h-full min-w-0 flex-1 flex-col justify-center gap-0.5 px-1.5",
            !onBack && "pl-3",
            // The whole title is the button; what a status links to lies over it.
            "[&_[data-slot=phone-sub]_:is(a,button)]:relative [&_[data-slot=phone-sub]_:is(a,button)]:z-10"
          )}
        >
          {entries.length > 0 ? (
            <button
              type="button"
              aria-label={`${options}: ${title}`}
              aria-haspopup="dialog"
              className="flex max-w-full min-w-0 items-center gap-1.5 self-start text-left outline-none after:absolute after:inset-0 after:rounded-md focus-visible:after:ring-2 focus-visible:after:ring-ring/50 focus-visible:after:ring-inset"
              onClick={() => setOpen(true)}
            >
              <span className={cn(text, mono && "font-mono")}>{title}</span>
              <CaretDownIcon
                weight="bold"
                className="size-3 shrink-0 text-muted-foreground"
              />
            </button>
          ) : (
            <span
              aria-current="page"
              className={cn(
                text,
                mono && "font-mono",
                !onBack && "font-heading"
              )}
            >
              {title}
            </span>
          )}
          <div
            data-slot="phone-sub"
            className="flex min-w-0 items-center gap-1.5 text-xs text-muted-foreground"
          >
            {sub}
            <TopBarSlot name="status" line />
          </div>
        </div>
      )}
      <ApprovalsButton />
      <TopBarSlot />
      {more ? (
        <DarkSwitch className={headerButton} />
      ) : (
        search && (
          <button
            type="button"
            aria-label="Search"
            className={headerButton}
            onClick={openPalette}
          >
            <MagnifyingGlassIcon />
          </button>
        )
      )}
      <Sheet open={open} onOpenChange={setOpen}>
        <SheetContent
          side="bottom"
          showCloseButton={false}
          className="max-h-[85dvh] gap-0 pb-[env(safe-area-inset-bottom)]"
        >
          <SheetGrip />
          <SheetTitle className="sr-only">
            {options}: {title}
          </SheetTitle>
          {head?.(close)}
          <div className="min-h-0 overflow-y-auto overscroll-contain pb-3">
            {entries.map((e, i) =>
              "rule" in e ? (
                <div key={i} aria-hidden className="h-px bg-border" />
              ) : "heading" in e ? (
                <p
                  key={i}
                  className="px-4 pt-4 pb-1.5 section-label text-muted-foreground"
                >
                  {e.heading}
                </p>
              ) : (
                <button
                  key={i}
                  type="button"
                  disabled={e.disabled}
                  aria-current={e.current ? "true" : undefined}
                  className={cn(
                    "flex min-h-13 w-full items-center gap-3.5 px-4 py-2 text-left text-sm outline-none focus-visible:bg-accent active:bg-accent disabled:opacity-50 [&_svg]:size-5 [&_svg]:shrink-0",
                    e.inset && "pl-9",
                    e.destructive && "text-destructive"
                  )}
                  onClick={() => {
                    close()
                    e.run()
                  }}
                >
                  {e.lead && (
                    <span className="grid size-5 shrink-0 place-items-center">
                      {e.lead}
                    </span>
                  )}
                  <span className="grid min-w-0 flex-1 gap-0.5">
                    <span className={cn("truncate", e.mono && "font-mono")}>
                      {e.label}
                    </span>
                    {e.hint && (
                      <span className="text-xs text-muted-foreground">
                        {e.hint}
                      </span>
                    )}
                  </span>
                  {e.right && (
                    <span className="max-w-32 shrink-0 truncate text-xs text-muted-foreground">
                      {e.right}
                    </span>
                  )}
                  {e.current && <CheckIcon className="text-primary" />}
                </button>
              )
            )}
          </div>
        </SheetContent>
      </Sheet>
    </nav>
  )
}
