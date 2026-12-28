package npmrelease

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestAged(t *testing.T) {
	const (
		codex = `{"name":"@openai/codex","dist-tags":{"latest":"0.180.0","alpha":"0.181.0-alpha.2"},
			"versions":{"0.178.0":{"name":"x","dist":{"size":1}},"0.179.0":{"deprecated":"broken"},"0.180.0":{},"0.181.0":{},"0.181.0-alpha.2":{}},
			"time":{"created":"2026-01-01T00:00:00.000Z","modified":"2026-12-28T00:00:00.000Z","0.178.0":"2026-12-15T22:00:00.000Z",
				"0.179.0":"2026-12-17T23:00:00.000Z","0.180.0":"2026-12-23T01:00:00.000Z","0.181.0":"2026-12-01T00:00:00.000Z","0.181.0-alpha.2":"2026-12-01T00:00:00.000Z"},"readme":["x"]}`
		claude = `{"dist-tags":{"stable":"2.1.352","latest":"2.1.358"},"versions":{"2.1.351":{},"2.1.352":{},"2.1.358":{}},
			"time":{"2.1.351":"2026-12-16T00:00:00.000Z","2.1.352":"2026-12-17T15:00:00.000Z","2.1.358":"2026-12-18T00:00:00.000Z"}}`
		opencode = `[{"tag_name":"cli-rs-v0.1.0","published_at":"2026-12-01T00:00:00Z"},{"tag_name":"v2.7.0","prerelease":true,"published_at":"2026-12-01T00:00:00Z"},
			{"tag_name":"v2.6.7","published_at":"2026-12-22T10:00:00Z"},{"tag_name":"v2.6.6","published_at":"2026-12-20T07:00:00Z"},{"tag_name":"v1.19.6","published_at":"2026-12-21T07:00:00Z"}]`
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.EscapedPath() {
		case "/@openai%2fcodex":
			_, _ = io.WriteString(w, codex)
		case "/@anthropic-ai%2fclaude-code":
			_, _ = io.WriteString(w, claude)
		case "/repos/anomalyco/opencode/releases":
			_, _ = io.WriteString(w, opencode)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	f := &Finder{Registry: srv.URL, GitHub: srv.URL}
	at := func(s string) time.Time {
		v, err := time.Parse(time.DateTime, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, tc := range []struct{ name, harness, by, want string }{
		{"the newest at latest", "codex", "2026-12-24 00:00:00", "0.180.0"},
		{"a young one waits, and a deprecated one doesn't count", "codex", "2026-12-22 00:00:00", "0.178.0"},
		{"only the stable tag", "claude", "2026-12-24 00:00:00", "2.1.352"},
		{"a young stable tag", "claude", "2026-12-17 00:00:00", ""},
		{"GitHub's", "opencode", "2026-12-24 00:00:00", "2.6.7"},
		{"GitHub's, by version", "opencode", "2026-12-22 00:00:00", "2.6.6"},
		{"none", "opencode", "2025-12-22 00:00:00", ""},
	} {
		r, err := f.Aged(context.Background(), tc.harness, at(tc.by))
		if tc.want == "" {
			if !errors.Is(err, ErrNoneAged) {
				t.Errorf("%s: %+v, %v", tc.name, r, err)
			}
			continue
		}
		if err != nil || r.Version != tc.want || r.Published.IsZero() {
			t.Errorf("%s: %+v, %v, want %s", tc.name, r, err, tc.want)
		}
	}
	if _, err := f.Aged(context.Background(), "left-pad", time.Now()); err == nil {
		t.Error("looked up something that isn't a harness")
	}
}

func TestCompare(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want int
	}{{"2.1.99", "2.1.340", -1}, {"1.0.0", "1.0.0", 0}, {"1.0.0-beta.1", "1.0.0", -1}, {"0.10.0", "0.9.9", 1}, {"", "0.0.1", -1}} {
		got := Compare(tc.a, tc.b)
		if got < 0 && tc.want >= 0 || got > 0 && tc.want <= 0 || got == 0 && tc.want != 0 {
			t.Errorf("%s and %s: %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}
