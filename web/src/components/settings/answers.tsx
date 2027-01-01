import { useState } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { HandPalmIcon, SealCheckIcon } from "@phosphor-icons/react"
import { toast } from "sonner"
import { EmptyState } from "@/components/empty-state"
import { SettingRow, SettingsGroup } from "@/components/setting-row"
import { SettingsPage } from "@/components/settings/page"
import { refreshMcp } from "@/components/mcp/tools"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group"
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table"
import { $api, errorMessage, type Grant } from "@/lib/api/client"
import { ago, dated } from "@/lib/time"

const explanation =
  "What is answered without asking, across kinds: network rules, browser actions, MCP tools, credentials, pushes and merges, and questions between teammates you allowed or denied for good, for a time, or until a computer or browser stops. Revoke one and what it covered asks again."

/** What a standing answer is about, by the approval kind it answers. */
const kindLabels: Record<string, string> = {
  network: "Network",
  "network.request": "Network",
  "browser.action": "Browser",
  "mcp.call": "MCP tool",
  "credential.issue": "Credentials",
  "git.push": "Git push",
  "git.pr": "Pull requests",
  "git.merge": "Merges",
  "teammate.ask": "Teammates",
}

const originLabels: Record<NonNullable<Grant["origin"]>, string> = {
  manual: "Set by hand",
  approval: "From an approval",
  reviewer: "By the AI reviewer",
  curated: "From the curated list",
}

/** Whom an answer covers: everyone in the environment, a teammate, or one computer. */
function covers(g: Grant): string {
  if (g.scope === "teammate") return g.teammate || "A teammate that is gone"
  if (g.scope === "sandbox") return g.sandbox || "A computer that is gone"
  return "Everyone"
}

/** Until when an answer stands. */
function until(g: Grant): string {
  if (g.lifetime === "session") {
    return g.source === "browser-session"
      ? "Until the browser stops"
      : "Until the computer stops"
  }
  return g.expiresAt ? `Until ${dated(g.expiresAt)}` : "Until revoked"
}

/**
 * What becomes of a request nothing has answered: held while Studio asks, or failed at once in
 * an environment nobody watches. It is the environment's, for every kind of request.
 */
function UnknownSetting({ env }: { env: string }) {
  const queryClient = useQueryClient()
  const environments = $api.useQuery("get", "/api/environments")
  const set = $api.useMutation("put", "/api/environments/{env}/unknown", {
    onSuccess: () =>
      queryClient.invalidateQueries({ queryKey: ["get", "/api/environments"] }),
    onError: (err) =>
      toast.error("Could not change it", { description: errorMessage(err) }),
  })
  const stored = environments.data?.find((e) => e.id === env)?.unknown
  const value = (set.isPending ? set.variables.body.unknown : stored) ?? "ask"
  return (
    <SettingsGroup>
      <SettingRow
        icon={HandPalmIcon}
        title="Requests nothing answers"
        // The choice made comes first: a phone shows only the first sentence until More.
        description={
          value === "deny"
            ? "Deny at once fails the action right away and asks nobody: the request still shows under Needs you, so allow what the work needs ahead. It is for an environment nobody watches; Ask me holds what a teammate is doing until you answer."
            : "Ask me holds what a teammate is doing and waits for your answer. Deny at once is for an environment nobody watches: the request still shows under Needs you, but the action fails right away, so allow what the work needs ahead."
        }
        control={
          <ToggleGroup
            aria-label="Requests nothing answers"
            variant="outline"
            value={[value]}
            disabled={!environments.data || set.isPending}
            onValueChange={(v) => {
              const next = v[0]
              if ((next === "ask" || next === "deny") && next !== value)
                set.mutate({
                  params: { path: { env } },
                  body: { unknown: next },
                })
            }}
          >
            <ToggleGroupItem value="ask" size="sm">
              Ask me
            </ToggleGroupItem>
            <ToggleGroupItem value="deny" size="sm">
              Deny at once
            </ToggleGroupItem>
          </ToggleGroup>
        }
      />
    </SettingsGroup>
  )
}

/** Settings → Standing answers: every kept answer of the environment, and Revoke. */
export function AnswersSettings({ env }: { env: string }) {
  const queryClient = useQueryClient()
  const grants = $api.useQuery("get", "/api/environments/{env}/grants", {
    params: { path: { env } },
  })
  const revoke = $api.useMutation("delete", "/api/environments/{env}/grants")
  const [revoking, setRevoking] = useState("")
  const list = grants.data ?? []

  const remove = async (g: Grant) => {
    setRevoking(g.id)
    try {
      await revoke.mutateAsync({
        params: { path: { env }, query: { id: g.id } },
      })
      toast.success(`Revoked: ${g.what}`)
    } catch (err) {
      toast.error(`Could not revoke it: ${errorMessage(err)}`)
    }
    setRevoking("")
    void queryClient.invalidateQueries({
      queryKey: ["get", "/api/environments/{env}/grants"],
    })
    void queryClient.invalidateQueries({
      queryKey: ["get", "/api/environments/{env}/rules"],
    })
    void queryClient.invalidateQueries({
      queryKey: ["get", "/api/environments/{env}/git-rules"],
    })
    refreshMcp(queryClient)
  }

  return (
    <SettingsPage title="Standing answers" intro={explanation}>
      <UnknownSetting env={env} />
      {grants.isPending ? (
        <Spinner className="mx-auto block" />
      ) : grants.isError ? (
        <p className="text-xs text-muted-foreground" role="alert">
          Could not list the answers: {errorMessage(grants.error)}
        </p>
      ) : list.length ? (
        <div className="rounded-lg ring-1 ring-foreground/10">
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>Answer</TableHead>
                <TableHead>What</TableHead>
                <TableHead className="max-md:hidden">For</TableHead>
                <TableHead className="max-md:hidden">Stands</TableHead>
                <TableHead>
                  <span className="sr-only">Revoke</span>
                </TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {list.map((g) => (
                <TableRow key={g.id} data-grant={g.id}>
                  <TableCell>
                    <Badge
                      variant={g.effect === "deny" ? "destructive" : "outline"}
                    >
                      {g.effect === "deny" ? "Deny" : "Allow"}
                    </Badge>
                  </TableCell>
                  {/* On a phone the row is the answer, what it covers and Revoke: for whom
                      and until when move under the name. */}
                  <TableCell className="w-full max-w-0 whitespace-normal">
                    <span className="grid">
                      {/* The host or tool is read whole: it wraps rather than truncates. */}
                      <span
                        className="font-medium wrap-anywhere"
                        title={g.what}
                      >
                        {g.what}
                      </span>
                      <span className="text-caption text-muted-foreground md:hidden">
                        {covers(g)} · {until(g)}
                      </span>
                      <span className="text-caption text-muted-foreground md:truncate">
                        {[
                          kindLabels[g.kind] ?? g.kind,
                          g.origin && originLabels[g.origin],
                          g.createdAt && ago(g.createdAt),
                        ]
                          .filter(Boolean)
                          .join(" · ")}
                      </span>
                    </span>
                  </TableCell>
                  {/* What takes the room: whom it covers gives way, a computer's long name
                      truncated. */}
                  <TableCell className="whitespace-nowrap max-md:hidden">
                    <span
                      className="block max-w-40 truncate lg:max-w-48"
                      title={covers(g)}
                    >
                      {covers(g)}
                    </span>
                  </TableCell>
                  <TableCell className="whitespace-nowrap text-muted-foreground max-md:hidden">
                    {until(g)}
                  </TableCell>
                  <TableCell>
                    <Button
                      variant="outline"
                      size="sm"
                      disabled={revoking === g.id}
                      aria-label={`Revoke ${g.what}`}
                      onClick={() => void remove(g)}
                    >
                      Revoke
                    </Button>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </div>
      ) : (
        <EmptyState icon={SealCheckIcon} title="No standing answers">
          Every request asks, or the security level decides it.
        </EmptyState>
      )}
    </SettingsPage>
  )
}
