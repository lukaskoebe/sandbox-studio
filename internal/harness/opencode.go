package harness

import (
	_ "embed"
	"fmt"
	"strings"

	"github.com/lukaskoebe/sandbox-studio/internal/acp"
	"github.com/lukaskoebe/sandbox-studio/internal/teammates"
)

// OpenCode is the adapter of OpenCode 2 (the base image installs 2.4.5 from its GitHub
// release; docs/harnesses.md#versions).
//
// The config keeps the 1.x key names, which OpenCode 2 reads as their 2.x forms
// (packages/core/src/config/normalize.ts at v2.4.5) and OpenCode 1.18.35, in computers on an
// older base image, still reads: "permission": "allow" becomes an allow-all permissions rule,
// "autoupdate": false update "disable", "snapshot": false snapshots false, "mcp" entries
// mcp.servers, and a provider's npm and options its package and settings. Docs:
// https://opencode.ai/docs/config/ (global config ~/.config/opencode/opencode.json),
// https://opencode.ai/docs/providers/ (custom OpenAI-compatible providers via
// @ai-sdk/openai-compatible, "{env:VAR}" substitution), https://opencode.ai/docs/rules/
// (global ~/.config/opencode/AGENTS.md), https://opencode.ai/docs/mcp-servers/,
// https://opencode.ai/docs/plugins/ (global ~/.config/opencode/plugins/).
type OpenCode struct{}

// opencodePlugin forwards OpenCode's events to `studio-agent hook`.
//
//go:embed opencode-plugin.js
var opencodePlugin string

// plainDashesOff is the plugin's line for Sandbox.PlainDashes.
const plainDashesOff = "const PLAIN_DASHES = false\n"

func plugin(plainDashes bool) string {
	if !plainDashes {
		return opencodePlugin
	}
	return strings.Replace(opencodePlugin, plainDashesOff, "const PLAIN_DASHES = true\n", 1)
}

func (OpenCode) Name() string { return teammates.HarnessOpenCode }

// compatibleID is the provider ID Studio gives an openai_compatible endpoint in OpenCode.
const compatibleID = "studio"

func (OpenCode) Render(p Teammate, s Sandbox, provider Provider) ([]GuestFile, error) {
	cfg := map[string]any{
		"$schema": "https://opencode.ai/config.json",
		// The VM is the sandbox: every tool runs without asking. Its question tool asks Studio's
		// user over ACP (elicitation/create, with oneOf and anyOf options): OpenCode 2 offers it
		// to every client that renders forms, so OPENCODE_ENABLE_QUESTION_TOOL, which 1.x
		// needed for clients other than its own, is not set (checked against 2.4.5's source).
		"permission": "allow",
		// The binary is installed by the image; the agent user can't update it.
		"autoupdate": false,
		// OpenCode's own copy of the workspace, in git, fills the home disk; Studio's
		// snapshots undo a turn instead.
		"snapshot": false,
		// Memory tools; the hooks are the plugin in plugins/. OpenCode 2 offers an MCP server's
		// tools inside its Code Mode tool (execute) unless codemode is false: Studio's stay
		// tools of their own, as in 1.x, which drops the key.
		"mcp": map[string]any{mcpServerName: map[string]any{
			"type": "local", "command": []string{AgentPath, "mcp"}, "enabled": true, "codemode": false,
		}},
	}
	apiKey := map[string]any{"apiKey": "{env:" + provider.EnvVar + "}"}
	m := model(p, provider)
	switch provider.Kind {
	case teammates.KindAnthropicAPI, teammates.KindOpenAIAPI:
		id := opencodeProviderID(provider.Kind)
		cfg["provider"] = map[string]any{id: map[string]any{"options": apiKey}}
		if m != "" {
			cfg["model"] = id + "/" + m
		}
	case teammates.KindOpenAICompatible:
		if provider.BaseURL == "" || m == "" {
			return nil, fmt.Errorf("an openai_compatible provider needs a base URL and a model")
		}
		// The endpoint's models OpenCode knows only from here: the default and the ones a chat
		// can switch to.
		models := map[string]any{m: compatibleModel(m, provider)}
		for _, o := range p.Models {
			models[o] = compatibleModel(o, provider)
		}
		cfg["provider"] = map[string]any{compatibleID: map[string]any{
			"npm":  "@ai-sdk/openai-compatible",
			"name": "Sandbox Studio",
			"options": map[string]any{
				"baseURL": provider.BaseURL,
				"apiKey":  "{env:" + provider.EnvVar + "}",
			},
			"models": models,
		}}
		cfg["model"] = compatibleID + "/" + m
	default:
		return nil, fmt.Errorf("opencode can't use a %s provider", provider.Kind)
	}
	b, err := marshalJSON(cfg)
	if err != nil {
		return nil, err
	}
	rules := instructions(p, s)
	rules.Path = ".config/opencode/AGENTS.md"
	return []GuestFile{
		{Path: ".config/opencode/opencode.json", Content: b, Mode: 0o644},
		{Path: ".config/opencode/service.json", Content: opencodeService, Mode: 0o600},
		{Path: ".config/opencode/plugins/studio-memory.js", Content: plugin(s.PlainDashes), Mode: 0o644},
		rules,
	}, nil
}

// opencodeService turns off OpenCode 2's background service. With it, the TUI starts
// `opencode serve --service`, which outlives the terminal and listens on 127.0.0.1:49374,
// where Studio would list it among the computer's ports. Without it, the TUI runs a server of
// its own, as `opencode acp` always does (packages/cli/src/services/service-config.ts at v2.4.5).
const opencodeService = "{\"disabled\": true}\n"

// opencodeProviderID is the provider ID a teammate's model is prefixed with in OpenCode.
func opencodeProviderID(kind string) string {
	switch kind {
	case teammates.KindAnthropicAPI:
		return "anthropic"
	case teammates.KindOpenAIAPI:
		return "openai"
	}
	return compatibleID
}

// compatibleModel is the entry of an OpenAI-compatible endpoint's model. OpenCode 1.x takes a
// model it doesn't know for text only; one that takes images says so, so that OpenCode passes
// them on rather than replace them with an error for the model. OpenCode 2 assumes text and
// images, and reads modalities as the model's capabilities. OpenCode compacts a conversation,
// and reports how full its context is, by the model's context limit: 1.x only for a model whose
// limit it knows, 2.x assumes 200000 tokens otherwise.
func compatibleModel(m string, provider Provider) map[string]any {
	entry := map[string]any{"name": m}
	if provider.Context > 0 {
		entry["limit"] = map[string]any{"context": provider.Context, "output": outputLimit(provider.Context)}
	}
	if provider.Images {
		entry["attachment"] = true
		entry["modalities"] = map[string]any{"input": []string{"text", "image"}, "output": []string{"text"}}
	}
	return entry
}

// outputLimit is the most a model with a context window of context tokens is asked to write in
// one answer: a quarter of the window, at most 32000 tokens (OpenCode's default for a model
// without an output limit).
func outputLimit(context int) int {
	return min(context/4, 32000)
}

// ParseHook reads what Studio's plugin writes (opencode-plugin.js).
func (OpenCode) ParseHook(event string, stdin []byte) (HookEvent, error) {
	return hookFormat(teammates.HarnessOpenCode).Parse(event, stdin)
}

func (OpenCode) RenderHookResponse(r HookResult) []byte {
	return hookFormat(teammates.HarnessOpenCode).Render(r)
}

func (OpenCode) TUICommand(opts SessionOpts) []string {
	if opts.Resume != "" {
		return []string{"opencode", "--session", opts.Resume}
	}
	return []string{"opencode"}
}

// ACPCommand: https://opencode.ai/docs/acp/. OpenCode 2 serves the agent from a server of its
// own on stdio, never the background service (packages/cli/src/acp at v2.4.5).
func (OpenCode) ACPCommand(Provider) []string { return []string{"opencode", "acp"} }

// JoinsPrompts is for OpenCode 1.x, in computers on an older base image: its session loop
// reads the session's messages anew at every step, so a prompt that comes while it runs is
// answered in the same loop. OpenCode 2 refuses a session/prompt while one runs and takes
// _session/steering instead, which Studio uses wherever the agent offers it.
func (OpenCode) JoinsPrompts() bool { return true }

// ReportsCompaction: OpenCode 2 sends compaction_update to a client that offers
// session.compaction, and otherwise only a session_info_update with its own _meta
// (packages/cli/src/acp at v2.4.5).
func (OpenCode) ReportsCompaction() bool { return true }

// SessionsLate: OpenCode 2 copies 1.x sessions into its new tables in the background once its
// server starts, and until a session is copied it answers "session not found" for it, as it
// does on the first start after a computer moved from a 1.x base image.
func (OpenCode) SessionsLate() bool { return true }

// ACPEnv is empty: `opencode acp` reads the same config as the TUI.
func (OpenCode) ACPEnv(Provider) map[string]string { return nil }

// ACPMCPServers is empty: OpenCode reads its mcp section from opencode.json.
func (OpenCode) ACPMCPServers() []acp.MCPServer { return nil }

// StateDirs: sessions (opencode.db, into which OpenCode 2 migrates 1.x sessions, keeping their
// IDs), credentials and logs are under the XDG data dir, the TUI's state under the XDG state
// dir.
func (OpenCode) StateDirs() []string { return hookFormat(teammates.HarnessOpenCode).StateDirs }

// CompactsOnRequest: OpenCode's agent takes /compact (docs/harnesses.md#context-and-compacting).
func (OpenCode) CompactsOnRequest() bool { return true }
