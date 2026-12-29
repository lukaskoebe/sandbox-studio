package harness

import (
	"encoding/json"
	"flag"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/acp"
	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/teammates"
)

var update = flag.Bool("update", false, "rewrite the golden files")

const placeholder = "studio-0123456789abcdef0123456789abcdef"

var teammate = Teammate{
	Name:     "Ada",
	Role:     "Backend engineer",
	Soul:     "Careful and terse.\n\nNever writes " + agentproto.BlockEnd + " twice.",
	GitName:  "Ada Lovelace",
	GitEmail: "ada@example.com",
}

var providers = map[string]Provider{
	teammates.KindAnthropicAPI: {Kind: teammates.KindAnthropicAPI, EnvVar: "ANTHROPIC_API_KEY", Placeholder: placeholder},
	teammates.KindOpenAIAPI:    {Kind: teammates.KindOpenAIAPI, EnvVar: "OPENAI_API_KEY", Placeholder: placeholder},
	teammates.KindOpenAICompatible: {Kind: teammates.KindOpenAICompatible, BaseURL: "https://llm.example.com/v1?x=1&y=2",
		Model: "qwen3-coder:30b", EnvVar: "OPENAI_API_KEY", Placeholder: placeholder},
}

// TestGolden renders every harness with every API-key provider kind it supports and
// compares the files and environment with testdata/<harness>-<kind>.golden. Run
// `go test ./internal/harness -update` to rewrite them after a deliberate change.
func TestGolden(t *testing.T) {
	for _, h := range all {
		for kind, provider := range providers {
			if !teammates.Supports(kind, h.Name()) {
				if _, err := Files(h, teammate, Sandbox{Name: "api"}, provider); err == nil {
					t.Errorf("%s rendered for %s", h.Name(), kind)
				}
				continue
			}
			t.Run(h.Name()+"-"+kind, func(t *testing.T) {
				p := teammate
				if kind != teammates.KindOpenAICompatible {
					p.Model = "model-1"
				}
				files, err := Files(h, p, Sandbox{Name: "api", Others: []string{"docs-site"}}, provider)
				if err != nil {
					t.Fatal(err)
				}
				env := Env(provider)
				if !maps.Equal(env, map[string]string{provider.EnvVar: placeholder}) {
					t.Fatalf("env: %v", env)
				}
				acpEnv := ACPEnvironment(h, provider)
				checkACPEnv(t, acpEnv)
				got := dump(files, env, h.TUICommand(SessionOpts{Workdir: "/workspace"})) +
					dumpACP(h.ACPCommand(provider), acpEnv, h.ACPMCPServers())
				// No file carries a credential, not even the placeholder: the harness reads
				// it from the environment.
				for _, f := range files {
					if strings.Contains(f.Content, "studio-0123") || strings.Contains(f.Content, "sk-") {
						t.Errorf("%s carries a credential", f.Path)
					}
				}
				golden := filepath.Join("testdata", h.Name()+"-"+kind+".golden")
				if *update {
					if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				want, err := os.ReadFile(golden)
				if err != nil {
					t.Fatal(err)
				}
				if got != string(want) {
					t.Errorf("%s differs; run with -update and review the diff:\n%s", golden, got)
				}
			})
		}
	}
}

func dump(files []GuestFile, env map[string]string, cmd []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "== command\n%q\n", cmd)
	for k, v := range env {
		fmt.Fprintf(&b, "== env %s=%s\n", k, v)
	}
	for _, f := range files {
		fmt.Fprintf(&b, "== %s mode=%o block=%t\n%s", f.Path, f.Mode, f.Block, f.Content)
	}
	return b.String()
}

// dumpACP is the chat side of a golden: the ACP command, its environment sorted, and the
// MCP servers of session/new.
func dumpACP(cmd []string, env map[string]string, servers []acp.MCPServer) string {
	var b strings.Builder
	fmt.Fprintf(&b, "== acp command\n%q\n", cmd)
	for _, k := range slices.Sorted(maps.Keys(env)) {
		fmt.Fprintf(&b, "== acp env %s=%s\n", k, env[k])
	}
	for _, m := range servers {
		fmt.Fprintf(&b, "== acp mcp %s: %s %q\n", m.Name, m.Command, m.Args)
	}
	return b.String()
}

// acpConstants are the only values besides placeholders an ACP agent's environment may
// hold: paths and modes, nothing secret.
var acpConstants = map[string]string{
	"CLAUDE_CODE_EXECUTABLE":  "/usr/local/bin/claude",
	"CLAUDE_CODE_FIZZY_GROVE": "1",
	"CODEX_PATH":              "/usr/local/bin/codex",
	"NO_BROWSER":              "1",
	"INITIAL_AGENT_MODE":      "agent-full-access",
	"MODEL_PROVIDER":          "studio",
}

// checkACPEnv: an ACP agent sees placeholders and acpConstants, never anything else.
func checkACPEnv(t *testing.T, env map[string]string) {
	t.Helper()
	for k, v := range env {
		if v == placeholder {
			continue
		}
		if want, ok := acpConstants[k]; !ok || v != want {
			t.Errorf("ACP env %s=%s is neither a placeholder nor an allowed constant", k, v)
		}
	}
}

func TestACPEnvSubscription(t *testing.T) {
	// No placeholder, no credential variable: only the constants.
	for _, h := range all {
		env := ACPEnvironment(h, Provider{Kind: teammates.KindChatGPTSubscription, EnvVar: "OPENAI_API_KEY"})
		checkACPEnv(t, env)
		if _, ok := env["OPENAI_API_KEY"]; ok {
			t.Errorf("%s: credential variable without a placeholder", h.Name())
		}
	}
}

func TestInstructionsBlock(t *testing.T) {
	f := instructions(teammate, Sandbox{Name: "api"})
	if strings.Count(f.Content, agentproto.BlockBegin) != 1 || strings.Count(f.Content, agentproto.BlockEnd) != 1 ||
		!strings.HasPrefix(f.Content, agentproto.BlockBegin) || !strings.HasSuffix(f.Content, agentproto.BlockEnd+"\n") {
		t.Fatalf("markers: %q", f.Content)
	}
	// The block carries the soul and points to the memory tools.
	if !strings.Contains(f.Content, "## Your soul\n\nCareful and terse.") || !strings.Contains(f.Content, "`remember`") || !f.Block {
		t.Fatalf("block: %+v", f)
	}
}

func TestSubscriptionProviders(t *testing.T) {
	// Sessions refuse providers that need a sign-in (api.planSession), but the adapters render
	// without a credential variable.
	sub := Provider{Kind: teammates.KindClaudeSubscription, EnvVar: "CLAUDE_CODE_OAUTH_TOKEN"}
	if len(Env(sub)) != 0 {
		t.Fatal("env without a placeholder")
	}
	if _, err := Files(Claude{}, teammate, Sandbox{Name: "x"}, sub); err != nil {
		t.Fatal(err)
	}
	files, err := Files(Codex{}, teammate, Sandbox{Name: "x"}, Provider{Kind: teammates.KindChatGPTSubscription})
	if err != nil || strings.Contains(files[0].Content, "model_provider") {
		t.Fatalf("codex subscription: %v %q", err, files[0].Content)
	}
}

func TestTOMLString(t *testing.T) {
	if got := tomlString("a\"b\\c\x01"); got != `"a\"b\\c\u0001"` {
		t.Fatal(got)
	}
}

func TestEffortCommand(t *testing.T) {
	for name, want := range map[string]string{
		"claude":   "claude --effort max --mcp-config " + Home + "/" + claudeMCPConfig,
		"codex":    `codex --dangerously-bypass-hook-trust -c approval_policy="never" -c sandbox_mode="danger-full-access" -c model_reasoning_effort="xhigh"`,
		"opencode": "opencode",
	} {
		h, _ := Lookup(name)
		if got := strings.Join(h.TUICommand(SessionOpts{Effort: "max"}), " "); got != want {
			t.Errorf("%s: %s; want %s", name, got, want)
		}
	}
	if got := strings.Join(EffortsFrom("high"), ","); got != "high,medium,low" {
		t.Errorf("from high: %s", got)
	}
}

func TestResumeCommand(t *testing.T) {
	want := map[string]string{
		teammates.HarnessOpenCode: "opencode --session ses_1",
		teammates.HarnessClaude:   "claude --resume ses_1 --mcp-config " + Home + "/" + claudeMCPConfig,
		teammates.HarnessCodex:    `codex resume ses_1 --dangerously-bypass-hook-trust -c approval_policy="never" -c sandbox_mode="danger-full-access"`,
	}
	for name, cmd := range want {
		h, _ := Lookup(name)
		if got := strings.Join(h.TUICommand(SessionOpts{Workdir: "/workspace", Resume: "ses_1"}), " "); got != cmd {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func TestLookup(t *testing.T) {
	for _, name := range []string{teammates.HarnessOpenCode, teammates.HarnessClaude, teammates.HarnessCodex} {
		h, ok := Lookup(name)
		if !ok || h.Name() != name || len(h.StateDirs()) == 0 || len(h.TUICommand(SessionOpts{})) == 0 {
			t.Fatalf("%s: %v", name, h)
		}
		if _, err := h.ParseHook("x", nil); err == nil {
			t.Fatalf("%s parsed a hook", name)
		}
	}
	if _, ok := Lookup("aider"); ok {
		t.Fatal("unknown harness found")
	}
}

// TestRecordedACPInitialize reads the initialize reply spikes/acp recorded from the image's
// `opencode acp`: Studio relies on session/resume (no replay) and image prompts.
func TestRecordedACPInitialize(t *testing.T) {
	b, err := os.ReadFile("testdata/acp/opencode.json")
	if err != nil {
		t.Fatal(err)
	}
	var res acp.InitializeResponse
	if err := json.Unmarshal(b, &res); err != nil {
		t.Fatal(err)
	}
	caps := res.AgentCapabilities
	if res.ProtocolVersion != acp.ProtocolVersion || !caps.LoadSession || !caps.CanResume() || !caps.CanClose() || !caps.PromptCapabilities.Image {
		t.Fatalf("capabilities: %+v", res)
	}
}

func TestGitConfig(t *testing.T) {
	rw := []GitRewrite{
		{URL: "https://git.studio.internal/gh/", InsteadOf: []string{"https://github.com/", "git@github.com:"}},
		{URL: "https://git.studio.internal/bad/", InsteadOf: []string{"a\"b", "x\ny", "ssh://git@host/"}},
	}
	want := "# Managed by Sandbox Studio: rewritten when a session starts.\n" +
		"[credential]\n\thelper = /opt/studio/bin/studio-agent git-credential\n\tuseHttpPath = true\n" +
		"[url \"https://git.studio.internal/gh/\"]\n\tinsteadOf = \"https://github.com/\"\n\tinsteadOf = \"git@github.com:\"\n" +
		"[url \"https://git.studio.internal/bad/\"]\n\tinsteadOf = \"ssh://git@host/\"\n"
	if got := GitConfig(Teammate{}, rw); got.Content != want || got.Path != ".config/git/config" {
		t.Fatalf("got:\n%s\nwant:\n%s", got.Content, want)
	}
	h, _ := Lookup("claude")
	files, err := Files(h, Teammate{Name: "a"}, Sandbox{Name: "s", GitRewrites: rw}, Provider{Kind: "anthropic_api"})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range files {
		found = found || f.Path == ".config/git/config"
	}
	if !found {
		t.Fatal("rewrites without an identity wrote no git config")
	}
}

// With a signing key, git signs every commit through the agent, run as ssh-keygen; a key that
// isn't one authorized_keys line, or no identity to sign as, signs nothing. A guest of another
// version gets the blocks empty (EmptyElsewhere).
func TestGitConfigSigning(t *testing.T) {
	const key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl"
	ada := Teammate{GitName: "Ada", GitEmail: "ada@example.com", SigningKey: key}
	if got := GitConfig(ada, nil).Content; !strings.HasSuffix(got, "[include]\n\tpath = ~/.config/git/studio-signing\n") {
		t.Fatalf("the config doesn't include the signing setup last:\n%s", got)
	}
	files := SigningFiles(ada)
	want := []GuestFile{
		{Path: ".config/git/studio-signing", Mode: 0o644, Block: true, Comment: "# ", EmptyElsewhere: true, Content: "# " + agentproto.BlockBegin + "\n" +
			"[user]\n\tsigningkey = \"key::" + key + "\"\n[gpg]\n\tformat = ssh\n[gpg \"ssh\"]\n\tprogram = /opt/studio/bin/studio-agent\n" +
			"\tallowedSignersFile = ~/.config/git/allowed_signers\n[commit]\n\tgpgsign = true\n# " + agentproto.BlockEnd + "\n"},
		{Path: ".config/git/allowed_signers", Mode: 0o644, Block: true, Comment: "# ", EmptyElsewhere: true, Content: "# " + agentproto.BlockBegin + "\n" +
			"ada@example.com namespaces=\"git\" " + key + "\n# " + agentproto.BlockEnd + "\n"},
	}
	if !reflect.DeepEqual(files, want) {
		t.Fatalf("got %+v\nwant %+v", files, want)
	}
	for _, tm := range []Teammate{
		{GitName: "Ada", GitEmail: "ada@example.com", SigningKey: key + " ada@laptop"},
		{GitName: "Ada", GitEmail: "ada@example.com", SigningKey: "ssh-ed25519 AAAA\"\n[core]"},
		{GitName: "Ada", GitEmail: "ada@example.com", SigningKey: "ssh-ed25519 " + strings.Repeat("A", 20<<10)},
		{GitName: "Ada", GitEmail: "ada,*@example.com", SigningKey: key},
		{GitName: "Ada", GitEmail: "ada@example.com"},
		{SigningKey: key},
	} {
		if got := GitConfig(tm, nil).Content; strings.Contains(got, "include") {
			t.Errorf("%.60q %q signs:\n%s", tm.SigningKey, tm.GitEmail, got)
		}
		// Empty blocks, which take an earlier setup out of the files.
		for _, f := range SigningFiles(tm) {
			if f.Content != "# "+agentproto.BlockBegin+"\n# "+agentproto.BlockEnd+"\n" {
				t.Errorf("%.60q %q: %s holds %q", tm.SigningKey, tm.GitEmail, f.Path, f.Content)
			}
		}
	}
	// A session writes them whether it signs or not.
	h, _ := Lookup("claude")
	files, err := Files(h, Teammate{Name: "a", GitName: "Ada", GitEmail: "ada@example.com"}, Sandbox{Name: "s"}, Provider{Kind: "anthropic_api"})
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, f := range files {
		if f.Path == ".config/git/studio-signing" || f.Path == ".config/git/allowed_signers" {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("a session writes %d of the signing files", n)
	}
}

// git reads back the identity as it was given: a no-break space, a joined emoji, a quote and a
// backslash in the name, and a # in the email, which unquoted would start a comment.
func TestGitConfigIdentityReadsBackInGit(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git")
	}
	for _, id := range []Teammate{
		{GitName: "Ada\u00a0Lovelace \U0001F469\u200d\U0001F4BB", GitEmail: "ada#1@example.com"},
		{GitName: `Ada "the" \ Lovelace`, GitEmail: "ada@example.com"},
		{GitName: "Ada", GitEmail: "ada;x@example.com"},
	} {
		path := filepath.Join(t.TempDir(), "config")
		if err := os.WriteFile(path, []byte(GitConfig(id, nil).Content), 0o600); err != nil {
			t.Fatal(err)
		}
		for key, want := range map[string]string{"user.name": id.GitName, "user.email": id.GitEmail} {
			out, err := exec.Command(git, "config", "-f", path, key).Output()
			if err != nil {
				t.Fatalf("git can't read %s of %q: %v", key, id.GitName, err)
			}
			if got := strings.TrimSuffix(string(out), "\n"); got != want {
				t.Errorf("%s = %q, want %q", key, got, want)
			}
		}
	}
}

// The agent learns which sandbox it is in, which others it has, and that they don't share disks.
func TestInstructionsNameTheSandboxes(t *testing.T) {
	alone := whereInstructions(Sandbox{Name: "api"})
	if !strings.Contains(alone, `sandbox "api"`) || strings.Contains(alone, "You also have") {
		t.Fatalf("a single sandbox:\n%s", alone)
	}
	more := whereInstructions(Sandbox{Name: "api", Others: []string{"docs", "web"}})
	for _, want := range []string{`You also have these sandboxes: "docs", "web".`, "cannot reach or switch", "exist only in the sandbox"} {
		if !strings.Contains(more, want) {
			t.Errorf("missing %q in:\n%s", want, more)
		}
	}
}

// A teammate with a Studio repository hears, from every harness, that ~/studio is its own place
// and to read its README; one without hears nothing of it.
func TestInstructionsStudioRepository(t *testing.T) {
	with := teammate
	with.StudioRepo = true
	for _, name := range []string{teammates.HarnessClaude, teammates.HarnessCodex, teammates.HarnessOpenCode} {
		h, _ := Lookup(name)
		for _, p := range []Teammate{teammate, with} {
			files, err := h.Render(p, Sandbox{Name: "api"}, providers[teammates.KindOpenAIAPI])
			if name == teammates.HarnessClaude {
				files, err = h.Render(p, Sandbox{Name: "api"}, providers[teammates.KindAnthropicAPI])
			}
			if err != nil {
				t.Fatal(err)
			}
			i := slices.IndexFunc(files, func(f GuestFile) bool { return f.Block })
			if i < 0 {
				t.Fatalf("%s: no instructions file", name)
			}
			got := files[i].Content
			wants := []string{"## Your Studio repository", "`~/studio/README.md`", "`projects/<name>/`", "`one-time/<yyyy-mm-dd>/`",
				"`tasks/<name>/notes/<yyyy-mm-dd>.md`", "`wip/<chat>`", "`/workspace` is the project's checkout"}
			for _, want := range wants {
				if strings.Contains(got, want) != p.StudioRepo {
					t.Errorf("%s, repository %v: %q present %v", name, p.StudioRepo, want, !p.StudioRepo)
				}
			}
			if strings.Contains(got, "**Artifacts:**") != p.StudioRepo || strings.Contains(got, "## Artifacts\n") == p.StudioRepo {
				t.Errorf("%s, repository %v: what an artifact is", name, p.StudioRepo)
			}
			if !p.StudioRepo && strings.Contains(got, "~/studio") {
				t.Errorf("%s: mentions ~/studio without a repository", name)
			}
		}
	}
	// How its settings change follows where they live: a branch propose/<name> only when they
	// are files there.
	files := with
	files.SettingsInRepo = true
	for _, tc := range []struct {
		p             Teammate
		want, without string
	}{
		{with, "`studio soul propose` and `task_schedule` propose", "`propose/<name>`"},
		{files, "push the change to a branch `propose/<name>`", "aren't files here"},
	} {
		got := instructions(tc.p, Sandbox{Name: "api"}).Content
		if !strings.Contains(got, tc.want) || strings.Contains(got, tc.without) {
			t.Errorf("settings in the repository %v:\n%s", tc.p.SettingsInRepo, got)
		}
	}
	if got := instructions(files, Sandbox{Name: "api"}).Content; !strings.Contains(got, "title and brief of a task the user made") {
		t.Error("the user's tasks aren't named")
	}
}

// Servers and listeners go to jobs: the agent hears plainly that its tool's background dies with it.
func TestInstructionsServersAreJobs(t *testing.T) {
	got := instructions(teammate, Sandbox{Name: "api"}).Content
	for _, want := range []string{"Start a server, a listener, a watcher", "studio job start", "Never as your tool's background command: it dies with your process"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q", want)
		}
	}
}

// TestInstructionsStayShort caps the managed block without a soul: every session reads it, so
// details that change belong behind a tool. Raise the cap only on purpose: 5300 since the
// Docker disk's line, as agents moved Docker's data-root to /workspace when that disk filled;
// 5400 since the studio command's line, without which agents don't find it; 6000 since the
// browser left the MCP server, whose instructions and 18 tool schemas described it: this
// section is now the only place that says what Studio's command can do; 6200 since pictures
// in messages, which agents can't guess the chat shows; 6400 since reports, which agents don't
// offer unless told they can; 6600 since detached servers, which agents otherwise start as their
// tool's background commands, which end with the session; 6900 since soul changes, which agents
// can't propose unless told the command exists, nor tell from a memory without the guidance;
// 7100 since studio mcp, as agents loop over MCP tools in their context unless told they can script them;
// 7250 since studio: links, which agents can't guess the chat turns into buttons; 7400 since jobs,
// as the user sees no server an agent starts on its own, and no harness keeps one; 7750 since
// schedules agents propose and reminders, which agents would otherwise keep in a loop of sleeps;
// 7950 since host.studio.internal, as agents tried localhost or the LAN address for the user's
// computer and never learnt a closed port is the user's to open; 8050 since long builds go to
// jobs, as an agent ran a two-hour build in its tool's background and lost it when it was stopped;
// 8150 since what picks a task up, as agents left work in tasks that nothing would ever start;
// 8250 since agents propose MCP servers, as they otherwise asked the user to paste keys into the
// chat (the rest is in studio mcp --help); 8500 since studio chats, as two chats of a teammate
// each wrote the same message to the same person; 8950 since tools of their own, as agents worked
// out the same steps anew in each session; 9200 since what an artifact is, as agents made theirs
// with other tools, out of the user's sight, and served pages to show them; 9350 since the pull
// request of a pushed branch, as agents left it for the user to ask for after the push; 9430 since
// naming the ports of previews.
// The Studio repository's section, for teammates that have one, may add up to 1200: agents with
// a repository put everything in /workspace and never read it unless told where things go.
func TestInstructionsStayShort(t *testing.T) {
	const max, repo = 9430, 1300
	p := teammate
	p.Soul = ""
	if n := len(instructions(p, Sandbox{Name: "api"}).Content); n > max {
		t.Errorf("the instructions block is %d bytes, more than %d", n, max)
	}
	p.StudioRepo = true
	if n := len(instructions(p, Sandbox{Name: "api"}).Content); n > max+repo {
		t.Errorf("with a Studio repository the instructions block is %d bytes, more than %d", n, max+repo)
	}
}

// A teammate that works in a terminal only hears what chats would have done for it.
func TestTerminalOnlyInstructions(t *testing.T) {
	p := teammate
	p.NextSteps = true
	block := func(kind string) string {
		files, err := Files(Claude{}, p, Sandbox{Name: "api"}, Provider{Kind: kind})
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(files, func(f GuestFile) bool { return f.Path == ".claude/CLAUDE.md" })
		return files[i].Content
	}
	if got := block(teammates.KindClaudeTerminal); !strings.Contains(got, "## In a terminal") || strings.Contains(got, nextInstructions) {
		t.Error("a terminal-only teammate isn't told what it goes without")
	}
	if strings.Contains(block(teammates.KindAnthropicAPI), "## In a terminal") {
		t.Error("a teammate with chats is told it has none")
	}
	if n := len(terminalOnlyInstructions); n > 1000 {
		t.Errorf("the section is %d bytes", n)
	}
}

// Only a teammate the user lets set its own next steps hears of `studio next`, in one line.
func TestNextStepLine(t *testing.T) {
	p := teammate
	off := instructions(p, Sandbox{Name: "api"}).Content
	p.NextSteps = true
	on := instructions(p, Sandbox{Name: "api"}).Content
	if strings.Contains(off, "studio next") || !strings.Contains(on, "studio next") {
		t.Errorf("studio next in the instructions: off %t, on %t", strings.Contains(off, "studio next"), strings.Contains(on, "studio next"))
	}
	if n := len(on) - len(off); n > 200 {
		t.Errorf("the line is %d bytes", n)
	}
}

// OpenCode takes a model it doesn't know as text only, and swaps the images of a prompt for a
// note to the model. An OpenAI-compatible model that takes images says so in its entry.
func TestOpenCodeCompatibleModelImages(t *testing.T) {
	for _, images := range []bool{false, true} {
		provider := providers[teammates.KindOpenAICompatible]
		provider.Images = images
		files, err := OpenCode{}.Render(teammate, Sandbox{Name: "api"}, provider)
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(files, func(f GuestFile) bool { return f.Path == ".config/opencode/opencode.json" })
		if i < 0 {
			t.Fatal("no opencode.json")
		}
		var cfg struct {
			Snapshot *bool `json:"snapshot"`
			Provider map[string]struct {
				Models map[string]struct {
					Attachment bool `json:"attachment"`
					Modalities *struct {
						Input  []string `json:"input"`
						Output []string `json:"output"`
					} `json:"modalities"`
				} `json:"models"`
			} `json:"provider"`
		}
		if err := json.Unmarshal([]byte(files[i].Content), &cfg); err != nil {
			t.Fatal(err)
		}
		if cfg.Snapshot == nil || *cfg.Snapshot {
			t.Fatalf("OpenCode keeps snapshots of its own: %s", files[i].Content)
		}
		m, ok := cfg.Provider[compatibleID].Models["qwen3-coder:30b"]
		switch {
		case !ok:
			t.Fatalf("images %v: no model entry in %s", images, files[i].Content)
		case !images && (m.Attachment || m.Modalities != nil):
			t.Errorf("a text-only model says it takes images: %+v", m)
		case images && (!m.Attachment || m.Modalities == nil || !slices.Equal(m.Modalities.Input, []string{"text", "image"}) || !slices.Equal(m.Modalities.Output, []string{"text"})):
			t.Errorf("a model that takes images doesn't say so: %+v", m)
		}
	}
}

// TestChatModel: OpenCode names a model with its provider's ID, Claude its own default
// "default", and Codex the model as it is.
func TestChatModel(t *testing.T) {
	for _, c := range []struct {
		h    Harness
		kind string
		m    string
		want string
	}{
		{OpenCode{}, teammates.KindAnthropicAPI, "claude-opus-5-5", "anthropic/claude-opus-5-5"},
		{OpenCode{}, teammates.KindOpenAIAPI, "gpt-5", "openai/gpt-5"},
		{OpenCode{}, teammates.KindOpenAICompatible, "qwen3", "studio/qwen3"},
		{OpenCode{}, teammates.KindOpenAICompatible, "", ""},
		{Claude{}, teammates.KindClaudeSubscription, "", "default"},
		{Claude{}, teammates.KindAnthropicAPI, "claude-opus-5-5", "claude-opus-5-5"},
		{Codex{}, teammates.KindOpenAIAPI, "gpt-5", "gpt-5"},
	} {
		if got := ChatModel(c.h, Provider{Kind: c.kind}, c.m); got != c.want {
			t.Errorf("%s %s %q = %q; want %q", c.h.Name(), c.kind, c.m, got, c.want)
		}
	}
}

// OpenCode knows an OpenAI-compatible endpoint's models only from its config: the models a
// teammate also offers are there beside the default, so that a chat can switch to them.
func TestOpenCodeListsTheOfferedModels(t *testing.T) {
	p := teammate
	p.Models = []string{"qwen3-small", "llama4"}
	files, err := OpenCode{}.Render(p, Sandbox{Name: "api"}, providers[teammates.KindOpenAICompatible])
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(files, func(f GuestFile) bool { return f.Path == ".config/opencode/opencode.json" })
	var cfg struct {
		Model    string `json:"model"`
		Provider map[string]struct {
			Models map[string]any `json:"models"`
		} `json:"provider"`
	}
	if err := json.Unmarshal([]byte(files[i].Content), &cfg); err != nil {
		t.Fatal(err)
	}
	models := slices.Sorted(maps.Keys(cfg.Provider[compatibleID].Models))
	if cfg.Model != compatibleID+"/qwen3-coder:30b" || strings.Join(models, ",") != "llama4,qwen3-coder:30b,qwen3-small" {
		t.Fatalf("model %q, models %q", cfg.Model, models)
	}
}

// An OpenAI-compatible endpoint's context window reaches the agents, which compact a
// conversation and report how full it is only for a model whose window they know.
func TestCompatibleContextWindow(t *testing.T) {
	provider := providers[teammates.KindOpenAICompatible]
	provider.Context = 131072
	files, err := OpenCode{}.Render(teammate, Sandbox{Name: "api"}, provider)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(files, func(f GuestFile) bool { return f.Path == ".config/opencode/opencode.json" })
	var cfg struct {
		Provider map[string]struct {
			Models map[string]struct {
				Limit *struct {
					Context int `json:"context"`
					Output  int `json:"output"`
				} `json:"limit"`
			} `json:"models"`
		} `json:"provider"`
	}
	if err := json.Unmarshal([]byte(files[i].Content), &cfg); err != nil {
		t.Fatal(err)
	}
	if l := cfg.Provider[compatibleID].Models["qwen3-coder:30b"].Limit; l == nil || l.Context != 131072 || l.Output != 32000 {
		t.Fatalf("limit %+v in %s", l, files[i].Content)
	}
	files, err = Codex{}.Render(teammate, Sandbox{Name: "api"}, provider)
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.IndexFunc(files, func(f GuestFile) bool { return strings.HasSuffix(f.Path, "config.toml") }); i < 0 || !strings.Contains(files[i].Content, "model_context_window = 131072\n") {
		t.Fatalf("codex config %+v", files)
	}

	// Unknown, OpenCode gets no limit, which it would take as a window of 0.
	provider.Context = 0
	files, _ = OpenCode{}.Render(teammate, Sandbox{Name: "api"}, provider)
	i = slices.IndexFunc(files, func(f GuestFile) bool { return f.Path == ".config/opencode/opencode.json" })
	if strings.Contains(files[i].Content, `"limit"`) {
		t.Fatalf("limit without a window: %s", files[i].Content)
	}
	if outputLimit(16384) != 4096 {
		t.Fatalf("output limit of a small window %d", outputLimit(16384))
	}
}

// Claude Code's own artifact and document tools are denied, whatever the provider: what they
// make lands outside Studio, and a teammate's artifacts go in its Studio repository.
func TestClaudeDeniesAccountTools(t *testing.T) {
	for _, kind := range []string{teammates.KindAnthropicAPI, teammates.KindClaudeSubscription, teammates.KindClaudeTerminal} {
		files, err := Claude{}.Render(teammate, Sandbox{Name: "api"}, Provider{Kind: kind})
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(files, func(f GuestFile) bool { return f.Path == ".claude/settings.json" })
		var settings struct {
			Permissions struct {
				DefaultMode string   `json:"defaultMode"`
				Deny        []string `json:"deny"`
			} `json:"permissions"`
		}
		if i < 0 || json.Unmarshal([]byte(files[i].Content), &settings) != nil {
			t.Fatalf("%s: no settings", kind)
		}
		if settings.Permissions.DefaultMode != "bypassPermissions" || !slices.Contains(settings.Permissions.Deny, "mcp__claude-artifacts") ||
			!slices.Contains(settings.Permissions.Deny, "mcp__claude_ai_claude-artifacts") {
			t.Errorf("%s: permissions %+v", kind, settings.Permissions)
		}
	}
}
