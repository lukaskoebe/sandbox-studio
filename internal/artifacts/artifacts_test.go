package artifacts

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

// The vendored libraries are the files their packages published (npm), checked by hash so a
// change to one is a change to this list.
func TestLibrariesArePinned(t *testing.T) {
	want := map[string]string{
		"lib/chart-4.6.3.min.js":     "aa7281a46b2bee72d57d87f710ff7d4e085b6c44681b0eb79556dd2513c96ea8",
		"lib/d3-7.9.2.min.js":        "912111098ea99503a6f4967361d2bbdc9dbf58cf9c678c8e27e5b02d1a07f0c1",
		"lib/mermaid-12.4.1.tiny.js": "b600fd4cc8927eb4f8f0b2883bfcd864d3575a983d07a44e243c949bdd3ea27f",
		"lib/papaparse-5.7.1.min.js": "e032656b2c709e9a756d5be817da9885d58b2313c43d432c414eb8534a752685",
	}
	if len(Libraries) != len(want) {
		t.Fatalf("%d libraries, %d pinned", len(Libraries), len(want))
	}
	for _, l := range Libraries {
		b, ok := file(l.File)
		if !ok {
			t.Fatalf("%s isn't embedded", l.File)
		}
		sum := sha256.Sum256(b)
		if got := hex.EncodeToString(sum[:]); got != want[l.File] {
			t.Errorf("%s: sha256 %s, want %s", l.File, got, want[l.File])
		}
		if !strings.Contains(l.File, l.Version) {
			t.Errorf("%s doesn't name its version %s", l.File, l.Version)
		}
	}
	for _, name := range []string{"theme.v1.css", "base.v1.css", "charts.v1.js", "frame.v1.js",
		"licenses/chart.js.txt", "licenses/d3.txt", "licenses/mermaid.txt", "licenses/papaparse.txt", "licenses/fonts-ofl.txt",
		"fonts/instrument-sans-latin-wght-normal.woff2", "fonts/jetbrains-mono-wght-normal.woff2"} {
		if !Has(name) {
			t.Errorf("%s isn't served", name)
		}
	}
	for _, bad := range []string{"", "../artifacts.go", "lib/../theme.v1.css", "/theme.v1.css", "lib", "lib\\x.js"} {
		if Has(bad) {
			t.Errorf("%q is served", bad)
		}
	}
	a, ok := Get("lib/mermaid-12.4.1.tiny.js")
	if !ok || a.Type != "text/javascript; charset=utf-8" || len(a.Gzip) == 0 || len(a.Gzip) >= len(a.Content)/2 {
		t.Errorf("mermaid: %v %q gzip %d of %d", ok, a.Type, len(a.Gzip), len(a.Content))
	}
	if f, _ := Get("fonts/jetbrains-mono-wght-normal.woff2"); f.Type != "font/woff2" || f.Gzip != nil {
		t.Errorf("a font: %q, gzip %d", f.Type, len(f.Gzip))
	}
}

func TestPolicy(t *testing.T) {
	p := Policy("http://127.0.0.1:7878", "/a/tok/")
	for _, want := range []string{
		"sandbox allow-scripts allow-popups;",
		"default-src 'none';",
		"script-src http://127.0.0.1:7878/a/tok/ http://127.0.0.1:7878/_studio/ 'unsafe-inline';",
		"connect-src http://127.0.0.1:7878/a/tok/;",
		"img-src http://127.0.0.1:7878/a/tok/ http://127.0.0.1:7878/_studio/ data: blob:;",
		"form-action 'none'",
		"frame-ancestors http://127.0.0.1:7878",
	} {
		if !strings.Contains(p, want) {
			t.Errorf("want %q in %s", want, p)
		}
	}
	if strings.Contains(p, "allow-same-origin") || strings.Contains(p, "'self'") || strings.Contains(p, "allow-forms") ||
		strings.Contains(p, "allow-top-navigation") {
		t.Errorf("the policy gives too much: %s", p)
	}
}

func TestInject(t *testing.T) {
	tag := `<script src="/_studio/frame.v1.js" data-base="/a/t/" data-theme="dark" data-style="quiet"></script>`
	for in, want := range map[string]string{
		"<!doctype html>\n<html lang=en><head><title>x</title></head><body>hi</body></html>": "<!doctype html>\n<html lang=en><head>" + tag + "<title>x</title>",
		"<p>no head</p>":                        tag + "<p>no head</p>",
		"<!-- c --><html><body>x</body></html>": "<!-- c --><html>" + tag + "<body>",
		"":                                      tag,
	} {
		got := string(Inject([]byte(in), "/a/t/", "dark", "quiet"))
		if !strings.HasPrefix(got, want) {
			t.Errorf("Inject(%q) = %q, want it to start %q", in, got, want)
		}
	}
	if got := string(Inject([]byte("<head>"), `/a/"x/`, "", "")); !strings.Contains(got, `data-base="/a/&#34;x/"`) || strings.Contains(got, "data-theme") {
		t.Errorf("escaping: %s", got)
	}
}

func TestDownload(t *testing.T) {
	big := bytes.Repeat([]byte("x,"), MaxInlined)
	files := map[string][]byte{
		"one-time/2026-12-12/data.csv":    []byte("day,gb\n1,31\n"),
		"one-time/2026-12-12/big.csv":     big,
		"one-time/2026-12-12/pic.png":     []byte("\x89PNG\r\n"),
		"one-time/2026-12-12/own.css":     []byte("body{background:url(pic.png)}"),
		"one-time/2026-12-12/app.js":      []byte("console.log('</script>')"),
		"one-time/2026-12-12/sub/more.js": []byte("fetch('../data.csv')"),
	}
	read := func(p string) ([]byte, bool) {
		b, ok := files[p]
		return b, ok
	}
	page := strings.Join([]string{
		`<!DOCTYPE html>`,
		`<html><head><title>Disk</title>`,
		`<link rel="stylesheet" href="/_studio/theme.v1.css">`,
		`<link rel="stylesheet" href="../../_studio/base.v1.css">`,
		`<link rel="stylesheet" href="own.css">`,
		`<link rel="icon" href="pic.png">`,
		`<script src="/_studio/lib/papaparse-5.7.1.min.js"></script>`,
		`<script src="app.js"></script>`,
		`<script src="sub/more.js"></script>`,
		`<script src="https://cdn.example.com/x.js"></script>`,
		`</head><body><img src="pic.png" alt="p"><img src="missing.png">`,
		`<script>fetch("data.csv").then(r=>r.text()); fetch('big.csv')</script>`,
		`</body></html>`,
	}, "\n")
	out := string(Download([]byte(page), "one-time/2026-12-12/disk.html", "8c41e2a0123456789", read))

	if !strings.HasPrefix(out, "<!DOCTYPE html>\n<!-- one-time/2026-12-12/disk.html, downloaded from Sandbox Studio at 8c41e2a01234. -->\n"+
		"<!-- Left out, larger than 1 MB or too much in all: one-time/2026-12-12/big.csv -->\n") {
		t.Errorf("the top:\n%s", out[:min(len(out), 400)])
	}
	theme, _ := file("theme.v1.css")
	for _, want := range []string{
		"--chart-1: #008ba0",               // theme.v1.css written in
		"font/woff2;base64,",               // with its fonts
		".stats {",                         // base.v1.css, linked relatively
		`url("data:image/png;base64,`,      // own.css's picture
		`<link rel="icon" href="pic.png">`, // not a stylesheet: kept
		"Papa",                             // the library
		`console.log('<\/script>')`,        // a script can't end its tag early
		`<img src="data:image/png;base64,iVBORw0K" alt="p">`,
		`<img src="missing.png">`,
		`<script src="https://cdn.example.com/x.js"></script>`, // left as it is; the user sees it fail offline
		`"one-time/2026-12-12/data.csv":{"t":"text/csv; charset=utf-8","d":"ZGF5LGdiCjEsMzEK"}`,
		"XMLHttpRequest.prototype.open",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("want %q in the download", want)
		}
	}
	if strings.Contains(out, "/_studio/") && !strings.Contains(string(theme), "/_studio/") {
		for _, l := range strings.Split(out, "\n") {
			if strings.Contains(l, `="/_studio/`) {
				t.Errorf("a /_studio/ link is left: %s", l)
			}
		}
	}
	if strings.Contains(out, "big.csv\":{") {
		t.Error("the large file is written in")
	}
	// The fetch shim comes before the page's scripts.
	if strings.Index(out, "XMLHttpRequest.prototype.open") > strings.Index(out, "Papa") {
		t.Error("the shim comes after the scripts")
	}
}
