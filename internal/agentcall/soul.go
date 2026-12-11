package agentcall

import "github.com/lukaskoebe/sandbox-studio/internal/agentproto"

// SoulProposeTool proposes a new soul for the agent's teammate, which the user reviews before
// Studio saves it; internal/souls serves it (docs/teammates.md#soul-changes).
var SoulProposeTool = Tool{agentproto.MethodSoulPropose,
	"Propose a new soul for yourself: the whole new text of the soul in your instructions, which says how you work, and why. " +
		"It is for a lasting lesson about how to work with this user, such as a habit they keep correcting or a way of working they asked for " +
		"for good; not for task notes or facts about a project, which belong in memory. Nothing changes yet: the user sees the change as a diff " +
		"beside your reason, and saves it, edits it first, or declines it with a note. A new proposal replaces one still waiting; five an hour are the most. The call answers " +
		"at once with \"awaiting approval\" and the approval ID; `studio wait <id>` says what became of it later; don't wait for it: go on with your work.",
	obj([]string{"soul", "reason"}, map[string]any{
		"soul":   str("The whole new soul, in Markdown: carry over what still holds", "maxLength", 16384),
		"reason": str("One or two sentences for the user: what you learned and why it belongs in your soul", "maxLength", 500),
	})}

func init() {
	CLITools = append(CLITools, SoulProposeTool)
}
