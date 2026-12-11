import { useState } from "react"
import { toast } from "sonner"
import {
  ArrowClockwiseIcon,
  CopySimpleIcon,
  DownloadSimpleIcon,
  FileTextIcon,
  StethoscopeIcon,
} from "@phosphor-icons/react"
import { HostChecks } from "@/components/runtime-card"
import { SettingRow, SettingsGroup } from "@/components/setting-row"
import { SettingsPage } from "@/components/settings/page"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import { $api, errorMessage, type HostCheck } from "@/lib/api/client"
import { copyText } from "@/lib/clipboard"
import { formatAge } from "@/lib/utils"

/**
 * Settings → Diagnostics (docs/diagnostics.md): the host checks, and a report of versions,
 * checks, counts and the log's last lines to copy into an issue. Studio replaces names, hosts,
 * paths, addresses and emails before the report is shown, and sends it nowhere.
 */
export function DiagnosticsSettings() {
  return (
    <SettingsPage
      title="Diagnostics"
      intro="What Studio checks on this machine, and a report to paste into an issue. Studio sends neither anywhere."
    >
      <SettingsGroup label="Host checks">
        <DoctorRow />
      </SettingsGroup>
      <SettingsGroup label="Report">
        <ReportRow />
      </SettingsGroup>
    </SettingsPage>
  )
}

/** How the checks went in a line: "14 checks passed · 1 warning: Disk space". */
export function doctorSummary(checks: HostCheck[]) {
  const ok = checks.filter((c) => c.status === "ok").length
  const warns = checks.filter((c) => c.status === "warn").map((c) => c.name)
  const fails = checks.filter((c) => c.status === "fail").map((c) => c.name)
  const parts = [`${ok} ${ok === 1 ? "check" : "checks"} passed`]
  if (fails.length > 0)
    parts.push(
      `${fails.length} ${fails.length === 1 ? "failure" : "failures"}: ${fails.join(", ")}`
    )
  if (warns.length > 0)
    parts.push(
      `${warns.length} ${warns.length === 1 ? "warning" : "warnings"}: ${warns.join(", ")}`
    )
  return parts.join(" · ")
}

function DoctorRow() {
  const doctor = $api.useQuery("get", "/api/system/doctor", undefined, {
    staleTime: 60_000,
  })
  const checks = doctor.data?.checks ?? []
  return (
    <>
      <SettingRow
        icon={StethoscopeIcon}
        title="Checks on this machine"
        description={
          doctor.data
            ? `${doctorSummary(checks)}. The same checks run at startup and as studio doctor.`
            : "microsandbox, virtualization, the base image, disk space and ports. The same checks run at startup and as studio doctor."
        }
        control={
          <Button
            size="sm"
            variant="outline"
            disabled={doctor.isFetching}
            onClick={() => void doctor.refetch()}
          >
            {doctor.isFetching ? <Spinner /> : <ArrowClockwiseIcon />}
            Run again
          </Button>
        }
      />
      <div className="px-4 py-3">
        <HostChecks refresh={false} />
      </div>
    </>
  )
}

/** The report's file name: studio-diagnostics-2026-12-11-1402.txt. */
function fileName(at: Date) {
  const p = (n: number) => String(n).padStart(2, "0")
  return `studio-diagnostics-${at.getFullYear()}-${p(at.getMonth() + 1)}-${p(at.getDate())}-${p(at.getHours())}${p(at.getMinutes())}.txt`
}

/** Saves text as a file through the browser's download. */
function saveText(text: string, name: string) {
  const url = URL.createObjectURL(
    new Blob([text], { type: "text/plain;charset=utf-8" })
  )
  const link = document.createElement("a")
  link.href = url
  link.download = name
  link.hidden = true
  document.body.append(link)
  try {
    link.click()
  } finally {
    link.remove()
    window.setTimeout(() => URL.revokeObjectURL(url), 0)
  }
}

function ReportRow() {
  const create = $api.useMutation("post", "/api/system/diagnostics/report")
  const [copied, setCopied] = useState(false)
  const report = create.data
  return (
    <>
      <SettingRow
        icon={FileTextIcon}
        title="Diagnostics report"
        description="Studio's and msb's versions, the system, the host checks, how many computers, chats, teammates and MCP servers there are, and the last 500 lines of Studio's log. Names, hosts, paths, addresses and emails are replaced before you see it, the same value by the same stand-in. Nothing is sent: copy it or save it, and read it before you share it."
        control={
          <Button
            size="sm"
            variant="outline"
            disabled={create.isPending}
            onClick={() => {
              setCopied(false)
              create.mutate({})
            }}
          >
            {create.isPending ? <Spinner /> : <FileTextIcon />}
            {report ? "Create again" : "Create report"}
          </Button>
        }
      >
        {create.isError && (
          <p role="alert" className="text-destructive">
            {errorMessage(create.error)}
          </p>
        )}
      </SettingRow>
      {report && (
        <section
          aria-label="Created report"
          className="grid min-w-0 gap-2 px-4 py-3 text-xs"
        >
          <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
            <span className="text-muted-foreground">
              Created {formatAge(report.createdAt)} · {report.replaced}{" "}
              {report.replaced === 1 ? "thing" : "things"} replaced
            </span>
            <span className="ml-auto flex gap-1">
              <Button
                size="sm"
                variant="outline"
                onClick={() =>
                  copyText(report.text).then(
                    () => setCopied(true),
                    (err: unknown) =>
                      toast.error("Could not copy the report", {
                        description: errorMessage(err),
                      })
                  )
                }
              >
                <CopySimpleIcon />
                {copied ? "Copied" : "Copy"}
              </Button>
              <Button
                size="sm"
                variant="outline"
                onClick={() =>
                  saveText(report.text, fileName(new Date(report.createdAt)))
                }
              >
                <DownloadSimpleIcon />
                Save…
              </Button>
            </span>
          </div>
          <pre
            aria-label="Report text"
            tabIndex={0}
            className="max-h-[32rem] min-w-0 overflow-auto rounded-(--radius) border bg-muted/40 p-3 font-mono text-[11px]/relaxed break-words whitespace-pre-wrap"
          >
            {report.text}
          </pre>
        </section>
      )}
    </>
  )
}
