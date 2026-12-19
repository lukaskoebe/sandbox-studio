package agentcall

import "github.com/lukaskoebe/sandbox-studio/internal/agentproto"

// NextTool sets the chat's next step (docs/teammates.md#on-its-own). Studio refuses it for a
// teammate the user didn't turn this on for; internal/nextstep serves it.
var NextTool = Tool{agentproto.MethodNextStep,
	"Set your next step in this chat, at the end of a turn's work: one thing worth doing next, such as \"Look at why the import is slow\". " +
		"Depending on what the user lets you do on your own, they see it as a proposal and start or decline it, or Studio starts it as a turn of " +
		"its own in this chat once this turn ends. The answer says which. One step waits per chat: a new one replaces it. Set one only for work that " +
		"follows from what the user asked for, and none when you are done. In a turn nobody started, what the user hasn't allowed yet is refused " +
		"at once and recorded for them: go on with what is allowed, or end the turn and say what you need.",
	obj([]string{"title"}, map[string]any{
		"title": str("The step in one line, as the user reads it on the card", "maxLength", 120),
		"brief": str("What to do and when it is done, in a few sentences: it comes back to you as the turn's message, after the title", "maxLength", 2000),
	})}

func init() {
	CLITools = append(CLITools, NextTool)
}
