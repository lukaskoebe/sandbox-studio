import { useState } from "react"
import { Link } from "@tanstack/react-router"
import { ArrowClockwiseIcon } from "@phosphor-icons/react"
import { useSandboxLifecycle } from "@/components/sandbox-lifecycle"
import { Button } from "@/components/ui/button"
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover"
import { Spinner } from "@/components/ui/spinner"
import { $api, isReady, type Sandbox } from "@/lib/api/client"

/**
 * Restart to apply, on a computer's screen: one of its agents started with another set of MCP
 * servers than the computer has now. Harnesses read their MCP servers when they start, so the
 * agent sees the change after a restart. The popover names those agents and offers to restart
 * the computer, which restarts them all.
 */
export function McpRestartChip({
  env,
  sandbox,
}: {
  env: string
  sandbox: Sandbox
}) {
  const running = isReady(sandbox)
  const mcp = $api.useQuery(
    "get",
    "/api/environments/{env}/sandboxes/{id}/mcp",
    { params: { path: { env, id: sandbox.id } } },
    // Errors (no MCP service) stay quiet: the chip is a hint.
    { enabled: running, retry: false }
  )
  const chats = $api.useQuery(
    "get",
    "/api/environments/{env}/sandboxes/{id}/chats",
    { params: { path: { env, id: sandbox.id } } },
    { enabled: running && !!mcp.data?.restartNeeded }
  )
  const { path, start, stop } = useSandboxLifecycle(env, sandbox)
  const [open, setOpen] = useState(false)
  const restarting = stop.isPending || start.isPending
  if (!running || !mcp.data?.restartNeeded) return null
  const stale = mcp.data.stale ?? []
  const names = new Map((chats.data ?? []).map((c) => [c.id, c]))
  const restart = async () => {
    await stop.mutateAsync(path)
    await start.mutateAsync(path)
    setOpen(false)
  }
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger
        render={
          <Button
            variant="outline"
            size="xs"
            className="shrink-0 border-(--st-waiting)"
            aria-label="Restart to apply"
          />
        }
      >
        <ArrowClockwiseIcon />
        {/* A narrow screen keeps a word, so it doesn't read as a reload button. */}
        <span className="@max-[44rem]:hidden">Restart to apply</span>
        <span className="@min-[44rem]:hidden">Restart</span>
      </PopoverTrigger>
      <PopoverContent className="grid w-[24rem] gap-2 text-xs">
        <div className="grid gap-0.5">
          <strong className="text-sm font-medium">
            The MCP servers changed
          </strong>
          <p className="text-muted-foreground">
            Agents read their MCP servers when they start. These started before
            the change, so they see it after a restart:
          </p>
        </div>
        <ul className="grid gap-0.5">
          {stale.map((key) => {
            const [kind, id] = [
              key.slice(0, key.indexOf(":")),
              key.slice(key.indexOf(":") + 1),
            ]
            const chat = kind === "chat" ? names.get(id) : undefined
            return (
              <li key={key} className="min-w-0 truncate">
                {kind === "chat" ? (
                  chat ? (
                    <Link
                      to="/e/$env/teammates/$id"
                      params={{ env, id: chat.teammateId }}
                      search={{ thread: chat.id }}
                      onClick={() => setOpen(false)}
                      className="underline-offset-2 hover:underline"
                    >
                      The chat “{chat.title || "New chat"}”
                    </Link>
                  ) : (
                    "A chat's agent"
                  )
                ) : (
                  <>
                    The terminal session <span className="font-mono">{id}</span>
                  </>
                )}
              </li>
            )
          })}
        </ul>
        <p className="text-caption text-muted-foreground">
          A chat's agent also restarts by itself after 30 minutes without a
          message. Restarting the computer restarts them all now; its terminals
          close.
        </p>
        <div className="flex justify-end pt-1">
          <Button
            size="xs"
            disabled={restarting}
            onClick={() => void restart()}
          >
            {restarting && <Spinner className="size-3" />}
            Restart {sandbox.name}
          </Button>
        </div>
      </PopoverContent>
    </Popover>
  )
}
