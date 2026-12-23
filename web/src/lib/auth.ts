import { takeConnected } from "./connected"
import { takeStatus } from "./offline/copies"
import { remoteStateOf, setRemoteState } from "./remote"

export type AuthBootstrapResult = {
  authenticated: boolean
  /** Why this browser's login ended; none when it never had one. */
  ended?: LoginEnded
  error?: string
  /** Studio didn't answer, as while it restarts. */
  unreachable?: boolean
  /** Studio waits for the OS keychain to unlock. */
  keychain?: KeychainWait
}

/** Studio didn't answer, or answered that it can't serve yet. */
export class UnreachableError extends Error {}

/** How Studio waits for the OS keychain that holds its secrets' key (cmd/studio/keychain.go). */
export type KeychainWait = {
  waiting: "keychain"
  message: string
  /** The last read of the key. */
  error?: string
  since: string
  /** Seconds before Retry reads the key again. */
  retryIn: number
}

/** Studio runs, but waits for the OS keychain to unlock before it starts. */
export class KeychainLockedError extends UnreachableError {
  constructor(readonly wait: KeychainWait) {
    super(wait.message)
  }
}

/** The wait a response carries while Studio waits for the keychain, else null. */
async function keychainWait(response: Response): Promise<KeychainWait | null> {
  if (response.headers.get("X-Studio-Waiting") !== "keychain") return null
  try {
    return (await response.json()) as KeychainWait
  } catch {
    return null
  }
}

/**
 * Asks Studio to read the key from the keychain again, which may show the keychain's password
 * prompt on the desktop. Null once Studio no longer waits.
 */
export async function retryKeychain(): Promise<KeychainWait | null> {
  let response: Response
  try {
    response = await fetch("/api/keychain/retry", {
      method: "POST",
      credentials: "same-origin",
      headers: { Accept: "application/json" },
    })
  } catch {
    throw new UnreachableError(
      "Could not reach Studio. This page connects by itself once Studio runs again."
    )
  }
  return keychainWait(response)
}

/** Read the launch token and remove its fragment before any route can load. */
function consumeLaunchToken(): string | null {
  const fragment = window.location.hash.slice(1)
  const params = new URLSearchParams(fragment)
  if (!params.has("studio-login")) return null

  const token = params.get("studio-login")
  window.history.replaceState(
    window.history.state,
    "",
    `${window.location.pathname}${window.location.search}`
  )
  return token
}

export function bootstrapAuth(): Promise<AuthBootstrapResult> {
  let token = consumeLaunchToken()

  return (async () => {
    let exchangeError: string | undefined
    try {
      if (token) await exchangeToken(token)
    } catch (error) {
      exchangeError = authErrorMessage(error)
    } finally {
      token = null
    }

    try {
      return { ...(await readLoginState()), error: exchangeError }
    } catch (error) {
      return {
        authenticated: false,
        error: authErrorMessage(error),
        unreachable: error instanceof UnreachableError,
        keychain: error instanceof KeychainLockedError ? error.wait : undefined,
      }
    }
  })()
}

export async function exchangeToken(token: string): Promise<void> {
  let response: Response
  try {
    response = await fetch("/api/auth/exchange", {
      method: "POST",
      credentials: "same-origin",
      headers: {
        "Content-Type": "application/json",
        Accept: "application/json",
      },
      body: JSON.stringify({ token }),
    })
  } catch {
    throw new Error(
      "Could not reach Studio. Check the connection and try again."
    )
  }

  if (response.status === 401) {
    throw new Error(
      "That launch link or token is invalid or expired. Run `studio login-url` on the host to get a fresh link."
    )
  }
  if (!response.ok) {
    throw new Error(
      `Studio could not accept the login link (HTTP ${response.status}). Check the connection and try again.`
    )
  }
}

/**
 * Why this browser's login ended, when it had one: Studio's update ended the logins from
 * before it, the login ran out after 30 days, or it was signed out (internal/webauth
 * endedReason). "gone" is a browser that logged in here before and now sends no login at all,
 * as once the browser drops a login that ran out, or on a paired device whose pairing ended.
 */
export type LoginEnded = "update" | "expired" | "signed-out" | "gone"

export type LoginState = { authenticated: boolean; ended?: LoginEnded }

// Set once this browser has logged in, so that its login page later says the login ended
// rather than greet it as new. Per origin: the host's and the remote listener's are apart.
const loggedInKey = "studio-logged-in"

/** The same for this page: the answer that ends a device's pairing clears its storage too. */
let loggedIn = false

function rememberLogin(on: boolean) {
  loggedIn = on
  try {
    if (on) window.localStorage.setItem(loggedInKey, "1")
    else window.localStorage.removeItem(loggedInKey)
  } catch {
    // Storage may be off, as in some private windows; the server's answer still counts.
  }
}

function hadLogin() {
  if (loggedIn) return true
  try {
    return window.localStorage.getItem(loggedInKey) === "1"
  } catch {
    return false
  }
}

/** Forgets that this browser had logged in, after it chose to sign out. */
export function forgetLogin() {
  rememberLogin(false)
}

const endedReasons: readonly string[] = ["update", "expired", "signed-out"]

export async function readAuthStatus(signal?: AbortSignal): Promise<boolean> {
  return (await readLoginState(signal)).authenticated
}

/**
 * Whether this browser is logged in to Studio, and if not, why its login ended. Without an answer
 * before signal aborts, Studio counts as unreachable.
 */
export async function readLoginState(
  signal?: AbortSignal
): Promise<LoginState> {
  // Asked first: the answer may clear the browser's storage.
  const had = hadLogin()
  let response: Response
  try {
    response = await fetch("/api/auth/status", {
      credentials: "same-origin",
      signal,
      headers: { Accept: "application/json" },
    })
  } catch {
    throw new UnreachableError(
      "Could not reach Studio. This page connects by itself once Studio runs again."
    )
  }

  const wait = await keychainWait(response)
  if (wait) throw new KeychainLockedError(wait)
  if (!response.ok) {
    throw new UnreachableError(
      `Studio could not check the login state (HTTP ${response.status}). Retry when the connection is available.`
    )
  }

  let result: unknown
  try {
    result = await response.json()
  } catch {
    throw new Error(
      "Studio returned an unreadable login status. Retry the connection."
    )
  }

  if (
    !result ||
    typeof result !== "object" ||
    typeof (result as { authenticated?: unknown }).authenticated !== "boolean"
  ) {
    throw new Error(
      "Studio returned an unreadable login status. Retry the connection."
    )
  }

  // A paired phone on the remote listener, or the host itself (lib/remote.ts).
  const remote = remoteStateOf(result)
  setRemoteState(remote)
  takeConnected(result)
  // What a device keeps to read offline lasts as long as this answer says.
  takeStatus(result, remote)
  const { authenticated, ended, signIn } = result as {
    authenticated: boolean
    ended?: unknown
    signIn?: unknown
  }
  if (authenticated) {
    rememberLogin(true)
    return { authenticated }
  }
  if (typeof ended === "string" && endedReasons.includes(ended))
    return { authenticated, ended: ended as LoginEnded }
  // Kept for a reload of the page, past the storage the answer may have cleared.
  if (had) rememberLogin(true)
  // A device whose passkey signs it in again has its own page (remote-pair.tsx).
  return { authenticated, ended: had && !signIn ? "gone" : undefined }
}

export function tokenFromLoginInput(value: string): string {
  const input = value.trim()
  if (!input) throw new Error("Paste a Studio launch link or token to connect.")

  if (/^(https?:\/\/|\/)/i.test(input)) {
    let url: URL
    try {
      url = new URL(input, window.location.origin)
    } catch {
      throw new Error("That does not look like a valid Studio launch link.")
    }
    const token = new URLSearchParams(url.hash.slice(1)).get("studio-login")
    if (!token) {
      throw new Error("The launch link is missing its studio-login token.")
    }
    return token
  }

  const fragment = input.startsWith("#") ? input.slice(1) : input
  if (fragment.startsWith("studio-login=")) {
    const token = new URLSearchParams(fragment).get("studio-login")
    if (token) return token
  }
  return input
}

function authErrorMessage(error: unknown): string {
  return error instanceof Error
    ? error.message
    : "Studio could not complete authentication. Check the connection and try again."
}
