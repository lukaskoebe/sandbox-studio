package mcp

import (
	"errors"
	"testing"
)

func TestParseCustom(t *testing.T) {
	// A Claude-style entry: ${VAR} headers become fields, secret by name; a literal one is the
	// header's own value.
	p, err := ParseCustom([]byte(`{"mcpServers":{"Jira Cloud":{"type":"http","url":"https://mcp.example.com/v1",
		"headers":{"Authorization":"Bearer ${JIRA_TOKEN}","X-Team":"core-team"}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if p.Slug != "jira-cloud" || len(p.Server.Remotes) != 1 || p.Server.Remotes[0].Type != "streamable-http" {
		t.Fatalf("parsed %+v", p)
	}
	fields := p.Server.Remotes[0].Fields()
	if len(fields) != 1 || fields[0].Name != "JIRA_TOKEN" || !fields[0].Secret || len(p.Values) != 0 {
		t.Fatalf("fields %+v, values %v", fields, p.Values)
	}
	u, h, err := resolve(p.Server.Remotes[0], map[string]string{"JIRA_TOKEN": "t0k3n"})
	if err != nil || u != "https://mcp.example.com/v1" || h.Get("Authorization") != "Bearer t0k3n" || h.Get("X-Team") != "core-team" {
		t.Fatalf("resolved %s %v %v", u, h, err)
	}

	// A server.json with a URL variable.
	p, err = ParseCustom([]byte(`{"name":"io.example/tracker","title":"Tracker","remotes":[{"type":"sse","url":"https://{tenant}.example.com/sse",
		"variables":{"tenant":{"isRequired":true,"choices":["acme","initech"]}}}]}`))
	if err != nil || p.Title != "Tracker" || p.Server.Remotes[0].Type != "sse" {
		t.Fatalf("server.json: %+v, %v", p, err)
	}
	r := p.Server.Remotes[0]
	if _, err := CheckValues(r, nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a missing required field: %v", err)
	}
	if _, err := CheckValues(r, map[string]string{"tenant": "evil.com/x"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a value off the choices: %v", err)
	}

	for name, raw := range map[string]string{
		"stdio":        `{"mcpServers":{"x":{"command":"npx","args":["x"]}}}`,
		"packages":     `{"name":"x","packages":[{"registryType":"npm","identifier":"x"}]}`,
		"plain http":   `{"mcpServers":{"x":{"type":"http","url":"http://mcp.example.com"}}}`,
		"userinfo":     `{"mcpServers":{"x":{"type":"http","url":"https://a:b@mcp.example.com"}}}`,
		"two servers":  `{"mcpServers":{"x":{"url":"https://a.example.com"},"y":{"url":"https://b.example.com"}}}`,
		"Host header":  `{"mcpServers":{"x":{"url":"https://a.example.com","headers":{"Host":"evil"}}}}`,
		"not JSON":     `{`,
		"no transport": `{"name":"x"}`,
	} {
		if _, err := ParseCustom([]byte(raw)); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestHostLabel(t *testing.T) {
	for host, want := range map[string]string{
		"www.name.app":           "name",
		"mcp.example.com":        "example",
		"api.foo.co.uk":          "foo",
		"tools.example.com":      "example",
		"Example.COM.":           "example",
		"mcp.name.github.io":     "name",
		"mcp-login.example.test": "example",
		"localhost":              "localhost",
		"mcp.localhost":          "localhost",
		"api.mcp.internal":       "internal",
		"10.0.0.5":               "10",
		"::1":                    "::1",
		"mcp":                    "mcp",
	} {
		if got := hostLabel(host); got != want {
			t.Errorf("hostLabel(%q) = %q, want %q", host, got, want)
		}
	}
	p, err := ParseCustom([]byte("https://www.name.app/api/mcp"))
	if err != nil || p.Slug != "name" || p.Title != "name" {
		t.Fatalf("parsed as %+v, %v", p, err)
	}
}
