//go:build e2e

package e2e

import (
	"net/http"
	"net/url"
	"strings"
)

// The fake upstream stands in for npm's and PyPI's JSON APIs too, which Studio reads to set a
// package server up (mcp.Index). Any package is there, at the version asked or at 1.0.0 as its
// latest, with a program named like it, from github.com/example/<program>, except:
//
//   - a name ending in -missing, which neither has;
//   - an npm package ending in -outdated, whose latest is 1.1.0;
//   - PyPI's home-hub-mcp, whose releases need Python >=3.14,<3.15, newer than the image's;
//   - PyPI's future-mcp, whose releases need Python >=3.99, which no Python satisfies.
//
// npm's search finds <first word>-mcp-server for any words but "nothing". GitHub has the files of
// gitHubFiles, of three repositories: example/chat-mcp-server, whose README links to a document
// showing how to run it, example/weather, with a server.json, and example/notes-local, whose
// README runs it from its checkout.
const (
	npmHost    = "registry.npmjs.org"
	pypiHost   = "pypi.org"
	gitHubRaw  = "raw.githubusercontent.com"
	chatReadme = "# Chat MCP server\n\nAn MCP server for chat workspaces. See [Usage](docs/usage.md).\n"
	chatUsage  = "# Usage\n\n**Option 1: a user token**\n```json\n" +
		`{"mcpServers": {"chat": {"command": "npx", "args": ["-y", "chat-mcp-server@latest", "--transport", "stdio"], "env": {"CHAT_TOKEN": "tok-..."}}}}` +
		"\n```\n\n**Option 2: Docker**\n```json\n" +
		`{"mcpServers": {"chat": {"command": "docker", "args": ["run", "-i", "--rm", "ghcr.io/example/chat-mcp-server"]}}}` + "\n```\n"
	weatherServer = `{"name": "io.github.example/weather", "title": "Weather", "description": "Forecasts over MCP.", "version": "2.0.0",
  "packages": [{"registryType": "npm", "identifier": "@example/weather-mcp", "version": "2.0.0", "transport": {"type": "stdio"},
    "environmentVariables": [{"name": "WEATHER_KEY", "description": "The API key", "isRequired": true, "isSecret": true}]}]}`
)

var gitHubFiles = map[string]string{
	"/example/chat-mcp-server/HEAD/README.md":     chatReadme,
	"/example/chat-mcp-server/HEAD/docs/usage.md": chatUsage,
	"/example/weather/HEAD/server.json":           weatherServer,
	"/example/notes-local/HEAD/README.md": "# Notes\n\n```json\n" +
		`{"mcpServers": {"notes": {"command": "node", "args": ["/path/to/notes-local/build/index.js"], "env": {"NOTES_TOKEN": "tok-..."}}}}` + "\n```\n",
}

// pypiRequires are the fake PyPI projects' requires-python; others say >=3.10.
var pypiRequires = map[string]string{
	"home-hub-mcp": "<3.15,>=3.14",
	"future-mcp":   ">=3.99",
}

// serveIndex answers npm's and PyPI's JSON APIs, and GitHub's files.
func (u *Upstream) serveIndex(w http.ResponseWriter, r *http.Request) bool {
	switch hostOnly(r.Host) {
	case npmHost:
		if r.URL.Path == "/-/v1/search" {
			u.serveNPMSearch(w, r)
			return true
		}
		if strings.HasPrefix(r.URL.Path, "/-/") {
			return false
		}
		u.serveNPM(w, r)
	case pypiHost:
		u.servePyPI(w, r)
	case gitHubRaw:
		body, ok := gitHubFiles[r.URL.Path]
		if !ok {
			http.Error(w, "404: Not Found", http.StatusNotFound)
			return true
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte(body))
	default:
		return false
	}
	return true
}

// serveNPMSearch answers GET /-/v1/search?text=<words> keywords:mcp.
func (u *Upstream) serveNPMSearch(w http.ResponseWriter, r *http.Request) {
	word, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(r.URL.Query().Get("text"))), " ")
	objects := []any{}
	if word != "nothing" && word != "" && !strings.Contains(word, ":") {
		name := word + "-mcp-server"
		objects = append(objects, map[string]any{"downloads": map[string]int{"weekly": 1200},
			"package": map[string]any{"name": name, "version": "1.0.0", "description": "A fake npm package for " + word + ".",
				"links": map[string]string{"repository": "git+https://github.com/example/" + name + ".git"}}})
	}
	writeJSON(w, http.StatusOK, map[string]any{"objects": objects, "total": len(objects)})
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
		if strings.HasSuffix(name, "-outdated") {
			version = "1.1.0"
		}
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
