import { Checkbox } from "@/components/ui/checkbox"
import { $api, type Sandbox } from "@/lib/api/client"
import type { McpServer } from "@/lib/mcp"
import { cn } from "@/lib/utils"

export type Assignment = { all: boolean; ids: string[] }

/** The computers a server can go to: the agents' and the plain ones, by teammate. */
export function useComputers(env: string) {
  const sandboxes = $api.useQuery("get", "/api/environments/{env}/sandboxes", {
    params: { path: { env } },
  })
  const teammates = $api.useQuery("get", "/api/environments/{env}/teammates", {
    params: { path: { env } },
  })
  const names = new Map((teammates.data ?? []).map((t) => [t.id, t.name]))
  const list = [...(sandboxes.data ?? [])].sort(
    (a, b) =>
      (names.get(a.teammateId ?? "") ?? "~").localeCompare(
        names.get(b.teammateId ?? "") ?? "~"
      ) || a.name.localeCompare(b.name)
  )
  return { list, names, isPending: sandboxes.isPending }
}

/** Where a server goes, in a few words: "All computers", "2 computers", "No computer". */
export function assignmentSummary(
  m: Pick<McpServer, "assignAll" | "sandboxIds">,
  computers: Sandbox[]
) {
  if (m.assignAll) return "All computers"
  const ids = m.sandboxIds ?? []
  if (ids.length === 0) return "No computer"
  if (ids.length === 1) {
    const sb = computers.find((s) => s.id === ids[0])
    return sb ? sb.name : "1 computer"
  }
  return `${ids.length} computers`
}

/**
 * Which computers get a server: every one, present and future, or those ticked. With all on,
 * the list shows every computer ticked, as that's what all covers.
 */
export function AssignmentPicker({
  env,
  value,
  onChange,
  disabled,
}: {
  env: string
  value: Assignment
  onChange: (next: Assignment) => void
  disabled?: boolean
}) {
  const { list, names, isPending } = useComputers(env)
  const toggle = (id: string, on: boolean) =>
    onChange({
      all: false,
      ids: on
        ? [...value.ids.filter((x) => x !== id), id]
        : value.ids.filter((x) => x !== id),
    })
  return (
    <div className="grid gap-2 text-xs/relaxed">
      <label className="flex items-start gap-2">
        <Checkbox
          checked={value.all}
          disabled={disabled}
          onCheckedChange={(all) => onChange({ all, ids: value.ids })}
          className="mt-0.5"
        />
        <span>
          All my computers, new ones too
          <span className="block text-muted-foreground">
            Every agent's computer and every plain one, now and later.
          </span>
        </span>
      </label>
      {isPending ? null : list.length === 0 ? (
        <p className="pl-6 text-muted-foreground">No computers yet.</p>
      ) : (
        <ul
          aria-label="Computers"
          className="grid grid-cols-1 gap-1 pl-6 sm:grid-cols-2"
        >
          {list.map((sb) => (
            <li key={sb.id}>
              <label
                className={cn(
                  "flex min-w-0 items-center gap-2",
                  (value.all || disabled) && "text-muted-foreground"
                )}
              >
                <Checkbox
                  checked={value.all || value.ids.includes(sb.id)}
                  disabled={value.all || disabled}
                  onCheckedChange={(on) => toggle(sb.id, on)}
                />
                <span className="min-w-0 truncate">
                  {sb.name}
                  <span className="text-muted-foreground">
                    {" "}
                    · {names.get(sb.teammateId ?? "") ?? "plain computer"}
                  </span>
                </span>
              </label>
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}
