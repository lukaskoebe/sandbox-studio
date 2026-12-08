import { useCallback, useEffect, useRef, useState } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { Link } from "@tanstack/react-router"
import { toast } from "sonner"
import { KeyIcon, SignInIcon, SignOutIcon } from "@phosphor-icons/react"
import { useDecideApproval } from "@/components/approval-decision"
import { Ident } from "@/components/ident"
import { BrokerSignIn } from "@/components/mcp/broker-sign-in"
import { refreshMcp } from "@/components/mcp/tools"
import { SectionHeader } from "@/components/section-header"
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
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Field, FieldDescription, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Spinner } from "@/components/ui/spinner"
import { $api, errorMessage, type Approval } from "@/lib/api/client"
import type { components } from "@/lib/api/schema.gen"
import type { McpServer } from "@/lib/mcp"
import { onDevice, useOnDevice } from "@/lib/remote"
import { ago, when } from "@/lib/time"

type LoginStart = components["schemas"]["LoginStart"]
type Target = { id: string; title: string }

/**
 * Starts an OAuth sign-in to a server (docs/mcp.md#signing-in). The tab opens on the click, as
 * a browser blocks one opened later, and goes to the provider once Studio answers with its
 * address. The provider sends it back to Studio, which finishes the sign-in; the page hears of
 * it over the mcp events. A sign-in that ends at the user's own redirect URI waits for a paste.
 */
export function useSignIn(env: string, server: Target) {
  const [pending, setPending] = useState<LoginStart>()
  const [pasting, setPasting] = useState(false)
  const done = useCallback(() => setPending(undefined), [])
  const start = $api.useMutation(
    "post",
    "/api/environments/{env}/mcp/{id}/login"
  )
  const begin = async () => {
    // A paired phone signs in in paste mode, from a link in the paste dialog: a tab opened
    // first would hide the passkey check this may ask for.
    if (onDevice()) {
      try {
        const s = await start.mutateAsync({
          params: { path: { env, id: server.id } },
        })
        setPending(s)
        setPasting(true)
      } catch (err) {
        toast.error(`Could not sign in to ${server.title}`, {
          description: errorMessage(err),
        })
      }
      return
    }
    const tab = window.open("", "_blank")
    try {
      const s = await start.mutateAsync({
        params: { path: { env, id: server.id } },
      })
      if (!tab) window.open(s.url, "_blank", "noopener,noreferrer")
      else if (!tab.closed) {
        // A tab the user closed meanwhile stays closed; the paste is still there.
        tab.opener = null
        tab.location.href = s.url
      }
      setPending(s)
      setPasting(s.mode === "paste")
    } catch (err) {
      tab?.close()
      toast.error(`Could not sign in to ${server.title}`, {
        description: errorMessage(err),
      })
    }
  }
  const dialog = (
    <PasteDialog
      env={env}
      server={server}
      pending={pending}
      open={pasting}
      onOpenChange={setPasting}
      onDone={done}
    />
  )
  return {
    begin,
    busy: start.isPending,
    pending,
    done,
    paste: () => setPasting(true),
    dialog,
  }
}

/** Sign in, or Sign in again, with the paste dialog it may need. */
export function SignInButton({
  env,
  server,
  again,
  size = "sm",
}: {
  env: string
  server: Target
  again?: boolean
  size?: "sm" | "xs"
}) {
  const s = useSignIn(env, server)
  return (
    <>
      <Button size={size} disabled={s.busy} onClick={() => void s.begin()}>
        {s.busy ? <Spinner /> : <SignInIcon />}
        {again ? "Sign in again" : "Sign in"}
      </Button>
      {s.dialog}
    </>
  )
}

/**
 * The address the browser ended on, for a sign-in Studio can't receive: the provider sent the
 * browser to the client's own redirect URI. Studio checks it as it checks its callback.
 */
function PasteDialog({
  env,
  server,
  pending,
  open,
  onOpenChange,
  onDone,
}: {
  env: string
  server: Target
  pending?: LoginStart
  open: boolean
  onOpenChange: (open: boolean) => void
  onDone: () => void
}) {
  const queryClient = useQueryClient()
  const [address, setAddress] = useState("")
  const paste = $api.useMutation(
    "post",
    "/api/environments/{env}/mcp/{id}/login/{attempt}/paste",
    {
      onSuccess: (m) => {
        setAddress("")
        onOpenChange(false)
        onDone()
        toast.success(`Signed in to ${server.title}`, {
          description:
            m.status === "ready"
              ? "Agents can use it now."
              : `Studio couldn't list its tools yet: ${m.statusNote}`,
        })
      },
      onSettled: () => refreshMcp(queryClient),
    }
  )
  const valid = /^https?:\/\/\S+$/.test(address.trim())
  const device = useOnDevice()
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>Paste the address your browser ended on</DialogTitle>
          <DialogDescription>
            After you sign in, the provider sends your browser to{" "}
            <span className="font-mono break-all">
              {pending?.redirectUri ?? "its redirect address"}
            </span>
            .{" "}
            {device
              ? "That is the computer running Studio, so on this phone the page won't load. Copy the whole address from the tab's address bar, code and all, and paste it here."
              : "That page may not load: copy the whole address from the tab's address bar, code and all, and Studio finishes the sign-in with it."}
          </DialogDescription>
        </DialogHeader>
        {device && pending && (
          <Button
            variant="outline"
            render={
              <a href={pending.url} target="_blank" rel="noopener noreferrer" />
            }
          >
            <SignInIcon />
            Open the sign-in page
          </Button>
        )}
        <form
          className="grid gap-3"
          onSubmit={(e) => {
            e.preventDefault()
            if (!pending || !valid) return
            paste.mutate({
              params: {
                path: { env, id: server.id, attempt: pending.attempt },
              },
              body: { url: address.trim() },
            })
          }}
        >
          <Field>
            <FieldLabel htmlFor="mcp-login-paste">Address</FieldLabel>
            <Input
              id="mcp-login-paste"
              className="font-mono"
              autoComplete="off"
              spellCheck={false}
              placeholder="http://127.0.0.1/callback?code=…&state=…"
              value={address}
              onChange={(e) => setAddress(e.target.value)}
            />
            <FieldDescription>
              {device
                ? "It works once, within 10 minutes of Sign in, and only on this device."
                : "It works once, within 10 minutes of Sign in, and only in this Studio session."}
            </FieldDescription>
          </Field>
          {paste.isError && (
            <p className="text-xs text-destructive" role="alert">
              {errorMessage(paste.error)}
            </p>
          )}
          <DialogFooter>
            <Button
              type="button"
              variant="ghost"
              onClick={() => onOpenChange(false)}
            >
              Cancel
            </Button>
            <Button
              type="submit"
              disabled={!pending || !valid || paste.isPending}
            >
              {paste.isPending && <Spinner />}
              Finish sign-in
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

/** When a token runs out, from now: "in 50 min", "in 3 h", or the clock time. */
function expiry(iso: string, now = Date.now()) {
  const minutes = Math.round((Date.parse(iso) - now) / 60_000)
  if (minutes <= 0) return "ran out"
  if (minutes < 60) return `in ${minutes} min`
  if (minutes < 12 * 60) return `in ${Math.round(minutes / 60)} h`
  return when(iso, now)
}

/**
 * A server's OAuth sign-in on its page: whether Studio holds one, what it was granted and when
 * it runs out, Sign in or Sign in again, Sign out, and the client Studio signs in as.
 */
export function SignInSection({
  env,
  server: m,
}: {
  env: string
  server: McpServer
}) {
  const queryClient = useQueryClient()
  const l = m.login
  const s = useSignIn(env, m)
  const signedInAt = useRef(l?.signedInAt)
  // The callback lands in the other tab: the page hears of it over the mcp events.
  useEffect(() => {
    if (!l?.signedIn || l.signedInAt === signedInAt.current) return
    signedInAt.current = l.signedInAt
    if (!s.pending) return
    toast.success(`Signed in to ${m.title}`)
    s.done() // the hint and its paste are for that attempt only
  }, [l?.signedIn, l?.signedInAt, m.title, s.pending, s.done])
  const signOut = $api.useMutation(
    "delete",
    "/api/environments/{env}/mcp/{id}/login",
    {
      onSuccess: () => toast.success(`Signed out of ${m.title}`),
      onError: (err) =>
        toast.error(`Could not sign out of ${m.title}`, {
          description: errorMessage(err),
        }),
      onSettled: () => refreshMcp(queryClient),
    }
  )
  if (m.auth !== "oauth" || !l) return null
  const lapsed = l.signedIn ? false : !!l.signedInAt
  const again = l.signedIn || lapsed || (l.stepUp?.length ?? 0) > 0
  return (
    <section aria-label="Sign-in" className="grid gap-2">
      <SectionHeader
        title="Sign-in"
        icon={KeyIcon}
        actions={
          <>
            {l.signedIn && (
              <AlertDialog>
                <AlertDialogTrigger
                  render={<Button size="sm" variant="ghost" />}
                >
                  <SignOutIcon />
                  Sign out
                </AlertDialogTrigger>
                <AlertDialogContent>
                  <AlertDialogHeader>
                    <AlertDialogTitle>Sign out of {m.title}?</AlertDialogTitle>
                    <AlertDialogDescription>
                      {l.revocation
                        ? "Studio asks the provider to revoke its tokens, and deletes them. "
                        : "Studio deletes its tokens; the provider offers no revocation, so revoke Studio's access there too if you want it gone. "}
                      Agents can't use {m.title} until you sign in again.
                    </AlertDialogDescription>
                  </AlertDialogHeader>
                  <AlertDialogFooter>
                    <AlertDialogCancel>Cancel</AlertDialogCancel>
                    <AlertDialogAction
                      variant="destructive"
                      disabled={signOut.isPending}
                      onClick={() =>
                        signOut.mutate({ params: { path: { env, id: m.id } } })
                      }
                    >
                      {signOut.isPending && <Spinner />}
                      Sign out
                    </AlertDialogAction>
                  </AlertDialogFooter>
                </AlertDialogContent>
              </AlertDialog>
            )}
            <Button
              size="sm"
              variant={l.signedIn && !l.stepUp?.length ? "outline" : "default"}
              disabled={s.busy || m.status === "off"}
              title={m.status === "off" ? "Turn it on to sign in" : undefined}
              onClick={() => void s.begin()}
            >
              {s.busy ? <Spinner /> : <SignInIcon />}
              {again ? "Sign in again" : "Sign in"}
            </Button>
          </>
        }
      />
      <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-1.5 rounded-(--radius) border bg-card px-4 py-3 text-xs">
        <dt className="text-muted-foreground">State</dt>
        <dd>
          {l.signedIn
            ? `Signed in${l.signedInAt ? ` ${ago(l.signedInAt)}` : ""}`
            : lapsed
              ? "The sign-in ran out: sign in again for agents to use it"
              : "Not signed in: sign in for Studio to list its tools"}
        </dd>
        {l.issuer && (
          <>
            <dt className="text-muted-foreground">Provider</dt>
            <dd>
              <Ident>{l.issuer}</Ident>
            </dd>
          </>
        )}
        {l.signedIn && (
          <>
            <dt className="text-muted-foreground">Access</dt>
            <dd className="font-mono break-words">
              {l.scopes?.length ? l.scopes.join(" ") : "What the provider gave"}
            </dd>
          </>
        )}
        {(l.stepUp?.length ?? 0) > 0 && (
          <>
            <dt className="text-muted-foreground">Asks for</dt>
            <dd>
              <span className="font-mono">{l.stepUp?.join(" ")}</span>
              <span className="text-muted-foreground">
                {" "}
                · a tool needs more access: Sign in again asks for it
              </span>
            </dd>
          </>
        )}
        {l.signedIn && l.expiresAt && (
          <>
            <dt className="text-muted-foreground">Runs out</dt>
            <dd>
              {expiry(l.expiresAt)}
              <span className="text-muted-foreground">
                {l.refreshable
                  ? " · Studio renews it before"
                  : " · no refresh token: sign in again then"}
              </span>
            </dd>
          </>
        )}
        <dt className="text-muted-foreground">Client</dt>
        <dd className="grid gap-0.5">
          <span>
            {l.clientSource === "user" ? (
              <>
                Your own, <span className="font-mono">{l.clientId}</span>
                {l.clientSecret && ", with a secret Studio keeps"}
              </>
            ) : l.clientSource === "registered" ? (
              "Studio registered itself at the provider"
            ) : (
              "Studio registers itself at the provider when you sign in"
            )}
          </span>
          <OwnClient env={env} server={m} />
        </dd>
      </dl>
      {s.pending && !l.signedIn && (
        <p className="text-xs text-muted-foreground" role="status">
          {s.pending.mode === "paste"
            ? "Sign in in the other tab, then paste the address it ended on. "
            : "Sign in in the other tab; this page updates when you're done. "}
          <button
            type="button"
            className="underline underline-offset-4 hover:text-foreground"
            onClick={s.paste}
          >
            Paste the address
          </button>
        </p>
      )}
      {s.dialog}
    </section>
  )
}

/**
 * The client Studio signs in as: a client you registered with the provider, when its server
 * offers no registration or you'd rather use your own, with its secret, a redirect URI of its
 * own (the sign-in then ends with a paste) and the scopes to ask for.
 */
function OwnClient({ env, server: m }: { env: string; server: McpServer }) {
  const queryClient = useQueryClient()
  const l = m.login
  const [open, setOpen] = useState(false)
  const [clientId, setClientId] = useState(
    l?.clientSource === "user" ? (l.clientId ?? "") : ""
  )
  const [secret, setSecret] = useState("")
  const [redirect, setRedirect] = useState(l?.redirectUri ?? "")
  const [scopes, setScopes] = useState(l?.userScopes ?? "")
  const save = $api.useMutation(
    "put",
    "/api/environments/{env}/mcp/{id}/login/client",
    {
      onSuccess: () => {
        setOpen(false)
        setSecret("")
        toast.success(
          `${m.title} signs in with ${clientId.trim() ? "your client" : "a client Studio registers"} now`,
          {
            description: "It takes effect at the next Sign in.",
          }
        )
      },
      onSettled: () => refreshMcp(queryClient),
    }
  )
  return (
    <>
      <button
        type="button"
        className="w-fit text-muted-foreground underline underline-offset-4 hover:text-foreground"
        onClick={() => setOpen(true)}
      >
        Your own client
      </button>
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent className="sm:max-w-lg">
          <DialogHeader>
            <DialogTitle>Your own client for {m.title}</DialogTitle>
            <DialogDescription>
              When the provider lets no app register itself, register one there
              yourself and enter it here. Give it the redirect URI{" "}
              <span className="font-mono break-all">
                {location.origin}/oauth/mcp/callback
              </span>
              , or one of your own and paste the address the browser ends on.
              Leave the client ID empty for Studio to register itself.
            </DialogDescription>
          </DialogHeader>
          <form
            className="grid gap-3"
            onSubmit={(e) => {
              e.preventDefault()
              save.mutate({
                params: { path: { env, id: m.id } },
                body: {
                  clientId: clientId.trim(),
                  clientSecret: secret ? secret : undefined,
                  redirectUri: redirect.trim() || undefined,
                  scopes: scopes.trim() || undefined,
                },
              })
            }}
          >
            <Field>
              <FieldLabel htmlFor="mcp-client-id">Client ID</FieldLabel>
              <Input
                id="mcp-client-id"
                className="font-mono"
                autoComplete="off"
                spellCheck={false}
                value={clientId}
                onChange={(e) => setClientId(e.target.value)}
              />
            </Field>
            <Field>
              <FieldLabel htmlFor="mcp-client-secret">Client secret</FieldLabel>
              <Input
                id="mcp-client-secret"
                type="password"
                className="font-mono"
                autoComplete="off"
                data-1p-ignore
                data-lpignore="true"
                placeholder={
                  l?.clientSecret ? "Kept: type to replace it" : "None"
                }
                value={secret}
                onChange={(e) => setSecret(e.target.value)}
              />
              <FieldDescription>
                Studio keeps it as a studio-only secret: no computer sees it.
              </FieldDescription>
            </Field>
            <Field>
              <FieldLabel htmlFor="mcp-client-redirect">
                Redirect URI
              </FieldLabel>
              <Input
                id="mcp-client-redirect"
                className="font-mono"
                autoComplete="off"
                spellCheck={false}
                placeholder="Studio's own"
                value={redirect}
                onChange={(e) => setRedirect(e.target.value)}
              />
            </Field>
            <Field>
              <FieldLabel htmlFor="mcp-client-scopes">Scopes</FieldLabel>
              <Input
                id="mcp-client-scopes"
                className="font-mono"
                autoComplete="off"
                spellCheck={false}
                placeholder="The ones the server names"
                value={scopes}
                onChange={(e) => setScopes(e.target.value)}
              />
            </Field>
            {save.isError && (
              <p className="text-xs text-destructive" role="alert">
                {errorMessage(save.error)}
              </p>
            )}
            <DialogFooter>
              <Button
                type="button"
                variant="ghost"
                onClick={() => setOpen(false)}
              >
                Cancel
              </Button>
              <Button type="submit" disabled={save.isPending}>
                {save.isPending && <Spinner />}
                Save
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
    </>
  )
}

/**
 * Answers an mcp.login card: Studio's sign-in to a server ran out, was revoked, or lacks a
 * scope a tool needs. Sign in starts a sign-in here, which closes the card when it is done; Not
 * now dismisses it.
 */
export function McpLoginDecision({ approval }: { approval: Approval }) {
  const p = approval.mcpLogin
  const decide = useDecideApproval()
  const env = approval.environmentId
  if (!p) return null
  if (p.broker) return <BrokerLoginDecision approval={approval} />
  return (
    <div className="grid gap-2">
      <p className="text-xs text-muted-foreground">
        {p.reason === "scope" ? (
          <>
            A tool of <span className="text-foreground">{p.title}</span>{" "}
            <span className="font-mono">{p.mcp}</span> needs more access than
            the sign-in has
            {p.scopes?.length ? (
              <>
                : <span className="font-mono">{p.scopes.join(" ")}</span>
              </>
            ) : null}
            . Signing in again asks for it.
          </>
        ) : (
          <>
            Studio's sign-in to{" "}
            <span className="text-foreground">{p.title}</span>{" "}
            <span className="font-mono">{p.mcp}</span> ran out or was revoked.
            Its agents get an error naming Studio until you sign in again.
          </>
        )}{" "}
        <Link
          to="/e/$env/settings/mcp/$id"
          params={{ env, id: p.mcpId }}
          className="underline underline-offset-4 hover:text-foreground"
        >
          Its page
        </Link>
      </p>
      <div className="flex items-center gap-1.5">
        <Button
          variant="ghost"
          size="xs"
          disabled={decide.isPending}
          onClick={() =>
            decide.mutate({
              params: { path: { env, id: approval.id } },
              body: { action: "dismiss", scope: "environment" },
            })
          }
        >
          Not now
        </Button>
        <span className="ml-auto">
          <SignInButton
            env={env}
            server={{ id: p.mcpId, title: p.title }}
            again
          />
        </span>
      </div>
    </div>
  )
}

/**
 * The card of a sign-in a local server's own program asked for: it ran open-url in its broker
 * VM, as it would open a browser. The provider's host is named plainly, as the user signs in
 * there; the page, a device code and the paste-back are below. Not now dismisses it; the
 * program asks again when an agent next needs it.
 */
function BrokerLoginDecision({ approval }: { approval: Approval }) {
  const p = approval.mcpLogin
  const decide = useDecideApproval()
  const env = approval.environmentId
  const b = p?.broker
  if (!p || !b) return null
  return (
    <div className="grid gap-3">
      <p className="text-xs text-muted-foreground">
        <span className="text-foreground">{p.title}</span>{" "}
        <span className="font-mono">{p.mcp}</span> wants you to sign in at{" "}
        <Ident>{b.host}</Ident>. Its program runs in a VM of its own, for{" "}
        <span className="text-foreground">{b.computerName ?? b.computer}</span>,
        and keeps the sign-in there; Studio holds no token.{" "}
        <Link
          to="/e/$env/settings/mcp/$id"
          params={{ env, id: p.mcpId }}
          className="underline underline-offset-4 hover:text-foreground"
        >
          Its page
        </Link>
      </p>
      <BrokerSignIn
        env={env}
        server={{ id: p.mcpId, title: p.title }}
        login={b}
      />
      <div className="flex items-center gap-1.5">
        <Button
          variant="ghost"
          size="xs"
          disabled={decide.isPending}
          onClick={() =>
            decide.mutate({
              params: { path: { env, id: approval.id } },
              body: { action: "dismiss", scope: "environment" },
            })
          }
        >
          Not now
        </Button>
        <span className="ml-auto text-xs text-muted-foreground">
          Works until {when(b.expires)}
        </span>
      </div>
    </div>
  )
}
