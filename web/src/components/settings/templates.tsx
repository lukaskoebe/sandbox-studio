import { useRef, useState } from "react"
import { Link } from "@tanstack/react-router"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import { ArrowClockwiseIcon, HammerIcon, PlusIcon } from "@phosphor-icons/react"
import { BuildDialog } from "@/components/build-dialog"
import { BuildJobSheet } from "@/components/build-job-sheet"
import { BuildCleanupStatus, BuildStatusBadge } from "@/components/build-status"
import { CreateTemplateSandboxDialog } from "@/components/create-template-sandbox-dialog"
import {
  TemplateSources,
  templateSourcesPath,
} from "@/components/template-sources"
import { Ident } from "@/components/ident"
import { SettingsPage } from "@/components/settings/page"
import { SectionHeader } from "@/components/section-header"
import { Button } from "@/components/ui/button"
import {
  Empty,
  EmptyContent,
  EmptyDescription,
  EmptyHeader,
  EmptyTitle,
} from "@/components/ui/empty"
import { Spinner } from "@/components/ui/spinner"
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table"
import { EmptyState } from "@/components/empty-state"
import { $api, errorMessage } from "@/lib/api/client"
import { templateStack } from "@/lib/lineage"
import { exampleTemplateSource } from "@/lib/template-spec-example"
import { formatAge } from "@/lib/utils"

export function TemplatesSettings({ env }: { env: string }) {
  return <BuildsWorkspace key={env} env={env} />
}

function BuildsWorkspace({ env }: { env: string }) {
  const [selectedId, setSelectedId] = useState<string | null>(null)
  const [creatingFromTemplateId, setCreatingFromTemplateId] = useState<
    string | null
  >(null)
  const [submission, setSubmission] = useState<{
    source: string
    key: number
    name?: string
    setupFile?: boolean
  } | null>(null)
  const submissionKey = useRef(0)
  const builds = $api.useQuery(
    "get",
    "/api/environments/{env}/builds",
    { params: { path: { env } } },
    { refetchInterval: 3000 }
  )
  const templates = $api.useQuery("get", "/api/environments/{env}/templates", {
    params: { path: { env } },
  })
  // Saved templates have a section of their own, which stands for the empty list too.
  const saved =
    $api.useQuery("get", templateSourcesPath, { params: { path: { env } } })
      .data?.length ?? 0
  const queryClient = useQueryClient()
  const rebuild = $api.useMutation(
    "post",
    "/api/environments/{env}/templates/{id}/rebuild",
    {
      onSuccess: async (job) => {
        await queryClient.invalidateQueries({
          queryKey: ["get", "/api/environments/{env}/builds"],
        })
        setSelectedId(job.id)
      },
      onError: (error) =>
        toast.error(`Could not rebuild the template: ${errorMessage(error)}`),
    }
  )
  // A template on an older base offers a rebuild unless a version of it on the current base
  // exists, or is being built.
  const stacks = new Set(
    (templates.data ?? [])
      .filter((t) => !t.baseOutdated)
      .map((t) => templateStack(t.name))
  )
  const building = new Set(
    (builds.data ?? [])
      .filter((job) => !["ready", "failed", "cancelled"].includes(job.status))
      .map((job) => templateStack(job.templateName))
  )
  const behind = new Set(
    (templates.data ?? [])
      .filter(
        (t) =>
          t.baseOutdated &&
          !stacks.has(templateStack(t.name)) &&
          !building.has(templateStack(t.name))
      )
      .map((t) => t.id)
  )

  function openSubmission(source: string, name?: string, setupFile?: boolean) {
    submissionKey.current += 1
    setSubmission({ source, key: submissionKey.current, name, setupFile })
  }

  return (
    <>
      <SettingsPage
        title="Templates"
        actions={
          // While there are no builds, the empty list has the one button.
          builds.data?.length || templates.data?.length || saved ? (
            <Button
              size="sm"
              onClick={() => openSubmission(exampleTemplateSource)}
            >
              <PlusIcon />
              Build a template
            </Button>
          ) : undefined
        }
        intro={
          <>
            Build reusable computer templates from YAML, then start fresh
            computers from ready templates.
          </>
        }
      >
        <TemplateSources
          env={env}
          onEdit={(s) => openSubmission(s.spec, s.name, Boolean(s.setup))}
          onBuilt={(job) => setSelectedId(job.id)}
        />
        {builds.isPending ? (
          <Spinner className="mx-auto block" />
        ) : builds.isError && !builds.data ? (
          <Empty>
            <EmptyHeader>
              <EmptyTitle>Could not load builds</EmptyTitle>
              <EmptyDescription>{errorMessage(builds.error)}</EmptyDescription>
            </EmptyHeader>
            <EmptyContent>
              <Button variant="outline" onClick={() => void builds.refetch()}>
                <ArrowClockwiseIcon />
                Retry
              </Button>
            </EmptyContent>
          </Empty>
        ) : (
          <>
            {builds.isError && (
              <div
                role="alert"
                className="flex flex-wrap items-center gap-2 rounded-md border border-destructive/30 p-3 text-destructive"
              >
                <p className="mr-auto">
                  Could not refresh builds: {errorMessage(builds.error)}
                </p>
                <Button
                  variant="outline"
                  size="sm"
                  onClick={() => void builds.refetch()}
                >
                  <ArrowClockwiseIcon />
                  Retry
                </Button>
              </div>
            )}
            {builds.data?.length ? (
              <div className="grid gap-2">
                <SectionHeader
                  title="Builds"
                  icon={HammerIcon}
                  count={builds.data.length}
                />
                <div className="overflow-hidden rounded-lg ring-1 ring-foreground/10">
                  <Table className="min-w-[38rem]">
                    <TableHeader>
                      <TableRow>
                        <TableHead>Build</TableHead>
                        <TableHead>Status</TableHead>
                        <TableHead>Created</TableHead>
                        <TableHead>Cleanup</TableHead>
                        <TableHead>
                          <span className="sr-only">Actions</span>
                        </TableHead>
                      </TableRow>
                    </TableHeader>
                    <TableBody>
                      {builds.data.map((job) => {
                        const createdAt = new Date(job.createdAt)
                        return (
                          <TableRow key={job.id}>
                            <TableCell>
                              <Link
                                to="/e/$env/builds/$id"
                                params={{ env, id: job.id }}
                                className="underline-offset-4 hover:underline"
                              >
                                {job.templateName ? (
                                  <>
                                    <span className="font-medium">
                                      {job.templateName}
                                    </span>{" "}
                                    <Ident>{shortId(job.id)}</Ident>
                                  </>
                                ) : (
                                  <>
                                    Build <Ident>{shortId(job.id)}</Ident>
                                  </>
                                )}
                              </Link>
                            </TableCell>
                            <TableCell>
                              <BuildStatusBadge status={job.status} />
                            </TableCell>
                            <TableCell className="text-muted-foreground">
                              <time
                                dateTime={job.createdAt}
                                title={createdAt.toLocaleString()}
                              >
                                {formatAge(job.createdAt)}
                              </time>
                            </TableCell>
                            <TableCell>
                              <BuildCleanupStatus job={job} />
                            </TableCell>
                            <TableCell>
                              <div className="flex justify-end gap-2">
                                {job.templateId &&
                                  behind.has(job.templateId) && (
                                    <Button
                                      variant="outline"
                                      size="sm"
                                      title="The template is built on an older base image. Build it again on the current one, then rebase its computers onto the new version."
                                      disabled={rebuild.isPending}
                                      onClick={() =>
                                        job.templateId &&
                                        rebuild.mutate({
                                          params: {
                                            path: { env, id: job.templateId },
                                          },
                                        })
                                      }
                                    >
                                      {rebuild.isPending &&
                                      rebuild.variables.params.path.id ===
                                        job.templateId ? (
                                        <Spinner />
                                      ) : (
                                        <ArrowClockwiseIcon />
                                      )}
                                      Rebuild on the current base
                                    </Button>
                                  )}
                                <Button
                                  variant="outline"
                                  size="sm"
                                  aria-label={`Open build ${shortId(job.id)}`}
                                  onClick={() => setSelectedId(job.id)}
                                >
                                  Open
                                </Button>
                              </div>
                            </TableCell>
                          </TableRow>
                        )
                      })}
                    </TableBody>
                  </Table>
                </div>
              </div>
            ) : saved ? null : (
              <EmptyState
                icon={HammerIcon}
                title="No templates yet"
                action={
                  <Button
                    size="sm"
                    onClick={() => openSubmission(exampleTemplateSource)}
                  >
                    <PlusIcon />
                    Build a template
                  </Button>
                }
              >
                A template is a ready computer built from a YAML spec.
              </EmptyState>
            )}
          </>
        )}
      </SettingsPage>
      {selectedId && (
        <BuildJobSheet
          env={env}
          id={selectedId}
          onClose={() => setSelectedId(null)}
          onUseSpec={(source) => {
            setSelectedId(null)
            openSubmission(source)
          }}
          onCreate={(templateId) => {
            setSelectedId(null)
            setCreatingFromTemplateId(templateId)
          }}
        />
      )}
      {creatingFromTemplateId && (
        <CreateTemplateSandboxDialog
          key={creatingFromTemplateId}
          env={env}
          templateId={creatingFromTemplateId}
          open
          onOpenChange={(open) => {
            if (!open) setCreatingFromTemplateId(null)
          }}
        />
      )}
      {submission && (
        <BuildDialog
          key={submission.key}
          env={env}
          open
          source={submission.source}
          name={submission.name}
          setupFile={submission.setupFile}
          onOpenChange={(open) => {
            if (!open) setSubmission(null)
          }}
          onSubmitted={(job) => {
            setSubmission(null)
            setSelectedId(job.id)
          }}
        />
      )}
    </>
  )
}

function shortId(id: string) {
  return id.slice(0, 8)
}
