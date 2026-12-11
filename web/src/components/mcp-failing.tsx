import { Link } from "@tanstack/react-router"
import { useQueryClient } from "@tanstack/react-query"
import { PlugsIcon } from "@phosphor-icons/react"
import { toast } from "sonner"
import { Notice } from "@/components/notice"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import { $api, errorMessage } from "@/lib/api/client"
import type { components } from "@/lib/api/schema.gen"

type McpServer = components["schemas"]["MCPServerView"]

/**
 * Home's line for each MCP server whose calls fail (docs/mcp.md#a-failing-server): "Tracker
 * fails: <why>", with Restart for a server Studio runs itself and the server's page for its logs
 * and Test. Studio restarted it once already; the line goes once a call works or Restart.
 */
export function McpFailingNotice({ env }: { env: string }) {
  const servers = $api.useQuery("get", "/api/environments/{env}/mcp", {
    params: { path: { env } },
  })
  const failing = (servers.data ?? []).filter(
    (m) => m.failing?.state === "failing"
  )
  if (failing.length === 0) return null
  return (
    <>
      {failing.map((m) => (
        <FailingServer key={m.id} env={env} server={m} />
      ))}
    </>
  )
}

function FailingServer({ env, server: m }: { env: string; server: McpServer }) {
  const queryClient = useQueryClient()
  const restart = $api.useMutation(
    "post",
    "/api/environments/{env}/mcp/{id}/restart",
    {
      onSuccess: () => toast.success(`Restarted ${m.title}`),
      onSettled: () =>
        void queryClient.invalidateQueries({
          queryKey: ["get", "/api/environments/{env}/mcp"],
        }),
      onError: (err) =>
        toast.error(`Could not restart ${m.title}`, {
          description: errorMessage(err),
        }),
    }
  )
  const f = m.failing
  if (!f) return null
  return (
    <Notice
      aria-label={`${m.title} fails`}
      data-testid="mcp-failing"
      tone="waiting"
      icon={<PlugsIcon />}
      actions={
        <>
          <Button
            size="sm"
            variant="outline"
            render={
              <Link to="/e/$env/settings/mcp/$id" params={{ env, id: m.id }} />
            }
          >
            {m.transport === "stdio" ? "Logs" : "Test"}
          </Button>
          {f.restartable && (
            <Button
              size="sm"
              disabled={restart.isPending}
              onClick={() =>
                restart.mutate({ params: { path: { env, id: m.id } } })
              }
            >
              {restart.isPending && <Spinner />}
              Restart
            </Button>
          )}
        </>
      }
    >
      <b className="font-medium">{m.title}</b> fails:{" "}
      <span className="[overflow-wrap:anywhere]">{f.lastError}</span>
      {f.restartedAt && (
        <span className="text-muted-foreground">
          {" "}
          Studio restarted it once already.
        </span>
      )}
    </Notice>
  )
}
