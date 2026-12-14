package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestSandboxesAreEnvironmentScoped(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	work, _ := s.CreateEnvironment(ctx, "work")
	private, _ := s.CreateEnvironment(ctx, "private")

	sb, err := s.CreateSandbox(ctx, Sandbox{EnvironmentID: work.ID, Name: "dev", CPUs: 2, MemoryMiB: 2048, WorkspaceMiB: 1024, DockerMiB: 1024})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateSandbox(ctx, Sandbox{EnvironmentID: work.ID, Name: "dev", CPUs: 1}); !errors.Is(err, ErrExists) {
		t.Fatal("duplicate name in one environment accepted")
	}
	if _, err := s.CreateSandbox(ctx, Sandbox{EnvironmentID: private.ID, Name: "dev", CPUs: 1}); err != nil {
		t.Fatalf("same name in another environment rejected: %v", err)
	}
	if _, err := s.Sandbox(ctx, private.ID, sb.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-environment read: %v", err)
	}
	if err := s.DeleteSandbox(ctx, private.ID, sb.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-environment delete: %v", err)
	}
	got, err := s.Sandbox(ctx, work.ID, sb.ID)
	if err != nil || got.Name != "dev" || got.Generation != 1 || got.MemoryMiB != 2048 {
		t.Fatalf("got %+v %v", got, err)
	}
	list, _ := s.Sandboxes(ctx, work.ID)
	if len(list) != 1 {
		t.Fatalf("list %+v", list)
	}
}

func TestForkDefaultsMakeASandboxABase(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	env, _ := s.CreateEnvironment(ctx, "work")
	sb, err := s.CreateSandbox(ctx, Sandbox{EnvironmentID: env.ID, Name: "dev", CPUs: 1})
	if err != nil {
		t.Fatal(err)
	}
	if sb, _ = s.Sandbox(ctx, env.ID, sb.ID); sb.ForkDefaults != nil {
		t.Fatalf("a new sandbox is a base: %+v", sb.ForkDefaults)
	}
	if err := s.SetSandboxForkDefaults(ctx, env.ID, sb.ID, &ForkDefaults{Docker: true, Script: true}); err != nil {
		t.Fatal(err)
	}
	if sb, _ = s.Sandbox(ctx, env.ID, sb.ID); sb.ForkDefaults == nil || *sb.ForkDefaults != (ForkDefaults{Docker: true, Script: true}) {
		t.Fatalf("defaults = %+v", sb.ForkDefaults)
	}
	if err := s.SetSandboxForkDefaults(ctx, env.ID, sb.ID, nil); err != nil {
		t.Fatal(err)
	}
	if sb, _ = s.Sandbox(ctx, env.ID, sb.ID); sb.ForkDefaults != nil {
		t.Fatalf("still a base: %+v", sb.ForkDefaults)
	}
	if err := s.SetSandboxForkDefaults(ctx, env.ID, "missing", nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestRenameEnvironment(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	work, _ := s.CreateEnvironment(ctx, "work")
	if _, err := s.CreateEnvironment(ctx, "private"); err != nil {
		t.Fatal(err)
	}
	got, err := s.RenameEnvironment(ctx, work.ID, "client")
	if err != nil || got.ID != work.ID || got.Name != "client" {
		t.Fatalf("got %+v %v", got, err)
	}
	if _, err := s.RenameEnvironment(ctx, work.ID, "private"); !errors.Is(err, ErrExists) {
		t.Fatalf("a taken name: %v", err)
	}
	if _, err := s.RenameEnvironment(ctx, "nope", "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a missing environment: %v", err)
	}
}

func TestOpenReadOnly(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "studio.db")
	st, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateEnvironment(ctx, "work"); err != nil {
		t.Fatal(err)
	}
	st.Close()
	ro, err := OpenReadOnly(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	envs, err := ro.Environments(ctx)
	if err != nil || len(envs) != 1 {
		t.Fatalf("environments %v, %v", envs, err)
	}
	if _, err := ro.CreateEnvironment(ctx, "other"); err == nil {
		t.Error("a read-only catalog took a write")
	}
	if _, err := OpenReadOnly(ctx, filepath.Join(t.TempDir(), "missing.db")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a missing catalog: %v", err)
	}
}
