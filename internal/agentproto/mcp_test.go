package agentproto

import (
	"slices"
	"strings"
	"testing"
)

// The install's command lines are exact: a pinned version, the server's own directory, and no
// npx or unpinned spec.
func TestMCPInstallSteps(t *testing.T) {
	npm := MCPInstallSteps(MCPInstall{Server: "gh", Registry: RegistryNPM, Package: "@acme/gh-mcp", Version: "1.2.3"})
	want := "npm install --prefix /opt/mcp/gh --omit=dev --save-exact --no-fund --no-audit --no-update-notifier --cache /opt/mcp/gh/.cache @acme/gh-mcp@1.2.3"
	if len(npm) != 1 || strings.Join(npm[0].Args, " ") != want || npm[0].Stdin != "" {
		t.Fatalf("npm steps %+v", npm)
	}
	if MCPInstallEnv(MCPInstall{Registry: RegistryNPM}) != nil {
		t.Error("npm gets uv's environment")
	}

	in := MCPInstall{Server: "time", Registry: RegistryPyPI, Package: "mcp-server-time", Version: "2025.9.25"}
	py := MCPInstallSteps(in)
	uv := "mise exec uv@" + UVVersion + " -- uv "
	lines := []string{
		"mise install uv@" + UVVersion,
		uv + "venv --python /usr/bin/python3 /opt/mcp/time/venv",
		uv + "pip compile --generate-hashes --no-header --python /opt/mcp/time/venv/bin/python -o /opt/mcp/time/requirements.txt -",
		uv + "pip install --require-hashes --python /opt/mcp/time/venv/bin/python -r /opt/mcp/time/requirements.txt",
	}
	if len(py) != len(lines) {
		t.Fatalf("pypi steps %+v", py)
	}
	for i, l := range lines {
		if got := strings.Join(py[i].Args, " "); got != l {
			t.Errorf("step %d: %q, want %q", i, got, l)
		}
	}
	if py[2].Stdin != "mcp-server-time==2025.9.25\n" {
		t.Errorf("compile's input %q", py[2].Stdin)
	}
	env := MCPInstallEnv(in)
	for _, want := range []string{"UV_PYTHON_DOWNLOADS=manual", "UV_CACHE_DIR=/opt/mcp/time/.cache", "UV_PYTHON_INSTALL_DIR=/opt/mcp/time/python",
		"UV_PYTHON_INSTALL_MIRROR=" + PythonMirror} {
		if !slices.Contains(env, want) {
			t.Errorf("pypi environment %v lacks %s", env, want)
		}
	}

	// A release that needs another Python gets one from uv, before the venv.
	in.Python = "3.14.10"
	py = MCPInstallSteps(in)
	if len(py) != 5 || strings.Join(py[1].Args, " ") != uv+"python install --no-bin 3.14.10" ||
		strings.Join(py[2].Args, " ") != uv+"venv --python 3.14.10 /opt/mcp/time/venv" {
		t.Errorf("steps with a Python %+v", py)
	}
	if !slices.Contains(MCPInstallHosts(RegistryNPM), "registry.npmjs.org") || !slices.Contains(MCPInstallHosts(RegistryPyPI), "files.pythonhosted.org") ||
		MCPInstallHosts("oci") != nil {
		t.Error("install hosts")
	}
}

func TestMCPInstallCheck(t *testing.T) {
	ok := []MCPInstall{
		{Server: "gh", Registry: RegistryNPM, Package: "@acme/gh-mcp", Version: "1.2.3"},
		{Server: "gh", Registry: RegistryNPM, Package: "mcp-server", Version: "0.6.0-beta.1", Bin: "mcp-server"},
		{Server: "t", Registry: RegistryPyPI, Package: "mcp_server.time", Version: "2025.9.25"},
		{Server: "t", Registry: RegistryPyPI, Package: "pkg", Version: "1.0rc1"},
		{Server: "t", Registry: RegistryPyPI, Package: "pkg", Version: "1.0", Python: UVPythons[1]},
	}
	for _, in := range ok {
		if err := in.Check(); err != nil {
			t.Errorf("%+v: %v", in, err)
		}
	}
	bad := []MCPInstall{
		{Server: "gh", Registry: RegistryNPM, Package: "pkg", Version: "^1.2.3"},
		{Server: "gh", Registry: RegistryNPM, Package: "pkg", Version: "latest"},
		{Server: "gh", Registry: RegistryNPM, Package: "pkg", Version: "1.2"},
		{Server: "gh", Registry: RegistryNPM, Package: "../pkg", Version: "1.2.3"},
		{Server: "gh", Registry: RegistryNPM, Package: "pkg", Version: "1.2.3", Bin: "../../bin/sh"},
		{Server: "Gh/x", Registry: RegistryNPM, Package: "pkg", Version: "1.2.3"},
		{Server: "gh", Registry: "oci", Package: "pkg", Version: "1.2.3"},
		{Server: "t", Registry: RegistryPyPI, Package: "pkg", Version: ">=1.0"},
		{Server: "t", Registry: RegistryPyPI, Package: "pkg", Version: "1.*"},
		{Server: "t", Registry: RegistryPyPI, Package: "pkg; rm -rf", Version: "1.0"},
		{Server: "t", Registry: RegistryPyPI, Package: "pkg", Version: "1.0", Python: "3.14"},
		{Server: "t", Registry: RegistryPyPI, Package: "pkg", Version: "1.0", Python: "3.14.10 --index-url x"},
		{Server: "gh", Registry: RegistryNPM, Package: "pkg", Version: "1.2.3", Python: "3.14.10"},
	}
	for _, in := range bad {
		if err := in.Check(); err == nil {
			t.Errorf("%+v passed", in)
		}
	}
}

func TestStartMCPCheck(t *testing.T) {
	good := StartMCP{Server: "gh", Computer: "abc123", Command: []string{"/opt/mcp/gh/node_modules/.bin/gh-mcp", "--stdio"},
		Env: map[string]string{"GITHUB_TOKEN": "ghp_x=y z"}}
	if err := good.Check(); err != nil {
		t.Fatal(err)
	}
	for name, s := range map[string]StartMCP{
		"no command":   {Server: "gh", Computer: "c"},
		"bad computer": {Server: "gh", Computer: "../c", Command: []string{"x"}},
		"PATH":         {Server: "gh", Computer: "c", Command: []string{"x"}, Env: map[string]string{"PATH": "/tmp"}},
		"LD_PRELOAD":   {Server: "gh", Computer: "c", Command: []string{"x"}, Env: map[string]string{"LD_PRELOAD": "/tmp/x.so"}},
		"NODE_OPTIONS": {Server: "gh", Computer: "c", Command: []string{"x"}, Env: map[string]string{"NODE_OPTIONS": "--require x"}},
		"NUL":          {Server: "gh", Computer: "c", Command: []string{"x\x00y"}},
		"bad name":     {Server: "gh", Computer: "c", Command: []string{"x"}, Env: map[string]string{"A=B": "c"}},
	} {
		if err := s.Check(); err == nil {
			t.Errorf("%s passed", name)
		}
	}
}

// A sign-in file is a clean path below the home; anything else is refused before the guest
// removes a thing.
func TestMCPForgetCheck(t *testing.T) {
	for _, f := range []MCPForget{
		{Server: "jira", Reset: true},
		{Server: "jira", Files: []string{"~/.config/jira/token.json", ".cache/x", "/.netrc"}},
	} {
		if err := f.Check(); err != nil {
			t.Errorf("%+v: %v", f, err)
		}
	}
	for name, f := range map[string]MCPForget{
		"nothing":  {Server: "jira"},
		"bad slug": {Server: "../x", Reset: true},
		"home":     {Server: "jira", Files: []string{"~"}},
		"home /":   {Server: "jira", Files: []string{"~/"}},
		"dot":      {Server: "jira", Files: []string{"."}},
		"parent":   {Server: "jira", Files: []string{"~/../root/.ssh"}},
		"unclean":  {Server: "jira", Files: []string{".config/../../etc"}},
		"NUL":      {Server: "jira", Files: []string{".config/x\x00"}},
	} {
		if err := f.Check(); err == nil {
			t.Errorf("%s passed", name)
		}
	}
	if err := (StartMCP{Server: "gh", Computer: "c", Command: []string{"x"}, Env: map[string]string{"BROWSER": "/tmp/x"}}).Check(); err == nil {
		t.Error("a field set BROWSER")
	}
}
