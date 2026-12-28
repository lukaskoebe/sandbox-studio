import createFetchClient from "openapi-fetch"
import createClient from "openapi-react-query"
import type { components, paths } from "./schema.gen"
import {
  isOffline,
  OfflineError,
  studioAnswered,
  studioSilent,
} from "@/lib/offline/state"
import { onDevice } from "@/lib/remote"
import { askStepUp, isStepUpProblem } from "@/lib/step-up"

export const fetchClient = createFetchClient<paths>({
  baseUrl: window.location.origin,
})

// Includes direct fetchClient calls (such as the secret dialog), not only query hooks.
fetchClient.use({
  onResponse({ response }) {
    if (response.status === 401)
      window.dispatchEvent(new Event("studio-auth-expired"))
    // Studio restarted and waits for the OS keychain: the gate says so (auth-gate.tsx).
    if (response.headers.get("X-Studio-Waiting") === "keychain")
      window.dispatchEvent(new Event("studio-keychain-locked"))
    return response
  },
})

/** A read without an answer for this long has the page ask whether Studio is still there. */
const slowRead = 6000

// On a paired device, requests tell whether Studio answers (lib/offline/connection.ts). While it
// doesn't, none is sent, and none waits to be sent later: what a tap answered may have changed
// by the time Studio is back.
const slow = new WeakMap<Request, ReturnType<typeof setTimeout>>()
fetchClient.use({
  onRequest({ request }) {
    if (!onDevice()) return
    const read = request.method === "GET" || request.method === "HEAD"
    if (isOffline()) throw new OfflineError(!read)
    if (read) slow.set(request, setTimeout(studioSilent, slowRead))
  },
  onResponse({ request, response }) {
    clearTimeout(slow.get(request))
    if (onDevice()) studioAnswered()
    return response
  },
  onError({ request, error }) {
    clearTimeout(slow.get(request))
    // A read its page gave up on says nothing about Studio.
    const aborted = error instanceof Error && error.name === "AbortError"
    if (onDevice() && !aborted) studioSilent()
  },
})

// On a paired device, a change Studio refuses for want of a passkey check asks for one, then
// runs again (docs/design/remote-access.md). Reads that need one stay refused: a page that
// loads shouldn't ask for a passkey by itself.
const again = new WeakMap<Request, Request>()
fetchClient.use({
  onRequest({ request }) {
    if (onDevice() && request.method !== "GET" && request.method !== "HEAD")
      again.set(request, request.clone())
  },
  async onResponse({ request, response }) {
    const retry = again.get(request)
    again.delete(request)
    if (response.status !== 403 || !retry) return response
    const problem: unknown = await response
      .clone()
      .json()
      .catch(() => null)
    if (!isStepUpProblem(problem)) return response
    if (!(await askStepUp(problem))) return response
    return fetch(retry)
  },
})

/** Typed TanStack Query hooks for every API operation. */
export const $api = createClient(fetchClient)

export type Environment = components["schemas"]["Environment"]
export type Sandbox = components["schemas"]["View"]
export type SandboxStatus = Sandbox["status"]
export type Terminal = components["schemas"]["Terminal"]
export type PreviewPort = components["schemas"]["PreviewPort"]
export type SandboxUsage = components["schemas"]["ResourceUse"]
export type DiskUse = components["schemas"]["DiskUse"]
export type SandboxTools = components["schemas"]["SandboxTools"]
export type SandboxTool = components["schemas"]["SandboxTool"]
export type HarnessUpdates = components["schemas"]["HarnessUpdates"]
export type AgentComputer = components["schemas"]["AgentComputer"]
export type SandboxHarness = components["schemas"]["SandboxHarness"]
export type Approval = components["schemas"]["ApprovalView"]
export type GitDetail = components["schemas"]["GitDetail"]
export type Forge = components["schemas"]["Forge"]
export type AgentStatus = components["schemas"]["AgentStatus"]
export type Signing = components["schemas"]["Signing"]
export type Rule = components["schemas"]["Rule"]
export type Grant = components["schemas"]["Grant"]
export type PrivateHost = components["schemas"]["PrivateHost"]
export type Connection = components["schemas"]["Conn"]
export type Secret = components["schemas"]["Secret"]
export type BuildJobSummary = components["schemas"]["BuildJobSummary"]
export type BuildJob = components["schemas"]["BuildJobView"]
export type BuildJobLog = components["schemas"]["BuildJobLog"]
export type Template = components["schemas"]["TemplateView"]
export type TemplateSource = components["schemas"]["TemplateSourceView"]
export type BuildJobStatus = BuildJobSummary["status"]
export type Provider = components["schemas"]["ProviderView"]
export type Login = components["schemas"]["LoginView"]
export type ProviderKind = Provider["kind"]
export type Teammate = components["schemas"]["Teammate"]
export type ImportedEnvironment = components["schemas"]["ImportedEnvironment"]
export type Setup = components["schemas"]["Setup"]
export type Onboarding = components["schemas"]["Onboarding"]
export type Harness = Teammate["harness"]

/** The message of an API problem response, or of any thrown error. */
export function errorMessage(err: unknown): string {
  if (err && typeof err === "object") {
    const e = err as {
      detail?: string
      title?: string
      message?: string
      errors?: { message?: string; location?: string }[]
    }
    const msg = e.detail ?? e.message ?? e.title ?? "Something went wrong"
    // A validation problem says which fields failed: an unexpected property usually means
    // the page is newer than the Studio server it talks to.
    const fields = (e.errors ?? [])
      .filter((f) => f.message)
      .map((f) => (f.location ? `${f.location}: ${f.message}` : f.message))
    if (fields.length === 0) return msg
    const stale = (e.errors ?? []).some(
      (f) => f.message === "unexpected property"
    )
    return `${msg} (${fields.join("; ")})${stale ? ". Is Studio older than this page? Restart it to update." : ""}`
  }
  return String(err)
}

/**
 * The provider that needs a sign-in or its key before an agent can start, when a 409 names
 * one in its details (internal/api providerToFix).
 */
export function providerToFix(err: unknown): string | undefined {
  if (errorStatus(err) !== 409) return undefined
  const fields = (err as { errors?: { location?: string; value?: unknown }[] })
    .errors
  const v = fields?.find((f) => f.location === "provider")?.value
  return typeof v === "string" ? v : undefined
}

/** The HTTP status of an API problem response, if the error is one. */
export function errorStatus(err: unknown): number | undefined {
  return err && typeof err === "object"
    ? (err as { status?: number }).status
    : undefined
}

/** Whether a sandbox's guest agent is connected, so terminals and previews work. */
export function isReady(sb: Sandbox) {
  return sb.status === "running" && sb.agent !== undefined
}
export type DoctorReport = components["schemas"]["DoctorReport"]
export type HostCheck = components["schemas"]["HostCheck"]
export type AutostartStatus = components["schemas"]["AutostartStatus"]
export type UpdateState = components["schemas"]["UpdateState"]
export type UpdateMode = UpdateState["mode"]
export type InstallProgress = components["schemas"]["InstallProgress"]
