import { useQueryClient, type QueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import { Badge } from "@/components/ui/badge"
import { Switch } from "@/components/ui/switch"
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
  "/api/environments/{env}/mcp/{id}/rules",
  "/api/environments/{env}/mcp/{id}/views",
  "/api/environments/{env}/mcp/watches",
  "/api/environments/{env}/sandboxes/{id}/mcp",
]

export function refreshMcp(queryClient: QueryClient) {
  for (const path of mcpQueries)
    void queryClient.invalidateQueries({ queryKey: ["get", path] })
}

/** Sets a tool's policy (Allow, Review or Off), whether it's treated as a read, or both. */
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

/**
 * The user's word that a tool the server doesn't mark read-only only reads: agents may watch
 * it, and its calls count as reads. Only the user sets it, here; a new definition clears it.
 */
export function TreatAsReadSwitch({
  tool,
  checked,
  onChange,
  disabled,
}: {
  tool: string
  checked: boolean
  onChange: (next: boolean) => void
  disabled?: boolean
}) {
  return (
    <div className="grid gap-1 text-xs">
      <label className="flex w-fit items-center gap-2">
        <Switch
          aria-label={`Treat ${tool} as read`}
          checked={checked}
          disabled={disabled}
          onCheckedChange={onChange}
        />
        Treat as read
      </label>
      <p className="text-caption text-muted-foreground">
        {checked
          ? "Agents may watch it, so Studio may call it as often as every 30 seconds, and its calls count as reads. Keep this on only if calling it again and again changes nothing."
          : "The server doesn't mark it read-only. If its calls only read, agents may watch it once you turn this on."}
      </p>
    </div>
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
