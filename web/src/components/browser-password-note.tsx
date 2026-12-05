import { Popover as PopoverPrimitive } from "@base-ui/react/popover"
import { Button } from "@/components/ui/button"
import type { FrameAnchor } from "@/lib/browser-coords"

const docsURL =
  "https://lukaskoebe.github.io/sandbox-studio/browser/#passwords-you-type"

/**
 * What a teammate can and can't see of a password the user types into its browser
 * (docs/browser.md#passwords-the-user-types). It shows beside the field the first time the user
 * focuses one while driving, and again from the window's menu. It doesn't take the focus, so
 * typing goes on into the page while it shows.
 */
export function PasswordNote({
  name,
  anchor,
  first,
  onClose,
}: {
  name: string
  /** The field, or the menu's button; the note is open while there is one. */
  anchor?: FrameAnchor | Element | null
  /** Shown because a password field got the focus, rather than asked for. */
  first: boolean
  /** Got it: the note was read. */
  onClose: () => void
}) {
  return (
    <PopoverPrimitive.Root open={!!anchor} modal={false}>
      <PopoverPrimitive.Portal>
        <PopoverPrimitive.Positioner
          anchor={anchor}
          // Beside the field, so it covers neither the field nor, under it, Sign in; without
          // the room it goes to the other side, else above or under the field.
          side={first ? "right" : "bottom"}
          align={first ? "center" : "end"}
          sideOffset={10}
          collisionPadding={8}
          className="isolate z-50 outline-none"
        >
          <PopoverPrimitive.Popup
            data-testid="password-note"
            initialFocus={false}
            finalFocus={false}
            className="grid w-80 max-w-[calc(100vw-1rem)] gap-1.5 rounded-lg bg-popover p-3 text-xs/relaxed text-popover-foreground shadow-lg ring-1 ring-primary outline-none"
            // Keys stay with the note: the live view's shortcuts around it are not for them.
            onKeyDown={(e) => e.stopPropagation()}
          >
            <PopoverPrimitive.Arrow className="size-2.5 rotate-45 border-primary bg-popover data-[side=bottom]:-top-1.5 data-[side=bottom]:border-t data-[side=bottom]:border-l data-[side=left]:-right-1.5 data-[side=left]:border-t data-[side=left]:border-r data-[side=right]:-left-1.5 data-[side=right]:border-b data-[side=right]:border-l data-[side=top]:-bottom-1.5 data-[side=top]:border-r data-[side=top]:border-b" />
            {first && (
              <p className="section-label text-primary">First password field</p>
            )}
            <PopoverPrimitive.Title className="text-sm font-medium">
              What {name} sees of your password
            </PopoverPrimitive.Title>
            <PopoverPrimitive.Description
              render={<ul />}
              className="grid list-disc gap-1 pl-4 text-muted-foreground"
            >
              <li>
                While you drive, {name} is paused: no screenshots, page text or
                keys reach it.
              </li>
              <li>
                After you hand back, password fields stay blank to it, and show
                as dots in screenshots.
              </li>
              <li>
                Until this page&apos;s address changes, it gets no screenshots
                or field values of the page at all, in case the page shows the
                password.
              </li>
              <li>
                Text in other fields it can read after you hand back (on this
                page, once the address changes).
              </li>
              <li>
                Signed in, {name} can use the site as you, within its site
                rules. On an app {name} runs itself, its code gets what you
                type.
              </li>
            </PopoverPrimitive.Description>
            <div className="mt-1 flex items-center justify-between gap-1.5">
              <a
                href={docsURL}
                target="_blank"
                rel="noreferrer"
                className="underline underline-offset-4"
              >
                Learn more
              </a>
              <Button size="xs" onClick={onClose}>
                Got it
              </Button>
            </div>
          </PopoverPrimitive.Popup>
        </PopoverPrimitive.Positioner>
      </PopoverPrimitive.Portal>
    </PopoverPrimitive.Root>
  )
}
