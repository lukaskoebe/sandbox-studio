import { useQueryClient, type QueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import { Badge } from "@/components/ui/badge"
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group"
import { $api, errorMessage } from "@/lib/api/client"
import { policyHints, policyLabels, type McpPolicy } from "@/lib/mcp"
import { cn } from "@/lib/utils"

const policies: McpPolicy[] = ["allow", "review", "off"]

/** The queries an MCP server's change makes stale, as its event does (hooks/use-events.ts). */
export const mcpQueries = [
  "/api/environments/{env}/mcp",
  "/api/environments/{env}/mcp/{id}",
  "/api/environments/{env}/mcp/{id}/tools",
  "/api/environments/{env}/mcp/{id}/calls",
  "/api/environments/{env}/mcp/watches",
  "/api/environments/{env}/sandboxes/{id}/mcp",
]

export function refreshMcp(queryClient: QueryClient) {
  for (const path of mcpQueries)
    void queryClient.invalidateQueries({ queryKey: ["get", path] })
}

/** Sets a tool's policy: Allow, Review or Off. */
export function useSetToolPolicy() {
  const queryClient = useQueryClient()
  return $api.useMutation(
    "patch",
    "/api/environments/{env}/mcp/{id}/tools/{name}",
    {
      onSettled: () => refreshMcp(queryClient),
      onError: (err, vars) =>
        toast.error(`Could not change ${vars.params.path.name}`, {
          description: errorMessage(err),
        }),
    }
  )
}

/**
 * A tool's policy as three buttons: Allow runs its calls without asking, Review has each wait
 * for the user, Off hides the tool from agents.
 */
export function ToolPolicySwitch({
  tool,
  value,
  onChange,
  disabled,
  className,
}: {
  tool: string
  value: McpPolicy
  onChange: (policy: McpPolicy) => void
  disabled?: boolean
  className?: string
}) {
  return (
    <ToggleGroup
      aria-label={`What agents may do with ${tool}`}
      variant="outline"
      size="sm"
      spacing={0}
      value={[value]}
      disabled={disabled}
      onValueChange={(v) => {
        const next = policies.find((p) => p === v[0])
        if (next && next !== value) onChange(next)
      }}
      className={cn("shrink-0", className)}
    >
      {policies.map((p) => (
        <ToggleGroupItem key={p} value={p} title={policyHints[p]}>
          {policyLabels[p]}
        </ToggleGroupItem>
      ))}
    </ToggleGroup>
  )
}

/** The server's read-only hint on a tool: the server says so, Studio can't check it. */
export function ReadOnlyBadge() {
  return (
    <Badge
      variant="outline"
      title="The server marks this tool read-only. It's the server's word: Studio can't check it."
    >
      Read-only
    </Badge>
  )
}

/** A tool's description in full, as the agents read it. */
export function ToolDescription({
  text,
  className,
}: {
  text: string
  className?: string
}) {
  if (!text)
    return (
      <p className={cn("text-xs text-muted-foreground", className)}>
        No description.
      </p>
    )
  return (
    <p
      className={cn(
        "text-xs/relaxed break-words whitespace-pre-wrap text-muted-foreground",
        className
      )}
    >
      {text}
    </p>
  )
}
