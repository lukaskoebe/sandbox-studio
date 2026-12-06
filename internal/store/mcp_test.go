package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestMCPServers(t *testing.T) {
	ctx := context.Background()
	s, work, other := openTeammateStore(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	sec, err := s.CreateSecret(ctx, Secret{ID: NewID(), EnvironmentID: work.ID, Name: "MCP_JIRA_TOKEN", Sealed: []byte("x"), Placeholder: "p1", StudioOnly: true})
	must(err)
	foreign, err := s.CreateSecret(ctx, Secret{ID: NewID(), EnvironmentID: other.ID, Name: "MCP_OTHER", Sealed: []byte("x"), Placeholder: "p2", StudioOnly: true})
	must(err)

	m := MCPServer{EnvironmentID: work.ID, Slug: "jira", Title: "Jira", Source: "custom", ServerJSON: json.RawMessage(`{"name":"x"}`),
		Target: "remote:0", FieldValues: map[string]string{"site": "acme"}, Secrets: map[string]string{"token": sec.ID}, Auth: "header",
		AssignAll: true, Status: "ready"}
	tools := []MCPTool{{Name: "echo", Def: json.RawMessage(`{"name":"echo"}`), Hash: "h1", Policy: MCPAllow, State: MCPToolSeen}}
	created, err := s.CreateMCPServer(ctx, m, tools)
	must(err)
	if _, err := s.CreateMCPServer(ctx, m, nil); !errors.Is(err, ErrExists) {
		t.Fatalf("a taken slug: %v", err)
	}
	bad := m
	bad.Slug, bad.Secrets = "bad", map[string]string{"token": foreign.ID}
	if _, err := s.CreateMCPServer(ctx, bad, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another environment's secret: %v", err)
	}
	got, err := s.MCPServerBySlug(ctx, work.ID, "jira")
	must(err)
	if got.ID != created.ID || got.Secrets["token"] != sec.ID || got.FieldValues["site"] != "acme" || !got.AssignAll {
		t.Fatalf("read back %+v", got)
	}
	if slug, err := s.SecretMCPServer(ctx, work.ID, sec.ID); err != nil || slug != "jira" {
		t.Fatalf("the secret's server: %q, %v", slug, err)
	}
	// A secret in use can't be deleted.
	if err := s.DeleteSecret(ctx, work.ID, sec.ID); err == nil {
		t.Fatal("deleted a secret a server uses")
	}

	// Assignments: every computer, or the listed ones.
	sb, err := s.CreateSandbox(ctx, Sandbox{EnvironmentID: work.ID, Name: "box", CPUs: 1, MemoryMiB: 512, WorkspaceMiB: 1024, DockerMiB: 1024})
	must(err)
	sb2, err := s.CreateSandbox(ctx, Sandbox{EnvironmentID: work.ID, Name: "box2", CPUs: 1, MemoryMiB: 512, WorkspaceMiB: 1024, DockerMiB: 1024})
	must(err)
	for _, b := range []Sandbox{sb, sb2} {
		if list, err := s.MCPServersFor(ctx, b); err != nil || len(list) != 1 {
			t.Fatalf("assigned to all: %v, %v", list, err)
		}
	}
	must(s.SetMCPAssignments(ctx, work.ID, created.ID, false, []string{sb.ID, sb.ID}))
	if list, _ := s.MCPServersFor(ctx, sb2); len(list) != 0 {
		t.Fatalf("an unassigned computer has %v", list)
	}
	if list, _ := s.MCPServersFor(ctx, sb); len(list) != 1 {
		t.Fatalf("the assigned computer has %v", list)
	}
	if ids, _ := s.MCPAssignments(ctx, created.ID); len(ids) != 1 || ids[0] != sb.ID {
		t.Fatalf("assignments %v", ids)
	}
	if err := s.SetMCPAssignments(ctx, work.ID, created.ID, false, []string{"nope"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an unknown sandbox: %v", err)
	}
	must(s.SetMCPServerStatus(ctx, work.ID, created.ID, "off", ""))
	if list, _ := s.MCPServersFor(ctx, sb); len(list) != 0 {
		t.Fatalf("a server that is off is listed: %v", list)
	}

	// Tools.
	must(s.PutMCPTools(ctx, []MCPTool{{MCPID: created.ID, Name: "echo", Def: json.RawMessage(`{"name":"echo","description":"new"}`), Hash: "h2",
		PrevDef: json.RawMessage(`{"name":"echo"}`), Policy: MCPReview, State: MCPToolChanged}}))
	tool, err := s.MCPTool(ctx, created.ID, "echo")
	must(err)
	if tool.Hash != "h2" || tool.State != MCPToolChanged || string(tool.PrevDef) != `{"name":"echo"}` || tool.Policy != MCPReview {
		t.Fatalf("tool %+v", tool)
	}
	must(s.SetMCPToolPolicy(ctx, created.ID, "echo", MCPOff))
	// Setting a policy takes note of the change.
	if tool, err = s.MCPTool(ctx, created.ID, "echo"); err != nil || tool.Policy != MCPOff || tool.State != MCPToolSeen || len(tool.PrevDef) != 0 {
		t.Fatalf("after a policy: %+v, %v", tool, err)
	}
	if err := s.SetMCPToolPolicy(ctx, created.ID, "nope", MCPOff); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an unknown tool: %v", err)
	}

	// Calls are pruned by age and by count.
	old := time.Now().Add(-8 * 24 * time.Hour)
	must(s.AddMCPCall(ctx, MCPCall{MCPID: created.ID, Tool: "echo", ArgsHash: "a", DecidedBy: "policy", Status: "ok", At: old}))
	for range 3 {
		must(s.AddMCPCall(ctx, MCPCall{MCPID: created.ID, Tool: "echo", ArgsHash: "a", DecidedBy: "policy", Status: "ok"}))
	}
	if n, err := s.PruneMCPCalls(ctx, time.Now().Add(-7*24*time.Hour), 2); err != nil || n != 2 {
		t.Fatalf("pruned %d, %v", n, err)
	}
	if calls, _ := s.MCPCalls(ctx, created.ID, 10); len(calls) != 2 {
		t.Fatalf("calls left: %v", calls)
	}

	// Deleting the server takes its rows and frees the secret.
	must(s.DeleteMCPServer(ctx, work.ID, created.ID))
	if tools, _ := s.MCPTools(ctx, created.ID); len(tools) != 0 {
		t.Fatalf("tools left: %v", tools)
	}
	must(s.DeleteSecret(ctx, work.ID, sec.ID))
}

// Deleting an environment takes its servers with the secrets they use.
func TestMCPServerEnvironmentDelete(t *testing.T) {
	ctx := context.Background()
	s, work, _ := openTeammateStore(t)
	sec, err := s.CreateSecret(ctx, Secret{ID: NewID(), EnvironmentID: work.ID, Name: "MCP_JIRA_TOKEN", Sealed: []byte("x"), Placeholder: "p1", StudioOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateMCPServer(ctx, MCPServer{EnvironmentID: work.ID, Slug: "jira", Title: "Jira", Source: "custom", ServerJSON: json.RawMessage(`{}`),
		Target: "remote:0", Secrets: map[string]string{"token": sec.ID}, Auth: "header", AssignAll: true, Status: "ready"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteEnvironment(ctx, work.ID); err != nil {
		t.Fatal(err)
	}
}

// A package server's broker VM, install record and placeholder fields.
func TestMCPBroker(t *testing.T) {
	ctx := context.Background()
	s, work, _ := openTeammateStore(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	sec, err := s.CreateSecret(ctx, Secret{ID: NewID(), EnvironmentID: work.ID, Name: "MCP_GH_TOKEN", Sealed: []byte("x"), Placeholder: "p1", StudioOnly: true})
	must(err)
	plain, err := s.CreateSecret(ctx, Secret{ID: NewID(), EnvironmentID: work.ID, Name: "MCP_GH_OTHER", Sealed: []byte("x"), Placeholder: "p2", StudioOnly: true})
	must(err)
	in := &MCPInstall{Registry: "npm", Package: "@acme/gh-mcp", Version: "1.2.3"}
	m, err := s.CreateMCPServer(ctx, MCPServer{EnvironmentID: work.ID, Slug: "gh", Title: "GitHub", Source: "custom", ServerJSON: json.RawMessage(`{}`),
		Target: "package:0", Secrets: map[string]string{"TOKEN": sec.ID, "OTHER": plain.ID}, PlaceholderHosts: map[string][]string{"TOKEN": {"api.github.com"}},
		Placeholders: map[string]string{"TOKEN": "studio-abc"}, Auth: "header", AssignAll: true, Status: "installing", Install: in}, nil)
	must(err)
	got, err := s.MCPServer(ctx, work.ID, m.ID)
	must(err)
	if got.Install == nil || got.Install.Package != "@acme/gh-mcp" || got.Placeholders["TOKEN"] != "studio-abc" || len(got.PlaceholderHosts["TOKEN"]) != 1 ||
		got.Placeholders["OTHER"] != "" {
		t.Fatalf("read back %+v", got)
	}
	if _, err := s.BrokerSandbox(ctx, work.ID, m.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a broker before one was made: %v", err)
	}
	sb, err := s.CreateBrokerSandbox(ctx, Sandbox{EnvironmentID: work.ID, Name: "mcp-gh", CPUs: 1, MemoryMiB: 1024, WorkspaceMiB: 1024, DockerMiB: 256}, m.ID)
	must(err)
	if sb.Kind != SandboxKindMCPBroker {
		t.Fatalf("kind %q", sb.Kind)
	}
	if _, err := s.CreateBrokerSandbox(ctx, Sandbox{EnvironmentID: work.ID, Name: "mcp-gh", CPUs: 1, MemoryMiB: 1024}, m.ID); !errors.Is(err, ErrExists) {
		t.Fatalf("a second broker: %v", err)
	}
	if b, err := s.BrokerSandbox(ctx, work.ID, m.ID); err != nil || b.ID != sb.ID {
		t.Fatalf("the broker: %+v, %v", b, err)
	}
	if srv, err := s.BrokerServer(ctx, work.ID, sb.ID); err != nil || srv.ID != m.ID {
		t.Fatalf("the broker's server: %+v, %v", srv, err)
	}
	list, err := s.BrokerSecrets(ctx, work.ID, sb.ID)
	must(err)
	if len(list) != 1 || list[0].SecretID != sec.ID || list[0].Placeholder != "studio-abc" || list[0].Hosts[0] != "api.github.com" {
		t.Fatalf("broker secrets %+v", list)
	}
	in.Path, in.Integrity = "/opt/mcp/gh/node_modules/.bin/gh-mcp", "sha512-x"
	must(s.SetMCPInstall(ctx, work.ID, m.ID, in, "added 1 package"))
	if got, _ := s.MCPServer(ctx, work.ID, m.ID); got.Install.Path != in.Path || got.Install.Integrity != "sha512-x" {
		t.Fatalf("install %+v", got.Install)
	}
	if log, err := s.MCPInstallLog(ctx, work.ID, m.ID); err != nil || log != "added 1 package" {
		t.Fatalf("log %q, %v", log, err)
	}
	// Once the row is gone, a new broker can be made.
	must(s.DeleteSandbox(ctx, work.ID, sb.ID))
	if _, err := s.CreateBrokerSandbox(ctx, Sandbox{EnvironmentID: work.ID, Name: "mcp-gh", CPUs: 1, MemoryMiB: 1024, WorkspaceMiB: 1024, DockerMiB: 256}, m.ID); err != nil {
		t.Fatalf("a new broker: %v", err)
	}
	if all, _ := s.BrokerSandboxes(ctx); len(all) != 1 {
		t.Fatalf("brokers %v", all)
	}
	must(s.ClearBroker(ctx, work.ID, m.ID))
	if got, _ := s.MCPServer(ctx, work.ID, m.ID); got.BrokerID != "" {
		t.Fatalf("broker kept: %q", got.BrokerID)
	}
}

// A forge's or provider's secret that an MCP server's field uses isn't deleted with the
// forge's credential: the delete is refused, and the forge keeps it.
func TestOwnedSecretUsedByAnMCPServer(t *testing.T) {
	ctx := context.Background()
	st, env, _ := openTeammateStore(t)
	sec, err := st.CreateSecret(ctx, Secret{ID: NewID(), EnvironmentID: env.ID, Name: "FORGE_TOKEN", Placeholder: "p-1", Sealed: []byte("x"), StudioOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	m, err := st.CreateMCPServer(ctx, MCPServer{EnvironmentID: env.ID, Slug: "tracker", Title: "Tracker", Source: "custom", ServerJSON: []byte(`{}`),
		Target: "remote:0", Auth: "header", Status: "ready", Secrets: map[string]string{"X-Api-Key": sec.ID}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := st.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := deleteOwnedSecret(ctx, tx, env.ID, sec.ID); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), m.Slug) {
		t.Fatalf("err %v, want ErrConflict naming %s", err, m.Slug)
	}
}
