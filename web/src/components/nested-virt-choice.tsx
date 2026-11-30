import { Checkbox } from "@/components/ui/checkbox"
import { $api } from "@/lib/api/client"
import { cn } from "@/lib/utils"

/**
 * Nested virtualization for a new VM, as a checkbox. On a host without it the box is off and
 * says why, though one that is on can still be turned off.
 */
export function NestedVirtChoice({
  checked,
  onCheckedChange,
  disabled,
}: {
  checked: boolean
  onCheckedChange: (on: boolean) => void
  disabled?: boolean
}) {
  const host = $api.useQuery("get", "/api/system/nested-virt")
  const unsupported = host.data && !host.data.supported
  const off = disabled || (unsupported && !checked)
  return (
    <label
      className={cn(
        "flex items-start gap-2 text-xs/relaxed",
        off && "cursor-not-allowed"
      )}
    >
      <Checkbox
        checked={checked}
        onCheckedChange={onCheckedChange}
        disabled={off}
        className="mt-0.5"
      />
      <span>
        <span className={cn(off && "text-muted-foreground")}>
          Nested virtualization
        </span>
        <span className="block text-muted-foreground">
          {unsupported
            ? host.data.reason
            : "Lets it run VMs of its own, such as KVM guests or an Android emulator."}
        </span>
      </span>
    </label>
  )
}
