import { useState } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import {
  ArrowSquareOutIcon,
  CheckCircleIcon,
  CopyIcon,
  KeyIcon,
  ShieldCheckIcon,
  SignOutIcon,
  TrashIcon,
  WarningCircleIcon,
} from "@phosphor-icons/react"
import { Ident } from "@/components/ident"
import { refreshMcp } from "@/components/mcp/tools"
import { SectionHeader } from "@/components/section-header"
import {
  AlertDialog,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogTrigger,
} from "@/components/ui/alert-dialog"
import { Button } from "@/components/ui/button"
import { Field, FieldDescription, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Spinner } from "@/components/ui/spinner"
import { $api, errorMessage } from "@/lib/api/client"
import type { components } from "@/lib/api/schema.gen"
import { openLoginWindow } from "@/lib/login-window"
import type { McpServer } from "@/lib/mcp"
import { ago } from "@/lib/time"

type BrokerLogin = components["schemas"]["BrokerLogin"]

const via: Record<string, string> = {
  paste: "with the address you pasted",
  window: "in Studio's login window",
}

/** Opens a page in a tab of the user's own browser, which Studio never sees into. */
function openOwn(url: string) {
  window.open(url, "_blank", "noopener,noreferrer")
}

/**
 * A sign-in a local server's own program asked for (docs/mcp.md#signing-in-to-a-local-server):
 * the provider's page, a device code if the program printed one, and the address the user's
 * browser ended on, which Studio hands to the program in its broker VM.
 */
export function BrokerSignIn({
  env,
  server,
  login: b,
}: {
  env: string
  server: { id: string; title: string }
  login: BrokerLogin
}) {
  const queryClient = useQueryClient()
  const [address, setAddress] = useState("")
  const replay = $api.useMutation(
    "post",
    "/api/environments/{env}/mcp/{id}/login/{attempt}/replay",
    {
      onSuccess: (r) => {
        if (!r.signedIn) return
        setAddress("")
        toast.success(`${server.title} took the sign-in`, {
          description: "Its program keeps it in its broker VM.",
        })
      },
      onSettled: () => refreshMcp(queryClient),
    }
  )
  const valid = /^http:\/\/\S+$/i.test(address.trim())
  const result = replay.data
  const device = b.device
  // Studio's login window hands the answer over on the program's port, for an https page.
  const here = !!b.port && b.url.startsWith("https://")
  return (
    <div className="grid gap-3">
      {device && (
        <div className="grid gap-1.5 rounded-(--radius) border bg-muted/40 px-3 py-2">
          <p className="text-xs">
            Open <Ident>{device.host}</Ident> and enter
          </p>
          <div className="flex items-center gap-2">
            <code className="text-lg font-semibold tracking-widest select-all">
              {device.code}
            </code>
            <Button
              size="icon-xs"
              variant="ghost"
              aria-label="Copy the code"
              onClick={() => {
                void navigator.clipboard.writeText(device.code)
                toast.success("Copied the code")
              }}
            >
              <CopyIcon />
            </Button>
            <Button
              size="xs"
              variant="outline"
              className="ml-auto"
              onClick={() => openOwn(device.url)}
            >
              <ArrowSquareOutIcon />
              Open {device.host}
            </Button>
          </div>
        </div>
      )}
      {here && (
        <div className="flex flex-wrap items-center gap-2">
          <Button
            size="sm"
            onClick={() =>
              openLoginWindow({
                env,
                server: { id: server.id, title: server.title },
                attempt: b.attempt,
                url: b.url,
                host: b.host,
              })
            }
          >
            <ShieldCheckIcon />
            Sign in here
          </Button>
          <span className="text-xs text-muted-foreground">
            In a browser Studio starts for this sign-in alone. It hands the
            answer to the program for you.
          </span>
        </div>
      )}
      {(!device || device.url !== b.url) && (
        <div className="flex flex-wrap items-center gap-2">
          <Button size="sm" variant="outline" onClick={() => openOwn(b.url)}>
            <ArrowSquareOutIcon />
            Open in my own browser
          </Button>
          <span className="text-xs text-muted-foreground">
            Opens <Ident>{b.host}</Ident> in a new tab
            {here
              ? ", for a passkey or a device your provider trusts. Paste the address it ends on below."
              : "."}
          </span>
        </div>
      )}
      {b.port ? (
        <form
          className="grid gap-2"
          onSubmit={(e) => {
            e.preventDefault()
            if (!valid) return
            replay.mutate({
              params: { path: { env, id: server.id, attempt: b.attempt } },
              body: { url: address.trim() },
            })
          }}
        >
          <Field>
            <FieldLabel htmlFor={`mcp-replay-${b.attempt}`}>
              Paste the address your browser ended on
            </FieldLabel>
            <div className="flex gap-2">
              <Input
                id={`mcp-replay-${b.attempt}`}
                className="font-mono"
                autoComplete="off"
                spellCheck={false}
                placeholder={`http://localhost:${b.port}${b.path ?? "/"}?code=…`}
                value={address}
                onChange={(e) => setAddress(e.target.value)}
              />
              <Button
                type="submit"
                size="sm"
                disabled={!valid || replay.isPending}
              >
                {replay.isPending && <Spinner />}
                Hand it over
              </Button>
            </div>
            <FieldDescription>
              After you sign in, the provider sends your browser to localhost:
              {b.port}, where the program waits in its VM. That page won't load
              on your computer: copy its whole address, and Studio hands it to
              the program. If a program of your own listens on that port, it may
              get the code first.
            </FieldDescription>
          </Field>
          {replay.isError && (
            <p className="text-xs text-destructive" role="alert">
              {errorMessage(replay.error)}
            </p>
          )}
          {result && (
            <p
              role="status"
              className={
                result.signedIn
                  ? "text-success flex items-start gap-1.5 text-xs"
                  : "flex items-start gap-1.5 text-xs text-destructive"
              }
            >
              {result.signedIn ? (
                <CheckCircleIcon className="mt-px size-3.5 shrink-0" />
              ) : (
                <WarningCircleIcon className="mt-px size-3.5 shrink-0" />
              )}
              <span>
                {result.signedIn
                  ? `${server.title} took it (HTTP ${result.status}).`
                  : `${server.title} answered HTTP ${result.status}.`}
                {result.text && (
                  <span className="text-muted-foreground">
                    {" "}
                    It said: “{result.text}”
                  </span>
                )}
              </span>
            </p>
          )}
        </form>
      ) : (
        !device && (
          <p className="text-xs text-muted-foreground">
            The program waits for no answer on a port: finish the sign-in where
            the page says.
          </p>
        )
      )}
    </div>
  )
}

/**
 * A local server's own sign-in on its page: when the user last signed in through Studio and
 * where, a sign-in the program waits for, and Sign out or Forget the sign-in. The program keeps
 * its tokens in its broker VM's home; Studio holds none of them.
 */
export function BrokerSignInSection({
  env,
  server: m,
}: {
  env: string
  server: McpServer
}) {
  const queryClient = useQueryClient()
  const l = m.brokerLogin
  const [confirming, setConfirming] = useState(false)
  const forget = $api.useMutation(
    "delete",
    "/api/environments/{env}/mcp/{id}/login",
    {
      onSuccess: (_, vars) => {
        setConfirming(false)
        toast.success(
          vars.params.query?.reset
            ? `Forgot ${m.title}'s sign-in`
            : `Signed out of ${m.title}`
        )
      },
      onError: (err) =>
        toast.error(`Could not remove ${m.title}'s sign-in`, {
          description: errorMessage(err),
        }),
      onSettled: () => refreshMcp(queryClient),
    }
  )
  if (!l) return null
  const files = l.files ?? []
  // With the files known, Sign out deletes them; otherwise the home goes.
  const reset = files.length === 0
  const action = reset ? "Forget the sign-in" : "Sign out"
  return (
    <section aria-label="Sign-in" className="grid gap-2">
      <SectionHeader
        title="Sign-in"
        icon={KeyIcon}
        actions={
          <AlertDialog open={confirming} onOpenChange={setConfirming}>
            <AlertDialogTrigger render={<Button size="sm" variant="ghost" />}>
              {reset ? <TrashIcon /> : <SignOutIcon />}
              {action}
            </AlertDialogTrigger>
            <AlertDialogContent>
              <AlertDialogHeader>
                <AlertDialogTitle>
                  {reset
                    ? `Forget ${m.title}'s sign-in?`
                    : `Sign out of ${m.title}?`}
                </AlertDialogTitle>
                <AlertDialogDescription>
                  {m.image ? (
                    <>
                      Studio deletes the folders {m.title}'s containers keep
                      {m.image.keeps?.length
                        ? `, ${m.image.keeps.join(", ")}`
                        : ""}
                      : everything the server saved there goes, its sign-in with
                      it. The image stays.
                    </>
                  ) : reset ? (
                    <>
                      Studio doesn't know which files {m.title}'s program keeps
                      its sign-in in, so it resets the program's home in its
                      broker VM: everything the program saved there goes, its
                      sign-in with it. The install stays.
                    </>
                  ) : (
                    <>
                      Studio deletes the files {m.title}'s program keeps its
                      sign-in in:{" "}
                      <span className="font-mono">{files.join(", ")}</span>.
                    </>
                  )}{" "}
                  Studio stops the server's processes first, and the program
                  asks you to sign in again when an agent next uses it.
                </AlertDialogDescription>
              </AlertDialogHeader>
              <AlertDialogFooter>
                <AlertDialogCancel>Cancel</AlertDialogCancel>
                <Button
                  variant="destructive"
                  disabled={forget.isPending}
                  onClick={() =>
                    forget.mutate({
                      params: { path: { env, id: m.id }, query: { reset } },
                    })
                  }
                >
                  {forget.isPending && <Spinner />}
                  {action}
                </Button>
              </AlertDialogFooter>
            </AlertDialogContent>
          </AlertDialog>
        }
      />
      <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-1.5 rounded-(--radius) border bg-card px-4 py-3 text-xs">
        <dt className="text-muted-foreground">State</dt>
        <dd>
          {l.signedInAt
            ? `Signed in ${ago(l.signedInAt)}${l.via ? `, ${via[l.via] ?? l.via}` : ""}`
            : "No sign-in through Studio yet: the program asks for one when it needs it"}
        </dd>
        {l.host && (
          <>
            <dt className="text-muted-foreground">Provider</dt>
            <dd>
              <Ident>{l.host}</Ident>
            </dd>
          </>
        )}
        <dt className="text-muted-foreground">Kept</dt>
        <dd className="text-muted-foreground">
          {m.image
            ? "By the program, in the folders its containers keep"
            : "By the program, in its broker VM's home"}
          {files.length > 0 && (
            <>
              : <span className="font-mono">{files.join(", ")}</span>
            </>
          )}
          . A reinstall keeps it; Studio holds no token.
        </dd>
      </dl>
      {l.waiting && (
        <div className="grid gap-2 rounded-(--radius) border border-primary/40 px-4 py-3">
          <p className="text-xs">
            {m.title} wants you to sign in at <Ident>{l.waiting.host}</Ident>.
          </p>
          <BrokerSignIn env={env} server={m} login={l.waiting} />
        </div>
      )}
    </section>
  )
}
