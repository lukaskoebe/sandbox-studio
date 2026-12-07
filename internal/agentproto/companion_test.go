package agentproto

import (
	"slices"
	"strings"
	"testing"
)

const hash = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func TestMCPCompanionInstallCheck(t *testing.T) {
	ok := []MCPCompanionInstall{
		{Name: "bridge", URL: "https://github.com/acme/tool/releases/download/v1.0.0/tool-linux-amd64", ChecksumURL: "https://github.com/acme/tool/releases/download/v1.0.0/tool-linux-amd64.sha256"},
		{Name: "bridge", URL: "https://example.com/tool", SHA256: hash, Pinned: true},
		{Name: "db", URL: "https://example.com:443/db-1.2.tar.gz", Path: "db-1.2/bin/db"},
		{Name: "db", URL: "https://example.com/db.zip", Path: "./db"},
		{Name: "daemon", Program: "acme-daemon"},
		{Name: "plain", URL: "https://example.com/tool"},
	}
	for _, c := range ok {
		if err := c.Check(); err != nil {
			t.Errorf("%+v: %v", c, err)
		}
	}
	bad := map[string]MCPCompanionInstall{
		"no source":           {Name: "x"},
		"both sources":        {Name: "x", Program: "a", URL: "https://example.com/a"},
		"bad name":            {Name: "X_1", Program: "a"},
		"program with a hash": {Name: "x", Program: "a", SHA256: hash},
		"program path":        {Name: "x", Program: "../bin/sh"},
		"http":                {Name: "x", URL: "http://example.com/a"},
		"file":                {Name: "x", URL: "file:///etc/passwd"},
		"user":                {Name: "x", URL: "https://me:pw@example.com/a"},
		"port":                {Name: "x", URL: "https://example.com:8443/a"},
		"blank":               {Name: "x", URL: "https://example.com/a b"},
		"newline":             {Name: "x", URL: "https://example.com/a\n-o/etc/x"},
		"short hash":          {Name: "x", URL: "https://example.com/a", SHA256: "abc"},
		"upper hash":          {Name: "x", URL: "https://example.com/a", SHA256: strings.ToUpper(hash)},
		"path for a binary":   {Name: "x", URL: "https://example.com/a", Path: "a"},
		"archive, no path":    {Name: "x", URL: "https://example.com/a.tar.gz"},
		"path leaves":         {Name: "x", URL: "https://example.com/a.tar.gz", Path: "../a"},
		"absolute path":       {Name: "x", URL: "https://example.com/a.zip", Path: "/bin/sh"},
		"bad checksum url":    {Name: "x", URL: "https://example.com/a", ChecksumURL: "http://example.com/a.sha256"},
	}
	for name, c := range bad {
		if err := c.Check(); err == nil {
			t.Errorf("%s: %+v passed", name, c)
		}
	}
	in := MCPInstall{Server: "wa", Registry: RegistryPyPI, Package: "pkg", Version: "1.0"}
	in.Companions = []MCPCompanionInstall{{Name: "a", Program: "a"}, {Name: "a", Program: "b"}}
	if err := in.Check(); err == nil || !strings.Contains(err.Error(), "two companions") {
		t.Errorf("duplicate names: %v", err)
	}
	in.Companions = []MCPCompanionInstall{{Name: "a", Program: "a"}, {Name: "b", Program: "a"}, {Name: "c", Program: "a"}, {Name: "d", Program: "a"}, {Name: "e", Program: "a"}}
	if err := in.Check(); err == nil {
		t.Error("five companions passed")
	}
}

func TestCompanionSteps(t *testing.T) {
	in := MCPInstall{Server: "wa", Registry: RegistryNPM, Package: "pkg", Version: "1.0.0", Companions: []MCPCompanionInstall{
		{Name: "daemon", Program: "pkg-daemon"},
		{Name: "bridge", URL: "https://github.com/acme/b/releases/download/v1/bridge-linux-amd64", ChecksumURL: "https://checks.example.com/bridge.sha256"},
		{Name: "db", URL: "https://example.com/db.tar.gz", Path: "bin/db", SHA256: hash},
		{Name: "odd", URL: "https://example.com/get?file=x"},
	}}
	if err := in.Check(); err != nil {
		t.Fatal(err)
	}
	steps := MCPInstallSteps(in)
	if len(steps) != 5 {
		t.Fatalf("%d steps: %+v", len(steps), steps)
	}
	if steps[0].Args[0] != "npm" {
		t.Errorf("the package installs first: %v", steps[0].Args)
	}
	curl := "curl --fail --silent --show-error --location --proto =https --proto-redir =https --max-filesize 536870912 --retry 2 --create-dirs --output "
	want := []string{
		curl + "/opt/mcp/wa/.download/bridge/bridge-linux-amd64 https://github.com/acme/b/releases/download/v1/bridge-linux-amd64",
		curl + "/opt/mcp/wa/.download/bridge/checksum https://checks.example.com/bridge.sha256",
		curl + "/opt/mcp/wa/.download/db/db.tar.gz https://example.com/db.tar.gz", // a given hash needs no checksum file
		curl + "/opt/mcp/wa/.download/odd/get https://example.com/get?file=x",
	}
	for i, w := range want {
		if got := strings.Join(steps[i+1].Args, " "); got != w {
			t.Errorf("step %d:\n got %s\nwant %s", i+1, got, w)
		}
	}
	if hosts := CompanionHosts(in); !slices.Equal(hosts, []string{"github.com", "checks.example.com", "example.com"}) {
		t.Errorf("hosts %v", hosts)
	}
}

func TestCompanionFileAndArchive(t *testing.T) {
	for raw, want := range map[string][2]string{
		"https://example.com/a/tool-linux-amd64":    {"tool-linux-amd64", ""},
		"https://example.com/a/tool.tar.gz?x=1":     {"tool.tar.gz", "tar.gz"},
		"https://example.com/a/Tool.TGZ":            {"Tool.TGZ", "tar.gz"},
		"https://example.com/a/tool.zip":            {"tool.zip", "zip"},
		"https://example.com/":                      {"download", ""},
		"https://example.com/checksum":              {"download", ""},
		"https://example.com/a/%2e%2e%2fetc%2fx":    {"x", ""}, // decoded, only its last part counts
		"https://example.com/a/..":                  {"download", ""},
		"https://example.com/a/name%20with%20blank": {"download", ""},
	} {
		if got := CompanionFile(raw); got != want[0] {
			t.Errorf("CompanionFile(%s) = %q, want %q", raw, got, want[0])
		}
		if got := CompanionArchive(raw); got != want[1] {
			t.Errorf("CompanionArchive(%s) = %q, want %q", raw, got, want[1])
		}
	}
}

func TestStartCompanionCheck(t *testing.T) {
	ok := StartCompanion{Name: "bridge", Command: []string{"/opt/mcp/wa/companions/bridge/bridge", "-port", "8080"},
		Env: map[string]string{"DB_KEY": "x"}, ReadyPort: 8080, ReadyTimeout: 120}
	if err := ok.Check(); err != nil {
		t.Fatal(err)
	}
	if ok.ReadyWait() != 120 || (StartCompanion{}).ReadyWait() != DefaultCompanionReadyTimeout {
		t.Error("ready wait")
	}
	for name, mod := range map[string]func(*StartCompanion){
		"name":     func(s *StartCompanion) { s.Name = "A" },
		"command":  func(s *StartCompanion) { s.Command = nil },
		"nul":      func(s *StartCompanion) { s.Command = []string{"a\x00b"} },
		"env name": func(s *StartCompanion) { s.Env = map[string]string{"PATH": "/tmp"} },
		"prefix":   func(s *StartCompanion) { s.Env = map[string]string{"LD_PRELOAD": "/tmp/x.so"} },
		"port":     func(s *StartCompanion) { s.ReadyPort = 70000 },
		"timeout":  func(s *StartCompanion) { s.ReadyTimeout = MaxCompanionReadyTimeout + 1 },
	} {
		s := ok
		s.Env = map[string]string{}
		mod(&s)
		if err := s.Check(); err == nil {
			t.Errorf("%s passed", name)
		}
	}
	set := MCPCompanions{Server: "wa", Companions: []StartCompanion{ok, ok}}
	if err := set.Check(); err == nil {
		t.Error("two companions of one name passed")
	}
	if err := (MCPCompanionRef{Server: "wa"}).Check(true); err == nil {
		t.Error("a nameless ref passed")
	}
}

func TestCleanArchivePath(t *testing.T) {
	for p, want := range map[string]string{"bin/tool": "bin/tool", "./tool": "tool", "a/./b": "a/b", "a/../b": "b"} {
		if got, err := CleanArchivePath(p); err != nil || got != want {
			t.Errorf("%q: %q, %v", p, got, err)
		}
	}
	for _, p := range []string{"", "/tool", "..", "../tool", "a/../../tool", ".", "a\\b"} {
		if _, err := CleanArchivePath(p); err == nil {
			t.Errorf("%q passed", p)
		}
	}
}
