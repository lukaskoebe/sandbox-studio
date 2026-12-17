import { useQueryClient } from "@tanstack/react-query"
import { Link } from "@tanstack/react-router"
import { GitBranchIcon, StarIcon, XIcon } from "@phosphor-icons/react"
import { toast } from "sonner"
import { Button } from "@/components/ui/button"
import { Notice } from "@/components/notice"
import { $api, errorMessage, type Teammate } from "@/lib/api/client"
import { useOnboarding } from "@/lib/onboarding"
import { repositoryURL } from "@/lib/studio"

/**
 * Home's one suggestion, which the server picks (docs/frontend.md#suggestions): a Studio
 * repository for a teammate, or a star on GitHub. Any answer ends it for good.
 */
export function SuggestionNotice({
  env,
  teammates,
}: {
  env: string
  teammates: Teammate[]
}) {
  const queryClient = useQueryClient()
  const { onboarding, readNote, saving } = useOnboarding(env)
  const turnOn = $api.useMutation(
    "put",
    "/api/environments/{env}/teammates/{id}/repository",
    {
      onSuccess: (_, { params }) => {
        readNote("studio-repository")
        void queryClient.invalidateQueries({
          queryKey: ["get", "/api/environments/{env}/teammates"],
        })
        const name = teammates.find((t) => t.id === params.path.id)?.name
        toast.success(`${name ?? "The teammate"} keeps a Studio repository`)
      },
      onError: (err) =>
        toast.error("Could not turn it on", { description: errorMessage(err) }),
    }
  )
  const first = teammates.at(0)
  if (onboarding?.suggest === "studio-repository" && first)
    return (
      <Notice
        aria-label="Suggestion"
        icon={<GitBranchIcon />}
        actions={
          <>
            <Button
              size="sm"
              variant="outline"
              disabled={turnOn.isPending || saving}
              onClick={() =>
                turnOn.mutate({
                  params: { path: { env, id: first.id } },
                  body: { on: true },
                })
              }
            >
              Turn on for {first.name}
            </Button>
            <Dismiss onClick={() => readNote("studio-repository")} />
          </>
        }
      >
        Give {first.name} a Studio repository: notes, reports and pages it
        makes, kept in git and shown here, whatever becomes of its computer.
        It&apos;s in each teammate&apos;s{" "}
        <Link
          to="/e/$env/teammates/$id"
          params={{ env, id: first.id }}
          search={{ profile: "settings" }}
          className="underline underline-offset-4"
        >
          settings
        </Link>{" "}
        too.
      </Notice>
    )
  if (onboarding?.suggest === "github-star")
    return (
      <Notice
        aria-label="Suggestion"
        icon={<StarIcon />}
        actions={
          <>
            <Button
              size="sm"
              variant="outline"
              onClick={() => readNote("github-star")}
              render={
                <a href={repositoryURL} target="_blank" rel="noreferrer" />
              }
            >
              Open GitHub
            </Button>
            <Dismiss onClick={() => readNote("github-star")} />
          </>
        }
      >
        Is Studio useful to you? A star on GitHub helps others find it. Studio
        won&apos;t ask again.
      </Notice>
    )
  return null
}

function Dismiss({ onClick }: { onClick: () => void }) {
  return (
    <Button
      size="icon-sm"
      variant="ghost"
      aria-label="Dismiss"
      title="Dismiss"
      onClick={onClick}
    >
      <XIcon />
    </Button>
  )
}
