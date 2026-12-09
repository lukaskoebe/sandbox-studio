package mcp

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// fakePyPI answers /pypi/<name>/<version>/json with the requires-python set for the name.
type fakePyPI struct {
	mu       sync.Mutex
	requires map[string]string
	down     bool
}

func (p *fakePyPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if p.down {
		http.Error(w, "down", http.StatusServiceUnavailable)
		return
	}
	req, ok := p.requires[parts[1]]
	if len(parts) != 4 || !ok {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"info": map[string]any{"name": parts[1], "version": parts[2], "requires_python": req}})
}

func (p *fakePyPI) set(fn func(p *fakePyPI)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	fn(p)
}

func uvxEntry(pkg string) string {
	return `{"mcpServers":{"hub":{"command":"uvx","args":["` + pkg + `"]}}}`
}

// A PyPI release that needs a newer Python than the image's gets one from uv, in the setup's
// commands and the install; one no Python satisfies fails at the setup, and at a reinstall
// before its VM starts. PyPI being down changes nothing.
func TestPackagePython(t *testing.T) {
	f := newFixture(t, newFakeUpstream(t, "new"))
	brokers, guest := f.brokered()
	pypi := &fakePyPI{requires: map[string]string{"home-hub-mcp": "<3.15,>=3.14", "future-mcp": ">=3.99", "plain-mcp": ">=3.10"}}
	srv := httptest.NewServer(pypi)
	defer srv.Close()
	f.svc.Index = &Index{PyPIURL: srv.URL, HTTPClient: srv.Client()}

	p, err := ParseCustom([]byte(uvxEntry("home-hub-mcp==9.4.0")))
	if err != nil {
		t.Fatal(err)
	}
	f.svc.CheckReleases(f.ctx, &p)
	if p.Unusable[0] != "" || p.Pythons[0] != "3.14.10" {
		t.Fatalf("checked %q %q", p.Unusable, p.Pythons)
	}
	if c := ParsedCommand(p, 0); !strings.Contains(strings.Join(c.Install, "\n"), "uv python install --no-bin 3.14.10\n") ||
		!strings.Contains(strings.Join(c.Install, "\n"), "uv venv --python 3.14.10 /opt/mcp/hub/venv") {
		t.Fatalf("commands %q", c.Install)
	}
	m, err := f.svc.Create(f.ctx, f.vault, Setup{EnvironmentID: f.sb.EnvironmentID, Parsed: p, AssignAll: true})
	if err != nil {
		t.Fatal(err)
	}
	m = f.waitInstall(m.ID)
	guest.mu.Lock()
	sent := guest.installs[len(guest.installs)-1]
	guest.mu.Unlock()
	if m.Status != "ready" || sent.Python != "3.14.10" || m.Install.Python != "3.14.10" || m.Install.RequiresPython != "<3.15,>=3.14" {
		t.Fatalf("installed %+v, sent %+v", m.Install, sent)
	}
	if log, _ := f.st.MCPInstallLog(f.ctx, m.EnvironmentID, m.ID); !strings.Contains(log, "home-hub-mcp 9.4.0 needs Python >=3.14,<3.15, which the image's 3.13.5 doesn't satisfy: uv installs CPython 3.14.10") {
		t.Fatalf("log %q", log)
	}

	// The release now needs what no Python offers: the reinstall fails before the VM starts.
	pypi.set(func(p *fakePyPI) { p.requires["home-hub-mcp"] = ">=3.99" })
	f.svc.Index = &Index{PyPIURL: srv.URL, HTTPClient: srv.Client()} // nothing kept
	starts := brokers.starts
	if err := f.svc.Reinstall(f.ctx, m); err != nil {
		t.Fatal(err)
	}
	m = f.waitInstall(m.ID)
	if m.Status != "failed" || !strings.Contains(m.StatusNote, "home-hub-mcp 9.4.0 needs Python >=3.99") || brokers.starts != starts {
		t.Fatalf("unmet reinstall %+v, starts %d → %d", m, starts, brokers.starts)
	}

	// At the setup, a release no Python satisfies is unusable, and Create refuses it.
	p, _ = ParseCustom([]byte(uvxEntry("future-mcp==1.0.0")))
	f.svc.CheckReleases(f.ctx, &p)
	if !strings.HasPrefix(p.Unusable[0], "future-mcp 1.0.0 needs Python >=3.99,") {
		t.Fatalf("unusable %q", p.Unusable)
	}
	if _, err := f.svc.Create(f.ctx, f.vault, Setup{EnvironmentID: f.sb.EnvironmentID, Slug: "future", Parsed: p}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("created an unmet release: %v", err)
	}
	// One PyPI doesn't have is unusable too; with PyPI down, the image's Python stays.
	p, _ = ParseCustom([]byte(uvxEntry("gone-mcp==1.0.0")))
	f.svc.CheckReleases(f.ctx, &p)
	if !strings.Contains(p.Unusable[0], "PyPI has no release 1.0.0 of gone-mcp") {
		t.Fatalf("missing %q", p.Unusable)
	}
	pypi.set(func(p *fakePyPI) { p.down = true })
	p, _ = ParseCustom([]byte(uvxEntry("plain-mcp==2.0.0")))
	f.svc.CheckReleases(f.ctx, &p)
	if p.Unusable[0] != "" || p.Pythons[0] != "" {
		t.Fatalf("PyPI down: %q %q", p.Unusable, p.Pythons)
	}
}

// A release whose requires-python Studio can't read, as one with an epoch, installs on the
// image's Python, as every release did before Studio read it, at the setup and a reinstall, and
// its install log says so. A legacy >=3.6.* reads as >=3.6.
func TestPackagePythonUnreadable(t *testing.T) {
	f := newFixture(t, newFakeUpstream(t, "new"))
	_, guest := f.brokered()
	pypi := &fakePyPI{requires: map[string]string{"epoch-mcp": ">=0!3.9", "legacy-mcp": ">=3.6.*"}}
	srv := httptest.NewServer(pypi)
	defer srv.Close()
	f.svc.Index = &Index{PyPIURL: srv.URL, HTTPClient: srv.Client()}
	for _, c := range []struct{ pkg, note string }{
		{"epoch-mcp", `epoch-mcp 1.0.0 has a requires-python Studio can't read, ">=0!3.9": it installs on the image's Python ` + agentproto.ImagePython},
		{"legacy-mcp", ""},
	} {
		p, err := ParseCustom([]byte(uvxEntry(c.pkg + "==1.0.0")))
		if err != nil {
			t.Fatal(err)
		}
		f.svc.CheckReleases(f.ctx, &p)
		if p.Unusable[0] != "" || p.Pythons[0] != "" {
			t.Fatalf("%s: checked %q %q", c.pkg, p.Unusable, p.Pythons)
		}
		m, err := f.svc.Create(f.ctx, f.vault, Setup{EnvironmentID: f.sb.EnvironmentID, Slug: strings.TrimSuffix(c.pkg, "-mcp"), Parsed: p, AssignAll: true})
		if err != nil {
			t.Fatalf("%s: %v", c.pkg, err)
		}
		for range 2 { // the setup's install, then a reinstall, which reads PyPI again
			m = f.waitInstall(m.ID)
			guest.mu.Lock()
			sent := guest.installs[len(guest.installs)-1]
			guest.mu.Unlock()
			if m.Status != "ready" || sent.Python != "" || m.Install.Python != "" {
				t.Fatalf("%s: installed %+v %q, sent %+v", c.pkg, m.Install, m.StatusNote, sent)
			}
			log, _ := f.st.MCPInstallLog(f.ctx, m.EnvironmentID, m.ID)
			if c.note != "" && !strings.Contains(log, "Sandbox Studio: "+c.note+".\n") || c.note == "" && strings.Contains(log, "Sandbox Studio:") {
				t.Fatalf("%s: log %q", c.pkg, log)
			}
			if err := f.svc.Reinstall(f.ctx, m); err != nil {
				t.Fatal(err)
			}
		}
		f.waitInstall(m.ID)
	}
}

// A reinstall keeps the Python the server's files were pinned with while the release's
// requires-python still allows it, even when a newer Python, or the image's, fits now: on
// another, pip would pick other wheels. One it no longer allows gives way.
func TestReinstallKeepsPython(t *testing.T) {
	f := newFixture(t, newFakeUpstream(t, "new"))
	_, guest := f.brokered()
	pypi := &fakePyPI{requires: map[string]string{"home-hub-mcp": "<3.15,>=3.14"}}
	srv := httptest.NewServer(pypi)
	defer srv.Close()
	f.svc.Index = &Index{PyPIURL: srv.URL, HTTPClient: srv.Client()}
	p, err := ParseCustom([]byte(uvxEntry("home-hub-mcp==9.4.0")))
	if err != nil {
		t.Fatal(err)
	}
	f.svc.CheckReleases(f.ctx, &p)
	m, err := f.svc.Create(f.ctx, f.vault, Setup{EnvironmentID: f.sb.EnvironmentID, Parsed: p, AssignAll: true})
	if err != nil {
		t.Fatal(err)
	}
	if m = f.waitInstall(m.ID); m.Status != "ready" || m.Install.Python != "3.14.10" || m.Install.Integrity == "" {
		t.Fatalf("installed %+v", m.Install)
	}
	for _, c := range []struct{ requires, python, note string }{
		// 3.15.2 is the newest that fits now; the image's 3.13 fits next.
		{">=3.14", "3.14.10", "home-hub-mcp 9.4.0 needs Python >=3.14, which the image's " + agentproto.ImagePython + " doesn't satisfy: uv installs CPython 3.14.10"},
		{">=3.10", "3.14.10", "home-hub-mcp 9.4.0 keeps CPython 3.14.10, which its files were pinned with at the first install: uv installs it"},
		{">=3.15", "3.15.2", "home-hub-mcp 9.4.0 needs Python >=3.15, which the image's " + agentproto.ImagePython + " doesn't satisfy: uv installs CPython 3.15.2"},
	} {
		pypi.set(func(p *fakePyPI) { p.requires["home-hub-mcp"] = c.requires })
		f.svc.Index = &Index{PyPIURL: srv.URL, HTTPClient: srv.Client()} // nothing kept
		if err := f.svc.Reinstall(f.ctx, m); err != nil {
			t.Fatal(err)
		}
		m = f.waitInstall(m.ID)
		guest.mu.Lock()
		sent := guest.installs[len(guest.installs)-1]
		guest.mu.Unlock()
		if m.Status != "ready" || sent.Python != c.python || m.Install.Python != c.python || m.Install.RequiresPython != c.requires {
			t.Fatalf("requires %s: installed %+v %q, sent %q", c.requires, m.Install, m.StatusNote, sent.Python)
		}
		if log, _ := f.st.MCPInstallLog(f.ctx, m.EnvironmentID, m.ID); !strings.HasPrefix(log, "Sandbox Studio: "+c.note+".\n") {
			t.Fatalf("requires %s: log %q", c.requires, log)
		}
	}
}
