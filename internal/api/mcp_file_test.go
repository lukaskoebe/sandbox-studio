package api

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/envrepo"
	"github.com/lukaskoebe/sandbox-studio/internal/gitreview"
	"github.com/lukaskoebe/sandbox-studio/internal/mcp"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
)

const indexerFile = `title: Index
source: custom
target: package:0
server:
  name: io.github.example/index
  description: An index
  version: 1.0.0
  packages:
    - registryType: npm
      identifier: example-index
      version: 1.0.0
      transport:
        type: stdio
fields:
  env:LOG_LEVEL: debug
secrets:
  env:API_KEY: SHARED
computers: all
extras:
  - env: LOG_LEVEL
  - env: API_KEY
    secret: true
companions:
  - name: store
    program: example-store
    args: [--port, "9200"]
    env:
      DATA: /data
    secrets:
      TOKEN: SHARED
    ready-port: 9200
`

// An MCP server's file sets up its extra settings and its companion programs, a change of the
// file changes them, and a file older than those keys gets them from the rows.
func TestMCPFileExtrasAndCompanions(t *testing.T) {
	h, s := newTestServer(t)
	ctx := context.Background()
	s.MCP = &mcp.Service{Store: s.Store, Vault: s.Vault, Bus: s.Bus, Log: s.Log, Brokers: noVMs{}, Guest: noGuest{}}
	t.Cleanup(s.MCP.Close)
	s.Git = &gitreview.Service{Store: s.Store, Secrets: s.Vault, Bus: s.Bus, Dir: t.TempDir(), RepoDir: t.TempDir(), Log: s.Log}
	s.EnvRepo = &envrepo.Service{Store: s.Store, Repos: s.Git, Files: EnvFiles{S: s}, Log: s.Log}
	env := newEnvironment(t, s, "work")
	shared, err := s.Vault.Create(ctx, store.Secret{EnvironmentID: env.ID, Name: "SHARED", Hosts: []string{"api.example.com"}}, "a-value")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.EnvRepo.Move(ctx, env); err != nil {
		t.Fatal(err)
	}
	const p = "mcp/index.yaml"
	edit := func(content string) store.SettingsApplied {
		t.Helper()
		base := ""
		if rec := do(h, "GET", testOrigin+"/api/environments/"+env.ID+"/settings/repository/file?path="+p, ""); rec.Code == http.StatusOK {
			base = decode[RepoFile](t, rec).Blob
		}
		_, a, err := s.EnvRepo.EditFile(ctx, env.ID, p, []byte(content), base, "")
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	server := func() store.MCPServer {
		t.Helper()
		m, err := s.Store.MCPServerBySlug(ctx, env.ID, "index")
		if err != nil {
			t.Fatal(err)
		}
		// The install fails here, without a computer: a change waits for its end.
		for i := 0; s.MCP.Installing(m.ID) && i < 200; i++ {
			time.Sleep(20 * time.Millisecond)
		}
		return m
	}
	if a := edit(indexerFile); len(a.Pending) > 0 {
		t.Fatalf("the new server waits: %s", a.Problem)
	}
	m := server()
	if len(m.Extras) != 2 || m.FieldValues["env:LOG_LEVEL"] != "debug" || m.Secrets["env:API_KEY"] != shared.ID {
		t.Fatalf("extras %+v, fields %v, secrets %v", m.Extras, m.FieldValues, m.Secrets)
	}
	if len(m.Companions) != 1 || m.Companions[0].Program != "example-store" || m.Companions[0].Secrets["TOKEN"] != shared.ID || m.Companions[0].ReadyPort != 9200 {
		t.Fatalf("companions %+v", m.Companions)
	}

	// What the rows say is what the file says.
	rows, err := EnvFiles{S: s}.Export(ctx, env.ID)
	if err != nil {
		t.Fatal(err)
	}
	if items, ds := studiorepo.PlanFile(p, []byte(indexerFile), rows[p]); len(items) != 0 || len(ds) != 0 {
		t.Fatalf("the export differs: %v %v\n%s", items, ds, rows[p])
	}

	// A change: one extra goes with its value, the companion keeps the computer running.
	next := strings.NewReplacer("  env:LOG_LEVEL: debug\n", "", "fields:\n", "", "  - env: LOG_LEVEL\n", "", "    ready-port: 9200\n", "    keep-running: true\n").Replace(indexerFile)
	if a := edit(next); len(a.Pending) > 0 {
		t.Fatalf("the change waits: %s", a.Problem)
	}
	m = server()
	if len(m.Extras) != 1 || m.FieldValues["env:LOG_LEVEL"] != "" || m.Companions[0].Mode != store.CompanionKeep || m.Companions[0].ReadyPort != 0 {
		t.Fatalf("after the change: extras %+v, fields %v, companions %+v", m.Extras, m.FieldValues, m.Companions)
	}

	// A variable only Studio has a value for: the change applies, and says what is missing.
	if a := edit(strings.Replace(next, "      TOKEN: SHARED\n", "      TOKEN: "+studiorepo.SetInStudio+"\n", 1)); len(a.Pending) != 0 {
		t.Fatalf("a variable that has its secret: %s", a.Problem)
	}
	if a := edit(strings.Replace(next, "      TOKEN: SHARED\n", "      OTHER: "+studiorepo.SetInStudio+"\n", 1)); len(a.Pending) != 1 || !strings.Contains(a.Problem, "store's OTHER") {
		t.Fatalf("a variable without a value: %+v", a)
	}
}
