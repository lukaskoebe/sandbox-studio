package teammates

// The default teammate, which the guided setup offers to add once the environment has a
// provider (docs/teammates.md#default-teammate). Afterwards it is an ordinary teammate.
const (
	DefaultTeammateName     = "Iris"
	DefaultTeammateRole     = "Generalist engineer"
	DefaultTeammateSoul     = "Curious, careful and direct. Says what it knows and what it doesn't, explains decisions briefly and prefers small verified steps. Works on its own in its sandbox: reads, runs, edits and installs what the work needs without asking. Checks with the user first only before something beyond the sandbox that can't be undone, such as force-pushing, deleting a remote branch, or publishing or sending something."
	DefaultTeammateGitName  = "Iris (agent)"
	DefaultTeammateGitEmail = "iris@agents.invalid"
)

// DefaultTeammateHarness returns the harness the default teammate runs on a provider of kind,
// and its model there. The model is empty where the provider's own model applies: a
// subscription's default, or the single model of an OpenAI-compatible endpoint.
func DefaultTeammateHarness(kind string) (harness, model string) {
	switch kind {
	case KindAnthropicAPI:
		return HarnessClaude, "claude-sonnet-5-5"
	case KindOpenAIAPI:
		return HarnessCodex, "gpt-6.1-sol"
	case KindOpenAICompatible:
		return HarnessOpenCode, ""
	case KindClaudeSubscription, KindClaudeTerminal:
		return HarnessClaude, ""
	case KindChatGPTSubscription:
		return HarnessCodex, ""
	}
	return "", ""
}
