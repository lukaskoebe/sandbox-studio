package mcp

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// A Claude-style stdio entry is npx or uvx with an exact version; Studio converts it into a
// package and runs the installed program with the rest of the arguments.
func TestParseStdio(t *testing.T) {
	p, err := ParseCustom([]byte(`{"mcpServers":{"GitHub":{"command":"npx","args":["-y","@modelcontextprotocol/server-github@2025.4.8","--toolsets","${TOOLSETS}"],
		"env":{"GITHUB_PERSONAL_ACCESS_TOKEN":"ghp_secret","GITHUB_HOST":"${HOST}"}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if p.Slug != "github" || len(p.Server.Packages) != 1 || len(p.Server.Remotes) != 0 {
		t.Fatalf("parsed %+v", p)
	}
	pkg := p.Server.Packages[0]
	if pkg.RegistryType != "npm" || pkg.Identifier != "@modelcontextprotocol/server-github" || pkg.Version != "2025.4.8" || p.Bin != "" {
		t.Fatalf("package %+v", pkg)
	}
	fields := pkg.Fields()
	names := make([]string, len(fields))
	for i, f := range fields {
		names[i] = f.Name
	}
	if !slices.Equal(names, []string{"TOOLSETS", "HOST", "GITHUB_PERSONAL_ACCESS_TOKEN"}) || fields[0].Secret || !fields[1].Secret || !fields[2].Secret {
		t.Fatalf("fields %+v", fields)
	}
	if p.Values["GITHUB_PERSONAL_ACCESS_TOKEN"] != "ghp_secret" {
		t.Fatalf("values %v", p.Values)
	}
	args, env := pkg.run(map[string]string{"TOOLSETS": "repos", "GITHUB_PERSONAL_ACCESS_TOKEN": "ghp_secret", "HOST": "github.example"})
	if !slices.Equal(args, []string{"--toolsets", "repos"}) || env["GITHUB_PERSONAL_ACCESS_TOKEN"] != "ghp_secret" || env["GITHUB_HOST"] != "github.example" {
		t.Fatalf("run %q %v", args, env)
	}

	// uvx, with the version as == or @, or --from and a program of its own.
	for raw, want := range map[string][3]string{
		`{"command":"uvx","args":["mcp-server-fetch==2025.4.7"]}`:                      {"mcp-server-fetch", "2025.4.7", ""},
		`{"command":"uvx","args":["mcp-server-time@2025.8.4","--local-timezone=UTC"]}`: {"mcp-server-time", "2025.8.4", ""},
		`{"command":"uvx","args":["--from","awslabs.core-mcp-server==1.0.2","core"]}`:  {"awslabs.core-mcp-server", "1.0.2", "core"},
		`{"command":"npx","args":["--package=@acme/tools@3.1.0","acme-mcp"]}`:          {"@acme/tools", "3.1.0", "acme-mcp"},
	} {
		p, err := ParseCustom([]byte(raw))
		if err != nil {
			t.Errorf("%s: %v", raw, err)
			continue
		}
		pkg := p.Server.Packages[0]
		if got := [3]string{pkg.Identifier, pkg.Version, p.Bin}; got != want {
			t.Errorf("%s: %v", raw, got)
		}
	}

	for raw, want := range map[string]string{
		`{"command":"npx","args":["-y","@acme/tracker"]}`:                "pinned to one exact version",
		`{"command":"npx","args":["-y","tracker@latest"]}`:               "pinned to one exact version",
		`{"command":"npx","args":["-y","tracker@^1.2.0"]}`:               "pinned to one exact version",
		`{"command":"uvx","args":["mcp-server-fetch"]}`:                  "pinned to one exact version",
		`{"command":"uvx","args":["mcp-server-fetch>=1.0"]}`:             "pinned to one exact version",
		`{"command":"node","args":["server.js"]}`:                        "npx or uvx",
		`{"command":"/usr/bin/npx","args":["x@1.0.0"]}`:                  "npx or uvx",
		`{"command":"docker","args":["run","-i","x"]}`:                   "npx or uvx",
		`{"command":"npx","args":["--registry","https://evil","x"]}`:     "isn't supported",
		`{"command":"uvx","args":["--with","evil==1.0","x==1.0"]}`:       "isn't supported",
		`{"command":"npx","args":["x@1.0.0"],"env":{"PATH":"/tmp"}}`:     "set by Sandbox Studio",
		`{"command":"npx","args":["x@1.0.0"],"env":{"LD_PRELOAD":"/x"}}`: "reserved",
		`{"command":"npx","url":"https://a.example.com"}`:                "both a url and a command",
	} {
		_, err := ParseCustom([]byte(raw))
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", raw, err, want)
		}
	}
}

// A server.json's packages: npm and PyPI ones are usable, an OCI one isn't but doesn't spoil
// the rest, and a secret never goes on the command line.
func TestServerJSONPackages(t *testing.T) {
	p, err := ParseCustom([]byte(`{"name":"io.example/tracker","packages":[
		{"registryType":"oci","identifier":"ghcr.io/example/tracker","version":"1.0.0","transport":{"type":"stdio"}},
		{"registryType":"pypi","identifier":"tracker-mcp","version":"2.3.0","runtimeHint":"uvx","transport":{"type":"stdio"},
		 "packageArguments":[{"type":"positional","value":"serve"},{"type":"named","name":"--project","valueHint":"project","isRequired":true},
		  {"type":"named","name":"--read-only","format":"boolean"}],
		 "environmentVariables":[{"name":"TRACKER_TOKEN","isSecret":true,"isRequired":true},
		  {"name":"TRACKER_URL","value":"https://{tenant}.tracker.example","variables":{"tenant":{"isRequired":true}}},{"name":"LOG","value":"info"}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(p.Unusable[0], "OCI") || p.Unusable[1] != "" {
		t.Fatalf("unusable %q", p.Unusable)
	}
	pkg := p.Server.Packages[1]
	values, err := checkFields(pkg.Fields(), map[string]string{"project": "core", "read-only": "true", "TRACKER_TOKEN": "tok", "tenant": "acme"})
	if err != nil {
		t.Fatal(err)
	}
	m := store.MCPServer{Slug: "tracker", Secrets: map[string]string{"TRACKER_TOKEN": "s1"}, FieldValues: map[string]string{"project": "core", "read-only": "true", "tenant": "acme"}}
	c := CommandOf("tracker", pkg, store.MCPInstall{Registry: "pypi", Package: "tracker-mcp", Version: "2.3.0"}, displayValues(m, pkg.Fields()), nil)
	if c.Run != "/opt/mcp/tracker/venv/bin/tracker-mcp serve --project=core --read-only" {
		t.Fatalf("run %q", c.Run)
	}
	if c.Env["TRACKER_TOKEN"] != "****" || c.Env["TRACKER_URL"] != "https://acme.tracker.example" || c.Env["LOG"] != "info" {
		t.Fatalf("env %v", c.Env)
	}
	if len(c.Install) != 4 || c.Install[0] != "mise install uv@"+agentproto.UVVersion || !strings.Contains(c.Install[2], "printf '%s\\n' tracker-mcp==2.3.0 | mise exec uv@"+agentproto.UVVersion+" -- uv pip compile --generate-hashes") ||
		!strings.Contains(c.Install[3], "--require-hashes") || !slices.Contains(c.Hosts, "files.pythonhosted.org") {
		t.Fatalf("install %q hosts %v", c.Install, c.Hosts)
	}
	_, env := pkg.run(values)
	if env["TRACKER_TOKEN"] != "tok" {
		t.Fatalf("env %v", env)
	}
	// In placeholder mode the process gets the placeholder, and the page shows it.
	m.Placeholders, m.PlaceholderHosts = map[string]string{"TRACKER_TOKEN": "studio-abc"}, map[string][]string{"TRACKER_TOKEN": {"api.tracker.example"}}
	if c := CommandOf("tracker", pkg, store.MCPInstall{Registry: "pypi", Package: "tracker-mcp", Version: "2.3.0"}, displayValues(m, pkg.Fields()), nil); c.Env["TRACKER_TOKEN"] != "studio-abc" {
		t.Fatalf("placeholder env %v", c.Env)
	}
	npm := CommandOf("gh", Package{RegistryType: "npm", Identifier: "@acme/gh-mcp", Version: "1.0.0"}, store.MCPInstall{Registry: "npm", Package: "@acme/gh-mcp", Version: "1.0.0"}, nil, nil)
	if npm.Run != "/opt/mcp/gh/node_modules/.bin/gh-mcp" || len(npm.Install) != 1 ||
		npm.Install[0] != "npm install --prefix /opt/mcp/gh --omit=dev --save-exact --no-fund --no-audit --no-update-notifier --cache /opt/mcp/gh/.cache @acme/gh-mcp@1.0.0" {
		t.Fatalf("npm %+v", npm)
	}

	for name, raw := range map[string]string{
		"only OCI":        `{"name":"x","packages":[{"registryType":"oci","identifier":"x","version":"1.0.0"}]}`,
		"nuget":           `{"name":"x","packages":[{"registryType":"nuget","identifier":"x","version":"1.0.0"}]}`,
		"no version":      `{"name":"x","packages":[{"registryType":"npm","identifier":"x"}]}`,
		"a range":         `{"name":"x","packages":[{"registryType":"npm","identifier":"x","version":"^1.0.0"}]}`,
		"other registry":  `{"name":"x","packages":[{"registryType":"npm","registryBaseUrl":"https://npm.evil.example","identifier":"x","version":"1.0.0"}]}`,
		"http transport":  `{"name":"x","packages":[{"registryType":"npm","identifier":"x","version":"1.0.0","transport":{"type":"streamable-http"}}]}`,
		"runtime args":    `{"name":"x","packages":[{"registryType":"npm","identifier":"x","version":"1.0.0","runtimeArguments":[{"type":"named","name":"--node-options","value":"--require=/x"}]}]}`,
		"secret argument": `{"name":"x","packages":[{"registryType":"npm","identifier":"x","version":"1.0.0","packageArguments":[{"type":"named","name":"--token","isSecret":true}]}]}`,
		"reserved env":    `{"name":"x","packages":[{"registryType":"npm","identifier":"x","version":"1.0.0","environmentVariables":[{"name":"NODE_OPTIONS","value":"--require=/x"}]}]}`,
	} {
		if _, err := ParseCustom([]byte(raw)); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// npx's -y as a runtime argument is fine: Studio runs no npx.
	if _, err := ParseCustom([]byte(`{"name":"x","packages":[{"registryType":"npm","identifier":"x","version":"1.0.0","runtimeHint":"npx",
		"runtimeArguments":[{"type":"positional","value":"-y"}]}]}`)); err != nil {
		t.Fatal(err)
	}
}

func TestSameIntegrity(t *testing.T) {
	for _, c := range []struct {
		registry, pinned, found string
		same                    bool
	}{
		{"npm", "sha512-a", "sha512-a", true},
		{"npm", "sha512-a", "sha512-b", false},
		{"pypi", "sha256:a sha256:b", "sha256:b sha256:a", true},
		{"pypi", "sha256:a sha256:b", "sha256:a", true},           // a file was taken down
		{"pypi", "sha256:a sha256:b", "sha256:a sha256:c", false}, // a file Studio never pinned
		{"pypi", "sha256:a", "", false},
	} {
		if got := sameIntegrity(c.registry, c.pinned, c.found); got != c.same {
			t.Errorf("%+v: %v", c, got)
		}
	}
}
