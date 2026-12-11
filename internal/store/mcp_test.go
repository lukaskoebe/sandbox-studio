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
		AssignAll: true, Status: "ready", Extras: []MCPExtra{{Kind: MCPExtraHeader, Name: "X-Org", Secret: false}}}
	tools := []MCPTool{{Name: "echo", Def: json.RawMessage(`{"name":"echo"}`), Hash: "h1", Policy: MCPAllow, State: MCPToolSeen}}
	created, err := s.CreateMCPServer(ctx, m, tools)
	must(err)
	// Extras round-trip, and an update replaces them.
	if len(created.Extras) != 1 || created.Extras[0].Field() != "header:X-Org" {
		t.Fatalf("created extras %+v", created.Extras)
	}
	created.Extras = []MCPExtra{{Kind: MCPExtraHeader, Name: "X-Api-Key", Secret: true}}
	if again, err := s.UpdateMCPServer(ctx, created); err != nil || len(again.Extras) != 1 || !again.Extras[0].Secret || again.Extras[0].Name != "X-Api-Key" {
		t.Fatalf("updated extras %+v %v", again.Extras, err)
	}
	created.Extras = nil
	if again, err := s.UpdateMCPServer(ctx, created); err != nil || again.Extras == nil || len(again.Extras) != 0 {
		t.Fatalf("cleared extras %+v %v", again.Extras, err)
	}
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
	// Treat as read holds while the definition does: a new one clears it.
	must(s.SetMCPToolTreatAsRead(ctx, created.ID, "echo", true))
	tool, _ = s.MCPTool(ctx, created.ID, "echo")
	tool.State = MCPToolSeen
	tool.TreatAsRead = false // what the caller passes doesn't override the user's word
	must(s.PutMCPTools(ctx, []MCPTool{tool}))
	if tool, _ = s.MCPTool(ctx, created.ID, "echo"); !tool.TreatAsRead {
		t.Fatalf("the same definition lost Treat as read: %+v", tool)
	}
	tool.Def, tool.Hash = json.RawMessage(`{"name":"echo","description":"newer"}`), "h3"
	must(s.PutMCPTools(ctx, []MCPTool{tool}))
	if tool, _ = s.MCPTool(ctx, created.ID, "echo"); tool.TreatAsRead {
		t.Fatalf("a new definition kept Treat as read: %+v", tool)
	}
	if err := s.SetMCPToolTreatAsRead(ctx, created.ID, "nope", true); !errors.Is(err, ErrNotFound) {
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
// A tool's view is stored only for its current definition: a slow write for an older one doesn't
// replace the newer one's.
func TestMCPToolViewForCurrentDefinition(t *testing.T) {
	ctx := context.Background()
	s, work, _ := openTeammateStore(t)
	m, err := s.CreateMCPServer(ctx, MCPServer{EnvironmentID: work.ID, Slug: "views", Title: "Views", Source: "custom",
		ServerJSON: json.RawMessage(`{"name":"x"}`), Target: "remote:0", Auth: "none", Status: "ready"},
		[]MCPTool{{Name: "echo", Def: json.RawMessage(`{"name":"echo"}`), Hash: "h1", Policy: MCPReview, State: MCPToolSeen}})
	if err != nil {
		t.Fatal(err)
	}
	put := func(hash, sentence string) error {
		return s.PutMCPToolView(ctx, MCPToolView{MCPID: m.ID, Tool: "echo", DefHash: hash, View: json.RawMessage(`{"sentence":"` + sentence + `"}`), Model: "small"})
	}
	stored := func() MCPToolView {
		t.Helper()
		v, err := s.MCPToolView(ctx, m.ID, "echo")
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if err := put("h1", "first"); err != nil {
		t.Fatal(err)
	}
	if v := stored(); v.DefHash != "h1" || string(v.View) != `{"sentence":"first"}` {
		t.Fatalf("stored %+v", v)
	}
	// The definition changes, and its view is written before the old one's slow write ends.
	if err := s.PutMCPTools(ctx, []MCPTool{{MCPID: m.ID, Name: "echo", Def: json.RawMessage(`{"name":"echo","description":"new"}`), Hash: "h2",
		Policy: MCPReview, State: MCPToolChanged}}); err != nil {
		t.Fatal(err)
	}
	if err := put("h2", "second"); err != nil {
		t.Fatal(err)
	}
	if err := put("h1", "late"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an old definition's write: %v", err)
	}
	if v := stored(); v.DefHash != "h2" || string(v.View) != `{"sentence":"second"}` {
		t.Fatalf("after an old definition's write: %+v", v)
	}
	// Nor is one stored for a tool the server hasn't got.
	if err := s.PutMCPToolView(ctx, MCPToolView{MCPID: m.ID, Tool: "gone", DefHash: "h2", Refused: "x"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an unknown tool's view: %v", err)
	}
	if _, err := s.MCPToolView(ctx, m.ID, "gone"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an unknown tool's view was stored: %v", err)
	}
}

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
	if got.StopIdleMinutes != 0 {
		t.Fatalf("a new server stops after %d idle minutes, not the default", got.StopIdleMinutes)
	}
	must(s.SetMCPStopIdle(ctx, work.ID, m.ID, -1))
	if got, _ := s.MCPServer(ctx, work.ID, m.ID); got.StopIdleMinutes != -1 {
		t.Fatalf("stop when idle: %d", got.StopIdleMinutes)
	}
	if err := s.SetMCPStopIdle(ctx, work.ID, "nope", 5); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an unknown server: %v", err)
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

func TestMCPCompanions(t *testing.T) {
	ctx := context.Background()
	s, work, other := openTeammateStore(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	sec, err := s.CreateSecret(ctx, Secret{ID: NewID(), EnvironmentID: work.ID, Name: "DB_KEY", Sealed: []byte("x"), Placeholder: "p1"})
	must(err)
	foreign, err := s.CreateSecret(ctx, Secret{ID: NewID(), EnvironmentID: other.ID, Name: "OTHER", Sealed: []byte("x"), Placeholder: "p2"})
	must(err)
	bridge := MCPCompanion{Name: "bridge", URL: "https://example.com/bridge-linux-{arch}", ChecksumURL: "https://example.com/bridge-linux-{arch}.sha256",
		Args: []string{"-port", "8080"}, Env: map[string]string{"ENCRYPT": "true"}, Secrets: map[string]string{"DB_KEY": sec.ID},
		ReadyPort: 8080, Mode: CompanionKeep}
	m := MCPServer{EnvironmentID: work.ID, Slug: "chat", Title: "Chat", Source: "custom", ServerJSON: json.RawMessage(`{}`), Target: "package:0",
		Auth: "none", Status: "installing", Install: &MCPInstall{Registry: "pypi", Package: "chat-mcp", Version: "1.0.0"},
		Companions: []MCPCompanion{bridge, {Name: "indexer", Program: "chat-indexer", Mode: CompanionWithServer}}}
	created, err := s.CreateMCPServer(ctx, m, nil)
	must(err)
	got, err := s.MCPServer(ctx, work.ID, created.ID)
	must(err)
	if len(got.Companions) != 2 || got.Companions[0].Secrets["DB_KEY"] != sec.ID || got.Companions[0].Env["ENCRYPT"] != "true" ||
		got.Companions[0].ReadyPort != 8080 || got.Companions[1].Program != "chat-indexer" || got.Companions[1].Args == nil {
		t.Fatalf("read back %+v", got.Companions)
	}
	if slug, err := s.SecretMCPServer(ctx, work.ID, sec.ID); err != nil || slug != "chat" {
		t.Fatalf("the secret's server: %q, %v", slug, err)
	}
	if err := s.DeleteSecret(ctx, work.ID, sec.ID); err == nil {
		t.Fatal("deleted a secret a companion uses")
	}

	// The install's pins live in the install record.
	in := *got.Install
	in.Companions = []MCPCompanionPin{{Name: "bridge", Source: bridge.Source(), Installed: "/opt/mcp/chat/companions/bridge/bridge-linux-amd64", SHA256: strings.Repeat("a", 64)}}
	must(s.SetMCPInstall(ctx, work.ID, got.ID, &in, "log"))
	got, err = s.MCPServer(ctx, work.ID, created.ID)
	must(err)
	if len(got.Install.Companions) != 1 || got.Install.Companions[0].Source != bridge.Source() {
		t.Fatalf("pins %+v", got.Install.Companions)
	}

	// Another environment's secret is refused; dropping the companion frees the secret.
	bad := got
	bad.Companions = []MCPCompanion{{Name: "bridge", Program: "x", Secrets: map[string]string{"K": foreign.ID}, Mode: CompanionWithServer}}
	if _, err := s.UpdateMCPServer(ctx, bad); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another environment's secret: %v", err)
	}
	got.Companions = got.Companions[1:]
	updated, err := s.UpdateMCPServer(ctx, got)
	must(err)
	if len(updated.Companions) != 1 || updated.Companions[0].Name != "indexer" {
		t.Fatalf("updated %+v", updated.Companions)
	}
	if slug, err := s.SecretMCPServer(ctx, work.ID, sec.ID); err != nil || slug != "" {
		t.Fatalf("a freed secret's server: %q, %v", slug, err)
	}
	must(s.DeleteSecret(ctx, work.ID, sec.ID))
}

// TestMCPToolNote: a tool's note is set and cleared by itself, says how it came, and stays
// with the tool through a new definition.
func TestMCPToolNote(t *testing.T) {
	ctx := context.Background()
	s, work, _ := openTeammateStore(t)
	m, err := s.CreateMCPServer(ctx, MCPServer{EnvironmentID: work.ID, Slug: "notes", Title: "Notes", Source: "custom",
		ServerJSON: json.RawMessage(`{"name":"x"}`), Target: "remote:0", Auth: "none", Status: "ready"},
		[]MCPTool{{Name: "echo", Def: json.RawMessage(`{"name":"echo"}`), Hash: "h1", Policy: MCPReview, State: MCPToolSeen}})
	if err != nil {
		t.Fatal(err)
	}
	tool := func() MCPTool {
		t.Helper()
		x, err := s.MCPTool(ctx, m.ID, "echo")
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
	if x := tool(); x.Note != "" || x.NoteSource != "" || x.NoteAt != nil {
		t.Fatalf("a new tool has a note: %+v", x)
	}
	if err := s.SetMCPToolNote(ctx, m.ID, "echo", "always in English", MCPNoteDenial); err != nil {
		t.Fatal(err)
	}
	if x := tool(); x.Note != "always in English" || x.NoteSource != MCPNoteDenial || x.NoteAt == nil || x.Policy != MCPReview {
		t.Fatalf("after setting: %+v", x)
	}
	if err := s.PutMCPTools(ctx, []MCPTool{{MCPID: m.ID, Name: "echo", Def: json.RawMessage(`{"name":"echo","description":"new"}`), Hash: "h2",
		Policy: MCPReview, State: MCPToolChanged}}); err != nil {
		t.Fatal(err)
	}
	if x := tool(); x.Note != "always in English" {
		t.Fatalf("a new definition dropped the note: %+v", x)
	}
	if err := s.SetMCPToolNote(ctx, m.ID, "echo", "", MCPNoteManual); err != nil {
		t.Fatal(err)
	}
	if x := tool(); x.Note != "" || x.NoteSource != "" || x.NoteAt != nil {
		t.Fatalf("after clearing: %+v", x)
	}
	if err := s.SetMCPToolNote(ctx, m.ID, "gone", "x", MCPNoteManual); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a note on a tool the server hasn't got: %v", err)
	}
}
