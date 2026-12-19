package agentproto

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

const testDigest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func TestMCPInstallImage(t *testing.T) {
	ok := MCPInstall{Server: "notes", Registry: RegistryOCI, Package: "ghcr.io/acme/mcp", Version: testDigest, Size: 10 << 20}
	if err := ok.Check(); err != nil {
		t.Fatal(err)
	}
	steps := MCPInstallSteps(ok)
	if len(steps) != 1 || !slices.Equal(steps[0].Args, []string{"docker", "pull", "ghcr.io/acme/mcp@" + testDigest}) {
		t.Errorf("steps = %v", steps)
	}
	for name, change := range map[string]func(*MCPInstall){
		"a tag":            func(in *MCPInstall) { in.Version = "1.0.0" },
		"no digest":        func(in *MCPInstall) { in.Version = "" },
		"a tag in it":      func(in *MCPInstall) { in.Package = "ghcr.io/acme/mcp:1.0" },
		"no registry":      func(in *MCPInstall) { in.Package = "acme/mcp" },
		"a port":           func(in *MCPInstall) { in.Package = "ghcr.io:5000/acme/mcp" },
		"an option":        func(in *MCPInstall) { in.Package = "--privileged" },
		"a program":        func(in *MCPInstall) { in.Bin = "sh" },
		"too large":        func(in *MCPInstall) { in.Size = MaxMCPImage + 1 },
		"a companion":      func(in *MCPInstall) { in.Companions = []MCPCompanionInstall{{Name: "x", Program: "y"}} },
		"a Python":         func(in *MCPInstall) { in.Python = UVPythons[0] },
		"another registry": func(in *MCPInstall) { in.Registry = "nuget" },
	} {
		in := ok
		change(&in)
		if err := in.Check(); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestMCPImageCheck(t *testing.T) {
	ok := MCPImage{Volumes: []string{"/data", "/home/app/.cache"}, Tmpfs: []string{"/tmp", "/run:size=64m,mode=1777"}, Entrypoint: "node", Workdir: "/app",
		User: "1000:1000", CapDrop: []string{"ALL"}, PidsLimit: 64, ReadOnly: true, NoNetwork: true, NoNewPrivileges: true, Init: true}
	if err := ok.Check(); err != nil {
		t.Fatal(err)
	}
	for name, o := range map[string]MCPImage{
		"relative volume":    {Volumes: []string{"data"}},
		"volume root":        {Volumes: []string{"/"}},
		"volume with commas": {Volumes: []string{"/data,readonly=false"}},
		"volume with dots":   {Volumes: []string{"/data/../etc"}},
		"volume in /dev":     {Volumes: []string{"/dev/sandbox-studio"}},
		"volume over files":  {Volumes: []string{"/workspace"}},
		"twice":              {Volumes: []string{"/data"}, Tmpfs: []string{"/data"}},
		"tmpfs options":      {Tmpfs: []string{"/tmp:a b"}},
		"user":               {User: "-x"},
		"workdir":            {Workdir: "app"},
		"capability":         {CapDrop: []string{"ALL --privileged"}},
		"entrypoint":         {Entrypoint: "a\x00b"},
		"process limit":      {PidsLimit: -1},
		"many volumes":       {Volumes: strings.Split("/a /b /c /d /e /f /g /h /i", " ")},
	} {
		if err := o.Check(); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestMCPImageCommand(t *testing.T) {
	s := StartMCP{Server: "notes", Computer: "s1", Command: []string{"ghcr.io/acme/mcp@" + testDigest, "--log", "debug"},
		Env:   map[string]string{"API_KEY": "hunter2", "A_URL": "https://example.com"},
		Image: &MCPImage{Volumes: []string{"/data"}, ReadOnly: true, CapDrop: []string{"ALL"}, NoNewPrivileges: true, PidsLimit: 64, Tmpfs: []string{"/tmp"}}}
	if err := s.Check(); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(MCPImageCommand(s, "studio-mcp-x"), " ")
	want := "docker run --interactive --rm --pull=never --name=studio-mcp-x --label=studio.mcp=notes --log-driver=none --read-only " +
		"--security-opt=no-new-privileges --cap-drop=ALL --pids-limit=64 --tmpfs=/tmp --mount=type=volume,src=" + MCPVolume("notes", "/data") + ",dst=/data " +
		"--mount=type=bind,src=/workspace/files,dst=/workspace/files,readonly --env=API_KEY --env=A_URL ghcr.io/acme/mcp@" + testDigest + " --log debug"
	if got != want {
		t.Errorf("command = %s\nwant      %s", got, want)
	}
	if strings.Contains(got, "hunter2") {
		t.Error("the command line holds a secret")
	}
	for _, n := range []string{"DOCKER_HOST", "docker_config", "PATH", "SSL_CERT_FILE"} {
		bad := s
		bad.Env = map[string]string{n: "x"}
		if bad.Check() == nil {
			t.Errorf("%s: want an error", n)
		}
	}
	bad := s
	bad.Image = &MCPImage{Volumes: []string{"/proc"}}
	if bad.Check() == nil {
		t.Error("a start with a bad container: want an error")
	}
}

// A guest from before images refuses the install by its registry, and one that gets a start with
// an image it doesn't know can't have the program: the record's Program is no path.
func TestMCPImageOlderGuest(t *testing.T) {
	raw, err := json.Marshal(MCPInstall{Server: "notes", Registry: RegistryOCI, Package: "ghcr.io/acme/mcp", Version: testDigest})
	if err != nil {
		t.Fatal(err)
	}
	var old struct {
		Registry string `json:"registry"`
	}
	if err := json.Unmarshal(raw, &old); err != nil || old.Registry == RegistryNPM || old.Registry == RegistryPyPI {
		t.Errorf("an older guest would install %q", old.Registry)
	}
	if p := MCPImageProgram("ghcr.io/acme/mcp", testDigest); strings.HasPrefix(p, "/") {
		t.Errorf("program %s reads as a path", p)
	}
}
