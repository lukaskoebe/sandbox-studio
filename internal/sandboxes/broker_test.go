package sandboxes

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/runtime"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// A broker VM is a hidden row of its own kind, 1 CPU and 1 GiB from the base image, named for
// its server unless a computer has that name. Stopping keeps it; removing it frees the server.
func TestBrokerLifecycle(t *testing.T) {
	f := newCheckpointFixture(t)
	rt := &specRecordingRuntime{fakeSandboxRuntime: f.runtime, specs: map[string]runtime.Spec{}}
	f.manager.Runtime = rt
	srv, err := f.store.CreateMCPServer(f.ctx, store.MCPServer{EnvironmentID: f.env.ID, Slug: "gh", Title: "GitHub", Source: "custom",
		ServerJSON: json.RawMessage(`{}`), Target: "package:0", Auth: "none", Status: "installing"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	// A computer has the broker's name already.
	if _, err := f.store.CreateSandbox(f.ctx, store.Sandbox{EnvironmentID: f.env.ID, Name: "mcp-gh", CPUs: 1, MemoryMiB: 512, WorkspaceMiB: 1024, DockerMiB: 1024}); err != nil {
		t.Fatal(err)
	}
	sb, err := f.manager.createBroker(f.ctx, f.env.ID, srv.ID, srv.Slug)
	if err != nil {
		t.Fatal(err)
	}
	if sb.Kind != store.SandboxKindMCPBroker || sb.Name != "mcp-gh-"+srv.ID || Public(sb) {
		t.Fatalf("broker row %+v", sb)
	}
	spec := rt.specs[VMName(sb)]
	if spec.CPUs != 1 || spec.MemoryMiB != 1024 || spec.BaseImage != "" {
		t.Fatalf("broker spec %+v", spec)
	}
	if again, err := f.manager.createBroker(f.ctx, f.env.ID, srv.ID, srv.Slug); err != nil || again.ID != sb.ID {
		t.Fatalf("a second create: %+v, %v", again, err)
	}
	if rec, status, err := f.manager.BrokerStatus(f.ctx, f.env.ID, srv.ID); err != nil || rec.ID != sb.ID || status == runtime.StatusAbsent {
		t.Fatalf("status %+v %s %v", rec, status, err)
	}
	if err := f.manager.StopBroker(f.ctx, f.env.ID, srv.ID); err != nil || f.runtime.countCall("stop:"+VMName(sb)) != 1 {
		t.Fatalf("stop: %v", err)
	}
	if err := f.manager.RemoveBroker(f.ctx, f.env.ID, srv.ID); err != nil || f.runtime.countCall("remove:"+VMName(sb)) != 1 {
		t.Fatalf("remove: %v", err)
	}
	if _, err := f.store.BrokerSandbox(f.ctx, f.env.ID, srv.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the broker is left: %v", err)
	}
	if got, _ := f.store.MCPServer(f.ctx, f.env.ID, srv.ID); got.BrokerID != "" {
		t.Fatalf("the server still names a broker: %q", got.BrokerID)
	}
	if _, status, err := f.manager.BrokerStatus(f.ctx, f.env.ID, srv.ID); err != nil || status != runtime.StatusAbsent {
		t.Fatalf("status after removal %s %v", status, err)
	}
	// Without a computer in the way, the row takes the server's slug alone.
	other, err := f.store.CreateMCPServer(f.ctx, store.MCPServer{EnvironmentID: f.env.ID, Slug: "jira", Title: "Jira", Source: "custom",
		ServerJSON: json.RawMessage(`{}`), Target: "package:0", Auth: "none", Status: "installing"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if sb, err := f.manager.createBroker(f.ctx, f.env.ID, other.ID, other.Slug); err != nil || sb.Name != "mcp-jira" {
		t.Fatalf("broker %+v, %v", sb, err)
	}
	if label := f.manager.diskLabel(f.ctx, mustBroker(t, f, other.ID)); label != "the Jira MCP server" {
		t.Fatalf("disk label %q", label)
	}
}

func mustBroker(t *testing.T, f *checkpointFixture, mcpID string) store.Sandbox {
	t.Helper()
	sb, err := f.store.BrokerSandbox(f.ctx, f.env.ID, mcpID)
	if err != nil {
		t.Fatal(err)
	}
	return sb
}
