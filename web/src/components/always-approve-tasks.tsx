import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import { Switch } from "@/components/ui/switch"
import { $api, errorMessage, type Teammate } from "@/lib/api/client"

/**
 * The teammate's Always approve for changes to the user's tasks
 * (docs/design/studio-repository.md#the-users-tasks): where its settings live in its Studio
 * repository, the title and brief of a task the user made change through a proposal; on, its
 * push lands at once and a card approved at once records it. teammate.yaml carries it, as a
 * setting only the user changes.
 */
export function AlwaysApproveTasks({
  env,
  teammate,
}: {
  env: string
  teammate: Teammate
}) {
  const queryClient = useQueryClient()
  const set = $api.useMutation(
    "put",
    "/api/environments/{env}/teammates/{id}/tasks/always-approve",
    {
      onSuccess: (_, vars) => {
        queryClient.invalidateQueries({
          queryKey: ["get", "/api/environments/{env}/teammates"],
        })
        queryClient.invalidateQueries({
          queryKey: ["get", "/api/environments/{env}/teammates/{id}"],
        })
        toast.success(
          vars.body.on ? "Always approve is on" : "Always approve is off",
          {
            description: vars.body.on
              ? `${teammate.name}'s changes to your tasks land without asking you.`
              : `${teammate.name} proposes changes to your tasks for you to approve.`,
          }
        )
      },
      onError: (err) =>
        toast.error("Could not change Always approve", {
          description: errorMessage(err),
        }),
    }
  )
  if (teammate.settingsStorage !== "repository") return null
  return (
    <div className="space-y-1.5 border-t pt-3">
      <label className="flex items-center gap-2 text-xs">
        <Switch
          checked={teammate.alwaysApproveTasks}
          disabled={set.isPending}
          onCheckedChange={(on) =>
            set.mutate({
              params: { path: { env, id: teammate.id } },
              body: { on },
            })
          }
        />
        Always approve changes to your tasks
      </label>
      <p className="text-xs text-muted-foreground">
        {teammate.name} may change the status and due date of any task, and
        everything of its own tasks. The title and brief of a task you made
        change only with your approval: a proposal on Home. On, such changes
        land at once, without asking you; each still shows in the activity, as
        an approved proposal. {teammate.name} can't turn this on itself.
      </p>
    </div>
  )
}
