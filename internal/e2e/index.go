//go:build e2e

package e2e

import (
	"net/http"
	"net/url"
	"strings"
)

// The fake upstream stands in for npm's and PyPI's JSON APIs too, which Studio reads to set a
// package server up (mcp.Index). Any package is there, at the version asked or at 1.0.0 as its
// latest, with a program named like it, except:
//
//   - a name ending in -missing, which neither has;
//   - PyPI's home-hub-mcp, whose releases need Python >=3.14,<3.15, newer than the image's;
//   - PyPI's future-mcp, whose releases need Python >=3.99, which no Python satisfies.
const (
	npmHost  = "registry.npmjs.org"
	pypiHost = "pypi.org"
)

// pypiRequires are the fake PyPI projects' requires-python; others say >=3.10.
var pypiRequires = map[string]string{
	"home-hub-mcp": "<3.15,>=3.14",
	"future-mcp":   ">=3.99",
}

// serveIndex answers npm's and PyPI's JSON APIs.
func (u *Upstream) serveIndex(w http.ResponseWriter, r *http.Request) bool {
	switch hostOnly(r.Host) {
	case npmHost:
		if strings.HasPrefix(r.URL.Path, "/-/") {
			return false
		}
		u.serveNPM(w, r)
	case pypiHost:
		u.servePyPI(w, r)
	default:
		return false
	}
	return true
}

// serveNPM answers GET /<name>/<version or latest>, the name's / escaped as %2f.
func (u *Upstream) serveNPM(w http.ResponseWriter, r *http.Request) {
	p := strings.TrimPrefix(r.URL.EscapedPath(), "/")
	i := strings.LastIndexByte(p, '/')
	if i < 0 {
		http.Error(w, `{"error":"Not found"}`, http.StatusNotFound)
		return
	}
	name, _ := url.PathUnescape(p[:i])
	version, _ := url.PathUnescape(p[i+1:])
	if strings.HasSuffix(name, "-missing") {
		http.Error(w, `{"error":"Not found"}`, http.StatusNotFound)
		return
	}
	if version == "latest" {
		version = "1.0.0"
	}
	bin := name[strings.LastIndexByte(name, '/')+1:]
	writeJSON(w, http.StatusOK, map[string]any{"name": name, "version": version, "description": "A fake npm package.",
		"bin": map[string]string{bin: "index.js"}, "repository": map[string]string{"type": "git", "url": "git+https://github.com/example/" + bin + ".git"}})
}

// servePyPI answers GET /pypi/<name>/json and /pypi/<name>/<version>/json.
func (u *Upstream) servePyPI(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) < 3 || len(parts) > 4 || parts[0] != "pypi" || parts[len(parts)-1] != "json" || strings.HasSuffix(parts[1], "-missing") {
		http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
		return
	}
	name, version := parts[1], "1.0.0"
	if len(parts) == 4 {
		version = parts[2]
	}
	requires, ok := pypiRequires[name]
	if !ok {
		requires = ">=3.10"
	}
	writeJSON(w, http.StatusOK, map[string]any{"info": map[string]any{"name": name, "version": version, "summary": "A fake PyPI project.",
		"requires_python": requires, "project_urls": map[string]string{"Source": "https://github.com/example/" + name}}})
}
