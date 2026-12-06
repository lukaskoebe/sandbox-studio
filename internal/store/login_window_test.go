package store

import (
	"context"
	"testing"
)

// A login window's browser VM: its own kind, which the CHECK on sandboxes.kind takes, a name of
// its own and no teammate, and listed with the others of its kind.
func TestLoginSandbox(t *testing.T) {
	ctx := context.Background()
	s, work, _ := openTeammateStore(t)
	sb, err := s.CreateLoginSandbox(ctx, Sandbox{EnvironmentID: work.ID, TeammateID: "someone", Name: "ignored", CPUs: 2, MemoryMiB: 2048, WorkspaceMiB: 2048, DockerMiB: 256})
	if err != nil {
		t.Fatal(err)
	}
	if sb.Kind != SandboxKindMCPLogin || sb.TeammateID != "" || sb.Name == "ignored" {
		t.Fatalf("created %+v", sb)
	}
	other, err := s.CreateLoginSandbox(ctx, Sandbox{EnvironmentID: work.ID, CPUs: 2, MemoryMiB: 2048, WorkspaceMiB: 2048, DockerMiB: 256})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.LookupSandbox(ctx, sb.ID)
	if err != nil || got.Kind != SandboxKindMCPLogin {
		t.Fatalf("read back %+v, %v", got, err)
	}
	list, err := s.LoginSandboxes(ctx)
	if err != nil || len(list) != 2 || list[0].ID != sb.ID || list[1].ID != other.ID {
		t.Fatalf("listed %+v, %v", list, err)
	}
	if err := s.DeleteSandbox(ctx, work.ID, sb.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := s.LoginSandboxes(ctx); len(list) != 1 {
		t.Fatalf("after a delete: %+v", list)
	}
}
