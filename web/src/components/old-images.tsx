import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import { $api, errorMessage } from "@/lib/api/client"
import { formatBytes } from "@/lib/utils"

/**
 * Removes the base images of earlier Studio releases (docs/sandboxes.md#freeing-space). Computers
 * keep running, and what one of them, a checkpoint or a template needs stays.
 */
export function RemoveOldImages({
  size,
}: {
  size?: React.ComponentProps<typeof Button>["size"]
}) {
  const queryClient = useQueryClient()
  const clean = $api.useMutation("post", "/api/system/images/clean", {
    onSuccess: (r) => {
      for (const path of ["/api/system/images", "/api/system/host-disk"])
        void queryClient.invalidateQueries({ queryKey: ["get", path] })
      if (r.removed === 0)
        toast.info("No old images to remove", {
          description:
            r.inUse > 0
              ? "Computers and checkpoints still use the older ones. Rebasing a computer moves it to the current one."
              : undefined,
        })
      else
        toast.success(`Freed ${formatBytes(r.freed)}`, {
          description: `Removed ${r.removed} old ${r.removed === 1 ? "image" : "images"}.`,
        })
    },
    onError: (err) =>
      toast.error("Could not remove the old images", {
        description: errorMessage(err),
      }),
  })
  return (
    <Button
      size={size}
      variant="outline"
      disabled={clean.isPending}
      onClick={() => clean.mutate({})}
    >
      {clean.isPending && <Spinner />}
      Remove old images
    </Button>
  )
}
