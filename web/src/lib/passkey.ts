import type { RemoteDevice } from "@/lib/remote"

/**
 * Passkeys of a paired device (docs/design/remote-access.md), through the browser's own
 * WebAuthn API. "register" adds one, "step-up" opens the 10-minute window for step-up
 * operations, and "sign-in" signs the device in again after its pairing expired. A device
 * with a passkey adds another right after a "register-check" with one it has.
 */
export type PasskeyUse = "register" | "register-check" | "step-up" | "sign-in"

/** Problem types Studio answers with, which the page acts on. */
export const problemTypes = {
  stepUp: "urn:sandbox-studio:step-up",
  noPasskey: "urn:sandbox-studio:no-passkey",
  signIn: "urn:sandbox-studio:sign-in",
  passkeyWindow: "urn:sandbox-studio:passkey-window",
  passkeyCheck: "urn:sandbox-studio:passkey-check",
  address: "urn:sandbox-studio:address",
} as const

/** A passkey check that failed, with Studio's problem type when Studio refused it. */
export class PasskeyError extends Error {
  constructor(
    message: string,
    readonly type?: string
  ) {
    super(message)
  }
}

/** Whether this browser has WebAuthn at all; a page opened over plain HTTP doesn't. */
export function passkeysAvailable(): boolean {
  return typeof window !== "undefined" && "PublicKeyCredential" in window
}

function toBase64url(buf: ArrayBuffer): string {
  let s = ""
  for (const b of new Uint8Array(buf)) s += String.fromCharCode(b)
  return btoa(s).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "")
}

function fromBase64url(s: string): ArrayBuffer {
  const b = atob(s.replace(/-/g, "+").replace(/_/g, "/"))
  const out = new Uint8Array(b.length)
  for (let i = 0; i < b.length; i++) out[i] = b.charCodeAt(i)
  return out.buffer
}

type Descriptor = { type: "public-key"; id: string; transports?: string[] }

function descriptors(list?: Descriptor[]): PublicKeyCredentialDescriptor[] {
  return (list ?? []).map((d) => ({
    type: d.type,
    id: fromBase64url(d.id),
    transports: d.transports as AuthenticatorTransport[] | undefined,
  }))
}

type CreationJSON = Omit<
  PublicKeyCredentialCreationOptions,
  "challenge" | "user" | "excludeCredentials"
> & {
  challenge: string
  user: { id: string; name: string; displayName: string }
  excludeCredentials?: Descriptor[]
}

type RequestJSON = Omit<
  PublicKeyCredentialRequestOptions,
  "challenge" | "allowCredentials"
> & { challenge: string; allowCredentials?: Descriptor[] }

async function post(path: string, body: unknown): Promise<unknown> {
  let response: Response
  try {
    response = await fetch(path, {
      method: "POST",
      credentials: "same-origin",
      headers: {
        Accept: "application/json",
        "Content-Type": "application/json",
      },
      body: JSON.stringify(body),
    })
  } catch {
    throw new PasskeyError(
      "Could not reach Studio. Check that this device is on your home network or VPN."
    )
  }
  if (response.status === 429)
    throw new PasskeyError(
      "Too many failed tries. Wait a few minutes, then try again."
    )
  if (!response.ok) {
    let p: { type?: string; title?: string; detail?: string } = {}
    try {
      p = (await response.json()) as typeof p
    } catch {
      // not JSON
    }
    throw new PasskeyError(
      p.detail ?? p.title ?? `Studio answered HTTP ${response.status}.`,
      p.type
    )
  }
  return response.json()
}

/** What the browser's own refusal means, in the page's words. */
function browserError(use: PasskeyUse, err: unknown): PasskeyError {
  const name = err instanceof DOMException ? err.name : ""
  if (name === "InvalidStateError" && use === "register")
    return new PasskeyError("This device has that passkey already.")
  if (name === "NotAllowedError")
    return new PasskeyError(
      "The passkey check was cancelled or timed out. Try again."
    )
  if (name === "SecurityError")
    return new PasskeyError(
      "The browser refused a passkey for this address. Open Studio by its name, with Studio's certificate trusted."
    )
  return new PasskeyError(
    err instanceof Error ? err.message : "The passkey check failed."
  )
}

/**
 * Runs a passkey ceremony with Studio: asks for its options, has the browser make or use the
 * passkey, and hands the answer back. It answers with the device as Studio now sees it.
 * Call it from a tap: Safari asks for a passkey only then.
 */
export async function runPasskey(use: PasskeyUse): Promise<RemoteDevice> {
  if (!passkeysAvailable())
    throw new PasskeyError("This browser can't use passkeys here.")
  const options = (await post("/api/auth/passkey/options", { use })) as {
    publicKey: CreationJSON | RequestJSON
  }
  let credential: Credential | null
  try {
    if (use === "register") {
      const o = options.publicKey as CreationJSON
      credential = await navigator.credentials.create({
        publicKey: {
          ...o,
          challenge: fromBase64url(o.challenge),
          user: { ...o.user, id: fromBase64url(o.user.id) },
          excludeCredentials: descriptors(o.excludeCredentials),
        },
      })
    } else {
      const o = options.publicKey as RequestJSON
      credential = await navigator.credentials.get({
        publicKey: {
          ...o,
          challenge: fromBase64url(o.challenge),
          allowCredentials: descriptors(o.allowCredentials),
        },
      })
    }
  } catch (err) {
    throw browserError(use, err)
  }
  if (!(credential instanceof PublicKeyCredential))
    throw new PasskeyError("The browser gave no passkey.")
  return (await post("/api/auth/passkey", {
    use,
    credential: credentialJSON(credential),
  })) as RemoteDevice
}

/** The browser's answer as JSON, the shape go-webauthn parses. */
function credentialJSON(c: PublicKeyCredential) {
  const common = {
    id: c.id,
    rawId: toBase64url(c.rawId),
    type: c.type,
    authenticatorAttachment: c.authenticatorAttachment ?? undefined,
    clientExtensionResults: c.getClientExtensionResults(),
  }
  const r = c.response
  if (r instanceof AuthenticatorAttestationResponse)
    return {
      ...common,
      response: {
        clientDataJSON: toBase64url(r.clientDataJSON),
        attestationObject: toBase64url(r.attestationObject),
        transports:
          typeof r.getTransports === "function" ? r.getTransports() : [],
      },
    }
  const a = r as AuthenticatorAssertionResponse
  return {
    ...common,
    response: {
      clientDataJSON: toBase64url(a.clientDataJSON),
      authenticatorData: toBase64url(a.authenticatorData),
      signature: toBase64url(a.signature),
      userHandle: a.userHandle ? toBase64url(a.userHandle) : undefined,
    },
  }
}
