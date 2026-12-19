//go:build linux

package guest

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// fakeInstaller installs below a temporary prefix; its steps make what make writes in the
// server's directory instead of running npm or uv.
func fakeInstaller(t *testing.T, make func(dir string) error) (*mcpInstaller, *[][]string) {
	t.Helper()
	var ran [][]string
	m := &mcpInstaller{
		prefix: t.TempDir(),
		run: func(_ context.Context, step agentproto.MCPStep, _ []string, dir string, out io.Writer) error {
			ran = append(ran, step.Args)
			if _, err := io.WriteString(out, "step output\n"); err != nil {
				return err
			}
			if len(ran) == 1 {
				return make(dir)
			}
			return nil
		},
		own: func(string, bool) error { return nil },
	}
	return m, &ran
}

func writeMCPFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

// npmTree writes what npm install leaves for @acme/gh-mcp@1.2.3 with the bin gh-mcp.
func npmTree(t *testing.T) func(dir string) error {
	return func(dir string) error {
		writeMCPFile(t, filepath.Join(dir, "package-lock.json"),
			`{"packages":{"node_modules/@acme/gh-mcp":{"version":"1.2.3","integrity":"sha512-abc"}}}`, 0o644)
		pkg := filepath.Join(dir, "node_modules", "@acme", "gh-mcp")
		writeMCPFile(t, filepath.Join(pkg, "package.json"), `{"bin":{"gh-mcp":"dist/index.js"}}`, 0o644)
		writeMCPFile(t, filepath.Join(pkg, "dist", "index.js"), "#!/usr/bin/env node\n", 0o755)
		writeMCPFile(t, filepath.Join(dir, ".cache", "x"), "cached", 0o644)
		if err := os.MkdirAll(filepath.Join(dir, "node_modules", ".bin"), 0o755); err != nil {
			return err
		}
		return os.Symlink("../@acme/gh-mcp/dist/index.js", filepath.Join(dir, "node_modules", ".bin", "gh-mcp"))
	}
}

func TestInstallNPM(t *testing.T) {
	m, ran := fakeInstaller(t, npmTree(t))
	got := m.install(context.Background(), agentproto.MCPInstall{Server: "gh", Registry: agentproto.RegistryNPM, Package: "@acme/gh-mcp", Version: "1.2.3"})
	if got.Failure != "" {
		t.Fatalf("failure %q, log %q", got.Failure, got.Log)
	}
	dir := filepath.Join(m.prefix, "gh")
	if got.Program != filepath.Join(dir, "node_modules", ".bin", "gh-mcp") || got.Integrity != "sha512-abc" {
		t.Fatalf("installed %+v", got)
	}
	if len(*ran) != 1 || (*ran)[0][0] != "npm" || !strings.Contains(got.Log, "$ npm install") {
		t.Fatalf("ran %v, log %q", *ran, got.Log)
	}
	if _, err := os.Stat(filepath.Join(dir, ".cache")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the cache is left: %v", err)
	}
	var rec agentproto.MCPRecord
	if err := readJSONFile(filepath.Join(dir, agentproto.MCPInstallFile), &rec); err != nil || rec.Program != got.Program || rec.Integrity != "sha512-abc" {
		t.Fatalf("record %+v, %v", rec, err)
	}

	// A start may run the recorded program only.
	start := agentproto.StartMCP{Server: "gh", Computer: "c1", Command: []string{got.Program, "--stdio"}, Env: map[string]string{"GITHUB_TOKEN": "ghp"}}
	if _, err := checkStartMCP(m.prefix, start); err != nil {
		t.Fatalf("the recorded program: %v", err)
	}
	refused := map[string]agentproto.StartMCP{
		"a shell":         {Server: "gh", Computer: "c1", Command: []string{"/bin/sh", "-c", "id"}},
		"a relative path": {Server: "gh", Computer: "c1", Command: []string{"node_modules/.bin/gh-mcp"}},
		"the real file":   {Server: "gh", Computer: "c1", Command: []string{filepath.Join(dir, "node_modules", "@acme", "gh-mcp", "dist", "index.js")}},
		"an unclean path": {Server: "gh", Computer: "c1", Command: []string{filepath.Join(dir, "node_modules", ".bin") + "/../.bin/gh-mcp"}},
		"another server":  {Server: "jira", Computer: "c1", Command: []string{got.Program}},
		"a reserved env":  {Server: "gh", Computer: "c1", Command: []string{got.Program}, Env: map[string]string{"LD_PRELOAD": "/tmp/x.so"}},
		"a bad computer":  {Server: "gh", Computer: "../../etc", Command: []string{got.Program}},
	}
	for name, s := range refused {
		if _, err := checkStartMCP(m.prefix, s); err == nil {
			t.Errorf("%s was started", name)
		}
	}

	// The recorded program no longer resolves below the server's directory.
	link := got.Program
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/bin/sh", link); err != nil {
		t.Fatal(err)
	}
	if _, err := checkStartMCP(m.prefix, start); err == nil || !strings.Contains(err.Error(), "out of") {
		t.Fatalf("a link out of the directory: %v", err)
	}
}

func TestInstallPyPI(t *testing.T) {
	m, ran := fakeInstaller(t, func(dir string) error {
		writeMCPFile(t, filepath.Join(dir, "requirements.txt"), `anyio==4.4.0 \
    --hash=sha256:aaaa
    # via mcp
mcp-server-time==2025.9.25 \
    --hash=sha256:ffff \
    --hash=sha256:bbbb
    # via -r -
`, 0o644)
		writeMCPFile(t, filepath.Join(dir, "venv", "bin", "python3"), "", 0o755)
		writeMCPFile(t, filepath.Join(dir, "venv", "bin", "mcp-server-time"), "#!/opt/mcp/time/venv/bin/python\n", 0o755)
		return nil
	})
	got := m.install(context.Background(), agentproto.MCPInstall{Server: "time", Registry: agentproto.RegistryPyPI, Package: "mcp_server_time", Version: "2025.9.25"})
	if got.Failure != "" {
		t.Fatalf("failure %q, log %q", got.Failure, got.Log)
	}
	if got.Program != filepath.Join(m.prefix, "time", "venv", "bin", "mcp-server-time") || got.Integrity != "sha256:bbbb sha256:ffff" {
		t.Fatalf("installed %+v", got)
	}
	if len(*ran) != 4 {
		t.Fatalf("ran %v", *ran)
	}

	// A program that the package doesn't have names the ones it has.
	m2, _ := fakeInstaller(t, func(dir string) error {
		writeMCPFile(t, filepath.Join(dir, "requirements.txt"), "pkg==1.0 \\\n    --hash=sha256:cccc\n", 0o644)
		writeMCPFile(t, filepath.Join(dir, "venv", "bin", "python"), "", 0o755)
		writeMCPFile(t, filepath.Join(dir, "venv", "bin", "pkg-server"), "", 0o755)
		return nil
	})
	got = m2.install(context.Background(), agentproto.MCPInstall{Server: "p", Registry: agentproto.RegistryPyPI, Package: "pkg", Version: "1.0"})
	if !strings.Contains(got.Failure, "it has pkg-server") {
		t.Fatalf("failure %q", got.Failure)
	}
}

// A failed step is a reply with the log; an unpinned version runs nothing.
func TestInstallFailures(t *testing.T) {
	m, ran := fakeInstaller(t, func(string) error { return errors.New("exit status 1") })
	got := m.install(context.Background(), agentproto.MCPInstall{Server: "gh", Registry: agentproto.RegistryNPM, Package: "pkg", Version: "1.0.0"})
	if !strings.Contains(got.Failure, "npm failed: exit status 1") || !strings.Contains(got.Log, "step output") || got.Program != "" {
		t.Fatalf("reply %+v", got)
	}
	if _, err := checkStartMCP(m.prefix, agentproto.StartMCP{Server: "gh", Computer: "c", Command: []string{"/x"}}); err == nil || !strings.Contains(err.Error(), "isn't installed") {
		t.Fatalf("a failed install starts: %v", err)
	}
	*ran = nil
	got = m.install(context.Background(), agentproto.MCPInstall{Server: "gh", Registry: agentproto.RegistryNPM, Package: "pkg", Version: "^1.0.0"})
	if got.Failure == "" || len(*ran) != 0 {
		t.Fatalf("an unpinned version: %+v, ran %v", got, *ran)
	}
}

func TestNPMBin(t *testing.T) {
	for _, c := range []struct {
		pkg, bin, raw, want string
	}{
		{"@acme/gh-mcp", "", `"dist/index.js"`, "gh-mcp"},
		{"@acme/gh-mcp", "", `{"x":"a.js"}`, "x"},
		{"@acme/gh-mcp", "", `{"gh-mcp":"a.js","other":"b.js"}`, "gh-mcp"},
		{"@acme/gh-mcp", "other", `{"gh-mcp":"a.js","other":"b.js"}`, "other"},
		{"@acme/gh-mcp", "", `{"a":"a.js","b":"b.js"}`, ""},
		{"@acme/gh-mcp", "c", `{"a":"a.js","b":"b.js"}`, ""},
		{"@acme/gh-mcp", "", `null`, ""},
	} {
		got, err := npmBin(agentproto.MCPInstall{Package: c.pkg, Bin: c.bin}, json.RawMessage(c.raw))
		if got != c.want || (c.want == "") != (err != nil) {
			t.Errorf("%s %s %s: %q, %v; want %q", c.pkg, c.bin, c.raw, got, err, c.want)
		}
	}
}

func TestReadMCPLogs(t *testing.T) {
	dir := t.TempDir()
	writeMCPFile(t, filepath.Join(dir, "c1.log"), strings.Repeat("x", agentproto.MaxMCPLogTail)+"end", 0o600)
	writeMCPFile(t, filepath.Join(dir, "studio.log"), "listed", 0o600)
	if err := os.Symlink("/etc/passwd", filepath.Join(dir, "evil.log")); err != nil {
		t.Fatal(err)
	}
	got := readMCPLogs(dir)
	if len(got) != 2 || got["studio"] != "listed" || !strings.HasSuffix(got["c1"], "end") || len(got["c1"]) != agentproto.MaxMCPLogTail {
		t.Fatalf("logs %v", got)
	}
}
