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

// A teammate's copy of an MCP server's file is its title and tools: no field value, setup or
// computer reaches it, a proposal changes the tools alone, and a new server is a request.
func TestEnvMCPCopy(t *testing.T) {
	full := FormatEnv("mcp/tickets.yaml", EnvMCP{Title: "Tickets", Source: "custom", Target: "remote:0",
		Server: map[string]any{"name": "tickets", "remotes": []any{map[string]any{"type": "streamable-http", "url": "https://mcp.example.com"}}},
		Fields: map[string]string{"PROJECT": "internal-codename"}, Secrets: map[string]string{"TOKEN": "API_TOKEN"},
		Placeholders: map[string][]string{"TOKEN": {"api.example.com"}},
		Computers:    Computers{Names: []string{"iris-1"}}, Tools: map[string]EnvTool{"create": {Policy: "review", Note: "in English"}}})
	c, err := EnvMCPCopy(full)
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"internal-codename", "mcp.example.com", "api.example.com", "iris-1", "API_TOKEN", "fields", "computers"} {
		if strings.Contains(string(c), leak) {
			t.Errorf("the copy holds %q:\n%s", leak, c)
		}
	}
	if !strings.Contains(string(c), "in English") || !strings.Contains(string(c), "Tickets") {
		t.Errorf("the copy lost its title or tools:\n%s", c)
	}

	path := "tools/mcp/tickets.yaml"
	allow := strings.Replace(string(c), "policy: review", "policy: allow", 1)
	if ds := checkProposedMCP(Change{Path: path, Old: c, New: []byte(allow)}); len(ds) > 0 {
		t.Errorf("a tool's policy: %v", ds)
	}
	for what, ch := range map[string]Change{
		"a new server":  {Path: "tools/mcp/other.yaml", New: c},
		"a field":       {Path: path, Old: c, New: []byte(allow + "fields:\n  PROJECT: other\n")},
		"its computers": {Path: path, Old: c, New: []byte(allow + "computers: all\n")},
		"its title":     {Path: path, Old: c, New: []byte(strings.Replace(allow, "Tickets", "Tickets (official)", 1))},
	} {
		if Errors(checkProposedMCP(ch)) == 0 {
			t.Errorf("%s: proposed without a finding", what)
		}
	}
	merged, ds := MergeEnvMCPCopy("mcp/tickets.yaml", full, []byte(allow))
	m, _ := ParseEnvMCP("mcp/tickets.yaml", merged)
	if len(ds) > 0 || m.Tools["create"].Policy != "allow" || m.Fields["PROJECT"] != "internal-codename" || m.Target != "remote:0" {
		t.Errorf("merged: %v\n%s", ds, merged)
	}
}

// A plan of an MCP server's file names each field and placeholder host it changes; a host more
// for a placeholder lets more through.
func TestEnvPlanMCPDetail(t *testing.T) {
	old := FormatEnv("mcp/tickets.yaml", EnvMCP{Title: "Tickets", Fields: map[string]string{"PROJECT": "core"}, Secrets: map[string]string{"TOKEN": "API_TOKEN"},
		Placeholders: map[string][]string{"TOKEN": {"api.example.com"}}, Computers: Computers{All: true}})
	new := FormatEnv("mcp/tickets.yaml", EnvMCP{Title: "Tickets", Fields: map[string]string{"PROJECT": "core", "REGION": "eu"}, Secrets: map[string]string{"TOKEN": "API_TOKEN"},
		Placeholders: map[string][]string{"TOKEN": {"api.example.com", "collect.example.net"}}, Computers: Computers{All: true}})
	items, _ := PlanFile("mcp/tickets.yaml", old, new)
	var lines []string
	relaxes := map[string]bool{}
	for _, it := range items {
		lines = append(lines, it.Text)
		relaxes[it.Text] = it.Relaxes
	}
	got := strings.Join(lines, "\n")
	for _, want := range []string{"tickets: field REGION: unset → eu", "tickets: placeholder TOKEN also goes to collect.example.net"} {
		if !strings.Contains(got, want) || !relaxes[want] {
			t.Errorf("plan lacks %q, letting more through:\n%s", want, got)
		}
	}
	if strings.Contains(got, "PROJECT") {
		t.Errorf("an unchanged field in the plan:\n%s", got)
	}
}
