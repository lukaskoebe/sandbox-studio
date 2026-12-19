import { useEffect, useState, type FormEvent, type ReactNode } from "react"
import { FingerprintIcon } from "@phosphor-icons/react"
import { Button } from "@/components/ui/button"
import {
  Field,
  FieldDescription,
  FieldError,
  FieldLabel,
} from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Spinner } from "@/components/ui/spinner"
import { forgetLogin, readAuthStatus } from "@/lib/auth"
import { contactBeforeUpdate, forgetCopies } from "@/lib/offline/copies"
import { passkeysAvailable, runPasskey } from "@/lib/passkey"
import { holdAuthGate, useRemote } from "@/lib/remote"
import { dated } from "@/lib/time"

/** What /api/pair/info says before a device is paired. */
type PairInfo = {
  url: string
  words: string[]
  fingerprint: string
  paired: boolean
  /** The name this page was opened by has the owner's own certificate: no Studio CA needed. */
  trusted?: boolean
}

/** A pairing endpoint's refusal, with its HTTP status when Studio answered. */
class PairError extends Error {
  constructor(
    message: string,
    readonly status?: number
  ) {
    super(message)
  }
}

/** A pairing endpoint's answer: the JSON, or the problem's detail as the error. */
async function pairFetch<T>(path: string, body?: unknown): Promise<T> {
  let response: Response
  try {
    response = await fetch(path, {
      method: body === undefined ? "GET" : "POST",
      credentials: "same-origin",
      headers: {
        Accept: "application/json",
        ...(body === undefined ? {} : { "Content-Type": "application/json" }),
      },
      body: body === undefined ? undefined : JSON.stringify(body),
    })
  } catch {
    throw new Error(
      "Could not reach Studio. Check that this phone is on your home network or VPN."
    )
  }
  if (response.status === 429)
    throw new PairError(
      "Too many tries. Wait a few minutes, then try again.",
      429
    )
  if (!response.ok) {
    let detail = ""
    try {
      const p = (await response.json()) as { detail?: string; title?: string }
      detail = p.detail ?? p.title ?? ""
    } catch {
      // not JSON
    }
    throw new PairError(
      detail || `Studio answered HTTP ${response.status}.`,
      response.status
    )
  }
  return (await response.json()) as T
}

/** How often a claimed phone asks whether the host answered, and the longest wait. */
const pollEvery = 3000
const pollAtMost = 30000

/** The secret QR 2 carries after the #, read once and taken out of the address. */
function takeSecret(): string {
  const secret = window.location.hash.slice(1)
  if (!secret) return ""
  window.history.replaceState(
    window.history.state,
    "",
    window.location.pathname + window.location.search
  )
  return /^[a-z2-7]{16,64}$/i.test(secret) ? secret : ""
}

/** A name for this phone from its user agent, which the owner can change. */
function suggestedName(): string {
  const ua = navigator.userAgent
  if (/iPhone/.test(ua)) return "iPhone"
  if (/iPad/.test(ua)) return "iPad"
  if (/Android/.test(ua))
    return /Mobile/.test(ua) ? "Android phone" : "Android tablet"
  if (/Mac OS X/.test(ua)) return "Mac"
  if (/Windows/.test(ua)) return "Windows PC"
  return "My device"
}

function Screen({ title, children }: { title: string; children: ReactNode }) {
  return (
    <main className="flex min-h-svh items-start justify-center bg-background p-4 text-foreground sm:items-center sm:p-6">
      <section className="w-full max-w-sm space-y-5 rounded-lg border bg-card p-5 shadow-sm">
        <h1 className="font-heading text-lg font-semibold">{title}</h1>
        {children}
      </section>
    </main>
  )
}

/** What a device shows while Studio doesn't answer and it has no copies to show. */
export function AwayPage({
  checking,
  onRetry,
}: {
  checking: boolean
  onRetry: () => void
}) {
  const before = contactBeforeUpdate()
  return (
    <Screen title="Can't reach Studio">
      {before !== undefined && (
        <p className="text-sm">
          Last reached: {dated(before)}. Studio was updated, and this device has
          kept nothing from the new version yet. Drafts are still here.
        </p>
      )}
      <p className="text-sm text-muted-foreground">
        Check that this device is on your home network or VPN, and that the
        computer running Studio is on. This page goes on by itself once Studio
        answers.
      </p>
      <Button className="w-full" disabled={checking} onClick={onRetry}>
        {checking && <Spinner />}
        Try again
      </Button>
    </Screen>
  )
}

function Words({ words, label }: { words: string[]; label: string }) {
  return (
    <p
      aria-label={label}
      className="rounded-md border bg-muted/40 px-3 py-2 text-center font-mono text-base"
    >
      {words.join(" ")}
    </p>
  )
}

function usePairInfo() {
  const [info, setInfo] = useState<PairInfo>()
  const [error, setError] = useState<string>()
  useEffect(() => {
    pairFetch<PairInfo>("/api/pair/info").then(setInfo, (e: Error) =>
      setError(e.message)
    )
  }, [])
  return { info, error }
}

/**
 * What a phone that isn't paired sees on the remote listener: the certificate page at /ca,
 * the sign-in page when its pairing expired and it has a passkey, else the pairing page.
 * `expired` says the device was signed out or revoked while the page was open.
 */
export function RemoteGate({ expired }: { expired?: boolean }) {
  const { signIn } = useRemote()
  const [asked, setAsked] = useState(!expired)
  // A page that was open when the pairing ran out asks again: it may sign in with a passkey.
  useEffect(() => {
    if (asked) return
    readAuthStatus()
      .catch(() => {})
      .finally(() => setAsked(true))
  }, [asked])
  if (window.location.pathname === "/ca") return <CertificatePage />
  if (!asked)
    return (
      <Screen title="Checking this device">
        <Spinner />
      </Screen>
    )
  if (signIn) return <SignInPage />
  return <PairPage expired={expired} />
}

/** Signs a device in again with its passkey, after its pairing expired. */
export function SignInPage() {
  const { device } = useRemote()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  async function signIn() {
    setBusy(true)
    setError(undefined)
    try {
      await runPasskey("sign-in")
      window.location.reload()
    } catch (e) {
      setBusy(false)
      setError((e as Error).message)
    }
  }
  async function pairAgain() {
    setBusy(true)
    // Ends the old pairing, so the page shows pairing afresh.
    forgetLogin()
    await forgetCopies()
    await fetch("/api/auth/logout", {
      method: "POST",
      credentials: "same-origin",
    }).catch(() => {})
    window.location.replace("/pair")
  }
  return (
    <Screen title="Sign in again">
      <p className="text-sm text-muted-foreground">
        {device?.name ? `${device.name} wasn't` : "This device wasn't"} used for
        a while, so Studio signed it out. Its passkey signs it in again.
      </p>
      {error && (
        <p role="alert" className="text-sm text-destructive">
          {error}
        </p>
      )}
      <Button className="w-full" disabled={busy} onClick={() => void signIn()}>
        {busy ? <Spinner /> : <FingerprintIcon />}
        Sign in with passkey
      </Button>
      <p className="text-xs text-muted-foreground">
        No passkey on this phone any more?{" "}
        <button
          type="button"
          className="underline underline-offset-4"
          disabled={busy}
          onClick={() => void pairAgain()}
        >
          Pair it again
        </button>{" "}
        from the computer running Studio instead.
      </p>
    </Screen>
  )
}

/**
 * After the host allowed the pairing: the offer of a passkey, which lets the phone make
 * step-up changes and sign in again, or why it can't have one when it opened Studio by its
 * address.
 */
function PairedPage() {
  const { passkeyName, url } = useRemote()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const home = () => window.location.replace("/")
  async function add() {
    setBusy(true)
    setError(undefined)
    try {
      await runPasskey("register")
      home()
    } catch (e) {
      setBusy(false)
      setError((e as Error).message)
    }
  }
  if (!passkeyName)
    return (
      <Screen title="Paired">
        <p className="text-sm text-muted-foreground">
          This phone opened Studio by its address, and a passkey belongs to a
          name, so it can follow, chat and approve but not push or change
          settings.
          {url
            ? ` To add a passkey, open ${url} and pair there.`
            : " To add a passkey, open Studio by its name and pair there."}
        </p>
        <Button className="w-full" onClick={home}>
          Open Studio
        </Button>
      </Screen>
    )
  return (
    <Screen title="Paired. Add a passkey?">
      <p className="text-sm text-muted-foreground">
        With a passkey, this phone can also push, change settings and allow
        bigger requests after a quick check, and sign in again when its pairing
        runs out. It is saved for {passkeyName} only.
      </p>
      <p className="text-xs/relaxed text-muted-foreground">
        Your phone keeps it in its password manager. iCloud Keychain and Google
        Password Manager sync it to your other devices; a passkey that syncs
        still works only with this phone&apos;s pairing.
      </p>
      {error && (
        <p role="alert" className="text-sm text-destructive">
          {error}
        </p>
      )}
      <div className="grid gap-2">
        <Button
          disabled={busy || !passkeysAvailable()}
          onClick={() => void add()}
        >
          {busy ? <Spinner /> : <FingerprintIcon />}
          Add a passkey
        </Button>
        <Button variant="outline" disabled={busy} onClick={home}>
          Not now
        </Button>
      </div>
      <p className="text-xs text-muted-foreground">
        You can add one later in Settings → Remote access, within 10 minutes, or
        after the host allows it.
      </p>
    </Screen>
  )
}

/** /ca: the CA's words, its downloads and how each platform trusts it. */
export function CertificatePage() {
  const { info, error } = usePairInfo()
  const ua = navigator.userAgent
  const apple = /iPhone|iPad|Macintosh/.test(ua)
  const android = /Android/.test(ua)
  const steps: { id: string; title: string; body: ReactNode }[] = [
    {
      id: "ios",
      title: "iPhone and iPad",
      body: (
        <ol className="list-decimal space-y-1 pl-4">
          <li>Tap Download the profile, then Allow.</li>
          <li>
            Open Settings → Profile Downloaded → Install. Check that the
            profile&apos;s description shows the same words.
          </li>
          <li>
            Turn on full trust for Sandbox Studio under Settings → General →
            About → Certificate Trust Settings.
          </li>
        </ol>
      ),
    },
    {
      id: "android",
      title: "Android",
      body: (
        <ol className="list-decimal space-y-1 pl-4">
          <li>Tap Download the certificate.</li>
          <li>
            Open Settings → Security → Encryption &amp; credentials → Install a
            certificate → CA certificate, and pick the file. The menus differ a
            little between makers; search Settings for &quot;CA
            certificate&quot;.
          </li>
          <li>Chrome trusts it then; reload this page.</li>
        </ol>
      ),
    },
    {
      id: "firefox",
      title: "Firefox",
      body: (
        <p>
          Firefox keeps its own list. On Android, tap the Firefox logo in
          Settings → About Firefox five times, then turn on Settings → Secret
          Settings → Use third party CA certificates. On a computer, import the
          certificate under Settings → Privacy &amp; Security → View
          Certificates → Authorities.
        </p>
      ),
    },
  ]
  // This phone's own steps first.
  steps.sort(
    (a, b) =>
      Number((b.id === "ios" && apple) || (b.id === "android" && android)) -
      Number((a.id === "ios" && apple) || (a.id === "android" && android))
  )
  return (
    <Screen title="Trust Studio's certificate">
      {info?.trusted && (
        <p role="note" className="text-sm">
          This name has a certificate your browser already trusts, so this phone
          doesn&apos;t need Studio&apos;s here.{" "}
          <a href="/pair" className="underline underline-offset-4">
            Pair this phone
          </a>{" "}
          instead. Install Studio&apos;s only to open Studio by its other names.
        </p>
      )}
      <p className="text-sm text-muted-foreground">
        Your browser warned about this page&apos;s certificate. That&apos;s
        expected until this phone trusts Studio&apos;s own. Compare these words
        with the ones on the computer running Studio first:
      </p>
      {error ? (
        <p role="alert" className="text-sm text-destructive">
          {error}
        </p>
      ) : !info ? (
        <Spinner />
      ) : info.words.length === 0 ? (
        <p className="text-sm text-destructive">
          Studio has no certificate yet. Turn on remote access on the host.
        </p>
      ) : (
        <Words words={info.words} label="Certificate words" />
      )}
      <p className="text-sm">
        Different words mean another device is in the way: don&apos;t install
        anything, and check your network.
      </p>
      <div className="grid gap-2">
        <Button
          render={<a href="/ca.mobileconfig" />}
          variant={apple ? "default" : "outline"}
        >
          Download the profile (iPhone, iPad, Mac)
        </Button>
        <Button
          render={<a href="/ca.crt" />}
          variant={apple ? "outline" : "default"}
        >
          Download the certificate
        </Button>
      </div>
      <div className="grid gap-3 text-xs/relaxed">
        {steps.map((s) => (
          <div key={s.id} className="grid gap-1">
            <h2 className="font-medium">{s.title}</h2>
            {s.body}
          </div>
        ))}
      </div>
      <Button render={<a href="/pair" />} variant="outline" className="w-full">
        Next: pair this phone
      </Button>
    </Screen>
  )
}

type Claimed = { claim: string; words: string[]; expiresAt: string }

/** /pair: the code, or QR 2's secret, and this phone's name; then the match words. */
export function PairPage({ expired }: { expired?: boolean }) {
  const [secret] = useState(takeSecret)
  const [code, setCode] = useState("")
  const [name, setName] = useState(suggestedName)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const [claimed, setClaimed] = useState<Claimed>()
  const [closed, setClosed] = useState(false)
  const [paired, setPaired] = useState(false)
  const { info } = usePairInfo()

  // From the claim on, this page is in charge, so the passkey offer stays until the user
  // answers it (AuthGate would swap it for Studio once the cookie is set).
  useEffect(() => {
    if (!claimed) return
    holdAuthGate(true)
    return () => holdAuthGate(false)
  }, [claimed])

  // Once claimed, ask until the host answers: Allow sets the device cookie, then the offer of
  // a passkey, or Home where the browser has none. The host may take a while to compare the
  // words. Studio doesn't limit these asks, but on a 429 the page waits twice as long each
  // time, up to 30 s, rather than ask faster than it's let.
  useEffect(() => {
    if (!claimed) return
    let stop = false
    let delay = pollEvery
    const ask = async () => {
      try {
        const s = await pairFetch<{ state: string }>("/api/pair/status", {
          claim: claimed.claim,
        })
        if (stop) return
        delay = pollEvery
        setError(undefined)
        if (s.state === "allowed") {
          if (passkeysAvailable()) setPaired(true)
          else window.location.replace("/")
          return
        }
        if (s.state === "closed") {
          setClosed(true)
          return
        }
      } catch (e) {
        if (stop) return
        if (e instanceof PairError && e.status === 429)
          delay = Math.min(delay * 2, pollAtMost)
        else setError((e as Error).message)
      }
      timer = window.setTimeout(ask, delay)
    }
    let timer = window.setTimeout(ask, pollEvery / 2)
    return () => {
      stop = true
      window.clearTimeout(timer)
    }
  }, [claimed])

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    setError(undefined)
    setBusy(true)
    try {
      setClaimed(
        await pairFetch<Claimed>("/api/pair/claim", {
          ...(secret ? { secret } : { code }),
          name: name.trim(),
        })
      )
    } catch (e) {
      setError((e as Error).message)
    } finally {
      setBusy(false)
    }
  }

  if (paired) return <PairedPage />

  if (closed)
    return (
      <Screen title="Not paired">
        <p className="text-sm text-muted-foreground">
          The host denied it, or the pairing ran out. Start again with Add a
          device on the computer running Studio.
        </p>
        <Button onClick={() => window.location.replace("/pair")}>
          Start again
        </Button>
      </Screen>
    )

  if (claimed)
    return (
      <Screen title="Check the computer running Studio">
        <p className="text-sm text-muted-foreground">
          It asks whether this phone shows these words. Allow it there if they
          match.
        </p>
        <Words words={claimed.words} label="Match words" />
        <p
          className="flex items-center gap-2 text-sm text-muted-foreground"
          role="status"
        >
          <Spinner /> Waiting for the host…
        </p>
        {error && (
          <p role="alert" className="text-sm text-destructive">
            {error}
          </p>
        )}
      </Screen>
    )

  return (
    <Screen title="Pair this device">
      <p className="text-sm text-muted-foreground">
        {secret
          ? "Name this device, then confirm on the computer running Studio."
          : expired
            ? "This device's pairing ended: it was signed out, revoked or unused too long. Pair it again: open Settings → Remote access → Add a device on the computer running Studio."
            : "On the computer running Studio, open Settings → Remote access → Add a device, and type the code it shows."}
      </p>
      <form className="space-y-4" onSubmit={submit}>
        {!secret && (
          <Field data-invalid={!!error || undefined}>
            <FieldLabel htmlFor="pair-code">Code</FieldLabel>
            <Input
              id="pair-code"
              autoComplete="one-time-code"
              autoCapitalize="characters"
              spellCheck={false}
              placeholder="XXXX-XXXX"
              className="font-mono text-lg tracking-widest uppercase"
              value={code}
              onChange={(e) => setCode(e.target.value)}
              disabled={busy}
            />
          </Field>
        )}
        <Field>
          <FieldLabel htmlFor="pair-name">This device&apos;s name</FieldLabel>
          <Input
            id="pair-name"
            autoComplete="off"
            value={name}
            maxLength={64}
            onChange={(e) => setName(e.target.value)}
            disabled={busy}
          />
          <FieldDescription>
            The host lists it under this name.
          </FieldDescription>
        </Field>
        {error && <FieldError>{error}</FieldError>}
        <Button
          type="submit"
          className="w-full"
          disabled={busy || !name.trim() || (!secret && code.trim().length < 8)}
        >
          {busy && <Spinner />}
          Pair
        </Button>
      </form>
      {info && !info.trusted && (
        <p className="text-xs text-muted-foreground">
          First time?{" "}
          <a href="/ca" className="underline underline-offset-4">
            Trust Studio&apos;s certificate
          </a>{" "}
          before you pair, so the browser stops warning.
        </p>
      )}
    </Screen>
  )
}
