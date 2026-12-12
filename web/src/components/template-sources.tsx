import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import {
  BookmarkSimpleIcon,
  HammerIcon,
  PencilSimpleIcon,
  TrashIcon,
} from "@phosphor-icons/react"
import { SectionHeader } from "@/components/section-header"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogTrigger,
} from "@/components/ui/alert-dialog"
import {
  $api,
  errorMessage,
  type BuildJob,
  type TemplateSource,
} from "@/lib/api/client"

export const templateSourcesPath =
  "/api/environments/{env}/template-sources" as const

const statusLabels: Record<TemplateSource["status"], string> = {
  built: "Built",
  building: "Building",
  "needs-build": "Needs a build",
  invalid: "Not a build",
}

const statusTones: Record<TemplateSource["status"], string> = {
  built: "bg-muted text-foreground",
  building:
    "bg-background text-foreground ring-1 ring-foreground/10 ring-inset",
  "needs-build": "bg-(--st-waiting)/15 text-(--st-waiting-fg)",
  invalid: "bg-destructive/10 text-destructive",
}

/**
 * Templates kept under a name: what each one's next build is made of. A change, here or in
 * templates/<name>/ of the environment's repository, marks it as needing a build, which the
 * user starts: nothing builds by itself. Hidden while there are none.
 */
export function TemplateSources({
  env,
  onEdit,
  onBuilt,
}: {
  env: string
  onEdit: (source: TemplateSource) => void
  onBuilt: (job: BuildJob) => void
}) {
  const queryClient = useQueryClient()
  const sources = $api.useQuery(
    "get",
    templateSourcesPath,
    { params: { path: { env } } },
    { refetchInterval: 3000 }
  )
  const refresh = () =>
    Promise.all([
      queryClient.invalidateQueries({
        queryKey: ["get", templateSourcesPath],
      }),
      queryClient.invalidateQueries({
        queryKey: ["get", "/api/environments/{env}/builds"],
      }),
    ])
  const build = $api.useMutation(
    "post",
    "/api/environments/{env}/template-sources/{name}/build",
    {
      onSuccess: async (job) => {
        await refresh()
        onBuilt(job)
      },
      onError: (err) =>
        toast.error("Could not start the build", {
          description: errorMessage(err),
        }),
    }
  )
  const remove = $api.useMutation(
    "delete",
    "/api/environments/{env}/template-sources/{name}",
    {
      onError: (err) =>
        toast.error("Could not forget the template", {
          description: errorMessage(err),
        }),
      onSettled: refresh,
    }
  )
  const list = sources.data ?? []
  if (list.length === 0) return null
  return (
    <section aria-label="Saved templates" className="grid gap-2">
      <SectionHeader
        title="Saved templates"
        icon={BookmarkSimpleIcon}
        count={list.length}
      />
      <ul className="grid divide-y overflow-hidden rounded-lg ring-1 ring-foreground/10">
        {list.map((s) => (
          <li
            key={s.name}
            aria-label={s.name}
            className="flex flex-wrap items-center gap-x-3 gap-y-1 px-3 py-2"
          >
            <div className="grid min-w-0 flex-1 gap-0.5">
              <div className="flex min-w-0 flex-wrap items-center gap-2">
                <span className="truncate font-mono font-medium">{s.name}</span>
                <Badge className={statusTones[s.status]}>
                  {statusLabels[s.status]}
                </Badge>
              </div>
              <p className="truncate text-caption text-muted-foreground">
                {s.status === "invalid"
                  ? s.problem
                  : [s.stack, s.setup ? "setup.sh" : ""]
                      .filter(Boolean)
                      .join(" · ")}
              </p>
            </div>
            <div className="flex items-center gap-1">
              {s.status !== "invalid" && s.status !== "building" && (
                <Button
                  size="sm"
                  variant={s.status === "needs-build" ? "outline" : "ghost"}
                  disabled={build.isPending}
                  onClick={() =>
                    build.mutate({
                      params: { path: { env, name: s.name } },
                    })
                  }
                >
                  {build.isPending &&
                  build.variables.params.path.name === s.name ? (
                    <Spinner />
                  ) : (
                    <HammerIcon />
                  )}
                  Build
                </Button>
              )}
              <Button
                size="icon-sm"
                variant="ghost"
                aria-label={`Edit ${s.name}`}
                title="Edit"
                onClick={() => onEdit(s)}
              >
                <PencilSimpleIcon />
              </Button>
              <AlertDialog>
                <AlertDialogTrigger
                  render={
                    <Button
                      size="icon-sm"
                      variant="ghost"
                      aria-label={`Forget ${s.name}`}
                      title="Forget"
                    />
                  }
                >
                  <TrashIcon />
                </AlertDialogTrigger>
                <AlertDialogContent>
                  <AlertDialogHeader>
                    <AlertDialogTitle>Forget {s.name}?</AlertDialogTitle>
                    <AlertDialogDescription>
                      Studio no longer keeps its spec. The templates built from
                      it, and the computers made from them, stay.
                    </AlertDialogDescription>
                  </AlertDialogHeader>
                  <AlertDialogFooter>
                    <AlertDialogCancel>Keep it</AlertDialogCancel>
                    <AlertDialogAction
                      onClick={() =>
                        remove.mutate({
                          params: { path: { env, name: s.name } },
                        })
                      }
                    >
                      Forget it
                    </AlertDialogAction>
                  </AlertDialogFooter>
                </AlertDialogContent>
              </AlertDialog>
            </div>
          </li>
        ))}
      </ul>
    </section>
  )
}
