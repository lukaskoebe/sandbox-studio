package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeRegistry answers as the MCP Registry's API v0.1 does, from a few entries.
type fakeRegistry struct {
	t   *testing.T
	srv *httptest.Server

	mu       sync.Mutex
	fail     bool
	requests []string
}

var fakeEntries = []string{
	`{"name":"com.atlassian/atlassian-mcp-server","title":"Atlassian Rovo MCP Server","description":"Jira and Confluence.","version":"1.0.0",
	  "remotes":[{"type":"streamable-http","url":"https://mcp.atlassian.com/v2/mcp"}]}`,
	`{"name":"test.example/acme-tracker","title":"Acme Tracker","version":"1.2.0",
	  "remotes":[{"type":"streamable-http","url":"https://mcp.example.test/mcp","headers":[{"name":"X-Api-Key","isRequired":true,"isSecret":true}]},
	             {"type":"streamable-http","url":"http://mcp.example.test/plain"}]}`,
	`{"name":"test.example/acme-local","version":"0.3.1","packages":[{"registryType":"npm","identifier":"@acme/local-mcp","version":"0.3.1","transport":{"type":"stdio"},
	  "environmentVariables":[{"name":"ACME_TOKEN","isRequired":true,"isSecret":true}]}]}`,
	`{"name":"test.example/acme-image","version":"2.0.0","packages":[{"registryType":"oci","identifier":"ghcr.io/acme/mcp","version":"2.0.0","transport":{"type":"stdio"}}]}`,
	`{"name":"ai.smithery/someone-tracker","version":"0.1.0",
	  "remotes":[{"type":"streamable-http","url":"https://server.smithery.ai/tracker","headers":[{"name":"Authorization","value":"Bearer {smithery_api_key}","isRequired":true}]}]}`,
	`{"name":"test.example/acme-gone","version":"0.0.1","remotes":[{"type":"sse","url":"https://gone.example.test/sse"}]}`,
}

func newFakeRegistry(t *testing.T) *fakeRegistry {
	f := &fakeRegistry{t: t}
	entry := func(raw string) map[string]any {
		var s map[string]any
		if err := json.Unmarshal([]byte(raw), &s); err != nil {
			t.Fatal(err)
		}
		status := "active"
		if strings.HasSuffix(s["name"].(string), "-gone") {
			status = "deleted"
		}
		return map[string]any{"server": s, "_meta": map[string]any{"io.modelcontextprotocol.registry/official": map[string]any{
			"status": status, "isLatest": true, "updatedAt": "2026-12-01T10:00:00Z"}}}
	}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.requests = append(f.requests, r.URL.RequestURI())
		fail := f.fail
		f.mu.Unlock()
		if fail {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v0.1/servers" {
			q := r.URL.Query()
			if q.Get("version") != "latest" || q.Get("limit") == "" {
				t.Errorf("search without version=latest and a limit: %s", r.URL)
			}
			list := []any{}
			for _, raw := range fakeEntries {
				e := entry(raw)
				if strings.Contains(e["server"].(map[string]any)["name"].(string), q.Get("search")) {
					list = append(list, e)
				}
			}
			next := ""
			if q.Get("cursor") == "" && q.Get("search") == "acme" {
				next = "page2"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"servers": list, "metadata": map[string]any{"count": len(list), "nextCursor": next}})
			return
		}
		rest, _ := strings.CutPrefix(r.URL.EscapedPath(), "/v0.1/servers/")
		name, version, ok := strings.Cut(rest, "/versions/")
		if ok && version == "latest" {
			for _, raw := range fakeEntries {
				if e := entry(raw); strings.ReplaceAll(e["server"].(map[string]any)["name"].(string), "/", "%2F") == name {
					_ = json.NewEncoder(w).Encode(e)
					return
				}
			}
		}
		http.Error(w, `{"title":"Not Found","status":404}`, http.StatusNotFound)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeRegistry) registry() *Registry {
	return &Registry{BaseURL: f.srv.URL, HTTPClient: f.srv.Client()}
}

// reset forgets what a Registry kept.
func (f *fakeRegistry) reset(r *Registry) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cache = nil
}

func (f *fakeRegistry) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

func TestRegistrySearch(t *testing.T) {
	ctx := context.Background()
	f := newFakeRegistry(t)
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	r := f.registry()
	r.Now = func() time.Time { return now }

	page, err := r.Search(ctx, "acme", "")
	if err != nil {
		t.Fatal(err)
	}
	// The deleted entry is left out.
	if len(page.Servers) != 3 || page.NextCursor != "page2" {
		t.Fatalf("page: %+v", page)
	}
	tracker, local := page.Servers[0], page.Servers[1]
	if tracker.Name != "test.example/acme-tracker" || !tracker.Remote || len(tracker.Remotes) != 2 || !tracker.Remotes[0].Usable ||
		tracker.Remotes[1].Usable || tracker.Remotes[0].Headers[0] != "X-Api-Key" || tracker.Status != "active" || tracker.UpdatedAt == nil {
		t.Errorf("tracker: %+v", tracker)
	}
	if local.Remote || !local.Local || len(local.Packages) != 1 || local.Packages[0].RegistryType != "npm" || local.Packages[0].Transport != "stdio" {
		t.Errorf("local: %+v", local)
	}
	// A second search within a few minutes is the one kept; later, the registry is asked again.
	if _, err := r.Search(ctx, "acme", ""); err != nil || f.count() != 1 {
		t.Errorf("cached search: %v, %d requests", err, f.count())
	}
	now = now.Add(registryTTL)
	if _, err := r.Search(ctx, "acme", ""); err != nil || f.count() != 2 {
		t.Errorf("expired search: %v, %d requests", err, f.count())
	}
	if _, err := r.Search(ctx, "ac", ""); !errors.Is(err, ErrInvalid) {
		t.Errorf("a short search: %v", err)
	}
	f.mu.Lock()
	f.fail = true
	f.mu.Unlock()
	if _, err := r.Search(ctx, "tracker", ""); !errors.Is(err, ErrRegistry) || !strings.Contains(err.Error(), "503") {
		t.Errorf("a failing registry: %v", err)
	}
}

func TestRegistryGetAndParse(t *testing.T) {
	ctx := context.Background()
	f := newFakeRegistry(t)
	r := f.registry()

	s, raw, err := r.Get(ctx, "test.example/acme-tracker", "")
	if err != nil || s.Version != "1.2.0" {
		t.Fatalf("get: %+v %v", s, err)
	}
	if !strings.Contains(f.requests[0], "/v0.1/servers/test.example%2Facme-tracker/versions/latest") {
		t.Errorf("asked %s", f.requests[0])
	}
	// Only the remote Studio reaches is kept.
	p, err := ParseRegistry(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Server.Remotes) != 1 || p.Slug != "acme-tracker" || p.Title != "Acme Tracker" {
		t.Errorf("parsed: %+v", p)
	}
	var kept map[string]any
	if err := json.Unmarshal(p.ServerJSON, &kept); err != nil || kept["name"] != "test.example/acme-tracker" {
		t.Errorf("kept server.json: %s", p.ServerJSON)
	}

	// A header's variable the entry leaves out takes the header's.
	_, raw, err = r.Get(ctx, "ai.smithery/someone-tracker", "latest")
	if err != nil {
		t.Fatal(err)
	}
	p, err = ParseRegistry(raw)
	if err != nil {
		t.Fatal(err)
	}
	if fields := p.Server.Remotes[0].Fields(); len(fields) != 1 || fields[0].Name != "smithery_api_key" || !fields[0].Required {
		t.Errorf("fields: %+v", fields)
	}

	// A package Studio runs in a broker VM; an OCI image it doesn't.
	s, raw, _ = r.Get(ctx, "test.example/acme-local", "")
	if s.Remote || !s.Local || !s.Packages[0].Usable {
		t.Errorf("a package entry: %+v", s)
	}
	p, err = ParseRegistry(raw)
	if err != nil || len(p.Server.Packages) != 1 || len(p.Server.Remotes) != 0 || p.Unusable[0] != "" {
		t.Fatalf("a package entry: %+v %v", p, err)
	}
	if fields := p.Server.Packages[0].Fields(); len(fields) != 1 || fields[0].Name != "ACME_TOKEN" || !fields[0].Secret {
		t.Errorf("the package's fields: %+v", fields)
	}
	s, raw, _ = r.Get(ctx, "test.example/acme-image", "")
	if s.Local || s.Packages[0].Usable || !strings.Contains(s.Packages[0].Unusable, "OCI") {
		t.Errorf("an OCI entry: %+v", s)
	}
	if _, err := ParseRegistry(raw); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "OCI") {
		t.Errorf("an OCI entry: %v", err)
	}
	if _, _, err := r.Get(ctx, "test.example/nothing", ""); !errors.Is(err, ErrInvalid) {
		t.Errorf("an unknown entry: %v", err)
	}
	if _, _, err := r.Get(ctx, "no-slash", ""); !errors.Is(err, ErrInvalid) {
		t.Errorf("a bad name: %v", err)
	}
}
