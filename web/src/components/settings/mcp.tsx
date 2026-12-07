import { useState } from "react"
import { Link } from "@tanstack/react-router"
import { CaretRightIcon, PlugsIcon, PlusIcon } from "@phosphor-icons/react"
import { AddServerDialog } from "@/components/mcp/add-server"
import { assignmentSummary, useComputers } from "@/components/mcp/assignments"
import { companionTrouble } from "@/components/mcp/companions"
import { EmptyState } from "@/components/empty-state"
import { SettingsPage } from "@/components/settings/page"
import { StatusDot } from "@/components/status-dot"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table"
import { $api, errorMessage, errorStatus } from "@/lib/api/client"
import { statusDots, statusLabels, type McpServer } from "@/lib/mcp"

const explanation =
  "Servers that give agents tools, such as an issue tracker's. Studio connects to them and keeps their keys; computers reach them through Studio. Each tool runs without asking, waits for you, or is off."

/** Settings → MCP servers: the environment's servers, and Add server. */
export function McpSettings({ env }: { env: string }) {
  const [adding, setAdding] = useState(false)
  const servers = $api.useQuery("get", "/api/environments/{env}/mcp", {
    params: { path: { env } },
  })
  const { list: computers } = useComputers(env)
  const list = servers.data ?? []
  return (
    <>
      <SettingsPage
        title="MCP servers"
        actions={
          list.length > 0 && (
            <Button size="sm" onClick={() => setAdding(true)}>
              <PlusIcon />
              Add server
            </Button>
          )
        }
        intro={explanation}
      >
        {servers.isPending ? (
          <Spinner className="mx-auto block" />
        ) : servers.isError ? (
          <p className="text-xs text-muted-foreground" role="alert">
            {errorStatus(servers.error) === 501
              ? "This Studio runs without its MCP service."
              : `Could not list the servers: ${errorMessage(servers.error)}`}
          </p>
        ) : list.length ? (
          <div className="rounded-lg ring-1 ring-foreground/10">
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>Server</TableHead>
                  <TableHead>Status</TableHead>
                  <TableHead>Computers</TableHead>
                  <TableHead>Tools</TableHead>
                  <TableHead>
                    <span className="sr-only">Open</span>
                  </TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {list.map((m) => (
                  <TableRow key={m.id}>
                    <TableCell>
                      <Link
                        to="/e/$env/settings/mcp/$id"
                        params={{ env, id: m.id }}
                        className="grid font-medium underline-offset-2 hover:underline"
                      >
                        {m.title}
                        <span className="font-mono text-caption font-normal text-muted-foreground">
                          {m.slug}
                        </span>
                      </Link>
                    </TableCell>
                    <TableCell>
                      <ServerStatus server={m} />
                    </TableCell>
                    <TableCell className="text-muted-foreground">
                      {assignmentSummary(m, computers)}
                    </TableCell>
                    <TableCell>
                      <ToolCounts server={m} />
                    </TableCell>
                    <TableCell className="w-8">
                      <Button
                        variant="ghost"
                        size="icon-sm"
                        aria-label={`Open ${m.title}`}
                        render={
                          <Link
                            to="/e/$env/settings/mcp/$id"
                            params={{ env, id: m.id }}
                          />
                        }
                      >
                        <CaretRightIcon />
                      </Button>
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </div>
        ) : (
          <EmptyState
            icon={PlugsIcon}
            title="No MCP servers yet"
            action={
              <Button size="sm" onClick={() => setAdding(true)}>
                <PlusIcon />
                Add server
              </Button>
            }
          >
            Give agents tools from a service you use, through Studio.
          </EmptyState>
        )}
      </SettingsPage>
      <AddServerDialog env={env} open={adding} onOpenChange={setAdding} />
    </>
  )
}

/**
 * A server's status as a dot and its word, why when it failed, and a companion program that
 * doesn't run as it should.
 */
export function ServerStatus({ server }: { server: McpServer }) {
  const trouble = companionTrouble(server)
  return (
    <div className="grid gap-0.5">
      <StatusDot
        status={statusDots[server.status]}
        label={statusLabels[server.status]}
      />
      {server.statusNote && server.status !== "ready" && (
        <span
          className="line-clamp-2 max-w-64 text-caption whitespace-normal text-muted-foreground"
          title={server.statusNote}
        >
          {server.statusNote}
        </span>
      )}
      {trouble && (
        <span className="inline-flex max-w-64 items-center gap-1.5 text-caption whitespace-normal text-muted-foreground">
          <span
            aria-hidden="true"
            className="inline-block size-1.5 shrink-0 rounded-full bg-(--st-waiting)"
          />
          {trouble}
        </span>
      )}
    </div>
  )
}

/** How many tools run without asking, wait for you and are off, and how many changed. */
export function ToolCounts({ server }: { server: McpServer }) {
  const t = server.tools
  return (
    <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-muted-foreground">
      <span>{t.allow} allowed</span>
      <span>{t.review} at review</span>
      {t.off > 0 && <span>{t.off} off</span>}
      {t.changed > 0 && (
        <Badge variant="outline" className="border-(--st-waiting)">
          {t.changed} changed
        </Badge>
      )}
    </div>
  )
}
