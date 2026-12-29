import { gitChangeCount, useGitStatus } from "@/components/computer/git-changes"
import { isGitApproval } from "@/components/git-review"
import { phase } from "@/components/status-badge"
import { usePendingApprovals } from "@/hooks/use-pending-approvals"
import { $api, type Sandbox, type Teammate } from "@/lib/api/client"
import { isBrowserAsk } from "@/lib/approval-kinds"
import type { ScreenTab } from "@/lib/computer"
import { usePreviewSetting } from "@/lib/preview-setting"

/** The tabs a computer's screen has now, the one asked for among them, and what each counts. */
export function useScreenTabs(
  env: string,
  sb: Sandbox,
  owner: Teammate | undefined,
  asked: ScreenTab | undefined,
  /** Whether the screen shows, rather than a bar that names its tabs. */
  open = true
) {
  const p = phase(sb)
  const previewSetting = usePreviewSetting()
  const previews = previewSetting.enabled
  // A link to the Preview tab, such as a preview on Home, shows it while previews are off too,
  // to say so (PreviewsOff).
  const previewTab = previews || asked === "preview"
  const pending = usePendingApprovals()
  const reviews = (pending.data ?? []).filter(
    (a) => a.sandboxId === sb.id && isGitApproval(a)
  )
  const browserAsks = owner
    ? (pending.data ?? []).filter(
        (a) => a.environmentId === env && isBrowserAsk(a, owner.id)
      ).length
    : 0
  // A teammate's artifacts: the pages and reports it writes in its Studio repository.
  const artifacts = !!owner?.studioRepo
  const tabs: ScreenTab[] = [
    "terminal",
    ...(owner ? (["browser"] as const) : []),
    "screen",
    ...(previewTab ? (["preview"] as const) : []),
    "files",
    "changes",
    ...(artifacts ? (["artifacts"] as const) : []),
    "details",
  ]
  const on = p === "ready"
  // Details works while the computer is off, the teammate's browser runs in a VM of its own, and
  // its artifacts are in its Studio repository on the host.
  const shown: ScreenTab[] = on
    ? tabs
    : owner && sb.status !== "creating" && sb.status !== "failed"
      ? [
          "terminal",
          "browser",
          ...(artifacts ? (["artifacts"] as const) : []),
          "details",
        ]
      : sb.status !== "creating"
        ? ["terminal", "details"]
        : []
  const tab = shown.find((t) => t === asked) ?? "terminal"
  // The Terminals tab's own query: the Terminal tab counts its sessions.
  const terminals = $api.useQuery(
    "get",
    "/api/environments/{env}/sandboxes/{id}/terminals",
    { params: { path: { env, id: sb.id } } },
    { refetchInterval: 5000, enabled: on }
  )
  // git's view of the computer: Changes counts its changed files, and Files marks them.
  const git = useGitStatus(env, sb.id, {
    enabled: on,
    shown: open && (tab === "changes" || tab === "files"),
  })
  const counts: Partial<Record<ScreenTab, number>> = {
    terminal: on ? (terminals.data?.length ?? 0) : 0,
    changes: on ? gitChangeCount(git.data?.repos) : 0,
  }
  const dots: Partial<Record<ScreenTab, boolean>> = {
    changes: reviews.length > 0,
    browser: browserAsks > 0,
    details: !!sb.baseOutdated,
  }
  return { on, shown, tab, counts, dots, reviews, git, previewSetting }
}
