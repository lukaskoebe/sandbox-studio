//go:build linux

package guest

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

func TestOpenEnv(t *testing.T) {
	env := openEnv([]string{"HOME=/home/agent", "PATH=/usr/bin:/bin", "PATH=/opt/x:/usr/bin"}, "/run/bin")
	// exec takes the last of a name, so the process sees the open commands first.
	var path, browser string
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			path = v
		}
		if v, ok := strings.CutPrefix(kv, "BROWSER="); ok {
			browser = v
		}
	}
	if path != "/run/bin:/opt/x:/usr/bin" || browser != "/run/bin/xdg-open" {
		t.Fatalf("PATH %q, BROWSER %q", path, browser)
	}
}

func TestLinkOpenCommands(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "bin")
	self := filepath.Join(t.TempDir(), "studio-agent")
	if err := linkOpenCommands(dir, self); err != nil {
		t.Fatal(err)
	}
	for _, name := range agentproto.MCPOpenCommands {
		if target, err := os.Readlink(filepath.Join(dir, name)); err != nil || target != self {
			t.Fatalf("%s → %q, %v", name, target, err)
		}
	}
	if err := linkOpenCommands(dir, self); err != nil {
		t.Fatalf("again: %v", err)
	}
}

func TestForgetHome(t *testing.T) {
	var ran [][]string
	run := func(name string, args ...string) ([]byte, error) {
		ran = append(ran, append([]string{name}, args...))
		return nil, nil
	}
	err := forgetHome(run, "/home/agent", "/nowhere", agentproto.MCPForget{Server: "jira", Files: []string{"~/.config/jira/token.json", ".cache/jira"}})
	if err != nil {
		t.Fatal(err)
	}
	want := [][]string{{"rm", "-rf", "--", "/home/agent/.config/jira/token.json"}, {"rm", "-rf", "--", "/home/agent/.cache/jira"}}
	if !slices.EqualFunc(ran, want, slices.Equal) {
		t.Fatalf("ran %q", ran)
	}
	ran = nil
	skel := t.TempDir()
	if err := forgetHome(run, "/home/agent", skel, agentproto.MCPForget{Server: "jira", Reset: true}); err != nil {
		t.Fatal(err)
	}
	want = [][]string{{"find", "/home/agent", "-mindepth", "1", "-delete"}, {"cp", "-a", skel + "/.", "/home/agent"}}
	if !slices.EqualFunc(ran, want, slices.Equal) {
		t.Fatalf("reset ran %q", ran)
	}
	if err := forgetHome(run, "/home/agent", skel, agentproto.MCPForget{Server: "jira", Files: []string{"../etc/passwd"}}); err == nil {
		t.Fatal("a file outside the home was removed")
	}
}
