package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func indexFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/index/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestReadReleases(t *testing.T) {
	py, err := readPyPIRelease(indexFixture(t, "pypi-release.json"))
	if err != nil {
		t.Fatal(err)
	}
	if py.Package != "home-hub-mcp" || py.Version != "9.4.0" || py.RequiresPython != "<3.15,>=3.14" ||
		py.Repository != "https://github.com/example/home-hub-mcp" || !slices.Contains(py.Keywords, "automation") {
		t.Errorf("PyPI release %+v", py)
	}
	if python, err := pythonOf(py); err != nil || python != "3.14.10" {
		t.Errorf("python %q, %v", python, err)
	}

	npm, err := readNPMRelease(indexFixture(t, "npm-release.json"))
	if err != nil {
		t.Fatal(err)
	}
	if npm.Package != "chat-mcp-server" || npm.Version != "1.3.0" || !slices.Equal(npm.Bins, []string{"chat-mcp-server"}) ||
		npm.Repository != "https://github.com/example/chat-mcp-server" {
		t.Errorf("npm release %+v", npm)
	}

	// What the registries answer is untrusted: a name or version Studio can't pin is refused.
	for _, bad := range []string{`{"name":"x; rm","version":"1.0.0"}`, `{"name":"x","version":"^1"}`, `[]`} {
		if _, err := readNPMRelease([]byte(bad)); err == nil {
			t.Errorf("npm %s read", bad)
		}
	}
	if _, err := readPyPIRelease([]byte(`{"info":{"name":"x","version":">=1"}}`)); err == nil {
		t.Error("PyPI range read")
	}
}

func TestRepositoryURL(t *testing.T) {
	for in, want := range map[string]string{
		`"git+https://github.com/example/tool.git"`:   "https://github.com/example/tool",
		`{"type":"git","url":"git://github.com/a/b"}`: "https://github.com/a/b",
		`"github:example/tool"`:                       "https://github.com/example/tool",
		`"example/tool"`:                              "https://github.com/example/tool",
		`"git@github.com:example/tool.git"`:           "https://github.com/example/tool",
		`"http://example.com/tool"`:                   "",
		`"javascript:alert(1)"`:                       "",
		`42`:                                          "",
	} {
		if got := repositoryURL(json.RawMessage(in)); got != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
}

// The index asks each registry's JSON API, keeps answers, and says a 404 is no such release.
func TestIndexRelease(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch r.URL.EscapedPath() {
		case "/pypi/home-hub-mcp/9.4.0/json":
			_, _ = w.Write(indexFixture(t, "pypi-release.json"))
		case "/@example%2fchat/latest":
			_, _ = w.Write([]byte(`{"name":"@example/chat","version":"2.0.1","bin":"cli.js"}`))
		case "/big/latest":
			_, _ = w.Write([]byte(strings.Repeat(" ", indexMaxBody+10)))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	x := &Index{NPMURL: srv.URL, PyPIURL: srv.URL, HTTPClient: srv.Client()}
	ctx := context.Background()
	r, err := x.Release(ctx, "pypi", "home-hub-mcp", "9.4.0")
	if err != nil || r.RequiresPython != "<3.15,>=3.14" {
		t.Fatalf("%+v, %v", r, err)
	}
	if _, err := x.Release(ctx, "pypi", "home-hub-mcp", "9.4.0"); err != nil || hits.Load() != 1 {
		t.Errorf("not kept: %d hits, %v", hits.Load(), err)
	}
	r, err = x.Release(ctx, "npm", "@example/chat", "")
	if err != nil || r.Version != "2.0.1" || !slices.Equal(r.Bins, []string{"chat"}) {
		t.Errorf("latest %+v, %v", r, err)
	}
	if _, err := x.Release(ctx, "pypi", "nothing", "1.0"); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "PyPI has no release 1.0 of nothing") {
		t.Errorf("404: %v", err)
	}
	if _, err := x.Release(ctx, "npm", "big", ""); !errors.Is(err, ErrIndex) {
		t.Errorf("too big: %v", err)
	}
	if _, err := x.Release(ctx, "npm", "../etc", ""); !errors.Is(err, ErrInvalid) {
		t.Errorf("bad name: %v", err)
	}
}
