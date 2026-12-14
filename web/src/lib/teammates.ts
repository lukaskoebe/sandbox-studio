import type { Harness, ProviderKind, Teammate } from "@/lib/api/client"

/**
 * Provider kinds in the order the provider dialog offers them. A Claude subscription signs in
 * inside the computer (claude_terminal); the host-held kind it replaces is no longer offered.
 */
export const providerKinds: ProviderKind[] = [
  "claude_terminal",
  "anthropic_api",
  "openai_api",
  "openai_compatible",
  "chatgpt_subscription",
]

export const kindLabels: Record<ProviderKind, string> = {
  anthropic_api: "Anthropic API key",
  openai_api: "OpenAI API key",
  openai_compatible: "OpenAI-compatible endpoint",
  claude_subscription: "Claude subscription (held by Studio)",
  chatgpt_subscription: "ChatGPT subscription",
  claude_terminal: "Claude subscription",
}

export const harnessLabels: Record<Harness, string> = {
  opencode: "OpenCode",
  claude: "Claude Code",
  codex: "Codex",
}

/** The scopes a teammate's approval cards can start with, narrowest first as the cards list them. */
export const approvalScopes: Teammate["approvalScope"][] = [
  "sandbox",
  "teammate",
  "environment",
]

/**
 * Whether a teammate on a provider of kind is terminal only: its Claude Code signs in inside its
 * computer, and Studio starts no chats, check-ins or scheduled runs for it.
 */
export function isTerminalOnly(kind: ProviderKind | undefined) {
  return kind === "claude_terminal"
}

/** Whether a kind is a subscription that Studio signs in, rather than an API key. */
export function isSubscription(kind: ProviderKind) {
  return kind === "claude_subscription" || kind === "chatgpt_subscription"
}
