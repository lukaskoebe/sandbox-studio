package harness

import (
	"fmt"
	"strings"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// MCPServer is an MCP server Studio owns, as a computer it is assigned to reaches it
// (docs/mcp.md): a name, which is also the harness's name for it, and its URL under
// https://mcp.studio.internal/. Studio holds the server's credentials, so the entry has none.
type MCPServer struct {
	Name string
	URL  string
}

// MCPToolTimeout is how long a harness waits for one MCP tool call, in seconds: above the 30
// seconds Studio holds a call that waits for the user's review, and the 4 minutes it gives a
// call upstream.
const MCPToolTimeout = 300

// System config paths, of agentproto.SystemPaths.
const (
	claudeManagedSettings = "/etc/claude-code/managed-settings.json"
	codexSystemConfig     = "/etc/codex/config.toml"
	codexRequirements     = "/etc/codex/requirements.toml"
	openCodeSystemConfig  = "/etc/opencode/opencode.json"
)

const mcpFileNote = "Written by Sandbox Studio: the MCP servers Studio owns and assigns to this computer (docs/mcp.md). " +
	"Studio rewrites this file whenever they change."

// MCPSystemFiles renders the system-wide config that gives every harness the servers and
// keeps the agent from adding others: Claude Code's managed settings, Codex's system config
// and requirements, and OpenCode's managed config with its mcp.use policy. Studio's own
// `studio` server stays allowed in each. With no servers it renders nothing, and the guest
// removes the files Studio wrote before.
func MCPSystemFiles(servers []MCPServer) ([]agentproto.SystemFile, error) {
	if len(servers) == 0 {
		return nil, nil
	}
	claude, err := claudeMCPSettings(servers)
	if err != nil {
		return nil, err
	}
	opencode, err := openCodeMCPConfig(servers)
	if err != nil {
		return nil, err
	}
	config, requirements := codexMCPConfig(servers)
	return []agentproto.SystemFile{
		{Path: claudeManagedSettings, Content: claude},
		{Path: codexSystemConfig, Content: config},
		{Path: codexRequirements, Content: requirements},
		{Path: openCodeSystemConfig, Content: opencode},
	}, nil
}

// claudeMCPSettings is Claude Code's managed settings (spike S14): the servers as
// managedMcpServers, which need no allowlist entry, and an allowlist of Studio's own stdio
// servers by exact command, which reach Claude through --mcp-config, session/new and the
// subscription shim's plugin. Any other server is dropped, and allowManagedMcpServersOnly
// keeps the user's settings from widening the list. There is no serverUrl pattern: with one,
// an --mcp-config entry could take a managed server's name.
func claudeMCPSettings(servers []MCPServer) (string, error) {
	managed := map[string]any{}
	for _, s := range servers {
		managed[s.Name] = map[string]any{"type": "http", "url": s.URL}
	}
	return marshalJSON(map[string]any{
		"managedMcpServers": managed,
		"allowedMcpServers": []map[string]any{
			{"serverCommand": []string{AgentPath, "mcp"}},
			{"serverCommand": []string{AgentPath, "claude-permission"}},
		},
		"allowManagedMcpServersOnly": true,
		"env":                        map[string]string{"MCP_TOOL_TIMEOUT": fmt.Sprint(MCPToolTimeout * 1000)},
	})
}

// CodexDefaults is Codex's system config.toml for a computer without MCP servers. A Codex the user
// starts by hand in a computer whose teammate runs on something else has no config of Studio's, and
// Codex's own default gives its commands neither the network nor sockets: no git.studio.internal, no
// `studio`. The user's own config and flags rank above it.
func CodexDefaults() agentproto.SystemFile {
	return agentproto.SystemFile{Path: codexSystemConfig, Default: true,
		Content: "# Written by Sandbox Studio. The computer is the sandbox: Codex needs none of its own.\n" + codexFullAccess}
}

// codexMCPConfig is Codex's system config.toml, which ranks below the user's field by field,
// and its requirements.toml, an allowlist that pins each server's identity so the user layer
// can't add a server or point a name elsewhere: the URL for Studio's servers, the command and
// its exact arguments for `studio` (spike S14). A typo in requirements.toml stops Codex.
func codexMCPConfig(servers []MCPServer) (config, requirements string) {
	var c, r strings.Builder
	c.WriteString("# " + mcpFileNote + "\n" + codexFullAccess)
	r.WriteString("# " + mcpFileNote + "\n")
	fmt.Fprintf(&r, "\n[mcp_servers.%s.identity.command]\nexecutable = %s\nargs = [{ match = \"exact\", value = \"mcp\" }]\n",
		mcpServerName, tomlString(AgentPath))
	for _, s := range servers {
		fmt.Fprintf(&c, "\n[mcp_servers.%s]\nurl = %s\nstartup_timeout_sec = 30\ntool_timeout_sec = %d\n", s.Name, tomlString(s.URL), MCPToolTimeout)
		// Studio's card is the review: under approval_policy = "never" Codex asks nothing anyway.
		c.WriteString("default_tools_approval_mode = \"approve\"\n")
		fmt.Fprintf(&r, "\n[mcp_servers.%s.identity]\nurl = %s\n", s.Name, tomlString(s.URL))
	}
	return c.String(), r.String()
}

// openCodeMCPConfig is OpenCode's managed config, its highest layer: the servers, with
// OpenCode's own OAuth off, and policies that deny mcp.use for every server but Studio's.
// Project and user config can't widen them (spike S13).
func openCodeMCPConfig(servers []MCPServer) (string, error) {
	mcp := map[string]any{}
	policies := []map[string]string{{"action": "mcp.use", "resource": "*", "effect": "deny"},
		{"action": "mcp.use", "resource": mcpServerName, "effect": "allow"}}
	for _, s := range servers {
		mcp[s.Name] = map[string]any{"type": "remote", "url": s.URL, "enabled": true, "oauth": false, "timeout": MCPToolTimeout * 1000}
		policies = append(policies, map[string]string{"action": "mcp.use", "resource": s.Name, "effect": "allow"})
	}
	return marshalJSON(map[string]any{"$schema": "https://opencode.ai/config.json", "mcp": mcp, "policies": policies})
}
