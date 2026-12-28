import { Fragment, useState } from "react"
import { Link } from "@tanstack/react-router"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import { ArrowCircleUpIcon, RobotIcon, XIcon } from "@phosphor-icons/react"
import { Notice } from "@/components/notice"
import { SettingRow } from "@/components/setting-row"
import { Button } from "@/components/ui/button"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import {
  $api,
  errorMessage,
  type AgentComputer,
  type HarnessUpdates,
} from "@/lib/api/client"
import { harnessLabels } from "@/lib/teammates"
import { formatAge } from "@/lib/utils"

const modes: Record<HarnessUpdates["mode"], string> = {
  off: "Off",
  tell: "Tell me",
  install: "Install when idle",
}

/** What Settings says of a computer that isn't on the newest version, or nothing. */
function computerLine(c: AgentComputer) {
  switch (c.state) {
    case "available":
      return c.note || "Has an older version."
    case "kept":
      return "Keeps its version."
    case "updating":
      return "Updating now."
    case "restart":
      return "Restart it once: it started before Studio could update it."
    default:
      return ""
  }
}

/** Settings › General: how the teammates' coding agents are updated (docs/harnesses.md). */
export function HarnessUpdatesSection() {
  const queryClient = useQueryClient()
  const { data: st } = $api.useQuery("get", "/api/system/harness-updates")
  const set = $api.useMutation("put", "/api/system/harness-updates", {
    onSuccess: (data) =>
      queryClient.setQueryData(["get", "/api/system/harness-updates"], data),
    onError: (err) =>
      toast.error("Could not change the updates of coding agents", {
        description: errorMessage(err),
      }),
  })
  const waiting = (st?.computers ?? []).filter((c) => computerLine(c))
  return (
    <SettingRow
      icon={RobotIcon}
      title="Update coding agents"
      description="Claude Code, Codex and OpenCode in the teammates' computers. Studio looks once a day for a stable release that has been out for a day. Install when idle also installs it in running computers where nothing works, one at a time, tries it, and puts the old version back if it doesn't work."
      control={
        <Select
          value={st?.mode ?? "tell"}
          onValueChange={(v) => v && set.mutate({ body: { mode: v } })}
          items={modes}
          disabled={!st || set.isPending}
        >
          <SelectTrigger
            size="sm"
            aria-label="Update coding agents"
            className="w-48"
          >
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {Object.entries(modes).map(([v, text]) => (
              <SelectItem key={v} value={v}>
                {text}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      }
    >
      {st && st.releases.length > 0 && (
        <p className="text-muted-foreground">
          Newest:{" "}
          {st.releases.map((r, i) => (
            <Fragment key={r.harness}>
              {i > 0 && ", "}
              {harnessLabels[r.harness]}{" "}
              <span className="font-mono">{r.version}</span>
              {r.skipped && " (didn't work, skipped)"}
            </Fragment>
          ))}
          {st.checkedAt && <> · checked {formatAge(st.checkedAt)}</>}
        </p>
      )}
      {waiting.length > 0 && (
        <ul
          aria-label="Computers not on the newest version"
          className="grid max-h-48 gap-1 overflow-y-auto text-muted-foreground"
        >
          {waiting.map((c) => (
            <li key={`${c.sandboxId} ${c.harness}`}>
              <ComputerLink computer={c} />: {harnessLabels[c.harness]}{" "}
              <span className="font-mono">{c.version}</span>. {computerLine(c)}
            </li>
          ))}
        </ul>
      )}
      {st?.error && (
        <p className="text-destructive">Last check failed: {st.error}</p>
      )}
    </SettingRow>
  )
}

function ComputerLink({
  computer: c,
}: {
  computer: { environmentId: string; sandboxId: string; name: string }
}) {
  return (
    <Link
      to="/e/$env/sandboxes/$id"
      params={{ env: c.environmentId, id: c.sandboxId }}
      className="font-mono underline underline-offset-4"
    >
      {c.name}
    </Link>
  )
}

/** How many computers a line on Home names; Settings lists them all. */
const shown = 3

const dismissedKey = "studio.harness-updates-notice"

function readDismissed(): string[] {
  try {
    const v: unknown = JSON.parse(localStorage.getItem(dismissedKey) ?? "[]")
    return Array.isArray(v) ? v.filter((x) => typeof x === "string") : []
  } catch {
    return []
  }
}

/**
 * Home's lines about the coding agents: a version that didn't work and was put back, and, when
 * Studio only tells, a release this environment's computers are behind. Dismissing one hides it
 * until the next version.
 */
export function HarnessUpdatesNotice({ env }: { env: string }) {
  const { data: st } = $api.useQuery("get", "/api/system/harness-updates")
  const [dismissed, setDismissed] = useState(readDismissed)
  if (!st) return null
  const dismiss = (key: string) => {
    const next = [...dismissed, key].slice(-50)
    setDismissed(next)
    try {
      localStorage.setItem(dismissedKey, JSON.stringify(next))
    } catch {
      // The line just shows again next time.
    }
  }
  const close = (key: string) => (
    <Button
      size="icon-sm"
      variant="ghost"
      aria-label="Dismiss"
      title="Dismiss until the next version"
      onClick={() => dismiss(key)}
    >
      <XIcon />
    </Button>
  )
  const failed = st.failures
    .filter((f) => f.environmentId === env)
    .map((f) => ({ f, key: `failed ${f.harness} ${f.version}` }))
    .filter(({ key }) => !dismissed.includes(key))
  const behind = st.releases
    .map((r) => ({
      r,
      key: `new ${env} ${r.harness} ${r.version}`,
      computers: st.computers.filter(
        (c) =>
          c.environmentId === env &&
          c.harness === r.harness &&
          c.state === "available"
      ),
    }))
    .filter(
      ({ key, computers }) =>
        st.mode === "tell" && computers.length > 0 && !dismissed.includes(key)
    )
  return (
    <>
      {failed.map(({ f, key }) => (
        <Notice
          key={key}
          aria-label={`${harnessLabels[f.harness]} update`}
          tone="waiting"
          icon={<ArrowCircleUpIcon />}
          actions={close(key)}
        >
          <span title={f.why}>
            {harnessLabels[f.harness]}{" "}
            <span className="font-mono">{f.version}</span> didn&apos;t work on{" "}
            <ComputerLink computer={f} />
            {f.stuck ? (
              <>
                , and <span className="font-mono">{f.previous}</span>{" "}
                couldn&apos;t be put back: {f.stuck}. Update it from the
                computer&apos;s Details.
              </>
            ) : (
              <>
                , so Studio put <span className="font-mono">{f.previous}</span>{" "}
                back and skips this version.
              </>
            )}
          </span>
        </Notice>
      ))}
      {behind.map(({ r, key, computers }) => (
        <Notice
          key={key}
          aria-label={`${harnessLabels[r.harness]} release`}
          icon={<ArrowCircleUpIcon />}
          actions={
            <>
              <Link
                to="/e/$env/settings/general"
                params={{ env }}
                className="underline underline-offset-4"
              >
                Install when idle
              </Link>
              {close(key)}
            </>
          }
        >
          {harnessLabels[r.harness]}{" "}
          <span className="font-mono">{r.version}</span> is out. Update it from
          Details of{" "}
          {computers.slice(0, shown).map((c, i) => (
            <Fragment key={c.sandboxId}>
              {i > 0 && ", "}
              <ComputerLink computer={c} />
            </Fragment>
          ))}
          {computers.length > shown && (
            <>
              {" "}
              and{" "}
              <Link
                to="/e/$env/settings/general"
                params={{ env }}
                className="underline underline-offset-4"
              >
                {computers.length - shown} more
              </Link>
            </>
          )}
          .
        </Notice>
      ))}
    </>
  )
}
