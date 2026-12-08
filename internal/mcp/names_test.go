package mcp

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// TestInstances: one more server from the same JSON gets the next free name and title, with
// secrets of its own, and a name the user gives that is taken is refused.
func TestInstances(t *testing.T) {
	up := newFakeUpstream(t, "new")
	f := newFixture(t, up)
	first := f.create(up)
	second := f.create(up)
	third := f.create(up)
	if first.Slug != "fake" || second.Slug != "fake-2" || third.Slug != "fake-3" {
		t.Fatalf("slugs %s, %s, %s", first.Slug, second.Slug, third.Slug)
	}
	if first.Title != "fake" || second.Title != "fake (2)" || third.Title != "fake (3)" {
		t.Fatalf("titles %q, %q, %q", first.Title, second.Title, third.Title)
	}
	names := map[string]bool{}
	for _, m := range []store.MCPServer{first, second, third} {
		for field, id := range m.Secrets {
			sec, err := f.st.SecretByID(f.ctx, m.EnvironmentID, id)
			if err != nil {
				t.Fatal(err)
			}
			if names[sec.Name] {
				t.Fatalf("%s's %s shares the secret %s", m.Slug, field, sec.Name)
			}
			names[sec.Name] = true
		}
	}
	if len(names) != 3 || !names["MCP_FAKE_2_X_API_KEY"] {
		t.Fatalf("secrets %v", names)
	}
	// Each keeps its own tools.
	if err := f.st.SetMCPToolPolicy(f.ctx, second.ID, "echo", store.MCPOff); err != nil {
		t.Fatal(err)
	}
	if tool, _ := f.st.MCPTool(f.ctx, first.ID, "echo"); tool.Policy == store.MCPOff {
		t.Fatal("a policy of the second instance changed the first's")
	}
	// A name the user chose that another server has is refused.
	p, err := ParseCustom(fmt.Appendf(nil, `{"mcpServers":{"fake":{"type":"http","url":%q,"headers":{"X-Api-Key":"k"}}}}`, up.url()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Create(f.ctx, f.vault, Setup{EnvironmentID: f.sb.EnvironmentID, Parsed: p, Slug: "fake-2", AssignAll: true}); err == nil {
		t.Fatal("a taken name was given twice")
	}
	// The setup form's suggestion is the next free one.
	if err := f.svc.Suggest(f.ctx, f.sb.EnvironmentID, &p); err != nil || p.Slug != "fake-4" || p.Title != "fake (4)" {
		t.Fatalf("suggested %s %q, %v", p.Slug, p.Title, err)
	}
}

// TestFreeName numbers within 32 characters and steps over the names Studio keeps.
func TestFreeName(t *testing.T) {
	up := newFakeUpstream(t, "new")
	f := newFixture(t, up)
	env := f.sb.EnvironmentID
	long := strings.Repeat("a", 32)
	if _, err := f.st.CreateMCPServer(f.ctx, store.MCPServer{EnvironmentID: env, Slug: long, Title: "Long", Source: "custom",
		ServerJSON: json.RawMessage(`{}`), Target: "remote:0", Auth: "none", Status: "ready"}, nil); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ slug, title, wantSlug, wantTitle string }{
		{"other", "Other", "other", "Other"},
		{long, "Long", strings.Repeat("a", 30) + "-2", "Long (2)"},
		{"studio", "Studio", "studio-2", "Studio"},
		{"watch", "Watch", "watch-2", "Watch"},
	} {
		slug, title, err := f.svc.freeName(f.ctx, env, c.slug, c.title)
		if err != nil || slug != c.wantSlug || title != c.wantTitle {
			t.Errorf("%s: %s %q, %v; want %s %q", c.slug, slug, title, err, c.wantSlug, c.wantTitle)
		}
	}
}
