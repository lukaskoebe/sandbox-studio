package mcp

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// An npm server moves to the newest release with all it has, and one that breaks goes back.
func TestUpdateVersion(t *testing.T) {
	f := newFixture(t, newFakeUpstream(t, "new"))
	_, guest := f.brokered()
	latest := "1.4.2"
	npm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		version := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		if version == "latest" {
			version = latest
		}
		if version == "7.0.0" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"name": "@acme/tracker", "version": version})
	}))
	defer npm.Close()
	f.svc.Index = &Index{NPMURL: npm.URL, HTTPClient: npm.Client()}
	p, err := ParseCustom([]byte(trackerEntry))
	if err != nil {
		t.Fatal(err)
	}
	m, err := f.svc.Create(f.ctx, f.vault, Setup{EnvironmentID: f.sb.EnvironmentID, Parsed: p, SandboxIDs: []string{f.sb.ID}})
	if err != nil {
		t.Fatal(err)
	}
	m = f.waitInstall(m.ID)
	check := func(version, want, change string) {
		t.Helper()
		if v, err := f.svc.CheckVersion(f.ctx, m, version); err != nil || v.Version != want || v.Change != change {
			t.Errorf("check %q: %+v %v, want %s %s", version, v, err, want, change)
		}
	}
	check("", "1.4.2", UpdateNone)
	latest = "1.4.1" // as when a release was withdrawn
	check("", "1.4.2", UpdateNone)
	check("1.4.1", "1.4.1", UpdateOlder)
	latest = "1.10.0"
	check("", "1.10.0", UpdateNewer)
	for version, why := range map[string]string{"^1.0.0": "exact version", "7.0.0": "no release", "1.4.2": "already", "": "give the version"} {
		if err := f.svc.UpdateVersion(f.ctx, m, version, ""); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), why) {
			t.Errorf("update to %q: %v", version, err)
		}
	}

	guest.set(func(g *fakeGuest) { g.integrity = "sha512-next" })
	if err := f.svc.UpdateVersion(f.ctx, m, "1.10.0", ""); err != nil {
		t.Fatal(err)
	}
	old := m
	m = f.waitInstall(m.ID)
	if m.Status != "ready" || m.Install.Version != "1.10.0" || m.Install.Integrity != "sha512-next" || !strings.Contains(string(m.ServerJSON), `"version":"1.10.0"`) {
		t.Fatalf("updated %s %q %+v %s", m.Status, m.StatusNote, m.Install, m.ServerJSON)
	}
	if m.Secrets["TRACKER_TOKEN"] != old.Secrets["TRACKER_TOKEN"] || m.BrokerID != old.BrokerID || m.AssignAll {
		t.Errorf("the update changed the server's settings: %+v, had %+v", m, old)
	}
	if got := text(call(t, f.connect("tracker", ""), "whoami", nil)); !strings.Contains(got, "--readonly") {
		t.Errorf("a call after the update: %s", got)
	}

	// The next release installs, but its process never lists tools: the old one comes back.
	guest.set(func(g *fakeGuest) { g.broken = "2.0.0" })
	if err := f.svc.UpdateVersion(f.ctx, m, "2.0.0", ""); err != nil {
		t.Fatal(err)
	}
	m = f.waitInstall(m.ID)
	if m.Status != "failed" || m.Install.Version != "1.10.0" || m.Install.Path == "" ||
		!strings.HasPrefix(m.StatusNote, "The update to @acme/tracker 2.0.0 failed, and the server runs @acme/tracker 1.10.0 again: it doesn't list its tools") {
		t.Fatalf("a release that breaks: %s %q %+v", m.Status, m.StatusNote, m.Install)
	}
	if n := len(guest.installs); guest.installs[n-2].Version != "2.0.0" || guest.installs[n-1].Version != "1.10.0" {
		t.Errorf("installs %+v", guest.installs)
	}
	if log, _ := f.st.MCPInstallLog(f.ctx, m.EnvironmentID, m.ID); !strings.Contains(log, "installed @acme/tracker 1.10.0 again") {
		t.Errorf("log %q", log)
	}
	if got := text(call(t, f.connect("tracker", ""), "whoami", nil)); !strings.Contains(got, "--readonly") {
		t.Errorf("a call after going back: %s", got)
	}

	// Studio stops while the next release is installed: the VM may have either, so nothing starts
	// until the recorded version is installed again.
	block := make(chan struct{})
	guest.set(func(g *fakeGuest) { g.block, g.failure, g.kept = block, "no such file", true })
	if err := f.svc.UpdateVersion(f.ctx, m, "3.0.0", ""); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		now, err := f.st.MCPServer(f.ctx, m.EnvironmentID, m.ID)
		if err != nil {
			t.Fatal(err)
		}
		if now.Install.Version != "1.10.0" {
			t.Fatalf("recorded %+v", now.Install)
		}
		if now.Install.Path == "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the old version still counts as installed")
		}
	}
	guest.set(func(g *fakeGuest) { g.block, g.failure, g.kept = nil, "", false })
	close(block)
	if m = f.waitInstall(m.ID); m.Install.Version != "1.10.0" || m.Install.Path == "" || !strings.Contains(m.StatusNote, "still runs @acme/tracker 1.10.0") {
		t.Fatalf("an update that left the old one: %q %+v", m.StatusNote, m.Install)
	}

	off := m
	off.Status = "off"
	if err := f.svc.UpdateVersion(f.ctx, off, "2.0.0", ""); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "is off") {
		t.Errorf("a server that is off: %v", err)
	}
	if _, err := f.svc.CheckVersion(f.ctx, store.MCPServer{Title: "x", Target: "remote:0"}, ""); !errors.Is(err, ErrInvalid) {
		t.Errorf("a remote server: %v", err)
	}
}

func TestSetVersion(t *testing.T) {
	for _, c := range []struct{ pkg, version, want string }{
		{`{"registryType":"npm","identifier":"@acme/x","version":"1.0.0","unknown":7}`, "1.1.0", `{"identifier":"@acme/x","registryType":"npm","unknown":7,"version":"1.1.0"}`},
		{`{"registryType":"oci","identifier":"ghcr.io/acme/x:v1"}`, "latest", `{"identifier":"ghcr.io/acme/x:latest","registryType":"oci"}`},
		{`{"registryType":"oci","identifier":"acme/x","registryBaseUrl":"https://ghcr.io","version":"1.0"}`, "2.0",
			`{"identifier":"ghcr.io/acme/x:2.0","registryBaseUrl":"https://ghcr.io","registryType":"oci"}`},
		{`{"registryType":"oci","identifier":"redis@` + digestOld + `"}`, "7", `{"identifier":"docker.io/library/redis:7","registryType":"oci"}`},
	} {
		out, err := setVersion(json.RawMessage(`{"name":"a/b","packages":[`+c.pkg+`]}`), "package:0", c.version)
		if want := `{"name":"a/b","packages":[` + c.want + `]}`; err != nil || string(out) != want {
			t.Errorf("%s to %s: %s %v, want %s", c.pkg, c.version, out, err, want)
		}
	}
	if _, err := setVersion(json.RawMessage(`{"packages":[{"registryType":"npm","identifier":"x","version":"1.0.0"}]}`), "package:0", "latest"); !errors.Is(err, ErrInvalid) {
		t.Errorf("a range: %v", err)
	}
}

func TestVersionOrder(t *testing.T) {
	for _, c := range []struct {
		registry, a, b string
		want           int
	}{
		{"npm", "1.10.0", "1.9.9", 1}, {"npm", "2.0.0-rc.1", "2.0.0", -1}, {"npm", "2.0.0-rc.10", "2.0.0-rc.9", 1}, {"npm", "1.0.0-1", "1.0.0-a", -1},
		{"npm", "1.0.0+a", "1.0.0", 0}, {"npm", "1.0.0-a", "1.0.0-a.1", -1}, {"pypi", "1.0rc1", "1.0", -1}, {"pypi", "1.0.post1", "1.0", 1}, {"pypi", "2024.10", "2024.9", 1},
	} {
		if got, ok := compareVersions(c.registry, c.a, c.b); !ok || got != c.want {
			t.Errorf("%s %s, %s: %d %v, want %d", c.registry, c.a, c.b, got, ok, c.want)
		}
	}
	tags := []string{"latest", "v0.1.0", "v0.2.0", "0.9.0", "v0.10.0-alpine", "v1", "v0.3", "v0.10.0", "v99.0.0-rc1", "20261101", "v0.9.0"}
	for have, want := range map[string]string{"v0.1.0": "v0.10.0", "v0.9.0-alpine": "v0.10.0-alpine", "v0.1": "v0.3", "v0.11.0": "v0.11.0"} {
		if got := newestTag(have, tags); got != want {
			t.Errorf("newest for %s: %s, want %s", have, got, want)
		}
	}
	if looksLikeVersion("7") || looksLikeVersion("latest") || !looksLikeVersion("3.12-alpine") {
		t.Error("what looks like a version")
	}
}
