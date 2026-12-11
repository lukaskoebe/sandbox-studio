package agentproto

// The `studio suggest` calls (docs/agent-cli.md#suggested-changes): a change to Studio's
// settings an agent suggests, which the user applies or declines on a card marked Proposed.
// The agent doesn't wait on it. They are no MCP tools: only the command makes them.
const (
	MethodSuggestRuleAdd    = "suggest_rule_add"
	MethodSuggestRuleChange = "suggest_rule_change"
	MethodSuggestRuleDelete = "suggest_rule_delete"
	MethodSuggestToolPolicy = "suggest_tool_policy"
	// MethodSuggestToolNote suggests the user's note on an MCP tool.
	MethodSuggestToolNote = "suggest_tool_note"
	// MethodSuggestWithdraw takes back a suggestion of the agent's own that still waits.
	MethodSuggestWithdraw = "suggest_withdraw"
)
