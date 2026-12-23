package sandboxes

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/runtime"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// A login window's browser VM boots from the browser image as a hidden row without an owner,
// and one whose guest never comes up is removed with its row, so no VM outlives a failed start.
func TestLoginBrowserThatDoesNotStartIsRemoved(t *testing.T) {
	f := newCheckpointFixture(t)
	rt := &specRecordingRuntime{fakeSandboxRuntime: f.runtime, specs: map[string]runtime.Spec{}}
	f.manager.Runtime = rt
	var created string
	rt.onCreate = func(name string) { created = name }

	ctx, cancel := context.WithTimeout(f.ctx, 50*time.Millisecond)
	defer cancel()
	if _, err := f.manager.CreateLoginBrowser(ctx, f.env.ID, "sandbox-studio-browser:dev"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("CreateLoginBrowser = %v, want the guest's wait to run out", err)
	}
	if spec := rt.specs[created]; spec.BaseImage != "sandbox-studio-browser:dev" || spec.WorkspaceMiB != uint32(browserResources().WorkspaceMiB) {
		t.Fatalf("login VM spec %+v", spec)
	}
	if f.runtime.countCall("remove:"+created) != 1 {
		t.Fatal("the VM that didn't start stayed")
	}
	if rows, err := f.store.LoginSandboxes(f.ctx); err != nil || len(rows) != 0 {
		t.Fatalf("rows after a failed start: %+v, %v", rows, err)
	}
}

// RemoveLoginBrowser removes a login window's VM with its row, and nothing else.
func TestRemoveLoginBrowser(t *testing.T) {
	f := newCheckpointFixture(t)
	rec, err := f.store.CreateLoginSandbox(f.ctx, store.Sandbox{EnvironmentID: f.env.ID, CPUs: 2, MemoryMiB: 2048, WorkspaceMiB: 2048, DockerMiB: 256})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.manager.provision(f.ctx, rec, browserResources(), "x"); err != nil {
		t.Fatal(err)
	}
	if Public(rec) {
		t.Fatal("a login window's VM is public")
	}
	if err := f.manager.RemoveLoginBrowser(f.ctx, f.sandbox); err == nil {
		t.Fatal("RemoveLoginBrowser took a computer")
	}
	if err := f.manager.RemoveLoginBrowser(f.ctx, rec); err != nil {
		t.Fatal(err)
	}
	if f.runtime.countCall("remove:"+VMName(rec)) != 1 {
		t.Fatal("the VM wasn't removed")
	}
	if _, err := f.store.LookupSandbox(f.ctx, rec.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("row after remove: %v", err)
	}
	if _, err := f.store.LookupSandbox(f.ctx, f.sandbox.ID); err != nil {
		t.Fatalf("the computer went too: %v", err)
	}
}
