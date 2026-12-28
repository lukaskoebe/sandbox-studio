package harness

import (
	"fmt"

	"github.com/lukaskoebe/sandbox-studio/internal/acp"
	"github.com/lukaskoebe/sandbox-studio/internal/teammates"
)

// Claude is the adapter of Claude Code (@anthropic-ai/claude-code on npm).
//
// Settings: https://code.claude.com/docs/en/settings (user settings ~/.claude/settings.json,
// user memory ~/.claude/CLAUDE.md), permission modes:
// https://code.claude.com/docs/en/settings-reference (permissions.defaultMode
// "bypassPermissions" and skipDangerousModePermissionPrompt are honored in user settings),
// environment variables: https://code.claude.com/docs/en/env-vars (ANTHROPIC_API_KEY,
// CLAUDE_CODE_OAUTH_TOKEN, DISABLE_AUTOUPDATER), hooks:
// https://code.claude.com/docs/en/hooks (settings "hooks", stdin fields, hookSpecificOutput),
// MCP: https://code.claude.com/docs/en/mcp (--mcp-config with an "mcpServers" file).
type Claude struct{}

// claudeMCPConfig is the MCP config file the TUI loads with --mcp-config. User-scope MCP
// servers live in ~/.claude.json, which Claude Code owns, so Studio passes its own file.
const claudeMCPConfig = ".claude/studio-mcp.json"

func (Claude) Name() string { return teammates.HarnessClaude }

func (Claude) Render(p Teammate, s Sandbox, provider Provider) ([]GuestFile, error) {
	switch provider.Kind {
	case teammates.KindAnthropicAPI, teammates.KindClaudeSubscription, teammates.KindClaudeTerminal:
	default:
		return nil, fmt.Errorf("claude can't use a %s provider", provider.Kind)
	}
	settings := map[string]any{
		"$schema": "https://json.schemastore.org/claude-code-settings.json",
		// The VM is the sandbox: every tool runs without asking.
		"permissions":                       map[string]any{"defaultMode": "bypassPermissions", "deny": claudeAccountTools},
		"skipDangerousModePermissionPrompt": true,
		"env":                               claudeEnv(provider),
		// Memory: every hook forwards to Studio through the guest agent.
		"hooks": claudeStyleHooks(teammates.HarnessClaude, s.PlainDashes),
	}
	if m := model(p, provider); m != "" {
		settings["model"] = m
	}
	b, err := marshalJSON(settings)
	if err != nil {
		return nil, err
	}
	mcp, err := marshalJSON(map[string]any{"mcpServers": map[string]any{
		mcpServerName: map[string]any{"type": "stdio", "command": AgentPath, "args": []string{"mcp"}},
	}})
	if err != nil {
		return nil, err
	}
	state, err := marshalJSON(claudeState(provider))
	if err != nil {
		return nil, err
	}
	p.TerminalOnly = teammates.TerminalOnly(provider.Kind)
	memory := instructions(p, s)
	memory.Path = ".claude/CLAUDE.md"
	return []GuestFile{
		{Path: ".claude/settings.json", Content: b, Mode: 0o644},
		{Path: claudeMCPConfig, Content: mcp, Mode: 0o644},
		// Claude Code's dark theme is hard to read in a light terminal; auto follows the
		// terminal's background (since 2.1.111). It's a default: /theme in the sandbox stays.
		{Path: ".claude.json", Content: state, Defaults: `{"theme":"auto"}`, Mode: 0o600, Keys: true},
		memory,
	}, nil
}

// claudeAccountTools are the artifact and document tools Claude Code brings for a claude.ai
// login. What they make lands on claude.ai, out of Studio's sight, where the user doesn't look
// for a teammate's work: its artifacts go in its Studio repository. Deny rules hold in
// bypassPermissions mode too.
var claudeAccountTools = []string{
	"mcp__claude-artifacts", "mcp__claude_ai_claude-artifacts",
	"mcp__Claude_Pages", "mcp__claude_ai_Claude_Pages",
	"mcp__Claude_Docs", "mcp__claude_ai_Claude_Docs",
}

// claudeEnv is the env block of the managed settings. Claude Code is installed in the home on
// the computer's first start (ClaudeCodeVersion), pinned for chats, whose adapter is made for
// that version, so it doesn't update itself. A terminal-only teammate has no chats: its Claude
// Code updates itself in the home, and its claude.ai connectors stay off, as they would reach
// the user's account services past Studio's MCP broker (docs/harnesses.md, terminal only).
func claudeEnv(provider Provider) map[string]any {
	if teammates.TerminalOnly(provider.Kind) {
		return map[string]any{"ENABLE_CLAUDEAI_MCP_SERVERS": "false"}
	}
	return map[string]any{"DISABLE_AUTOUPDATER": "1"}
}

// claudeState are the keys Studio sets in ~/.claude.json, which Claude Code owns. Without
// them a fresh home starts with the onboarding screens, which ask to sign in with a Claude
// account or a Console account although the provider's variable is set, and with
// ANTHROPIC_API_KEY Claude Code asks once whether to use the key. Objects merge key by key, so
// the other projects' state stays. Claude Code remembers an approved key by its last 20
// characters, here the placeholder's: 2.1.287 starts without the question with them and asks
// without them (S7).
//
// A terminal-only teammate signs in through Claude Code's own first run, so Studio leaves the
// onboarding key alone for it: Claude Code shows its sign-in itself.
func claudeState(provider Provider) map[string]any {
	state := map[string]any{
		// The workspace is trusted, like Codex's: the VM is the sandbox.
		"projects": map[string]any{"/workspace": map[string]any{"hasTrustDialogAccepted": true}},
	}
	if !teammates.TerminalOnly(provider.Kind) {
		state["hasCompletedOnboarding"] = true
	}
	if provider.Kind == teammates.KindAnthropicAPI && len(provider.Placeholder) >= 20 {
		state["customApiKeyResponses"] = map[string]any{
			"approved": []string{provider.Placeholder[len(provider.Placeholder)-20:]},
		}
	}
	return state
}

// TUICommand loads Studio's MCP server from its own file. Servers passed with --mcp-config
// connect without an approval prompt (2.1.287, S7), unlike a project's .mcp.json.
func (Claude) TUICommand(opts SessionOpts) []string {
	cmd := []string{"claude"}
	if opts.Resume != "" {
		cmd = append(cmd, "--resume", opts.Resume)
	}
	if opts.Effort != "" {
		cmd = append(cmd, "--effort", opts.Effort)
	}
	return append(cmd, "--mcp-config", Home+"/"+claudeMCPConfig)
}

// ParseHook reads Claude Code's hook stdin. The field names, and SessionStart firing with
// source "compact" right after a compaction, are recorded from 2.1.287 (S7).
func (Claude) ParseHook(event string, stdin []byte) (HookEvent, error) {
	return hookFormat(teammates.HarnessClaude).Parse(event, stdin)
}

func (Claude) RenderHookResponse(r HookResult) []byte {
	return hookFormat(teammates.HarnessClaude).Render(r)
}

// ACPCommand is the Claude Agent adapter (@agentclientprotocol/claude-agent-acp), which
// runs the Claude Code binary through the Claude Agent SDK. It reads the user settings, so
// the managed settings.json (model, bypassPermissions, hooks) applies to chats too. A Claude
// subscription runs `studio-agent claude-acp` instead, which runs `claude -p` itself
// (docs/harnesses.md, "Chats (ACP)").
func (Claude) ACPCommand(provider Provider) []string {
	if provider.Kind == teammates.KindClaudeSubscription {
		return []string{AgentPath, "claude-acp"}
	}
	return []string{"claude-agent-acp"}
}

// ACPEnv points the SDK at the image's Claude Code: the adapter is installed without the
// SDK's own copy of the binary, so chat and TUI run the same pinned version.
//
// CLAUDE_CODE_FIZZY_GROVE is a switch of Claude Code's own that it doesn't document. A message
// steered into a turn cuts off the tool calls that haven't started, as while a hook or a question
// holds them up, and by default Claude Code tells the model "The user doesn't want to take this
// action right now. STOP what you are doing and wait for the user", which it still obeys after a
// limit ended the turn. With the switch the model reads that the call was skipped, that nothing
// refused it, and to run it again if still needed (docs/harnesses.md, "Steering").
func (Claude) ACPEnv(Provider) map[string]string {
	return map[string]string{"CLAUDE_CODE_EXECUTABLE": "/usr/local/bin/claude", "CLAUDE_CODE_FIZZY_GROVE": "1"}
}

// ACPMCPServers: the TUI gets Studio's MCP server from --mcp-config, which the adapter has
// no way to pass, so a chat session gets it in session/new.
func (Claude) ACPMCPServers() []acp.MCPServer {
	return []acp.MCPServer{{Name: mcpServerName, Command: AgentPath, Args: []string{"mcp"}, Env: []acp.EnvVariable{}}}
}

// StateDirs: sessions and history are in ~/.claude (projects/, history.jsonl); account
// and onboarding state is in the file ~/.claude.json next to it.
func (Claude) StateDirs() []string { return hookFormat(teammates.HarnessClaude).StateDirs }

// CompactsOnRequest: Claude's agent takes /compact (docs/harnesses.md#context-and-compacting).
func (Claude) CompactsOnRequest() bool { return true }
