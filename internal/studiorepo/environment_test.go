package studiorepo

import (
	"strings"
	"testing"
)

// Every file Studio writes for an environment reads back without a finding.
func TestEnvFormatsRoundTrip(t *testing.T) {
	files := map[string]any{
		EnvNetworkFile:      EnvNetwork{Level: "guarded", Unknown: "ask", CuratedOff: []string{"npm"}},
		EnvPrivateHostsFile: EnvPrivateHosts{Hosts: []EnvPrivateHost{{Host: "nas.example.local", Ports: []int{443}}}, HostPorts: []int{8123}},
		EnvForgesFile:       EnvForges{Forges: []EnvForge{{Name: "work", Kind: "forgejo", URL: "https://git.example.com"}}},
		EnvSecretsFile: EnvSecrets{Secrets: []EnvSecret{{Name: "API_TOKEN", Hosts: []string{"api.example.com"}, Teammates: []string{"Iris"}}},
			Grants: []EnvGrant{{Secret: "API_TOKEN", Teammate: "Iris"}}},
		EnvNotifyFile: EnvNotify{Server: "chat", Tool: "send", Arguments: map[string]any{"text": "{text}"}, What: "needs"},
		"mcp/tickets.yaml": EnvMCP{Title: "Tickets", Source: "custom", Target: "remote:0",
			Server:    map[string]any{"name": "tickets", "remotes": []any{map[string]any{"type": "streamable-http", "url": "https://mcp.example.com"}}},
			Computers: Computers{Names: []string{"iris-1"}}, Tools: map[string]EnvTool{"create": {Policy: "review", Note: "in English"}}},
	}
	for p, v := range files {
		b := FormatEnv(p, v)
		if _, ds := ParseEnvFile(p, b); len(ds) > 0 {
			t.Errorf("%s: %v\n%s", p, ds, b)
		}
	}
	b := FormatEnvRules([]Rule{{Host: "api.example.com", Ports: []int{443}}, {Host: "ads.example.com", Action: "deny"}})
	if _, ds := ParseEnvRules(b); len(ds) > 0 {
		t.Errorf("rules: %v", ds)
	}
}

// No secret's value goes in the environment's repository: not in secrets.yaml, and not as an MCP
// server's secret field.
func TestEnvSecretValuesRefused(t *testing.T) {
	for _, value := range []string{"value: hunter2", "token: hunter2", "password: hunter2"} {
		_, ds := ParseEnvSecrets([]byte("secrets:\n  - name: API_TOKEN\n    " + value + "\n"))
		if Errors(ds) == 0 || ds[0].Code != CodeSecret {
			t.Errorf("%s: %v", value, ds)
		}
	}
	server := "server:\n  name: tickets\n  remotes:\n    - type: streamable-http\n      url: https://mcp.example.com\n      headers:\n" +
		"        - name: Authorization\n          isSecret: true\n"
	_, ds := ParseEnvMCP("mcp/tickets.yaml", []byte("target: remote:0\n"+server+"fields:\n  Authorization: Bearer hunter2\ncomputers: all\n"))
	if Errors(ds) == 0 || !strings.Contains(ds[0].Message, "never goes in a repository") {
		t.Errorf("a secret field's value: %v", ds)
	}
	ds = Check(Input{Environment: true, Gated: true, Final: []Change{{Path: EnvSecretsFile, New: []byte("secrets:\n  - name: A\n    value: x\n")}}})
	if Errors(ds) == 0 {
		t.Error("the environment's checks took a secret's value")
	}
}

// The plan says what a change does, and which changes let more through.
func TestEnvPlan(t *testing.T) {
	cases := []struct {
		p        string
		old, new string
		want     string
		relaxes  bool
	}{
		{EnvNetworkFile, "level: guarded\nunknown: deny\n", "level: guarded\nunknown: ask\n", "ask", true},
		{EnvNetworkFile, "level: open\nunknown: ask\n", "level: locked\nunknown: ask\n", "locked", false},
		{EnvRulesFile, "rules: []\n", "rules:\n  - host: api.example.com\n", "api.example.com", true},
		{EnvRulesFile, "rules:\n  - host: api.example.com\n", "rules: []\n", "api.example.com", false},
		{"mcp/tickets.yaml", "computers: all\ntools:\n  create:\n    policy: review\n", "computers: all\ntools:\n  create:\n    policy: allow\n", "create", true},
		{"mcp/tickets.yaml", "computers: all\ntools:\n  create:\n    policy: allow\n", "computers: all\ntools:\n  create:\n    policy: off\n", "create", false},
	}
	for _, c := range cases {
		items, ds := PlanFile(c.p, []byte(c.old), []byte(c.new))
		if Errors(ds) > 0 {
			t.Errorf("%s: %v", c.p, ds)
			continue
		}
		text := ""
		for _, it := range items {
			text += it.Text + "\n"
		}
		if !strings.Contains(text, c.want) || Relaxes(items) != c.relaxes {
			t.Errorf("%s %q → %q: %q, relaxes %v", c.p, c.old, c.new, text, Relaxes(items))
		}
	}
}

// A teammate's signed comments in its copy stay when Studio writes the copy again; other
// comments go with the old copy.
func TestCarryComments(t *testing.T) {
	old := []byte(EnvCopyHeader("mcp/tickets.yaml") + "computers: all\ntools:\n  create:\n    policy: review # note (Iris, 2026-12-12): asks every time\n" +
		"  delete:\n    policy: off # just a remark\n")
	src := []byte(EnvCopyHeader("mcp/tickets.yaml") + "computers: all\ntools:\n  create:\n    policy: allow\n  delete:\n    policy: off\n")
	got := string(CarryComments(old, src))
	if !strings.Contains(got, "note (Iris, 2026-12-12): asks every time") || strings.Contains(got, "just a remark") || !strings.Contains(got, "policy: allow") {
		t.Errorf("carried:\n%s", got)
	}
}

// The environment's layout: every file it keeps is a setting, Studio's own files aren't edited,
// and a file outside the layout is refused with a hint.
func TestEnvLayout(t *testing.T) {
	for p, want := range map[string]Class{
		EnvNetworkFile: Gated, EnvRulesFile: Gated, EnvSecretsFile: Gated, "mcp/tickets.yaml": Gated, "README.md": Generated,
	} {
		if ty, ok := EnvTypeOf(p); !ok || ty.Class != want {
			t.Errorf("%s: %v %v, want %v", p, ty.Class, ok, want)
		}
	}
	ds := Check(Input{Environment: true, Gated: true, Final: []Change{{Path: "templates/base.yaml", New: []byte("x: 1\n")}}})
	if Errors(ds) == 0 {
		t.Error("a file outside the layout was taken")
	}
	if EnvCopy("mcp/tickets.yaml") != "tools/mcp/tickets.yaml" || EnvSource("tools/mcp/tickets.yaml") != "mcp/tickets.yaml" || EnvCopy(EnvSecretsFile) != "" {
		t.Error("copies")
	}
}
