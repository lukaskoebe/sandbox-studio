package agentcall

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

func TestPreviewName(t *testing.T) {
	home := t.TempDir()
	run := func(args ...string) int {
		var out bytes.Buffer
		return RunCLI(context.Background(), nil, append([]string{"preview"}, args...), CLIEnv{Stdout: &out, Stderr: &out, Home: home})
	}
	name := func(port int) string {
		b, err := os.ReadFile(filepath.Join(home, agentproto.PortNamesFile))
		if err != nil {
			t.Fatal(err)
		}
		var n agentproto.PortNames
		if err := json.Unmarshal(b, &n); err != nil {
			t.Fatal(err)
		}
		return n.Of(port)
	}
	if code := run("name", "3000", "Shop", "front end"); code != ExitOK || name(3000) != "Shop front end" {
		t.Errorf("name: exit %d, %q", code, name(3000))
	}
	if code := run("name", ":4000", "API docs"); code != ExitOK || name(4000) != "API docs" || name(3000) != "Shop front end" {
		t.Errorf("a second name: exit %d, %q and %q", code, name(4000), name(3000))
	}
	if code := run("name", "3000", "--clear"); code != ExitOK || name(3000) != "" || name(4000) == "" {
		t.Errorf("clear: exit %d, %q", code, name(3000))
	}
	for _, args := range [][]string{{}, {"name"}, {"name", "3000"}, {"name", "0", "x"}, {"name", "web", "x"}, {"name", "3000", " "}, {"name", "3000", "--nope"}, {"open", "3000", "x"}} {
		if code := run(args...); code != ExitUsage {
			t.Errorf("studio preview %q: exit %d", args, code)
		}
	}
}
