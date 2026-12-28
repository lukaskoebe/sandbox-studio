// Package artifacts is what Studio adds to the artifacts a teammate writes in its Studio
// repository (docs/design/studio-repository.md#artifacts): the files it serves under /_studio/
// (its look as CSS variables, plain element styles, a few libraries, the script that hands an
// artifact's links to Studio), the Content-Security-Policy an artifact is served under, and the
// single-file download of an HTML artifact. It reads no repository: callers hand it the files.
package artifacts

import (
	"bytes"
	"compress/gzip"
	"embed"
	"fmt"
	"io/fs"
	"mime"
	"path"
	"sort"
	"strings"
	"sync"
)

//go:embed assets
var assets embed.FS

// Prefix is where Studio serves its files for artifacts, on its own origin.
const Prefix = "/_studio/"

// FrameScript is the script Studio adds to every HTML artifact it serves.
const FrameScript = "frame.v1.js"

// Library is one of the libraries Studio ships for artifacts.
type Library struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	// File is its path under /_studio/.
	File    string `json:"file"`
	License string `json:"license"`
	// Global is the name the library takes on window.
	Global string `json:"global"`
	About  string `json:"about"`
}

// Libraries are the libraries Studio ships, pinned: a file name never changes what it holds.
// An update adds a file with the new version beside the old one.
var Libraries = []Library{
	{Name: "Chart.js", Version: "4.6.3", File: "lib/chart-4.6.3.min.js", License: "MIT", Global: "Chart",
		About: "charts: line, bar, pie, scatter"},
	{Name: "D3", Version: "7.9.2", File: "lib/d3-7.9.2.min.js", License: "ISC", Global: "d3",
		About: "any visualisation drawn in SVG, scales, axes, CSV and JSON parsing"},
	{Name: "Mermaid", Version: "12.4.1", File: "lib/mermaid-12.4.1.tiny.js", License: "MIT", Global: "mermaid",
		About: "diagrams from text: flowcharts, sequence, Gantt, state, class, ER (the tiny build: no mindmaps, architecture diagrams or KaTeX)"},
	{Name: "Papa Parse", Version: "5.7.1", File: "lib/papaparse-5.7.1.min.js", License: "MIT", Global: "Papa",
		About: "CSV parsing"},
}

// Stylesheets are Studio's suggested styles: link theme first.
var Stylesheets = []string{"theme.v1.css", "base.v1.css"}

// Has reports whether Studio serves name under /_studio/.
func Has(name string) bool {
	_, ok := file(name)
	return ok
}

// Names lists every file Studio serves under /_studio/, sorted.
func Names() []string {
	var out []string
	_ = fs.WalkDir(assets, "assets", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			out = append(out, strings.TrimPrefix(p, "assets/"))
		}
		return nil
	})
	sort.Strings(out)
	return out
}

func file(name string) ([]byte, bool) {
	if name == "" || strings.Contains(name, "\\") || path.Clean("/"+name) != "/"+name {
		return nil, false
	}
	b, err := assets.ReadFile("assets/" + name)
	if err != nil {
		return nil, false
	}
	return b, true
}

// Asset is a file Studio serves under /_studio/: its contents, gzipped too when that is smaller,
// and its media type.
type Asset struct {
	Content []byte
	Gzip    []byte
	Type    string
}

var (
	cacheMu sync.Mutex
	cache   = map[string]*Asset{}
)

// Get returns the file name under /_studio/, compressed once and kept.
func Get(name string) (*Asset, bool) {
	cacheMu.Lock()
	defer cacheMu.Unlock()
	if a, ok := cache[name]; ok {
		return a, true
	}
	b, ok := file(name)
	if !ok {
		return nil, false
	}
	a := &Asset{Content: b, Type: ContentType(name)}
	if compressible(a.Type) {
		var buf bytes.Buffer
		w, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
		_, _ = w.Write(b)
		_ = w.Close()
		if buf.Len() < len(b) {
			a.Gzip = buf.Bytes()
		}
	}
	cache[name] = a
	return a, true
}

func compressible(mediaType string) bool {
	return strings.HasPrefix(mediaType, "text/") || strings.Contains(mediaType, "javascript") ||
		strings.Contains(mediaType, "json") || strings.Contains(mediaType, "svg")
}

// contentTypes are the media types an artifact's files are served as, by extension; anything
// else is application/octet-stream. Text is UTF-8.
var contentTypes = map[string]string{
	".html": "text/html; charset=utf-8", ".htm": "text/html; charset=utf-8",
	".css": "text/css; charset=utf-8", ".js": "text/javascript; charset=utf-8", ".mjs": "text/javascript; charset=utf-8",
	".json": "application/json", ".geojson": "application/json", ".csv": "text/csv; charset=utf-8",
	".tsv": "text/tab-separated-values; charset=utf-8", ".txt": "text/plain; charset=utf-8",
	".md": "text/plain; charset=utf-8", ".markdown": "text/plain; charset=utf-8", ".xml": "application/xml",
	".svg": "image/svg+xml", ".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif",
	".webp": "image/webp", ".avif": "image/avif", ".ico": "image/x-icon", ".woff2": "font/woff2", ".woff": "font/woff",
	".ttf": "font/ttf", ".otf": "font/otf", ".mp4": "video/mp4", ".webm": "video/webm", ".mp3": "audio/mpeg",
	".wav": "audio/wav", ".ogg": "audio/ogg", ".pdf": "application/pdf", ".wasm": "application/wasm",
}

// ContentType is the media type an artifact's file p is served as.
func ContentType(p string) string {
	if t, ok := contentTypes[strings.ToLower(path.Ext(p))]; ok {
		return t
	}
	return "application/octet-stream"
}

// IsHTML reports whether p is served as an HTML page.
func IsHTML(p string) bool {
	mt, _, _ := mime.ParseMediaType(ContentType(p))
	return mt == "text/html"
}

// Policy is the Content-Security-Policy of an artifact's file served under base (such as
// /a/<token>/) on origin (scheme://host): the header's sandbox gives it an opaque origin, also
// when opened as a tab of its own, so it has no cookies, no storage and no Studio API. Scripts,
// styles, pictures and fonts come from its own version and /_studio/ or inline, and it fetches
// only files of its own version. It sends no form and runs only in Studio's frames; around are
// other pages that may show Studio itself in a frame (inner.Around).
func Policy(origin, base string, around ...string) string {
	return "sandbox allow-scripts; " + FramePolicy(origin, base, around...)
}

// FramePolicy is Policy without its sandbox: what Studio's frame asks of what it shows (the
// iframe's csp attribute, where the browser has it), so a page that moves the frame to another
// address isn't shown. webrtc 'block' keeps peer connections closed where browsers know it.
func FramePolicy(origin, base string, around ...string) string {
	own := origin + base
	files := own + " " + origin + Prefix
	return fmt.Sprintf("default-src 'none'; "+
		"script-src %[1]s 'unsafe-inline'; style-src %[1]s 'unsafe-inline'; img-src %[1]s data: blob:; "+
		"font-src %[1]s data:; media-src %[1]s data: blob:; connect-src %[2]s; "+
		"form-action 'none'; base-uri 'none'; frame-ancestors %[3]s; webrtc 'block'", files, own, strings.Join(append([]string{origin}, around...), " "))
}

// AssetPolicy is the Content-Security-Policy of Studio's own files under /_studio/, opened by
// themselves: nothing runs.
const AssetPolicy = "sandbox; default-src 'none'; style-src 'unsafe-inline'"
