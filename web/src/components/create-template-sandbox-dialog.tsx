import { useState } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { useNavigate } from "@tanstack/react-router"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import {
  Field,
  FieldDescription,
  FieldError,
  FieldLabel,
} from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Spinner } from "@/components/ui/spinner"
import { NestedVirtChoice } from "@/components/nested-virt-choice"
import { TeammateField } from "@/components/teammate-field"
import { TemplateResources } from "@/components/template-resources"
import { warnMemory } from "@/components/sandbox-lifecycle"
import { $api, errorMessage } from "@/lib/api/client"

const namePattern = /^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$/

export function CreateTemplateSandboxDialog({
  env,
  templateId,
  open,
  onOpenChange,
}: {
  env: string
  templateId: string
  open: boolean
  onOpenChange: (open: boolean) => void
}) {
  const [name, setName] = useState("")
  const [teammateId, setTeammateId] = useState("")
  const [serverError, setServerError] = useState<string | null>(null)
  const [nestedVirt, setNestedVirt] = useState(false)
  const queryClient = useQueryClient()
  const navigate = useNavigate()
  const template = $api.useQuery(
    "get",
    "/api/environments/{env}/templates/{id}",
    { params: { path: { env, id: templateId } } },
    { enabled: open }
  )
  const create = $api.useMutation(
    "post",
    "/api/environments/{env}/templates/{id}/sandboxes",
    {
      onSuccess: (sandbox) => {
        warnMemory(sandbox)
        queryClient.invalidateQueries({
          queryKey: ["get", "/api/environments/{env}/sandboxes"],
        })
        setName("")
        setTeammateId("")
        setNestedVirt(false)
        setServerError(null)
        onOpenChange(false)
        navigate({
          to: "/e/$env/sandboxes/$id",
          params: { env, id: sandbox.id },
        })
      },
      onError: (error) => setServerError(errorMessage(error)),
    }
  )
  const invalid = name !== "" && !namePattern.test(name)
  const pending = create.isPending

  function handleOpenChange(nextOpen: boolean) {
    if (!nextOpen && pending) return
    onOpenChange(nextOpen)
  }

  return (
    <Dialog open={open} onOpenChange={handleOpenChange}>
      <DialogContent showCloseButton={!pending}>
        <form
          className="contents"
          onSubmit={(event) => {
            event.preventDefault()
            if (
              !template.data ||
              template.isError ||
              !name ||
              invalid ||
              pending
            )
              return
            setServerError(null)
            create.mutate({
              params: { path: { env, id: templateId } },
              body: {
                name,
                teammateId: teammateId || undefined,
                nestedVirt: nestedVirt || undefined,
              },
            })
          }}
        >
          <DialogHeader>
            <DialogTitle>New computer from template</DialogTitle>
            <DialogDescription>
              Start with the template image and resources. The workspace and
              Docker disks are fresh and contain no data from earlier computers.
            </DialogDescription>
          </DialogHeader>

          {template.isPending ? (
            <div
              className="grid min-h-24 place-items-center"
              aria-label="Loading template"
            >
              <Spinner />
            </div>
          ) : template.isError ? (
            <div className="space-y-3 rounded-md border p-3" role="alert">
              <div className="space-y-1">
                <h3 className="font-medium">Template unavailable</h3>
                <p className="break-words text-muted-foreground">
                  {errorMessage(template.error)}
                </p>
              </div>
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={() => void template.refetch()}
              >
                Retry
              </Button>
            </div>
          ) : (
            <>
              <TemplateResources resources={template.data.resources} />

              <Field data-invalid={invalid || undefined}>
                <FieldLabel htmlFor="template-sandbox-name">Name</FieldLabel>
                <Input
                  id="template-sandbox-name"
                  autoFocus
                  autoComplete="off"
                  placeholder="my-project"
                  value={name}
                  aria-invalid={invalid}
                  disabled={pending}
                  onChange={(event) => {
                    setName(event.target.value.toLowerCase())
                    setServerError(null)
                  }}
                />
                {invalid ? (
                  <FieldError>
                    Lowercase letters, digits and dashes; up to 40 characters.
                  </FieldError>
                ) : (
                  <FieldDescription>
                    Also the computer&apos;s hostname.
                  </FieldDescription>
                )}
              </Field>
              <TeammateField
                env={env}
                id="template-sandbox-teammate"
                value={teammateId}
                disabled={pending}
                onChange={(id) => {
                  setTeammateId(id)
                  setServerError(null)
                }}
              />
              <NestedVirtChoice
                checked={nestedVirt}
                onCheckedChange={(on) => {
                  setNestedVirt(on)
                  setServerError(null)
                }}
                disabled={pending}
              />
              {serverError && (
                <p role="alert" className="text-destructive">
                  Could not create the computer: {serverError}
                </p>
              )}
            </>
          )}

          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              disabled={pending}
              onClick={() => handleOpenChange(false)}
            >
              Close
            </Button>
            <Button
              type="submit"
              disabled={
                !template.data ||
                template.isError ||
                !name ||
                invalid ||
                pending
              }
            >
              {pending && <Spinner />}
              Create computer
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
