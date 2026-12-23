package sandboxes

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/runtime"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

type specRecordingRuntime struct {
	*fakeSandboxRuntime
	specs    map[string]runtime.Spec
	onCreate func(string)
}

func (r *specRecordingRuntime) Create(ctx context.Context, name string, spec runtime.Spec, socket string, labels map[string]string) error {
	r.specs[name] = spec
	err := r.fakeSandboxRuntime.Create(ctx, name, spec, socket, labels)
	if r.onCreate != nil {
		r.onCreate(name)
	}
	return err
}

type browserEnsureResult struct {
	sandbox store.Sandbox
	err     error
}

func browserTeammate(t *testing.T, f *checkpointFixture) store.Teammate {
	t.Helper()
	if _, err := f.store.CreateProvider(f.ctx, store.Provider{ID: "sub", EnvironmentID: f.env.ID, Name: "sub", Kind: "claude_subscription"}, nil); err != nil {
		t.Fatal(err)
	}
	p, err := f.store.CreateTeammate(f.ctx, store.Teammate{EnvironmentID: f.env.ID, Name: "ada", Harness: "claude", ProviderID: "sub", GitName: "ada", GitEmail: "ada@agents.invalid"})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestEnsureBrowserConfiguresConnectedGuestBeforeReturning(t *testing.T) {
	f := newCheckpointFixture(t)
	rt := &specRecordingRuntime{fakeSandboxRuntime: f.runtime, specs: map[string]runtime.Spec{}}
	f.manager.Runtime = rt
	p := browserTeammate(t, f)
	sb, err := f.manager.createBrowser(f.ctx, f.env.ID, p.ID, "sandbox-studio-browser:dev")
	if err != nil {
		t.Fatal(err)
	}
	guest, ctx := setupConfigTest(t, f, sb.ID, newConfigTestSecrets(map[string]string{"TOKEN": "placeholder"}, nil))

	result := make(chan browserEnsureResult, 1)
	go func() {
		got, err := f.manager.EnsureBrowser(ctx, f.env.ID, p.ID, "ignored")
		result <- browserEnsureResult{sandbox: got, err: err}
	}()
	call := receive(t, ctx, guest.calls, configTestTimeout, "browser guest configuration")
	if call.cfg.CA != "test CA PEM" || call.cfg.Env["TOKEN"] != "placeholder" {
		t.Fatalf("browser guest config = %+v", call.cfg)
	}
	assertQuiet(t, ctx, result, "EnsureBrowser before the guest configuration ACK")
	call.reply <- configTestReply{err: "guest rejected configuration"}
	out := receive(t, ctx, result, configTestTimeout, "EnsureBrowser rejection result")
	if out.err == nil || out.err.Error() != "guest rejected configuration" {
		t.Fatalf("EnsureBrowser rejection error = %v, want guest rejection", out.err)
	}
	if f.runtime.countCall("create:"+VMName(sb)) != 1 || f.runtime.countCall("start:"+VMName(sb)) != 0 {
		t.Fatal("configuration rejection triggered another browser VM create or start")
	}

	result = make(chan browserEnsureResult, 1)
	go func() {
		got, err := f.manager.EnsureBrowser(ctx, f.env.ID, p.ID, "ignored")
		result <- browserEnsureResult{sandbox: got, err: err}
	}()
	call = receive(t, ctx, guest.calls, configTestTimeout, "browser guest configuration retry")
	if call.cfg.CA != "test CA PEM" || call.cfg.Env["TOKEN"] != "placeholder" {
		t.Fatalf("browser guest retry config = %+v", call.cfg)
	}
	assertQuiet(t, ctx, result, "EnsureBrowser before the retry configuration ACK")
	call.reply <- configTestReply{}
	out = receive(t, ctx, result, configTestTimeout, "EnsureBrowser retry result")
	if out.err != nil || out.sandbox.ID != sb.ID {
		t.Fatalf("EnsureBrowser retry = %+v, %v", out.sandbox, out.err)
	}
}

func TestEnsureBrowserWaitsForNewGuestThenConfiguresIt(t *testing.T) {
	f := newCheckpointFixture(t)
	created := make(chan string, 1)
	rt := &specRecordingRuntime{
		fakeSandboxRuntime: f.runtime,
		specs:              map[string]runtime.Spec{},
		onCreate:           func(name string) { created <- name },
	}
	f.manager.Runtime = rt
	p := browserTeammate(t, f)
	f.manager.CA = configTestCA{cert: []byte("test CA PEM")}
	f.manager.Secrets = newConfigTestSecrets(nil, nil)
	ctx, cancel := context.WithTimeout(context.Background(), configTestTimeout)
	defer cancel()

	result := make(chan browserEnsureResult, 1)
	go func() {
		got, err := f.manager.EnsureBrowser(ctx, f.env.ID, p.ID, "sandbox-studio-browser:dev")
		result <- browserEnsureResult{sandbox: got, err: err}
	}()
	createdVM := receive(t, ctx, created, configTestTimeout, "browser VM creation")
	sb, err := f.store.BrowserSandbox(ctx, f.env.ID, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if createdVM != VMName(sb) {
		t.Fatalf("created VM = %q, want %q", createdVM, VMName(sb))
	}
	assertQuiet(t, ctx, result, "EnsureBrowser before the new guest connects")

	guest := startConfigTestGuest(t, f, sb.ID)
	call := receive(t, ctx, guest.calls, configTestTimeout, "new browser guest configuration")
	if call.cfg.CA != "test CA PEM" {
		t.Fatalf("new browser guest config = %+v", call.cfg)
	}
	assertQuiet(t, ctx, result, "EnsureBrowser before the new guest configuration ACK")
	call.reply <- configTestReply{}
	out := receive(t, ctx, result, configTestTimeout, "EnsureBrowser result")
	if out.err != nil || out.sandbox.ID != sb.ID {
		t.Fatalf("EnsureBrowser = %+v, %v", out.sandbox, out.err)
	}
}

// A guest session still open on a browser VM that msb reports crashed is left from the run
// that ended. EnsureBrowser drops it, starts the VM and configures the new run's guest; it
// used to take the session for a running VM, so waking a crashed browser changed nothing.
func TestEnsureBrowserStartsCrashedVMDespiteOpenSession(t *testing.T) {
	f := newCheckpointFixture(t)
	p := browserTeammate(t, f)
	sb, err := f.manager.createBrowser(f.ctx, f.env.ID, p.ID, "sandbox-studio-browser:dev")
	if err != nil {
		t.Fatal(err)
	}
	stale, ctx := setupConfigTest(t, f, sb.ID, newConfigTestSecrets(nil, nil))
	f.runtime.setStatus(VMName(sb), runtime.StatusCrashed)

	result := make(chan browserEnsureResult, 1)
	go func() {
		got, err := f.manager.EnsureBrowser(ctx, f.env.ID, p.ID, "ignored")
		result <- browserEnsureResult{sandbox: got, err: err}
	}()
	select {
	case <-stale.session.CloseChan():
	case <-ctx.Done():
		t.Fatal("the session of the crashed run was not dropped")
	}
	assertQuiet(t, ctx, result, "EnsureBrowser before the new run's guest connects")

	guest := startConfigTestGuest(t, f, sb.ID)
	call := receive(t, ctx, guest.calls, configTestTimeout, "new run's guest configuration")
	call.reply <- configTestReply{}
	out := receive(t, ctx, result, configTestTimeout, "EnsureBrowser result")
	if out.err != nil || out.sandbox.ID != sb.ID {
		t.Fatalf("EnsureBrowser = %+v, %v", out.sandbox, out.err)
	}
	if n := f.runtime.countCall("start:" + VMName(sb)); n != 1 {
		t.Errorf("crashed browser VM started %d times, want 1", n)
	}
	select {
	case <-stale.calls:
		t.Error("the session of the crashed run was configured")
	default:
	}
}

// The browser VM runs the browser image, is one per teammate and stays out of every public
// sandbox path: the API, terminals and previews (which would reach its DevTools port).
func TestBrowserVMIsPrivate(t *testing.T) {
	f := newCheckpointFixture(t)
	rt := &specRecordingRuntime{fakeSandboxRuntime: f.runtime, specs: map[string]runtime.Spec{}}
	f.manager.Runtime = rt
	p := browserTeammate(t, f)

	sb, err := f.manager.createBrowser(f.ctx, f.env.ID, p.ID, "sandbox-studio-browser:dev")
	if err != nil {
		t.Fatal(err)
	}
	if sb.Kind != store.SandboxKindBrowser || sb.TeammateID != p.ID || sb.Name != BrowserName(p.ID) {
		t.Fatalf("browser row %+v", sb)
	}
	if spec := rt.specs[VMName(sb)]; spec.BaseImage != "sandbox-studio-browser:dev" || spec.Image != nil {
		t.Fatalf("browser VM spec %+v", spec)
	}
	again, err := f.manager.createBrowser(f.ctx, f.env.ID, p.ID, "sandbox-studio-browser:dev")
	if err != nil || again.ID != sb.ID || f.runtime.countCall("create:"+VMName(sb)) != 1 {
		t.Fatalf("second create: %+v %v", again, err)
	}

	if _, err := f.manager.PublicSandbox(f.ctx, f.env.ID, sb.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("PublicSandbox = %v", err)
	}
	views, err := f.manager.List(f.ctx, f.env.ID)
	if err != nil || len(views) != 1 || views[0].ID != f.sandbox.ID {
		t.Errorf("List = %+v, %v", views, err)
	}
	if _, err := f.manager.DialPreviewTCP(f.ctx, sb.ID, 9223); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("DialPreviewTCP = %v", err)
	}
	if _, err := f.manager.OpenTerminal(f.ctx, f.env.ID, sb.ID, "main", 80, 24); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("OpenTerminal = %v", err)
	}
	if err := f.manager.Delete(f.ctx, f.env.ID, sb.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Delete = %v", err)
	}

	// Stopped, it is started again on the next use; the agent never connects here.
	f.runtime.setStatus(VMName(sb), runtime.StatusStopped)
	ctx, cancel := context.WithTimeout(f.ctx, 50*time.Millisecond)
	defer cancel()
	if _, err := f.manager.EnsureBrowser(ctx, f.env.ID, p.ID, "x"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("EnsureBrowser = %v", err)
	}
	if f.runtime.countCall("start:"+VMName(sb)) != 1 {
		t.Error("the stopped browser VM was not started")
	}

	if err := f.manager.RemoveBrowser(f.ctx, f.env.ID, p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.BrowserSandbox(f.ctx, f.env.ID, p.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("browser row after remove: %v", err)
	}
}

// A browser VM from before Studio recorded its image is made again from the image of now, with
// its profile's disk, once: that VM can't look up names under .local, and its Chromium is old.
func TestEnsureBrowserRenewsAnOldVM(t *testing.T) {
	f := newCheckpointFixture(t)
	h := newHandOverFake(f)
	p := browserTeammate(t, f)
	old, err := f.manager.createBrowser(f.ctx, f.env.ID, p.ID, "browser:old")
	if err != nil {
		t.Fatal(err)
	}
	h.setStatus(VMName(old), runtime.StatusStopped)
	h.setWorkspace(VMName(old), "logins")
	if f.manager.browserOutdated(f.ctx, old, "browser:new") {
		t.Fatal("a browser made today is outdated")
	}
	old.BaseImage = ""
	if !f.manager.browserOutdated(f.ctx, old, "browser:new") {
		t.Fatal("a browser of an unknown image isn't outdated")
	}
	now := f.manager.renewBrowser(f.ctx, old, "browser:new")
	if now.Generation != old.Generation+1 || now.BaseImage != "browser:new" || now.Kind != store.SandboxKindBrowser {
		t.Fatalf("renewed = %+v", now)
	}
	if h.workspace(VMName(now)) != "logins" || h.hasVM(VMName(old)) {
		t.Fatalf("profile %q, old VM there %v", h.workspace(VMName(now)), h.hasVM(VMName(old)))
	}
	if f.manager.browserOutdated(f.ctx, now, "browser:newer") {
		t.Fatal("a browser renewed today is outdated")
	}
	if spec := transferSpec(now, nil, runtime.Egress{}); spec.BaseImage != "browser:new" {
		t.Fatalf("spec = %+v; want the browser's image", spec)
	}
}

// One that can't be made again browses on in its old VM, and isn't tried again at each wake.
func TestEnsureBrowserKeepsTheOldVMWhenItCantRenew(t *testing.T) {
	f := newCheckpointFixture(t)
	h := newHandOverFake(f)
	p := browserTeammate(t, f)
	old, err := f.manager.createBrowser(f.ctx, f.env.ID, p.ID, "browser:old")
	if err != nil {
		t.Fatal(err)
	}
	h.setStatus(VMName(old), runtime.StatusStopped)
	ctx, cancel := context.WithCancel(f.ctx)
	cancel()
	unlock, err := f.manager.tryMutation(old.ID)
	if err != nil {
		t.Fatal(err)
	}
	if now := f.manager.renewBrowser(ctx, old, "browser:new"); now.Generation != old.Generation {
		t.Fatalf("renewed %+v while another change held it", now)
	}
	unlock()
	old.BaseImage = ""
	if !f.manager.browserOutdated(f.ctx, old, "browser:new") {
		t.Fatal("a busy browser isn't tried again")
	}
	f.manager.browserKept.Store(old.ID, struct{}{})
	if f.manager.browserOutdated(f.ctx, old, "browser:new") {
		t.Fatal("a browser that failed to renew is tried again at once")
	}
}

// A browser VM made with fewer CPUs than a new one gets them at its next start, not while it runs.
func TestEnsureBrowserWidensAStoppedVM(t *testing.T) {
	was := hostCPUs
	defer func() { hostCPUs = was }()
	hostCPUs = func() int { return 4 }
	f := newCheckpointFixture(t)
	h := newHandOverFake(f)
	p := browserTeammate(t, f)
	old, err := f.manager.createBrowser(f.ctx, f.env.ID, p.ID, "browser:old")
	if err != nil {
		t.Fatal(err)
	}
	if old.CPUs != 2 {
		t.Fatalf("%d CPUs on a small host", old.CPUs)
	}
	hostCPUs = func() int { return 8 }
	h.setStatus(VMName(old), runtime.StatusRunning)
	if now := f.manager.widenBrowser(f.ctx, old); now.CPUs != 2 {
		t.Fatalf("a running browser got %d CPUs", now.CPUs)
	}
	h.setStatus(VMName(old), runtime.StatusStopped)
	if now := f.manager.widenBrowser(f.ctx, old); now.CPUs != 4 || now.MemoryMiB != old.MemoryMiB {
		t.Fatalf("a stopped browser = %d CPUs, %d MiB", now.CPUs, now.MemoryMiB)
	}
	now, err := f.store.Sandbox(f.ctx, f.env.ID, old.ID)
	if err != nil || now.CPUs != 4 || now.LiveCPUs != 0 {
		t.Fatalf("recorded %+v, %v", now, err)
	}
}
