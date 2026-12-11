package mcp

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestParseLinkRef(t *testing.T) {
	for _, c := range []struct {
		in   string
		want linkRef
	}{
		{"https://github.com/example/chat-mcp-server", linkRef{gitHub: true, owner: "example", repo: "chat-mcp-server", ref: "HEAD"}},
		{"github.com/example/chat-mcp-server.git#readme", linkRef{gitHub: true, owner: "example", repo: "chat-mcp-server", ref: "HEAD"}},
		{"git+https://github.com/example/chat-mcp-server.git", linkRef{gitHub: true, owner: "example", repo: "chat-mcp-server", ref: "HEAD"}},
		{"git@github.com:example/chat-mcp-server.git", linkRef{gitHub: true, owner: "example", repo: "chat-mcp-server", ref: "HEAD"}},
		{"example/chat-mcp-server", linkRef{gitHub: true, owner: "example", repo: "chat-mcp-server", ref: "HEAD"}},
		{"https://github.com/example/servers/tree/main/src/time", linkRef{gitHub: true, owner: "example", repo: "servers", ref: "main", dir: "src/time"}},
		{"https://github.com/example/servers/blob/v2/docs/usage.md", linkRef{gitHub: true, owner: "example", repo: "servers", ref: "v2", file: "docs/usage.md"}},
		{"https://github.com/example/servers/blob/main/src/time/pyproject.toml", linkRef{gitHub: true, owner: "example", repo: "servers", ref: "main", dir: "src/time"}},
		{"https://www.npmjs.com/package/@example/weather-mcp/v/2.0.0", linkRef{registry: "npm", pkg: "@example/weather-mcp", version: "2.0.0"}},
		{"npmjs.com/package/chat-mcp-server", linkRef{registry: "npm", pkg: "chat-mcp-server"}},
		{"npm:chat-mcp-server@latest", linkRef{registry: "npm", pkg: "chat-mcp-server"}},
		{"pypi:notes-mcp==0.4.2", linkRef{registry: "pypi", pkg: "notes-mcp", version: "0.4.2"}},
		{"https://pypi.org/project/notes-mcp/0.4.2/", linkRef{registry: "pypi", pkg: "notes-mcp", version: "0.4.2"}},
		{"notes-mcp==0.4.2", linkRef{registry: "pypi", pkg: "notes-mcp", version: "0.4.2"}},
		{" chat-mcp-server ", linkRef{pkg: "chat-mcp-server"}},
		{"@example/weather-mcp@2.0.0", linkRef{pkg: "@example/weather-mcp", version: "2.0.0"}},
		{" https://tools.example.com/api/mcp ", linkRef{endpoint: "https://tools.example.com/api/mcp"}},
	} {
		got, err := parseLinkRef(c.in)
		if err != nil || got != c.want {
			t.Errorf("%q: %+v, %v", c.in, got, err)
		}
	}
	for _, in := range []string{"", "https://user:secret@tools.example.com/mcp", "https://github.com/example", "https://github.com/../etc",
		"https://github.com/example/repo/tree/main/../../etc", "file:///etc/passwd", "ftp://github.com/example/repo",
		"not a package!", "chat-mcp-server@^1.0", "https://www.npmjs.com/~someone", "a/b/c"} {
		if _, err := parseLinkRef(in); !errors.Is(err, ErrInvalid) {
			t.Errorf("%q: %v", in, err)
		}
	}
}

func TestDocEntries(t *testing.T) {
	entries := docEntries(string(indexFixture(t, "readme.md")))
	var got []string
	for _, e := range entries {
		got = append(got, e.name+" | "+e.label)
	}
	want := []string{"chat | Option 1: a user token", "chat | Option 2: Docker", "chat | Option 3: through a proxy", "chat-remote | VS Code", "chat-py | Python"}
	if !slices.Equal(got, want) {
		t.Errorf("entries\n%q\nwant\n%q", got, want)
	}
	if links := docLinks(linkRef{owner: "example", repo: "chat-mcp-server"}, "README.md", string(indexFixture(t, "readme.md"))); !slices.Equal(links, []string{"docs/02-installation.md", "docs/03-usage.md"}) {
		t.Errorf("links %q", links)
	}
	md := "See [usage](../outside.md), [it](/docs/a.md#top), [again](docs/a.md), [img](x.png), " +
		"[abs](https://github.com/example/repo/blob/main/docs/b.md), [other](https://github.com/someone/else/blob/main/c.md)"
	if links := docLinks(linkRef{owner: "example", repo: "repo"}, "README.md", md); !slices.Equal(links, []string{"docs/a.md", "docs/b.md"}) {
		t.Errorf("links %q", links)
	}
}

func TestReadPyproject(t *testing.T) {
	name, desc, scripts := readPyproject(string(indexFixture(t, "pyproject.toml")))
	if name != "notes-mcp" || desc != "Notes over MCP" || !slices.Equal(scripts, []string{"notes-mcp-server"}) {
		t.Errorf("%q %q %q", name, desc, scripts)
	}
	if name, _, _ := readPyproject("[tool.poetry]\nname = \"poetry-mcp\"\n"); name != "poetry-mcp" {
		t.Errorf("poetry %q", name)
	}
	if name, _ := readPackageJSON([]byte(`{"name":"tools","private":true}`)); name != "" {
		t.Errorf("private %q", name)
	}
}

// linkIndex serves npm, PyPI and GitHub's files for the lookups' tests.
func linkIndex(t *testing.T) *Index {
	t.Helper()
	readme := indexFixture(t, "readme.md")
	files := map[string][]byte{
		"/chat-mcp-server/latest":                    indexFixture(t, "npm-release.json"),
		"/-/v1/search":                               indexFixture(t, "npm-search.json"),
		"/pypi/chat-mcp-py/json":                     []byte(`{"info":{"name":"chat-mcp-py","version":"0.2.0","summary":"Chat, in Python"}}`),
		"/pypi/notes-mcp/json":                       []byte(`{"info":{"name":"notes-mcp","version":"0.4.2","summary":"Notes over MCP","project_urls":{"Source":"https://github.com/example/notes"}}}`),
		"/example/chat-mcp-server/HEAD/README.md":    readme,
		"/example/linked/HEAD/README.md":             []byte("# Linked\n\nSee [usage](docs/usage.md).\n"),
		"/example/linked/HEAD/docs/usage.md":         readme,
		"/example/linked/main/docs/usage.md":         readme,
		"/example/weather/HEAD/server.json":          indexFixture(t, "server.json"),
		"/example/notes/HEAD/pyproject.toml":         indexFixture(t, "pyproject.toml"),
		"/example/other/HEAD/package.json":           []byte(`{"name":"chat-mcp-server","description":"Not the one"}`),
		"/example/private-tools/HEAD/package.json":   []byte(`{"name":"tools","private":true}`),
		"/example/private-tools/HEAD/docs/usage.md":  readme,
		"/example/unpublished/HEAD/package.json":     []byte(`{"name":"never-published-missing"}`),
		"/example/unpublished/HEAD/README.md":        []byte("No blocks here.\n"),
		"/example/chat-mcp-server/HEAD/package.json": []byte(`{"name":"chat-mcp-server"}`),
		"/example/notes-local/HEAD/README.md": []byte("# Notes\n\n```json\n" +
			`{"mcpServers": {"notes": {"command": "node", "args": ["/path/to/notes-local/build/index.js"], "env": {"NOTES_TOKEN": "tok-..."}}}}` + "\n```\n"),
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/-/v1/search" && !strings.Contains(r.URL.Query().Get("text"), "keywords:mcp") {
			http.Error(w, "want keywords:mcp", http.StatusBadRequest)
			return
		}
		if b := files[r.URL.EscapedPath()]; b != nil {
			_, _ = w.Write(b)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	return &Index{NPMURL: srv.URL, PyPIURL: srv.URL, GitHubRaw: srv.URL, HTTPClient: srv.Client()}
}

func draftTitles(l LinkLookup) []string {
	var out []string
	for _, d := range l.Drafts {
		out = append(out, d.From+": "+d.Title)
	}
	return out
}

func TestLookupGitHub(t *testing.T) {
	x := linkIndex(t)
	ctx := context.Background()

	l, err := x.Lookup(ctx, "https://github.com/example/chat-mcp-server")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"README.md: npx -y chat-mcp-server@1.3.0 --transport stdio",
		"README.md: https://chat.example.com/mcp",
		"README.md: uvx --from chat-mcp-py==0.2.0 chat-mcp",
	}
	if !slices.Equal(draftTitles(l), want) {
		t.Fatalf("drafts %q", draftTitles(l))
	}
	first := l.Drafts[0]
	if first.Label != "Option 1: a user token" || !slices.Equal(first.Fields, []string{"CHAT_USER_TOKEN"}) ||
		!slices.Contains(first.Notes, "Pinned chat-mcp-server to 1.3.0: the example runs latest") {
		t.Errorf("first %+v", first)
	}
	if l.Drafts[1].Label != "VS Code" || !slices.Equal(l.Drafts[1].Fields, []string{"CHAT_KEY"}) {
		t.Errorf("remote %+v", l.Drafts[1])
	}
	for _, d := range l.Drafts {
		// An example's values are examples: they become fields, never values.
		if strings.Contains(d.JSON, "xoxp") || strings.Contains(d.JSON, `"https://chat.example.com"`) {
			t.Errorf("an example's value is kept: %s", d.JSON)
		}
		p, err := ParseCustom([]byte(d.JSON))
		if err != nil || len(p.Values) != 0 {
			t.Errorf("%s: %+v, %v", d.Title, p.Values, err)
		}
	}
	var why []string
	for _, s := range l.Skipped {
		why = append(why, s.Label+": "+s.Why)
	}
	if !slices.Equal(why, []string{
		"Option 2: Docker: it runs a container image, which Studio doesn't run",
		"Option 3: through a proxy: it runs mcp-remote, a proxy to a remote server: add that server's URL as a remote instead",
	}) {
		t.Errorf("skipped %q", why)
	}

	// The README has no entry: the documents it links to are read.
	if l, err := x.Lookup(ctx, "example/linked"); err != nil || len(l.Drafts) != 3 || l.Drafts[0].From != "docs/usage.md" {
		t.Errorf("linked %q, %v", draftTitles(l), err)
	}
	if l, err := x.Lookup(ctx, "https://github.com/example/linked/blob/main/docs/usage.md"); err != nil || len(l.Drafts) != 3 ||
		l.Source != "https://github.com/example/linked/blob/main/docs/usage.md" {
		t.Errorf("a document %q, %v", draftTitles(l), err)
	}

	l, err = x.Lookup(ctx, "github.com/example/weather")
	if err != nil || !slices.Equal(draftTitles(l), []string{"server.json: Weather"}) || !slices.Equal(l.Drafts[0].Fields, []string{"WEATHER_KEY"}) || l.Description != "Forecasts over MCP." {
		t.Errorf("server.json %q %+v, %v", draftTitles(l), l.Drafts, err)
	}

	l, err = x.Lookup(ctx, "example/notes")
	if err != nil || !slices.Equal(draftTitles(l), []string{"PyPI: uvx --from notes-mcp==0.4.2 notes-mcp-server"}) || l.Description != "Notes over MCP" {
		t.Errorf("pyproject %q %q, %v", draftTitles(l), l.Description, err)
	}

	// A package.json naming a package another repository publishes isn't taken for it.
	l, err = x.Lookup(ctx, "example/other")
	if err != nil || len(l.Drafts) != 0 || len(l.Skipped) != 1 ||
		l.Skipped[0].Why != "npm's chat-mcp-server comes from https://github.com/example/chat-mcp-server, not this one" {
		t.Errorf("another's package %+v, %v", l, err)
	}
	l, err = x.Lookup(ctx, "example/unpublished")
	if err != nil || len(l.Skipped) != 1 || !strings.Contains(l.Skipped[0].Why, "npm has no package never-published-missing") {
		t.Errorf("unpublished %+v, %v", l, err)
	}
	// A server that runs from its checkout: skipped, saying so, with its entry for Custom JSON.
	l, err = x.Lookup(ctx, "example/notes-local")
	if err != nil || len(l.Drafts) != 0 || len(l.Skipped) != 1 || !l.Skipped[0].FromSource || l.Search != "notes-local" {
		t.Fatalf("from its source %+v, %v", l, err)
	}
	if j := l.Skipped[0].JSON; !strings.Contains(j, `"NOTES_TOKEN": "${NOTES_TOKEN}"`) || strings.Contains(j, "tok-") ||
		!strings.Contains(j, `"/path/to/notes-local/build/index.js"`) || !strings.Contains(j, `"notes": {`) {
		t.Errorf("entry %s", j)
	}
	if l, _ := x.Lookup(ctx, "example/unpublished"); !l.Skipped[0].FromSource || l.Skipped[0].JSON != "" {
		t.Errorf("unpublished %+v", l.Skipped)
	}
	if l, _ := x.Lookup(ctx, "https://github.com/example/chat-mcp-server"); slices.ContainsFunc(l.Skipped, func(s LinkSkipped) bool { return s.FromSource }) {
		t.Errorf("a container or a proxy runs from its source: %+v", l.Skipped)
	}
	if _, err := x.Lookup(ctx, "example/private-tools"); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "found nothing to set up") {
		t.Errorf("nothing: %v", err)
	}
	if _, err := x.Lookup(ctx, "example/gone"); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "is it a public repository") {
		t.Errorf("gone: %v", err)
	}
}

func TestLookupPackage(t *testing.T) {
	x := linkIndex(t)
	ctx := context.Background()

	// The README's entries that run the package, and none of the others.
	l, err := x.Lookup(ctx, "chat-mcp-server")
	if err != nil || l.Name != "npm chat-mcp-server 1.3.0" || !slices.Equal(draftTitles(l), []string{"README.md: npx -y chat-mcp-server@1.3.0 --transport stdio"}) ||
		len(l.Skipped) != 0 || l.Source != "https://github.com/example/chat-mcp-server" {
		t.Errorf("npm %+v, %v", l, err)
	}
	l, err = x.Lookup(ctx, "https://pypi.org/project/notes-mcp/")
	if err != nil || !slices.Equal(draftTitles(l), []string{"PyPI: uvx notes-mcp==0.4.2"}) || !strings.HasPrefix(l.Drafts[0].Notes[0], "Studio found no example") {
		t.Errorf("PyPI %+v, %v", l, err)
	}
	if _, err := x.Lookup(ctx, "npm:nothing-missing"); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "npm has no package nothing-missing") {
		t.Errorf("npm 404: %v", err)
	}
	if _, err := x.Lookup(ctx, "nothing-missing"); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "neither npm nor PyPI") {
		t.Errorf("404: %v", err)
	}
}

func TestSearchPackages(t *testing.T) {
	hits, err := linkIndex(t).SearchPackages(context.Background(), "chat")
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 2 || hits[0] != (PackageHit{Package: "chat-mcp-server", Version: "1.3.0", Description: "MCP server for chat workspaces, over stdio or SSE.",
		Repository: "https://github.com/example/chat-mcp-server", WeeklyDownloads: 9000}) || hits[1].Package != "@example/chat-tools" {
		t.Errorf("hits %+v", hits)
	}
}

// A link that is neither a repository nor a package is the server's own address: one draft,
// which Custom JSON reads the same when the link is pasted there alone.
func TestLookupEndpoint(t *testing.T) {
	x := &Index{}
	got, err := x.Lookup(t.Context(), "https://tools.example.com/api/mcp")
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "tools.example.com/api/mcp" || len(got.Drafts) != 1 || got.Drafts[0].Title != "https://tools.example.com/api/mcp" {
		t.Fatalf("lookup %+v", got)
	}
	for _, in := range []string{got.Drafts[0].JSON, " https://tools.example.com/api/mcp\n"} {
		p, err := ParseCustom([]byte(in))
		if err != nil {
			t.Fatalf("%q: %v", in, err)
		}
		if p.Slug != "example" || len(p.Server.Remotes) != 1 || p.Server.Remotes[0].Type != "streamable-http" ||
			p.Server.Remotes[0].URL != "https://tools.example.com/api/mcp" {
			t.Fatalf("%q parsed as %+v", in, p)
		}
	}
	// A link Studio wouldn't dial is refused as it is in an entry.
	if _, err := x.Lookup(t.Context(), "http://tools.example.com/mcp"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("err %v", err)
	}
	if _, err := ParseCustom([]byte("https://tools.example.com/mcp and more")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("err %v", err)
	}
}
