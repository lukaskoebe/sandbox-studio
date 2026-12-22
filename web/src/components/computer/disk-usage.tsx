import { formatMiB } from "@/components/sandbox-details"
import { $api, type DiskUse, type Sandbox } from "@/lib/api/client"
import { cn, formatBytes } from "@/lib/utils"

const diskNames: Record<DiskUse["name"], string> = {
  workspace: "Workspace",
  home: "Home",
  docker: "Docker",
  root: "Root",
}

/** The disks Studio made the computer with, as their sizes alone. */
function sizesOf(sb: Sandbox): DiskUse[] {
  return [
    {
      name: "workspace",
      path: "/workspace",
      sizeMiB: sb.workspaceMiB,
      measured: false,
    },
    ...(sb.homeMiB
      ? [
          {
            name: "home" as const,
            path: "/home/agent",
            sizeMiB: sb.homeMiB,
            measured: false,
          },
        ]
      : []),
    {
      name: "docker",
      path: "/var/lib/docker",
      sizeMiB: sb.dockerMiB,
      measured: false,
    },
    { name: "root", path: "/", sizeMiB: sb.rootMiB ?? 4096, measured: false },
  ]
}

/**
 * The computer's disks, each with a bar of what is used against what is free, as its guest
 * said a few seconds ago. While it doesn't run, or its agent can't say, they show their sizes
 * alone.
 */
export function DiskUsageList({
  env,
  sandbox: sb,
}: {
  env: string
  sandbox: Sandbox
}) {
  const running = sb.status === "running"
  const usage = $api.useQuery(
    "get",
    "/api/environments/{env}/sandboxes/{id}/disks",
    { params: { path: { env, id: sb.id } } },
    // Disks fill slower than CPU and memory move, so this asks half as often as the meters.
    {
      enabled: running,
      refetchInterval: running ? 10_000 : false,
      retry: false,
    }
  )
  const data = running ? usage.data : undefined
  const disks = (data?.disks ?? sizesOf(sb)).filter(
    (d) => d.measured || d.sizeMiB
  )
  const measured = disks.some((d) => d.measured)
  const note = !running
    ? "How full each is shows while it runs."
    : data?.outdated
      ? measured
        ? "Restart it to see its root disk too: its agent is from an older Studio."
        : "Restart it to see how full its disks are: its agent is from an older Studio."
      : undefined
  return (
    <div className="grid gap-3">
      <ul className="grid gap-3">
        {disks.map((d) => (
          <DiskRow key={d.name} disk={d} />
        ))}
      </ul>
      {note && <p className="text-muted-foreground">{note}</p>}
    </div>
  )
}

/** One disk: its name, mount and size, and while measured its bar with used and free. */
function DiskRow({ disk: d }: { disk: DiskUse }) {
  const name = diskNames[d.name]
  const used = d.used ?? 0
  const free = d.free ?? 0
  const total = d.total ?? 0
  const size = d.sizeMiB ? formatMiB(d.sizeMiB) : formatBytes(total)
  return (
    <li className="grid min-w-0 gap-1">
      <span className="flex min-w-0 items-baseline gap-2">
        <span className="min-w-0 flex-1 truncate">
          {name}{" "}
          <span className="font-mono text-muted-foreground">{d.path}</span>
        </span>
        {/* Up here rather than beside the free space, which a narrow card would wrap. */}
        {d.measured && d.low && (
          <span className="shrink-0 text-caption text-(--st-waiting-fg) dark:text-(--st-waiting)">
            nearly full
          </span>
        )}
        <span className="shrink-0 font-mono tabular-nums">{size}</span>
      </span>
      {d.measured && total > 0 && (
        <>
          <span
            role="meter"
            aria-label={name}
            aria-valuemin={0}
            aria-valuemax={total}
            aria-valuenow={used}
            aria-valuetext={`${formatBytes(used)} used, ${formatBytes(free)} free${d.low ? ", nearly full" : ""}`}
            className="h-1.5 overflow-hidden rounded-full bg-muted"
          >
            <span
              className={cn(
                "block h-full rounded-full bg-primary/75",
                d.low && "bg-(--st-waiting)"
              )}
              style={{
                width: `${Math.min(100, Math.max(1, (used / total) * 100))}%`,
              }}
            />
          </span>
          <span className="flex min-w-0 justify-between gap-2 font-mono text-caption whitespace-nowrap text-muted-foreground tabular-nums">
            <span>{formatBytes(used)} used</span>
            <span
              className={cn(
                d.low && "text-(--st-waiting-fg) dark:text-(--st-waiting)"
              )}
            >
              {formatBytes(free)} free
            </span>
          </span>
        </>
      )}
    </li>
  )
}
