package agentcall

import "github.com/lukaskoebe/sandbox-studio/internal/agentproto"

// RequestMCPTool asks the user to give the sandbox an MCP server Studio owns, such as Jira or
// GitHub; internal/mcp serves it (docs/mcp.md#asking-for-a-server). The user sets the server
// up, or gives an existing one, in Studio's UI: its key never passes through the agent.
var RequestMCPTool = Tool{agentproto.MethodRequestMCP,
	"Ask the user for an MCP server you don't have, such as Jira, GitHub, Linear or Sentry. Studio owns the user's MCP servers and keeps their keys; " +
		"never ask the user for a token or set a server up yourself. The user sees a card with your reason and gives this computer a server they have, " +
		"or sets one up in Studio. The call waits up to 30 seconds for the answer: connected, with the server's name, or declined, with the user's note. " +
		"Undecided by then, it answers \"awaiting approval\" with the approval ID; `studio wait <id>` waits for the answer, and you can go on meanwhile. " +
		"A server you are given reaches you once your agent restarts, as MCP servers are read at start.",
	obj([]string{"name", "reason"}, map[string]any{
		"name":   str("The service or server you need, such as jira or github", "maxLength", 100),
		"reason": str("One or two sentences for the user: what you need it for", "maxLength", 500),
	})}

func init() {
	Tools = append(Tools, RequestMCPTool)
	commandNames[agentproto.MethodRequestMCP] = struct {
		words string
		args  []string
	}{"mcp request", []string{"name"}}
}
