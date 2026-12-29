package harness

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// TestMCPSystemFiles compares the system files for two servers with
// testdata/mcp-system.golden; run `go test ./internal/harness -update` after a deliberate change.
func TestMCPSystemFiles(t *testing.T) {
	files, err := MCPSystemFiles([]MCPServer{{Name: "jira", URL: "https://mcp.studio.internal/jira"}, {Name: "linear", URL: "https://mcp.studio.internal/linear"}})
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, f := range files {
		if !slices.Contains(agentproto.SystemPaths, f.Path) {
			t.Errorf("%s is not a path the guest writes", f.Path)
		}
		b.WriteString("=== " + f.Path + "\n" + f.Content)
		switch filepath.Ext(f.Path) {
		case ".json":
			var v any
			if err := json.Unmarshal([]byte(f.Content), &v); err != nil {
				t.Errorf("%s: %v", f.Path, err)
			}
		case ".toml":
			var v map[string]any
			if _, err := toml.Decode(f.Content, &v); err != nil {
				t.Errorf("%s: %v", f.Path, err)
			}
		}
	}
	got := b.String()
	golden := filepath.Join("testdata", "mcp-system.golden")
	if *update {
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("%s differs; run with -update and review the diff:\n%s", golden, got)
	}

	// Codex stops at a key it doesn't know in requirements.toml, and ignores one in config.toml
	// without a word (spike S14): both hold only the keys Codex 0.162.1 took.
	type matcher struct{ Match, Value string }
	var req struct {
		MCPServers map[string]struct {
			Identity struct {
				URL     string `toml:"url"`
				Command *struct {
					Executable string    `toml:"executable"`
					Args       []matcher `toml:"args"`
				} `toml:"command"`
			} `toml:"identity"`
		} `toml:"mcp_servers"`
	}
	var conf struct {
		Approval   string `toml:"approval_policy"`
		Sandbox    string `toml:"sandbox_mode"`
		MCPServers map[string]struct {
			URL          string `toml:"url"`
			Startup      int    `toml:"startup_timeout_sec"`
			Tool         int    `toml:"tool_timeout_sec"`
			ApprovalMode string `toml:"default_tools_approval_mode"`
		} `toml:"mcp_servers"`
	}
	for _, c := range []struct {
		path string
		v    any
	}{{codexRequirements, &req}, {codexSystemConfig, &conf}} {
		i := slices.IndexFunc(files, func(f agentproto.SystemFile) bool { return f.Path == c.path })
		md, err := toml.Decode(files[i].Content, c.v)
		if err != nil || len(md.Undecoded()) > 0 {
			t.Errorf("%s: %v, keys Codex doesn't know: %v", c.path, err, md.Undecoded())
		}
	}
	if conf.Approval != "never" || conf.Sandbox != "danger-full-access" {
		t.Errorf("Codex sandboxes its commands: %q, %q", conf.Approval, conf.Sandbox)
	}
	if s := req.MCPServers["studio"].Identity.Command; s == nil || s.Executable != AgentPath || len(s.Args) != 1 || s.Args[0] != (matcher{"exact", "mcp"}) {
		t.Errorf("studio's identity: %+v", s)
	}
	if req.MCPServers["jira"].Identity.URL != "https://mcp.studio.internal/jira" || conf.MCPServers["jira"].Tool != MCPToolTimeout {
		t.Errorf("jira: %+v, %+v", req.MCPServers["jira"], conf.MCPServers["jira"])
	}

	if files, err := MCPSystemFiles(nil); err != nil || files != nil {
		t.Errorf("no servers rendered %v, %v", files, err)
	}
}
