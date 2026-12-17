import { HardDriveIcon } from "@phosphor-icons/react"
import { Notice } from "@/components/notice"
import { RemoveOldImages } from "@/components/old-images"
import { $api } from "@/lib/api/client"
import { formatBytes } from "@/lib/utils"

/**
 * Home's and Computers' notice while the disk with Studio's data or microsandbox's home is
 * getting full (getHostDisk): under warnBelow it warns, under refuseBelow Studio makes no new
 * computers, except on macOS (refuses false), whose figure leaves out purgeable space. Asked
 * every half minute, as the disk fills while nobody clicks.
 */
export function HostDiskNotice() {
  const disk = $api.useQuery("get", "/api/system/host-disk", undefined, {
    refetchInterval: 30_000,
  }).data
  if (!disk || disk.level === "ok") return null
  const full = disk.level === "full"
  return (
    <Notice aria-label="Host disk" tone="waiting" icon={<HardDriveIcon />}>
      <strong className="font-medium text-foreground">
        Only {formatBytes(disk.free)} free on this machine&apos;s disk
      </strong>{" "}
      {disk.dir && (
        <>
          (<span className="font-mono">{disk.dir}</span>)
        </>
      )}
      .{" "}
      {!disk.refuses ? (
        <>
          That leaves out what macOS can purge, such as caches and local
          snapshots, so more may be free. Keep {formatBytes(disk.warnBelow)}{" "}
          free: when the disk fills, running computers stop writing.
        </>
      ) : full ? (
        <>
          Studio makes no new computers until {formatBytes(disk.refuseBelow)}{" "}
          are free; running ones keep going, but stop writing when the disk
          fills.
        </>
      ) : (
        <>
          Keep {formatBytes(disk.warnBelow)} free: under{" "}
          {formatBytes(disk.refuseBelow)} Studio makes no new computers.
        </>
      )}{" "}
      Delete computers, forks and checkpoints you no longer need, remove the
      base images of earlier Studio releases, or free space elsewhere on the
      disk.
      <span className="mt-2 block">
        <RemoveOldImages size="xs" />
      </span>
    </Notice>
  )
}
