package mcp

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

func TestExtraNames(t *testing.T) {
	for _, name := range []string{"HOMEASSISTANT_URL", "hub_token", "_X", "A1"} {
		if err := CheckExtraEnv(name); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, name := range []string{"", "1A", "A-B", "A B", strings.Repeat("A", 129), "PATH", "path", "HOME", "USER", "SHELL",
		"LD_PRELOAD", "DYLD_INSERT_LIBRARIES", "PYTHONPATH", "PYTHONWARNINGS", "NODE_OPTIONS", "NODE_PATH", "NPM_CONFIG_REGISTRY",
		"npm_config_registry", "UV_INDEX_URL", "MISE_DATA_DIR", "STUDIO_MCP", "HTTPS_PROXY", "SSL_CERT_FILE", "NODE_TLS_REJECT_UNAUTHORIZED",
		"BASH_FUNC_x%%", "BASH_ENV"} {
		if err := CheckExtraEnv(name); err == nil {
			t.Errorf("%q was taken", name)
		}
	}
	for _, name := range []string{"X-Api-Key", "Authorization", "X_Trace"} {
		if err := CheckExtraHeader(name, false); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, name := range []string{"", "X Api", "X:Y", "Host", "host", "Content-Length", "Connection", "Transfer-Encoding", "Mcp-Session-Id",
		"mcp-protocol-version", "Cookie", "Upgrade", "Te", "Proxy-Authorization", "Keep-Alive", "User-Agent"} {
		if err := CheckExtraHeader(name, false); err == nil {
			t.Errorf("%q was taken", name)
		}
	}
	if err := CheckExtraHeader("authorization", true); err == nil {
		t.Error("Authorization was taken next to Studio's sign-in")
	}
}

// openEntry is a remote server whose entry declares nothing: its key is an extra header.
func openEntry(up *fakeUpstream) string {
	return fmt.Sprintf(`{"mcpServers":{"open":{"type":"http","url":%q}}}`, up.url())
}

// A remote server's extra headers reach it, a secret one from a secret Studio keeps; they
// change, flip and go; names Studio manages or the entry declares are refused.
func TestRemoteExtraHeaders(t *testing.T) {
	up := newFakeUpstream(t, "new")
	f := newFixture(t, up)
	p, err := ParseCustom([]byte(openEntry(up)))
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Server.Remotes) != 1 || len(p.Server.Remotes[0].Fields()) != 0 {
		t.Fatalf("parsed %+v", p.Server)
	}
	key := store.MCPExtra{Kind: store.MCPExtraHeader, Name: "X-Api-Key", Secret: true}
	for _, bad := range [][]store.MCPExtra{
		{{Kind: store.MCPExtraHeader, Name: "Mcp-Session-Id"}},
		{{Kind: store.MCPExtraHeader, Name: "Host"}},
		{{Kind: store.MCPExtraEnv, Name: "HUB_TOKEN"}},
		{key, {Kind: store.MCPExtraHeader, Name: "x-api-key"}},
		{{Kind: "cookie", Name: "a"}},
	} {
		if _, err := f.svc.Create(f.ctx, f.vault, Setup{EnvironmentID: f.sb.EnvironmentID, Parsed: p, Extras: bad,
			Values: map[string]string{"header:" + bad[0].Name: "v"}}); err == nil {
			t.Fatalf("extras %+v were taken", bad)
		}
	}
	if _, err := f.svc.Create(f.ctx, f.vault, Setup{EnvironmentID: f.sb.EnvironmentID, Parsed: p, Extras: []store.MCPExtra{key}}); err == nil ||
		!strings.Contains(err.Error(), "header X-Api-Key needs a value") {
		t.Fatalf("an extra without a value: %v", err)
	}
	m, err := f.svc.Create(f.ctx, f.vault, Setup{EnvironmentID: f.sb.EnvironmentID, Parsed: p, AssignAll: true, Extras: []store.MCPExtra{key},
		Values: map[string]string{"header:X-Api-Key": "secret-value-123"}})
	if err != nil {
		t.Fatal(err)
	}
	id := m.Secrets["header:X-Api-Key"]
	// An extra secret leaves the sign-in to OAuth: only a declared field or Authorization is
	// the server's own.
	if m.Auth != "none" || id == "" || len(m.FieldValues) != 0 || !slices.Equal(m.Extras, []store.MCPExtra{key}) || !CanSignIn(m) {
		t.Fatalf("created %+v", m)
	}
	if sec, err := f.st.SecretByID(f.ctx, m.EnvironmentID, id); err != nil || !sec.StudioOnly || sec.Note != "Header X-Api-Key of MCP server open" ||
		sec.Name != "MCP_OPEN_HEADER_X_API_KEY" {
		t.Fatalf("its secret %+v %v", sec, err)
	}
	if got, _ := f.st.MCPServer(f.ctx, m.EnvironmentID, m.ID); !slices.Equal(got.Extras, m.Extras) {
		t.Fatalf("stored extras %+v", got.Extras)
	}

	cs := f.connect("open", "")
	if got := toolNames(t, cs); len(got) == 0 {
		t.Fatal("no tools")
	}
	last := func() http.Header { h := up.headers(); return h[len(h)-1] }
	call(t, cs, "echo", map[string]any{"text": "a"})
	if h := last(); h.Get("X-Api-Key") != "secret-value-123" || h.Get("Authorization") != "" || h.Get("Cookie") != "" {
		t.Fatalf("the upstream got %v", h)
	}

	// A plain header joins; the declared-looking one stays a secret.
	trace := store.MCPExtra{Kind: store.MCPExtraHeader, Name: "X-Trace"}
	if _, err := f.svc.Update(f.ctx, f.vault, m, Change{Extras: &[]store.MCPExtra{key, trace}}); err == nil {
		t.Fatal("a new extra without a value was taken")
	}
	if _, err := f.svc.Update(f.ctx, f.vault, m, Change{Extras: &[]store.MCPExtra{key, {Kind: store.MCPExtraHeader, Name: "Connection"}},
		Values: map[string]string{"header:Connection": "close"}}); err == nil {
		t.Fatal("Connection was taken")
	}
	if m, err = f.svc.Update(f.ctx, f.vault, m, Change{Extras: &[]store.MCPExtra{key, trace}, Values: map[string]string{"header:X-Trace": "on"}}); err != nil {
		t.Fatal(err)
	}
	if m.FieldValues["header:X-Trace"] != "on" || m.Secrets["header:X-Api-Key"] != id || m.Auth != "none" || !CanSignIn(m) {
		t.Fatalf("updated %+v", m)
	}
	cs = f.connect("open", "")
	call(t, cs, "echo", map[string]any{"text": "b"})
	if h := last(); h.Get("X-Trace") != "on" || h.Get("X-Api-Key") != "secret-value-123" {
		t.Fatalf("the upstream got %v", h)
	}

	// The secret turns into a value: Studio's secret goes. A wrong one changes nothing.
	plainKey := store.MCPExtra{Kind: store.MCPExtraHeader, Name: "X-Api-Key"}
	if _, err := f.svc.Update(f.ctx, f.vault, m, Change{Extras: &[]store.MCPExtra{plainKey, trace}, Values: map[string]string{"header:X-Api-Key": "wrong"}}); err == nil {
		t.Fatal("a key the server refuses was taken")
	}
	if m, err = f.svc.Update(f.ctx, f.vault, m, Change{Extras: &[]store.MCPExtra{plainKey, trace}, Values: map[string]string{"header:X-Api-Key": "secret-value-123"}}); err != nil {
		t.Fatal(err)
	}
	if m.FieldValues["header:X-Api-Key"] != "secret-value-123" || len(m.Secrets) != 0 || m.Auth != "none" {
		t.Fatalf("flipped %+v", m)
	}
	if _, err := f.st.SecretByID(f.ctx, m.EnvironmentID, id); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the old secret: %v", err)
	}
	// Removing the trace drops its value.
	if m, err = f.svc.Update(f.ctx, f.vault, m, Change{Extras: &[]store.MCPExtra{plainKey}}); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.FieldValues["header:X-Trace"]; ok || len(m.Extras) != 1 {
		t.Fatalf("after the removal %+v", m)
	}
	// A value for an extra the server doesn't have is refused.
	if _, err := f.svc.Update(f.ctx, f.vault, m, Change{Values: map[string]string{"header:X-Trace": "on"}}); err == nil ||
		!strings.Contains(err.Error(), "no header X-Trace") {
		t.Fatalf("a value of a removed extra: %v", err)
	}

	// An entry that declares X-Api-Key takes no extra of that name.
	declared := f.create(up)
	if _, err := f.svc.Update(f.ctx, f.vault, declared, Change{Extras: &[]store.MCPExtra{{Kind: store.MCPExtraHeader, Name: "x-api-key"}},
		Values: map[string]string{"header:x-api-key": "v"}}); err == nil || !strings.Contains(err.Error(), "declares it") {
		t.Fatalf("a declared header as an extra: %v", err)
	}
}

// With Studio's sign-in, Authorization is the sign-in's: an extra can't be one, and one kept
// from before isn't sent.
func TestExtraAuthorization(t *testing.T) {
	r := Remote{Type: "streamable-http", URL: "https://mcp.example.com/mcp"}
	list := []store.MCPExtra{{Kind: store.MCPExtraHeader, Name: "Authorization", Secret: true}, {Kind: store.MCPExtraHeader, Name: "X-Org"}}
	values := map[string]string{"header:Authorization": "Bearer t", "header:X-Org": "atlas"}
	_, h, err := resolveServer(r, list, values, false)
	if err != nil || h.Get("Authorization") != "Bearer t" || h.Get("X-Org") != "atlas" {
		t.Fatalf("without a sign-in %v %v", h, err)
	}
	_, h, err = resolveServer(r, list, values, true)
	if err != nil || h.Get("Authorization") != "" || h.Get("X-Org") != "atlas" {
		t.Fatalf("with a sign-in %v %v", h, err)
	}
	sj := []byte(`{"name":"com.example/hub","version":"1.0.0","remotes":[{"type":"streamable-http","url":"https://mcp.example.com/mcp"}]}`)
	m := store.MCPServer{Target: Target(0), ServerJSON: sj, Auth: "oauth"}
	if err := checkExtras(m, list); err == nil || !strings.Contains(err.Error(), "sign-in") {
		t.Fatalf("Authorization next to a sign-in: %v", err)
	}
	m.Auth = "none"
	if err := checkExtras(m, list); err != nil {
		t.Fatal(err)
	}
	if m.Extras = list; CanSignIn(m) {
		t.Fatal("a server that sends its own Authorization offers a sign-in")
	}
	if _, _, err := resolveServer(r, list, map[string]string{"header:X-Org": "a\x7fb"}, false); err == nil {
		t.Fatal("a control character went into a header")
	}
}

// A package server's extra variables reach its processes, a secret one's value or
// placeholder, and are masked in its command; they stay through a reinstall, and a change
// starts its processes again with them.
func TestPackageExtraEnv(t *testing.T) {
	f := newFixture(t, newFakeUpstream(t, "new"))
	_, guest := f.brokered()
	p, err := ParseCustom([]byte(trackerEntry))
	if err != nil {
		t.Fatal(err)
	}
	hubURL := store.MCPExtra{Kind: store.MCPExtraEnv, Name: "HUB_URL"}
	hubToken := store.MCPExtra{Kind: store.MCPExtraEnv, Name: "HUB_TOKEN", Secret: true}
	base := map[string]string{"TRACKER_TOKEN": "tok-value-1234", "TRACKER_KEY": "key-value-5678"}
	for _, bad := range []store.MCPExtra{{Kind: store.MCPExtraEnv, Name: "PATH"}, {Kind: store.MCPExtraEnv, Name: "PYTHONPATH"},
		{Kind: store.MCPExtraEnv, Name: "LD_PRELOAD"}, {Kind: store.MCPExtraEnv, Name: "TRACKER_TOKEN"}, {Kind: store.MCPExtraEnv, Name: "9LIVES"},
		{Kind: store.MCPExtraHeader, Name: "X-Api-Key"}} {
		if _, err := f.svc.Create(f.ctx, f.vault, Setup{EnvironmentID: f.sb.EnvironmentID, Parsed: p, Extras: []store.MCPExtra{bad},
			Values: map[string]string{bad.Field(): "v"}}); err == nil {
			t.Fatalf("%+v was taken", bad)
		}
	}
	m, err := f.svc.Create(f.ctx, f.vault, Setup{EnvironmentID: f.sb.EnvironmentID, Parsed: p, AssignAll: true, Extras: []store.MCPExtra{hubURL, hubToken},
		Values: map[string]string{"env:HUB_URL": "https://homeassistant.example:8123", "env:HUB_TOKEN": "hub-token-999"}})
	if err != nil {
		t.Fatal(err)
	}
	m = f.waitInstall(m.ID)
	if m.Status != "ready" || m.FieldValues["env:HUB_URL"] != "https://homeassistant.example:8123" || m.Secrets["env:HUB_TOKEN"] == "" {
		t.Fatalf("installed %+v", m)
	}
	starts := guest.startList()
	env := starts[len(starts)-1].Env
	if env["HUB_URL"] != "https://homeassistant.example:8123" || env["HUB_TOKEN"] != "hub-token-999" || env["TRACKER_TOKEN"] != base["TRACKER_TOKEN"] {
		t.Fatalf("the listing process got %v", env)
	}
	if strings.Contains(strings.Join(starts[len(starts)-1].Command, " "), "hub-token-999") {
		t.Fatal("the secret is on the command line")
	}
	cmd, ok := ServerCommand(m)
	if !ok || cmd.Env["HUB_TOKEN"] != "****" || cmd.Env["HUB_URL"] != "https://homeassistant.example:8123" {
		t.Fatalf("command %+v", cmd)
	}
	fields, _ := serverFields(m)
	if i := slices.IndexFunc(fields, func(f SetupField) bool { return f.Name == "env:HUB_TOKEN" }); i < 0 || !fields[i].Secret || fields[i].In != "env" {
		t.Fatalf("fields %+v", fields)
	}

	// Placeholder mode, and the URL changes: the next call's process gets both.
	cs := f.connect("tracker", "")
	call(t, cs, "whoami", nil)
	n := len(guest.startList())
	m, err = f.svc.Update(f.ctx, f.vault, m, Change{Extras: &[]store.MCPExtra{hubURL, hubToken}, Values: map[string]string{"env:HUB_URL": "https://hub.example.com"},
		Placeholders: map[string][]string{"env:HUB_TOKEN": {"homeassistant.example"}}})
	if err != nil {
		t.Fatal(err)
	}
	ph := m.Placeholders["env:HUB_TOKEN"]
	if !strings.HasPrefix(ph, "studio-") || !slices.Equal(m.PlaceholderHosts["env:HUB_TOKEN"], []string{"homeassistant.example"}) {
		t.Fatalf("placeholder %+v", m)
	}
	cs = f.connect("tracker", "")
	call(t, cs, "whoami", nil)
	starts = guest.startList()
	if len(starts) <= n {
		t.Fatal("the change didn't start a new process")
	}
	if env := starts[len(starts)-1].Env; env["HUB_URL"] != "https://hub.example.com" || env["HUB_TOKEN"] != ph {
		t.Fatalf("after the change the process got %v", env)
	}

	// A reinstall keeps the extras and their values.
	if err := f.svc.Reinstall(f.ctx, m); err != nil {
		t.Fatal(err)
	}
	if m = f.waitInstall(m.ID); !slices.Equal(m.Extras, []store.MCPExtra{hubURL, hubToken}) || m.FieldValues["env:HUB_URL"] != "https://hub.example.com" ||
		m.Secrets["env:HUB_TOKEN"] == "" || m.Placeholders["env:HUB_TOKEN"] != ph {
		t.Fatalf("after a reinstall %+v", m)
	}

	// Removing the token drops its secret and placeholder.
	id := m.Secrets["env:HUB_TOKEN"]
	if m, err = f.svc.Update(f.ctx, f.vault, m, Change{Extras: &[]store.MCPExtra{hubURL}}); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Secrets["env:HUB_TOKEN"]; ok || m.Placeholders["env:HUB_TOKEN"] != "" || len(m.Extras) != 1 {
		t.Fatalf("after the removal %+v", m)
	}
	if _, err := f.st.SecretByID(f.ctx, m.EnvironmentID, id); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the token's secret: %v", err)
	}
	if _, err := f.svc.Update(f.ctx, f.vault, m, Change{Extras: &[]store.MCPExtra{hubURL, {Kind: store.MCPExtraEnv, Name: "NODE_OPTIONS"}},
		Values: map[string]string{"env:NODE_OPTIONS": "--require x"}}); err == nil {
		t.Fatal("NODE_OPTIONS was taken")
	}
}
