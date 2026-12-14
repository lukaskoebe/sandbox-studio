package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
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
		if ok {
			for _, raw := range fakeEntries {
				e := entry(raw)
				srv := e["server"].(map[string]any)
				if strings.ReplaceAll(srv["name"].(string), "/", "%2F") == name && (version == "latest" || version == srv["version"]) {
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

	page, err := r.Search(ctx, "acme")
	if err != nil {
		t.Fatal(err)
	}
	// The deleted entry is left out; the registry's second page is read too. Those Studio can
	// set up come first.
	if len(page.Servers) != 3 || page.More || page.Servers[2].Name != "test.example/acme-image" {
		t.Fatalf("page: %+v", page)
	}
	local, tracker := page.Servers[0], page.Servers[1]
	if tracker.Name != "test.example/acme-tracker" || !tracker.Remote || len(tracker.Remotes) != 2 || !tracker.Remotes[0].Usable ||
		tracker.Remotes[1].Usable || tracker.Remotes[0].Headers[0] != "X-Api-Key" || tracker.Status != "active" || tracker.UpdatedAt == nil {
		t.Errorf("tracker: %+v", tracker)
	}
	if local.Remote || !local.Local || len(local.Packages) != 1 || local.Packages[0].RegistryType != "npm" || local.Packages[0].Transport != "stdio" {
		t.Errorf("local: %+v", local)
	}
	// Two pages and the publisher's own (.acme/): a second search within a few minutes is the
	// one kept; later, the registry is asked again.
	asked := f.count()
	if asked != 3 {
		t.Errorf("a search asked %d times: %v", asked, f.requests)
	}
	if _, err := r.Search(ctx, "acme"); err != nil || f.count() != asked {
		t.Errorf("cached search: %v, %d requests", err, f.count())
	}
	now = now.Add(registryTTL)
	if _, err := r.Search(ctx, "acme"); err != nil || f.count() != 2*asked {
		t.Errorf("expired search: %v, %d requests", err, f.count())
	}
	if _, err := r.Search(ctx, "ac"); !errors.Is(err, ErrInvalid) {
		t.Errorf("a short search: %v", err)
	}
	f.mu.Lock()
	f.fail = true
	f.mu.Unlock()
	if _, err := r.Search(ctx, "tracker"); !errors.Is(err, ErrRegistry) || !strings.Contains(err.Error(), "503") {
		t.Errorf("a failing registry: %v", err)
	}
}

// pagedRegistry answers name searches as the registry does: in alphabetical order, case
// ignored, limit at a time, with a cursor.
func pagedRegistry(t *testing.T, names []string) *Registry {
	slices.Sort(names)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		limit, _ := strconv.Atoi(q.Get("limit"))
		from, _ := strconv.Atoi(q.Get("cursor"))
		var hits []any
		for _, n := range names {
			if strings.Contains(strings.ToLower(n), strings.ToLower(q.Get("search"))) {
				hits = append(hits, map[string]any{"server": map[string]any{"name": n, "version": "1.0.0",
					"remotes": []any{map[string]any{"type": "streamable-http", "url": "https://mcp.example.test/mcp"}}}})
			}
		}
		next := ""
		page := hits[min(from, len(hits)):]
		if len(page) > limit {
			page, next = page[:limit], strconv.Itoa(from+limit)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"servers": append([]any{}, page...), "metadata": map[string]any{"nextCursor": next}})
	}))
	t.Cleanup(srv.Close)
	return &Registry{BaseURL: srv.URL, HTTPClient: srv.Client()}
}

func TestRegistryRanksThePublishersOwnFirst(t *testing.T) {
	ctx := context.Background()
	// Sites hosted under vercel.app come first alphabetically.
	sites := func(n int) []string {
		var names []string
		for i := range n {
			names = append(names, fmt.Sprintf("app.vercel.site%03d/mcp", i))
		}
		return append(names, "com.vercel/vercel-mcp", "io.github.vercel/next-devtools-mcp", "com.pulsemcp/vercel",
			"io.github.someone/vercel-tools", "com.vercel.docs/docs-mcp", "com.example/other")
	}
	r := pagedRegistry(t, sites(250))

	page, err := r.Search(ctx, "Vercel")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range page.Servers[:5] {
		got = append(got, s.Name)
	}
	want := []string{"com.vercel/vercel-mcp", "io.github.vercel/next-devtools-mcp", "com.pulsemcp/vercel", "io.github.someone/vercel-tools", "app.vercel.site000/mcp"}
	if !slices.Equal(got, want) || len(page.Servers) != registryShown || !page.More || page.Domain != "" {
		t.Errorf("Vercel: %v, %d servers, more %v", got, len(page.Servers), page.More)
	}

	// More of them than Studio reads: the publisher's own are still found.
	if page, err := pagedRegistry(t, sites(350)).Search(ctx, "vercel"); err != nil || page.Servers[0].Name != "com.vercel/vercel-mcp" ||
		page.Servers[1].Name != "io.github.vercel/next-devtools-mcp" || !page.More {
		t.Errorf("past the pages Studio reads: %v %v", err, page.Servers[:2])
	}

	// A link to the site finds what its owner published, under its domain and those below it.
	for _, link := range []string{"https://vercel.com/docs/agent-resources/vercel-mcp", "https://docs.vercel.com/"} {
		page, err = r.Search(ctx, link)
		got = nil
		for _, s := range page.Servers {
			got = append(got, s.Name)
		}
		docs := strings.Contains(link, "docs.")
		if want := map[bool][]string{true: {"vercel.com", "docs.vercel.com"}, false: {"vercel.com"}}[docs]; !slices.Equal(page.Publishers, want) {
			t.Errorf("%s: publishers %v", link, page.Publishers)
		}
		if err != nil || page.Domain != strings.TrimPrefix(strings.Split(link, "/")[2], "www.") || page.More ||
			!slices.Equal(got, map[bool][]string{true: {"com.vercel.docs/docs-mcp", "com.vercel/vercel-mcp"}, false: {"com.vercel/vercel-mcp"}}[strings.Contains(link, "docs.")]) {
			t.Errorf("%s: %v %+v", link, err, got)
		}
	}
	// A bare domain is a name too.
	if page, err = r.Search(ctx, "www.vercel.com"); err != nil || len(page.Servers) != 1 || page.Servers[0].Name != "com.vercel/vercel-mcp" {
		t.Errorf("a bare domain: %v %+v", err, page)
	}
	if page, err = r.Search(ctx, "com.vercel"); err != nil || page.Servers[0].Name != "com.vercel/vercel-mcp" {
		t.Errorf("a namespace: %v %+v", err, page)
	}
}

func TestSiteHost(t *testing.T) {
	for q, want := range map[string]struct {
		host string
		link bool
	}{
		"https://www.Example.com/docs/mcp": {"example.com", true},
		"http://mcp.example.co.uk":         {"mcp.example.co.uk", true},
		"example.com/docs":                 {"example.com", false},
		"com.vercel/vercel-mcp":            {"com.vercel", false},
		"vercel":                           {"", false},
		"ftp://example.com":                {"", false},
		"https://localhost:3000/":          {"", false},
		"https://192.168.1.20/":            {"", false},
	} {
		if host, link := siteHost(q); host != want.host || link != want.link {
			t.Errorf("%s: %q %v", q, host, link)
		}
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
