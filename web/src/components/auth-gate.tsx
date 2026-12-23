import {
  useEffect,
  useRef,
  useState,
  type FormEvent,
  type ReactNode,
} from "react"
import { useQueryClient } from "@tanstack/react-query"
import { Button } from "@/components/ui/button"
import {
  Field,
  FieldDescription,
  FieldError,
  FieldLabel,
} from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Spinner } from "@/components/ui/spinner"
import { AwayPage, RemoteGate } from "@/components/remote-pair"
import {
  exchangeToken,
  KeychainLockedError,
  readAuthStatus,
  readLoginState,
  retryKeychain,
  tokenFromLoginInput,
  UnreachableError,
  type AuthBootstrapResult,
  type KeychainWait,
  type LoginEnded,
} from "@/lib/auth"
import { openAgain, useConnected } from "@/lib/connected"
import { inApp, loginAgain } from "@/lib/desktop"
import { authGateHeld, remoteOrigin, useRemote } from "@/lib/remote"

/** Why a login ended, as the login page says it. */
const endedWhy: Record<LoginEnded, string> = {
  update: "Studio was updated, and the update ended the logins from before it.",
  expired: "Logins last 30 days, and this one ran out.",
  "signed-out": "It was signed out, as Sign out everywhere does.",
  gone: "Logins last 30 days, or until they're signed out.",
}

export function AuthGate({
  bootstrap,
  children,
}: {
  bootstrap: Promise<AuthBootstrapResult>
  children: ReactNode
}) {
  const queryClient = useQueryClient()
  const expired = useRef(false)
  // Whether the last check found Studio down.
  const [unreachable, setUnreachable] = useState(false)
  const [authenticated, setAuthenticated] = useState(false)
  const [loading, setLoading] = useState(true)
  const [busy, setBusy] = useState(false)
  const [value, setValue] = useState("")
  const [error, setError] = useState<string | null>(null)
  // Studio runs but waits for the OS keychain, which holds its secrets' key, to unlock.
  const [keychain, setKeychain] = useState<KeychainWait | null>(null)
  // On the remote listener a phone pairs instead (docs/design/remote-access.md).
  const remote = useRemote().remote
  // Another computer's Studio, whose login here is given by this computer's.
  const there = useConnected()

  // Why this browser's login ended, for one that had logged in: the page then says so rather
  // than greet it as new. Null for a browser that never logged in.
  const [ended, setEnded] = useState<string | null>(null)

  useEffect(() => {
    let mounted = true
    bootstrap.then((result) => {
      if (!mounted || expired.current) return
      setUnreachable(!!result.unreachable)
      setAuthenticated(result.authenticated)
      setKeychain(result.keychain ?? null)
      setEnded(result.ended ? endedWhy[result.ended] : null)
      setError(
        result.authenticated || result.keychain ? null : (result.error ?? null)
      )
      setLoading(false)
    })
    return () => {
      mounted = false
    }
  }, [bootstrap])

  // Why the session ended, when the page knows: Sign out everywhere says so with the event.
  // The 401s of requests still under way then don't replace it. Otherwise the page asks
  // Studio why, once per login, and the 401s after its answer keep it.
  const endedBecause = useRef<string | null>(null)
  const askedWhy = useRef(false)
  const studioSaid = useRef<string | null>(null)
  useEffect(() => {
    if (!authenticated) return
    endedBecause.current = null
    askedWhy.current = false
    studioSaid.current = null
    setEnded(null)
  }, [authenticated])

  useEffect(() => {
    const onExpired = (event: Event) => {
      if (event instanceof CustomEvent && typeof event.detail === "string")
        endedBecause.current = event.detail
      expired.current = true
      queryClient.clear()
      setAuthenticated(false)
      setLoading(false)
      setError(null)
      setEnded(endedBecause.current ?? studioSaid.current ?? endedWhy.gone)
      if (endedBecause.current || askedWhy.current) return
      askedWhy.current = true
      readLoginState().then(
        (state) => {
          setUnreachable(false)
          if (!state.ended) return
          studioSaid.current = endedWhy[state.ended]
          if (!endedBecause.current) setEnded(studioSaid.current)
        },
        (cause: unknown) => {
          askedWhy.current = false
          setUnreachable(cause instanceof UnreachableError)
        }
      )
    }
    window.addEventListener("studio-auth-expired", onExpired)
    return () => window.removeEventListener("studio-auth-expired", onExpired)
  }, [queryClient])

  // Studio restarted while this page was open and waits for the keychain: the page shows that
  // until Studio starts, then comes back with the session it has.
  useEffect(() => {
    const onLocked = () => {
      queryClient.clear()
      setAuthenticated(false)
      setLoading(false)
      readAuthStatus().then(
        (ok) => setAuthenticated(ok),
        (cause: unknown) => {
          if (cause instanceof KeychainLockedError) setKeychain(cause.wait)
        }
      )
    }
    window.addEventListener("studio-keychain-locked", onLocked)
    return () => window.removeEventListener("studio-keychain-locked", onLocked)
  }, [queryClient])

  // While the gate shows, Studio may be restarting: a page opened while it was down connects
  // by itself once it answers, with the session it already has. Not while the pairing page
  // holds the gate: it offers a passkey to the device it just paired, then goes on itself.
  useEffect(() => {
    if (authenticated || loading) return
    const id = window.setInterval(() => {
      if (document.hidden || authGateHeld()) return
      readAuthStatus().then(
        (ok) => {
          setKeychain(null)
          if (ok && !authGateHeld()) setAuthenticated(true)
          else if (unreachable) setError(null)
          setUnreachable(false)
        },
        (cause: unknown) => {
          if (cause instanceof KeychainLockedError) setKeychain(cause.wait)
          // The pairing page stays, with the code half typed.
          else if (cause instanceof UnreachableError && !remote)
            setUnreachable(true)
        }
      )
    }, 3000)
    return () => window.clearInterval(id)
  }, [authenticated, loading, unreachable, remote])

  async function connect(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    setError(null)
    setBusy(true)
    try {
      const token = tokenFromLoginInput(value)
      await exchangeToken(token)
      if (!(await readAuthStatus())) {
        throw new Error(
          "Studio did not confirm the login. Try a fresh launch link."
        )
      }
      setValue("")
      setAuthenticated(true)
    } catch (cause) {
      setError(
        cause instanceof Error
          ? cause.message
          : "Studio could not complete authentication. Check the connection and try again."
      )
    } finally {
      setBusy(false)
    }
  }

  async function retryUnlock() {
    setError(null)
    setBusy(true)
    try {
      const wait = await retryKeychain()
      if (wait) setKeychain(wait)
      else await retryStatus()
    } catch (cause) {
      setError(
        cause instanceof Error
          ? cause.message
          : "Could not reach Studio. Check the connection and try again."
      )
    } finally {
      setBusy(false)
    }
  }

  async function retryStatus() {
    setError(null)
    setBusy(true)
    try {
      const state = await readLoginState()
      setUnreachable(false)
      if (state.authenticated) {
        setValue("")
        setAuthenticated(true)
      } else if (state.ended || ended) {
        if (state.ended && !endedBecause.current)
          setEnded(endedWhy[state.ended])
        setError("This browser is still logged out.")
      } else {
        setError(
          "This browser isn't logged in to Studio yet. Open a launch link, or paste it here."
        )
      }
    } catch (cause) {
      setUnreachable(cause instanceof UnreachableError)
      if (cause instanceof KeychainLockedError) {
        setKeychain(cause.wait)
        return
      }
      setError(
        cause instanceof Error
          ? cause.message
          : "Could not reach Studio. Check the connection and try again."
      )
    } finally {
      setBusy(false)
    }
  }

  if (authenticated) return children

  if (there && !loading && !keychain)
    return (
      <main className="flex min-h-svh items-center justify-center bg-background p-6 text-foreground">
        <section className="w-full max-w-sm space-y-5 rounded-lg border bg-card p-6 shadow-sm">
          <div className="space-y-2">
            <h1 className="font-heading text-lg font-semibold wrap-anywhere">
              {unreachable
                ? `${there.name} can't be reached`
                : `Open ${there.name} again`}
            </h1>
            <p className="text-sm text-muted-foreground">
              {unreachable
                ? "The connection to it is gone for now. This page goes on by itself once it is back."
                : "The login of this computer's Studio ended, and this one's with it."}
            </p>
          </div>
          <div className="flex flex-wrap gap-2">
            <Button nativeButton={false} render={<a href={openAgain(there)} />}>
              Connect again
            </Button>
            <Button
              variant="outline"
              nativeButton={false}
              render={<a href={there.home} />}
            >
              Back to this computer&apos;s Studio
            </Button>
          </div>
        </section>
      </main>
    )

  if (unreachable && !loading && !keychain) {
    if (remoteOrigin())
      return <AwayPage checking={busy} onRetry={() => void retryStatus()} />
    // The app has its own way to start Studio and log in again.
    if (!inApp)
      return (
        <main className="flex min-h-svh items-center justify-center bg-background p-6 text-foreground">
          <section className="w-full max-w-sm space-y-5 rounded-lg border bg-card p-6 shadow-sm">
            <div className="space-y-2">
              <h1 className="font-heading text-lg font-semibold">
                Studio isn&apos;t running
              </h1>
              <p className="text-sm text-muted-foreground">
                It may be restarting, as after an update. This page goes on by
                itself once Studio runs again.
              </p>
            </div>
            <Button
              type="button"
              variant="outline"
              disabled={busy}
              onClick={() => void retryStatus()}
            >
              {busy && <Spinner />}
              Try again
            </Button>
          </section>
        </main>
      )
  }

  if (remote && !loading)
    return <RemoteGate expired={expired.current || ended !== null} />

  if (keychain)
    return (
      <main className="flex min-h-svh items-center justify-center bg-background p-6 text-foreground">
        <section
          className="w-full max-w-sm space-y-5 rounded-lg border bg-card p-6 shadow-sm"
          aria-labelledby="keychain-title"
        >
          <div className="space-y-2">
            <h1
              id="keychain-title"
              className="font-heading text-lg font-semibold"
            >
              Unlock your keychain
            </h1>
            <p className="text-sm text-muted-foreground">{keychain.message}</p>
            {keychain.error && (
              <p className="text-caption break-words text-muted-foreground">
                {keychain.error}
              </p>
            )}
          </div>
          <div className="space-y-2">
            <Button type="button" disabled={busy} onClick={retryUnlock}>
              {busy && <Spinner />}
              Retry
            </Button>
            <p className="text-caption text-muted-foreground" role="status">
              {keychain.retryIn > 0
                ? `Retry asks the keychain again in ${keychain.retryIn} s; it may show its password prompt on the desktop.`
                : "Retry asks the keychain again; it may show its password prompt on the desktop."}
            </p>
            {error && <p className="text-sm text-destructive">{error}</p>}
          </div>
        </section>
      </main>
    )

  return (
    <main className="flex min-h-svh items-center justify-center bg-background p-6 text-foreground">
      <section className="w-full max-w-sm space-y-5 rounded-lg border bg-card p-6 shadow-sm">
        {ended && !loading ? (
          <div className="space-y-2">
            <h1 className="font-heading text-lg font-semibold">
              Your login ended
            </h1>
            <p className="text-sm text-muted-foreground">{ended}</p>
            {!inApp && (
              <p className="text-sm text-muted-foreground">
                To log in again, run <code>studio login-url</code> on the
                computer running Studio and open the link it prints, or paste it
                below.
              </p>
            )}
          </div>
        ) : (
          <div className="space-y-2">
            <h1 className="font-heading text-lg font-semibold">
              Connect to Studio
            </h1>
            <p className="text-sm text-muted-foreground">
              Open the launch link printed by Studio, or run{" "}
              <code>studio login-url</code> on the host to get a fresh link. For
              the LAN UI, paste the full launch link here.
            </p>
          </div>
        )}

        {loading ? (
          <div
            className="flex items-center gap-2 text-sm text-muted-foreground"
            role="status"
          >
            <Spinner />
            Checking Studio login…
          </div>
        ) : (
          <form className="space-y-4" onSubmit={connect}>
            {inApp && (
              <div className="space-y-2">
                <Button type="button" className="w-full" onClick={loginAgain}>
                  Log in again
                </Button>
                <p className="text-sm text-muted-foreground">
                  The app asks Studio for a new login link.
                </p>
              </div>
            )}
            <Field>
              <FieldLabel htmlFor="studio-login">
                Launch link or token
              </FieldLabel>
              <Input
                id="studio-login"
                type="password"
                autoComplete="off"
                autoCapitalize="off"
                spellCheck={false}
                value={value}
                onChange={(event) => setValue(event.target.value)}
                aria-invalid={Boolean(error)}
                disabled={busy}
              />
              <FieldDescription>
                Launch links are one-use and expire after 10 minutes. Paste the
                full link or just its token.
              </FieldDescription>
              {error && <FieldError>{error}</FieldError>}
            </Field>
            <div className="flex items-center justify-between gap-2">
              <Button type="submit" disabled={!value.trim() || busy}>
                {busy && <Spinner />}
                Connect
              </Button>
              <Button
                type="button"
                variant="ghost"
                disabled={busy}
                onClick={retryStatus}
              >
                Retry status
              </Button>
            </div>
          </form>
        )}
      </section>
    </main>
  )
}
