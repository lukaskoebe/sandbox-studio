import { Checkbox } from "@/components/ui/checkbox"
import { $api } from "@/lib/api/client"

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
  return (
    <label className="flex items-start gap-2 text-xs/relaxed">
      <Checkbox
        checked={checked}
        onCheckedChange={onCheckedChange}
        disabled={disabled || (unsupported && !checked)}
        className="mt-0.5"
      />
      <span>
        Nested virtualization
        <span className="block text-muted-foreground">
          {unsupported
            ? host.data.reason
            : "Lets it run VMs of its own, such as KVM guests or an Android emulator."}
        </span>
      </span>
    </label>
  )
}
