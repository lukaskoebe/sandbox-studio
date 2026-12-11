package agentcall

import "github.com/lukaskoebe/sandbox-studio/internal/agentproto"

// `studio suggest` (docs/agent-cli.md#suggested-changes): a change to Studio's settings the
// agent suggests, such as a network rule for this computer. The user sees it on a card marked
// Proposed, beside the agent's reason, and applies or declines it; the agent doesn't wait.
// internal/suggest serves the calls.

const suggestReason = "One or two sentences for the user: why, in your words"

var suggestScope = map[string]any{"type": "string", "enum": []string{"computer", "teammate"},
	"description": "Whom the rule is for: this computer (the default), or every computer of your teammate"}

// The suggestion tools, which only `studio suggest` and `studio call` make.
var (
	SuggestRuleAddCall = Tool{agentproto.MethodSuggestRuleAdd,
		"Suggest a network rule that allows or denies a host for this computer, or for every computer of your teammate. " +
			"The user applies or declines it; you don't wait.",
		obj([]string{"host", "reason"}, map[string]any{
			"host":   str("example.com, *.example.com (includes example.com), an IP address, or a range of addresses such as 198.18.0.0/24", "maxLength", 253),
			"ports":  str("Ports, such as 443, 80,443 or 8000-8100; omitted: any port", "maxLength", 64),
			"action": map[string]any{"type": "string", "enum": []string{"allow", "deny"}, "description": "allow (the default) or deny"},
			"method": str("Only requests with this method, such as GET; omitted: any", "maxLength", 16),
			"path":   str("Only request paths with this prefix, ending in *, such as /repos/*; omitted: any", "maxLength", 512),
			"for":    suggestScope,
			"note":   str("The rule's note, which the Rules page shows", "maxLength", 500),
			"reason": str(suggestReason, "maxLength", 500),
		})}
	SuggestRuleChangeCall = Tool{agentproto.MethodSuggestRuleChange,
		"Suggest a change to a network rule for this computer or your teammate: its ports, action, method, path or note. " +
			"The user applies or declines it; you don't wait.",
		obj([]string{"host", "reason"}, map[string]any{
			"host":   str("The rule's host, as written", "maxLength", 253),
			"for":    suggestScope,
			"id":     str("The rule's ID, when several rules have the host", "maxLength", 64),
			"ports":  str("New ports, such as 443, 80,443 or 8000-8100; any for any port; omitted: as they are", "maxLength", 64),
			"action": map[string]any{"type": "string", "enum": []string{"allow", "deny"}, "description": "The new action; omitted: as it is"},
			"method": str("The new method, such as GET; any for any; omitted: as it is", "maxLength", 16),
			"path":   str("The new path prefix, ending in *; any for any; omitted: as it is", "maxLength", 512),
			"note":   str("The rule's new note; omitted: as it is", "maxLength", 500),
			"reason": str(suggestReason, "maxLength", 500),
		})}
	SuggestRuleDeleteCall = Tool{agentproto.MethodSuggestRuleDelete,
		"Suggest deleting a network rule for this computer or your teammate. The user applies or declines it; you don't wait.",
		obj([]string{"host", "reason"}, map[string]any{
			"host":   str("The rule's host, as written", "maxLength", 253),
			"for":    suggestScope,
			"id":     str("The rule's ID, when several rules have the host", "maxLength", 64),
			"reason": str(suggestReason, "maxLength", 500),
		})}
	SuggestToolPolicyCall = Tool{agentproto.MethodSuggestToolPolicy,
		"Suggest a policy for a tool of an MCP server this computer has: allow (its calls go through) or review (each call waits for the user). " +
			"The user applies or declines it; you don't wait.",
		obj([]string{"server", "tool", "policy", "reason"}, map[string]any{
			"server": str("The server's name, as studio mcp lists it", "maxLength", 64),
			"tool":   str("The tool's name", "maxLength", 128),
			"policy": map[string]any{"type": "string", "enum": []string{"allow", "review"}, "description": "allow or review"},
			"reason": str(suggestReason, "maxLength", 500),
		})}
	SuggestToolNoteCall = Tool{agentproto.MethodSuggestToolNote,
		"Suggest a note for a tool of an MCP server this computer has, such as always create tickets in English: once the user applies it, " +
			"Studio adds it to the tool's description for every agent that lists the server's tools. The user applies, edits or declines it; you don't wait.",
		obj([]string{"server", "tool", "note", "reason"}, map[string]any{
			"server": str("The server's name, as studio mcp lists it", "maxLength", 64),
			"tool":   str("The tool's name", "maxLength", 128),
			"note":   str("The note, plain text on one line: what every agent should know when it calls the tool", "maxLength", 300),
			"reason": str(suggestReason, "maxLength", 500),
		})}
	SuggestWithdrawCall = Tool{agentproto.MethodSuggestWithdraw,
		"Take back a suggestion of yours that still waits for the user, for example once you found it isn't needed. " +
			"Its card closes, marked as withdrawn by you; nothing changes in Studio's settings.",
		obj([]string{"approval"}, map[string]any{
			"approval": str("The suggestion's approval ID, as the suggest command returned it", "maxLength", 64),
		})}
)

// SuggestTools are `studio suggest`'s commands. They stay out of Tools, so MCP doesn't list them.
var SuggestTools = []Tool{SuggestRuleAddCall, SuggestRuleChangeCall, SuggestRuleDeleteCall, SuggestToolPolicyCall, SuggestToolNoteCall, SuggestWithdrawCall}

const suggestHelp = `studio suggest: suggest a change to Studio's settings. The user sees it on a card marked
Proposed, with your reason in your words, and applies or declines it; nothing changes until they
apply it. You don't wait: go on with your work. A declined suggestion's note comes to the chat
you suggested it in, and ` + "`studio wait <approval>`" + ` says what became of it. A new suggestion for the
same rule or tool replaces the one still waiting, and withdraw takes one back that is no
longer needed.

  studio suggest rule-add <host> --reason R [--ports 443] [--action allow|deny] [--for computer|teammate]
  studio suggest rule-change <host> --reason R [--ports P] [--action A] [--method M] [--path P] [--note N]
  studio suggest rule-delete <host> --reason R [--for computer|teammate]
  studio suggest tool-policy <server> <tool> --policy allow|review --reason R
  studio suggest tool-note <server> <tool> "<note>" --reason R
  studio suggest withdraw <approval>

A tool's note, such as "always create tickets in English", is added to the tool's description
for every agent once the user applies it; you never write one yourself.

Rules are for this computer (--for computer, the default) or every computer of your teammate
(--for teammate); studio info lists the rules that apply here. Proxy rules, secrets, security
levels and the like are the user's alone. To point the user at the place, link it:
[the rules for example.com](studio:network/rule?host=example.com).`

func init() {
	groupHelp["suggest"] = suggestHelp
}
