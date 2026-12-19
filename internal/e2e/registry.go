//go:build e2e

package e2e

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"

	"github.com/lukaskoebe/sandbox-studio/internal/mcp"
)

// RegistryHost is where the fake upstream serves an MCP Registry (API v0.1) with five entries:
// test.example/acme-tracker, a remote at the fake MCP server that takes X-Api-Key;
// test.example/acme-local, an npm package that takes ACME_TOKEN, which a broker VM's fake guest
// installs; test.example/acme-image, a container image of the fake registry (ociregistry.go); and two that
// declare no settings, for extra ones (docs/mcp.md#extra-settings): test.example/home-hub, an
// npm package, and test.example/open-tracker, a remote at the fake MCP server, whose
// X-Api-Key its entry leaves out.
const RegistryHost = "registry.example.test"

var registryEntries = []string{
	`{"name":"test.example/acme-tracker","title":"Acme Tracker","description":"Issues of the fake upstream, from the registry.","version":"1.2.0",
	  "remotes":[{"type":"streamable-http","url":"https://mcp.example.test/mcp",
	    "headers":[{"name":"X-Api-Key","description":"The tracker's API key","isRequired":true,"isSecret":true}]}]}`,
	`{"name":"test.example/acme-local","title":"Acme Local","description":"Runs from a package.","version":"0.3.1",
	  "packages":[{"registryType":"npm","identifier":"@acme/local-mcp","version":"0.3.1","transport":{"type":"stdio"},
	    "environmentVariables":[{"name":"ACME_TOKEN","description":"The tracker's token","isRequired":true,"isSecret":true}]}]}`,
	`{"name":"test.example/acme-image","title":"Acme Image","description":"Runs from a container image.","version":"2.0.0",
	  "packages":[{"registryType":"oci","identifier":"ghcr.io/acme/mcp","version":"2.0.0","transport":{"type":"stdio"},
	    "runtimeArguments":[{"type":"named","name":"-i"},{"type":"named","name":"--rm"},{"type":"named","name":"-e","value":"ACME_TOKEN"}]}]}`,
	`{"name":"test.example/home-hub","title":"Home Hub","description":"A home's devices, from a package that declares nothing.","version":"9.4.0",
	  "packages":[{"registryType":"npm","identifier":"@example/home-hub-mcp","version":"9.4.0","transport":{"type":"stdio"}}]}`,
	`{"name":"test.example/open-tracker","title":"Open Tracker","description":"Issues of the fake upstream, whose entry declares no header.","version":"1.0.0",
	  "remotes":[{"type":"streamable-http","url":"https://mcp.example.test/mcp"}]}`,
}

func registryEntry(raw string) map[string]any {
	var server map[string]any
	if err := json.Unmarshal([]byte(raw), &server); err != nil {
		panic(err)
	}
	return map[string]any{"server": server, "_meta": map[string]any{"io.modelcontextprotocol.registry/official": map[string]any{
		"status": "active", "isLatest": true, "updatedAt": "2026-12-01T10:00:00Z", "publishedAt": "2026-12-01T10:00:00Z"}}}
}

func (u *Upstream) serveRegistry(w http.ResponseWriter, r *http.Request) bool {
	if hostOnly(r.Host) != RegistryHost {
		return false
	}
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return true
	}
	if r.URL.Path == "/v0.1/servers" {
		q := strings.ToLower(r.URL.Query().Get("search"))
		list := []any{}
		for _, raw := range registryEntries {
			e := registryEntry(raw)
			if name := e["server"].(map[string]any)["name"].(string); strings.Contains(strings.ToLower(name), q) {
				list = append(list, e)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"servers": list, "metadata": map[string]any{"count": len(list)}})
		return true
	}
	rest, ok := strings.CutPrefix(r.URL.EscapedPath(), "/v0.1/servers/")
	if name, _, found := strings.Cut(rest, "/versions/"); ok && found {
		name, _ = url.PathUnescape(name)
		for _, raw := range registryEntries {
			if e := registryEntry(raw); e["server"].(map[string]any)["name"] == name {
				writeJSON(w, http.StatusOK, e)
				return true
			}
		}
	}
	http.Error(w, `{"title":"Not Found","status":404}`, http.StatusNotFound)
	return true
}

// MCPTemplates are the e2e build's templates, after Studio's own: e2e-tracker sets up the
// fake MCP server with its key in X-Api-Key.
func MCPTemplates() []mcp.Template {
	return []mcp.Template{mcp.NewTemplate(mcp.Template{
		ID: "e2e-tracker", Title: "E2E Tracker", Aliases: []string{"bugs"},
		Description: "Issues of the fake upstream, for the e2e tests.",
		Docs:        "https://mcp.example.test/docs", Key: "API key", KeyHelp: "The fake upstream's key is e2e-mcp-key.",
		Server: json.RawMessage(`{"name":"test.example/e2e-tracker","title":"E2E Tracker","description":"Issues of the fake upstream, for the e2e tests.",
		  "remotes":[{"type":"streamable-http","url":"https://mcp.example.test/mcp",
		    "headers":[{"name":"X-Api-Key","value":"{API_KEY}","isRequired":true,"isSecret":true,
		      "variables":{"API_KEY":{"description":"The tracker's API key","isRequired":true,"isSecret":true}}}]}]}`),
		// The sentence create_issue's cards show (internal/mcp/views.go).
		Views: map[string]json.RawMessage{"create_issue": json.RawMessage(`{"sentence":"Create an issue {title}[ due {due}][ for {assignee.name}]",
		  "fields":{"title":{"label":"Title"},"due":{"label":"Due","format":"date"},"body":{"label":"Description","format":"message"},
		    "project_id":{"label":"Project","technical":true}}}`)},
	})}
}
