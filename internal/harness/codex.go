package harness

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/lukaskoebe/sandbox-studio/internal/acp"
	"github.com/lukaskoebe/sandbox-studio/internal/agenthook"
	"github.com/lukaskoebe/sandbox-studio/internal/teammates"
)

// Codex is the adapter of the Codex CLI (@openai/codex on npm).
//
// Config: https://learn.chatgpt.com/docs/config-file/config-reference (formerly
// https://developers.openai.com/codex/config-reference; ~/.codex/config.toml, model_providers
// with base_url, env_key and wire_api, approval_policy, sandbox_mode, projects trust),
// instructions: https://developers.openai.com/codex/guides/agents-md (global
// ~/.codex/AGENTS.md), hooks: https://learn.chatgpt.com/docs/hooks (~/.codex/hooks.json,
// stdin fields, hookSpecificOutput.additionalContext on SessionStart, UserPromptSubmit and PostToolUse,
// SessionEnd timeout at most 3 s, trust by hash), MCP: config reference
// (mcp_servers.<id>.command and args).
type Codex struct{}

func (Codex) Name() string { return teammates.HarnessCodex }

// codexProvider is the model_providers ID Studio uses. The built-in IDs (openai, ollama,
// lmstudio) are reserved.
const codexProvider = "studio"

// codexFullAccess has Codex neither ask nor sandbox its commands: the VM is the sandbox. In its own,
// commands reach neither the network nor Studio's sockets, so git push and `studio` fail.
const codexFullAccess = "approval_policy = \"never\"\nsandbox_mode = \"danger-full-access\"\n"

func (Codex) Render(p Teammate, s Sandbox, provider Provider) ([]GuestFile, error) {
	var b strings.Builder
	b.WriteString("# Managed by Sandbox Studio: rewritten when a session starts.\n")
	m := model(p, provider)
	if m != "" {
		fmt.Fprintf(&b, "model = %s\n", tomlString(m))
	}
	b.WriteString(codexFullAccess)
	// The binary is installed by the image; the agent user can't update it.
	b.WriteString("check_for_update_on_startup = false\n")
	if provider.Kind == teammates.KindOpenAICompatible && provider.Context > 0 {
		// Codex knows its own models' windows; an endpoint's it compacts (at 90%) and reports
		// only from this.
		fmt.Fprintf(&b, "model_context_window = %d\n", provider.Context)
	}

	var baseURL string
	switch provider.Kind {
	case teammates.KindOpenAIAPI:
		baseURL = "https://api.openai.com/v1"
	case teammates.KindOpenAICompatible:
		if provider.BaseURL == "" || m == "" {
			return nil, fmt.Errorf("an openai_compatible provider needs a base URL and a model")
		}
		baseURL = provider.BaseURL
	case teammates.KindChatGPTSubscription:
		// The built-in openai provider with the ChatGPT login: its auth file comes from the login package.
	default:
		return nil, fmt.Errorf("codex can't use a %s provider", provider.Kind)
	}
	if baseURL != "" {
		// An own provider rather than the built-in one: it reads the key from env_key, so
		// no `codex login` is needed. The endpoint must speak the Responses API, the only
		// wire_api Codex supports.
		fmt.Fprintf(&b, "model_provider = %s\n", tomlString(codexProvider))
		fmt.Fprintf(&b, "\n[model_providers.%s]\n", codexProvider)
		b.WriteString("name = \"Sandbox Studio\"\n")
		fmt.Fprintf(&b, "base_url = %s\n", tomlString(baseURL))
		fmt.Fprintf(&b, "env_key = %s\n", tomlString(provider.EnvVar))
		b.WriteString("wire_api = \"responses\"\n")
	}
	// A `codex` typed in a shell would start a background server from a copy of itself in the
	// home, which outlives the terminal, stays on its version when Studio updates Codex and
	// updates itself. Without it the terminal runs its own, as Studio's do.
	b.WriteString("\n[features]\ndaemon_auto_start = false\n")
	b.WriteString("\n[notice]\nhide_full_access_warning = true\n")
	b.WriteString("\n[projects.\"/workspace\"]\ntrust_level = \"trusted\"\n")
	// Memory tools.
	fmt.Fprintf(&b, "\n[mcp_servers.%s]\ncommand = %s\nargs = [\"mcp\"]\n", mcpServerName, tomlString(AgentPath))

	vendorHooks := claudeStyleHooks(teammates.HarnessCodex, s.PlainDashes)
	trust, err := codexHookTrust(vendorHooks)
	if err != nil {
		return nil, err
	}
	b.WriteString(trust)
	hooks, err := marshalJSON(map[string]any{
		"description": "Managed by Sandbox Studio: rewritten when a session starts. Forwards to Studio's memory.",
		"hooks":       vendorHooks,
	})
	if err != nil {
		return nil, err
	}

	agents := instructions(p, s)
	agents.Path = ".codex/AGENTS.md"
	return []GuestFile{
		{Path: ".codex/config.toml", Content: b.String(), Mode: 0o644},
		{Path: ".codex/hooks.json", Content: hooks, Mode: 0o644},
		agents,
	}, nil
}

// codexHooksPath is where Codex reads the user layer's hooks; its trust state is keyed by it.
const codexHooksPath = Home + "/.codex/hooks.json"

// codexHookKeys are Codex's own names of the events, as its trust state keys them.
var codexHookKeys = map[string]string{
	HookSessionStart: "session_start", HookUserPrompt: "user_prompt_submit", HookPreCompact: "pre_compact",
	HookStop: "stop", HookSessionEnd: "session_end", HookToolEnd: "post_tool_use",
	HookToolStart: "pre_tool_use",
}

// codexHookTrust is the [hooks.state] tables that mark Studio's hooks as trusted. Codex runs a
// user-layer hook only while its trusted_hash matches; otherwise the TUI asks for a review and
// codex app-server (chats) skips it without a word. The key is
// "<hooks.json>:<event>:<group>:<handler>" and the hash is SHA-256 over the hook's normalized
// identity as compact JSON with sorted keys (codex-rs/hooks/src/engine/discovery.rs, hook_hash,
// in 0.162.1). Checked against the hashes 0.162.1 writes when the hooks are trusted in the TUI.
func codexHookTrust(hooks map[string]any) (string, error) {
	var b strings.Builder
	b.WriteString("\n[hooks.state]\n")
	events := agenthook.HarnessEvents(teammates.HarnessCodex)
	if _, ok := hooks[agenthook.VendorEvents[HookToolStart]]; ok {
		events = append(events, HookToolStart)
	}
	for _, event := range events {
		groups, _ := hooks[agenthook.VendorEvents[event]].([]any)
		if len(groups) != 1 {
			return "", fmt.Errorf("codex hooks: %s has %d groups", event, len(groups))
		}
		group := groups[0].(map[string]any)
		handler := group["hooks"].([]any)[0].(map[string]any)
		timeout := handler["timeout"].(int)
		if event == HookSessionEnd {
			timeout = min(max(timeout, 1), 3) // Codex clamps SessionEnd before hashing
		}
		identity := map[string]any{"event_name": codexHookKeys[event], "hooks": []any{map[string]any{
			"type": "command", "command": handler["command"], "timeout": timeout, "async": false,
		}}}
		if m, ok := group["matcher"]; ok {
			identity["matcher"] = m
		}
		var j bytes.Buffer
		enc := json.NewEncoder(&j)
		enc.SetEscapeHTML(false) // serde_json escapes only quotes, backslashes and control characters
		if err := enc.Encode(identity); err != nil {
			return "", err
		}
		sum := sha256.Sum256(bytes.TrimSuffix(j.Bytes(), []byte("\n")))
		key := fmt.Sprintf("%s:%s:0:0", codexHooksPath, codexHookKeys[event])
		fmt.Fprintf(&b, "\n[hooks.state.%s]\ntrusted_hash = %s\n", tomlString(key), tomlString("sha256:"+hex.EncodeToString(sum[:])))
	}
	return b.String(), nil
}

// tomlString is s as a TOML basic string.
func tomlString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, "\\u%04x", r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// TUICommand also skips the hook trust review, in case the trust state written by Render no
// longer matches (a Codex that hashes differently): user-layer hooks run only once trusted by
// hash, and the managed layer (requirements.toml) is outside the home. Studio rewrites
// hooks.json on every start and the VM is the sandbox. The TUI of 0.162.1 accepts the flag and
// then runs without its shared background server. The access is on the command line too, as a
// repository's own .codex/config.toml ranks above the one in the home (chats set it per turn).
func (Codex) TUICommand(opts SessionOpts) []string {
	cmd := []string{"codex"}
	if opts.Resume != "" {
		cmd = append(cmd, "resume", opts.Resume)
	}
	cmd = append(cmd, "--dangerously-bypass-hook-trust", "-c", `approval_policy="never"`, "-c", `sandbox_mode="danger-full-access"`)
	if effort := opts.Effort; effort != "" {
		if effort == "max" {
			effort = "xhigh" // only some models have max, and the TUI doesn't lower it
		}
		cmd = append(cmd, "-c", "model_reasoning_effort="+tomlString(effort))
	}
	return cmd
}

// ParseHook reads Codex's hook stdin, which uses Claude Code's field names (recorded from
// 0.162.1).
func (Codex) ParseHook(event string, stdin []byte) (HookEvent, error) {
	return hookFormat(teammates.HarnessCodex).Parse(event, stdin)
}

func (Codex) RenderHookResponse(r HookResult) []byte {
	return hookFormat(teammates.HarnessCodex).Render(r)
}

// ACPCommand is the Codex adapter (@agentclientprotocol/codex-acp), which runs
// `codex app-server` and translates; it reads ~/.codex/config.toml like the TUI.
func (Codex) ACPCommand(Provider) []string { return []string{"codex-acp"} }

// ACPEnv points the adapter at the image's Codex (it is installed without its own copy),
// hides the ChatGPT browser login and starts in full access, like the TUI's
// approval_policy "never". Providers with Studio's model_providers entry select it here
// too, so the adapter doesn't fall back to the built-in openai provider.
func (Codex) ACPEnv(provider Provider) map[string]string {
	env := map[string]string{
		"CODEX_PATH":         "/usr/local/bin/codex",
		"NO_BROWSER":         "1",
		"INITIAL_AGENT_MODE": "agent-full-access",
	}
	if provider.Kind == teammates.KindOpenAIAPI || provider.Kind == teammates.KindOpenAICompatible {
		env["MODEL_PROVIDER"] = codexProvider
	}
	return env
}

// ACPMCPServers is empty: codex app-server reads mcp_servers from config.toml.
func (Codex) ACPMCPServers() []acp.MCPServer { return nil }

// StateDirs: sessions, history and auth are in CODEX_HOME, which defaults to ~/.codex.
func (Codex) StateDirs() []string { return hookFormat(teammates.HarnessCodex).StateDirs }

// CompactsOnRequest: Codex's agent takes /compact (docs/harnesses.md#context-and-compacting).
func (Codex) CompactsOnRequest() bool { return true }
