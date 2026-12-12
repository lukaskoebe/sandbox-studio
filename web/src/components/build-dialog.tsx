import {
  type ChangeEvent,
  type FormEvent,
  useEffect,
  useRef,
  useState,
} from "react"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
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
import { TemplateSpecEditor } from "@/components/template-spec-editor"
import { templateSourcesPath } from "@/components/template-sources"
import {
  $api,
  errorMessage,
  fetchClient,
  type BuildJob,
} from "@/lib/api/client"
import {
  decodeTemplateSource,
  downloadTemplateSource,
  isTemplateSourceDownloadable,
  maxTemplateSourceBytes,
  TemplateSourceError,
  templateSourceByteLength,
} from "@/lib/template-source"

/** A template source's name: lower-case letters, digits and dashes, at most 40. */
const sourceName = /^[a-z0-9][a-z0-9-]{0,39}$/

/**
 * The spec editor, for a build. With name, it edits the template kept under that name, whose
 * setup script may be setup.sh beside it (setupFile); without, a name typed in keeps the spec
 * under it before it is built.
 */
export function BuildDialog({
  env,
  open,
  source,
  name,
  setupFile,
  onOpenChange,
  onSubmitted,
}: {
  env: string
  open: boolean
  source: string
  name?: string
  setupFile?: boolean
  onOpenChange: (open: boolean) => void
  onSubmitted: (job: BuildJob) => void
}) {
  const [draft, setDraft] = useState(source)
  const [keepAs, setKeepAs] = useState(name ?? "")
  const saveName = keepAs.trim()
  // A new build's name may not be a saved template's: saving it would replace that one.
  const sources = $api.useQuery(
    "get",
    templateSourcesPath,
    { params: { path: { env } } },
    { enabled: open && name === undefined }
  )
  const taken =
    name === undefined &&
    Boolean(saveName) &&
    (sources.data ?? []).some((s) => s.name === saveName && s.spec !== "")
  const nameError =
    saveName && !sourceName.test(saveName)
      ? "A name is lower-case letters, digits and dashes, at most 40."
      : taken
        ? `There is a saved template named ${saveName} already: open it under Saved templates to change it, or pick another name.`
        : null
  // Bumped when an import replaces the draft, so the editor is rebuilt from the file's exact bytes.
  const [editorKey, setEditorKey] = useState(0)
  const [serverError, setServerError] = useState<string | null>(null)
  const [sourceActionError, setSourceActionError] = useState<string | null>(
    null
  )
  const [pending, setPending] = useState(false)
  const [importPending, setImportPending] = useState(false)
  const fileInputRef = useRef<HTMLInputElement>(null)
  const importGenerationRef = useRef(0)
  const draftRevisionRef = useRef(0)
  const pendingRef = useRef(false)
  const importPendingRef = useRef(false)
  const mountedRef = useRef(false)
  const openRef = useRef(open)
  openRef.current = open

  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
      importGenerationRef.current += 1
      importPendingRef.current = false
    }
  }, [])

  useEffect(() => {
    if (!open) {
      importGenerationRef.current += 1
      importPendingRef.current = false
      setImportPending(false)
    }
  }, [open])

  const queryClient = useQueryClient()
  const sourceBytes = templateSourceByteLength(draft)
  const sizeError =
    sourceBytes > maxTemplateSourceBytes
      ? "The template spec must be at most 65,536 UTF-8 bytes."
      : null
  const visibleError = sourceActionError ?? sizeError ?? serverError
  const unchanged = name !== undefined && draft === source
  const busy = pending || importPending

  function handleOpenChange(nextOpen: boolean) {
    if (!nextOpen && (pendingRef.current || importPendingRef.current)) return
    onOpenChange(nextOpen)
  }

  async function importFile(file: File) {
    if (pendingRef.current) return
    const generation = importGenerationRef.current + 1
    importGenerationRef.current = generation
    const draftRevision = draftRevisionRef.current
    importPendingRef.current = true
    setImportPending(true)
    setSourceActionError(null)

    try {
      if (file.size > maxTemplateSourceBytes) {
        throw new TemplateSourceError("oversize")
      }
      const importedSource = decodeTemplateSource(await file.arrayBuffer())
      if (
        generation !== importGenerationRef.current ||
        draftRevision !== draftRevisionRef.current ||
        !mountedRef.current ||
        !openRef.current
      ) {
        return
      }

      setDraft(importedSource)
      draftRevisionRef.current += 1
      setEditorKey((key) => key + 1)
      setServerError(null)
      setSourceActionError(null)
    } catch (error) {
      if (
        generation === importGenerationRef.current &&
        draftRevision === draftRevisionRef.current &&
        mountedRef.current &&
        openRef.current
      ) {
        setSourceActionError(
          error instanceof TemplateSourceError
            ? error.message
            : "Could not read the YAML file."
        )
      }
    } finally {
      if (generation === importGenerationRef.current && mountedRef.current) {
        importPendingRef.current = false
        setImportPending(false)
      }
    }
  }

  function handleFileChange(event: ChangeEvent<HTMLInputElement>) {
    const file = event.currentTarget.files?.[0]
    // Reset immediately so selecting the same file again fires another change.
    event.currentTarget.value = ""
    if (file) void importFile(file)
  }

  function handleDraftChange(value: string) {
    draftRevisionRef.current += 1
    if (importPendingRef.current) {
      importGenerationRef.current += 1
      importPendingRef.current = false
      setImportPending(false)
    }
    setDraft(value)
    setServerError(null)
    setSourceActionError(null)
  }

  function handleDownload() {
    if (!isTemplateSourceDownloadable(draft) || busy) return
    setSourceActionError(null)
    try {
      downloadTemplateSource(draft)
    } catch {
      setSourceActionError("Could not download the template spec.")
    }
  }

  /** Keeps the draft under saveName; false, with the error shown, when it couldn't. */
  async function keep() {
    const saved = await fetchClient.PUT(
      "/api/environments/{env}/template-sources/{name}",
      {
        // A new build's name makes a new template only (409 when there is one).
        params: {
          path: { env, name: saveName },
          query: { new: name === undefined },
        },
        body: { spec: draft },
      }
    )
    await queryClient.invalidateQueries({
      queryKey: ["get", templateSourcesPath],
    })
    if (saved.error) {
      setServerError(errorMessage(saved.error))
      return false
    }
    return true
  }

  async function save() {
    if (pendingRef.current || !saveName || nameError || sizeError) return
    setServerError(null)
    pendingRef.current = true
    setPending(true)
    try {
      if (await keep()) {
        toast.success(`Saved ${saveName}`, {
          description: "It needs a build, which you start when you like.",
        })
        onOpenChange(false)
      }
    } catch (error) {
      setServerError(errorMessage(error))
    } finally {
      pendingRef.current = false
      setPending(false)
    }
  }

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (pendingRef.current || importPendingRef.current) return
    if (!draft) {
      setServerError("Enter a template spec to build.")
      return
    }
    if (sizeError || nameError) return

    setServerError(null)
    setSourceActionError(null)
    pendingRef.current = true
    setPending(true)
    try {
      // A named template is kept first, and built from what is kept: its setup.sh too.
      if (saveName && !unchanged && !(await keep())) return
      const result = saveName
        ? await fetchClient.POST(
            "/api/environments/{env}/template-sources/{name}/build",
            { params: { path: { env, name: saveName } } }
          )
        : await fetchClient.POST("/api/environments/{env}/builds", {
            params: { path: { env } },
            body: { source: draft },
          })
      if (result.error) {
        setServerError(errorMessage(result.error))
        return
      }
      await queryClient.invalidateQueries({
        queryKey: ["get", "/api/environments/{env}/builds"],
      })
      onSubmitted(result.data)
    } catch (error) {
      setServerError(errorMessage(error))
    } finally {
      pendingRef.current = false
      setPending(false)
    }
  }

  return (
    <Dialog open={open} onOpenChange={handleOpenChange}>
      <DialogContent className="sm:max-w-2xl" showCloseButton={!busy}>
        <form className="contents" onSubmit={submit}>
          <DialogHeader>
            <DialogTitle>
              {name !== undefined ? `Template ${name}` : "New template build"}
            </DialogTitle>
            <DialogDescription>
              {name !== undefined
                ? "The spec kept under this name. Saving a change marks it as needing a build; nothing builds until you start one."
                : "Build a reusable template from a YAML spec. A ready build does not start a computer."}
            </DialogDescription>
          </DialogHeader>
          {name === undefined && (
            <Field data-invalid={Boolean(nameError) || undefined}>
              <FieldLabel htmlFor="build-keep-as">Keep it as</FieldLabel>
              <Input
                id="build-keep-as"
                className="max-w-60 font-mono"
                placeholder="web"
                value={keepAs}
                disabled={busy}
                aria-invalid={Boolean(nameError) || undefined}
                onChange={(e) => {
                  setKeepAs(e.target.value)
                  setServerError(null)
                }}
              />
              <FieldDescription>
                Optional: a name keeps the spec in Studio, to change and build
                again later.
              </FieldDescription>
              <FieldError>{nameError}</FieldError>
            </Field>
          )}
          <Field data-invalid={Boolean(visibleError) || undefined}>
            <div className="flex flex-wrap items-center justify-between gap-2">
              <FieldLabel>Template spec</FieldLabel>
              <div className="flex flex-wrap gap-2">
                <input
                  ref={fileInputRef}
                  type="file"
                  accept=".yaml,.yml"
                  multiple={false}
                  className="sr-only"
                  tabIndex={-1}
                  aria-hidden="true"
                  disabled={busy}
                  onChange={handleFileChange}
                />
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  disabled={busy}
                  onClick={() => {
                    setSourceActionError(null)
                    fileInputRef.current?.click()
                  }}
                >
                  {importPending && <Spinner />}
                  {importPending ? "Reading YAML…" : "Import YAML"}
                </Button>
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  disabled={!isTemplateSourceDownloadable(draft) || busy}
                  onClick={handleDownload}
                >
                  Download YAML
                </Button>
              </div>
            </div>
            <TemplateSpecEditor
              key={editorKey}
              env={env}
              value={draft}
              invalid={Boolean(visibleError)}
              disabled={busy}
              describedBy="build-source-help"
              onChange={handleDraftChange}
            />
            <FieldDescription id="build-source-help">
              {sourceBytes.toLocaleString()} of 65,536 UTF-8 bytes. Problems are
              marked as you type. Tool version values must be quoted strings.
              {setupFile &&
                " Its setup script is setup.sh beside it in the environment's repository; a build takes it from there."}
            </FieldDescription>
            <FieldError>{visibleError}</FieldError>
          </Field>
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              disabled={busy}
              onClick={() => handleOpenChange(false)}
            >
              Close
            </Button>
            {saveName && (
              <Button
                type="button"
                variant="outline"
                disabled={
                  !draft ||
                  unchanged ||
                  Boolean(sizeError) ||
                  Boolean(nameError) ||
                  busy
                }
                onClick={() => void save()}
              >
                Save
              </Button>
            )}
            <Button
              type="submit"
              disabled={
                !draft || Boolean(sizeError) || Boolean(nameError) || busy
              }
            >
              {pending && <Spinner />}
              {saveName && !unchanged ? "Save and build" : "Build template"}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
