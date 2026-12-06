package browser

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// fakeLoginVMs keeps login window VM rows in the store and records the removals.
type fakeLoginVMs struct {
	st      *store.Store
	mu      sync.Mutex
	removed []string
}

func (v *fakeLoginVMs) CreateLoginBrowser(ctx context.Context, envID, image string) (store.Sandbox, error) {
	return v.st.CreateLoginSandbox(ctx, store.Sandbox{EnvironmentID: envID, CPUs: 2, MemoryMiB: 2048, WorkspaceMiB: 2048, DockerMiB: 256})
}

func (v *fakeLoginVMs) RemoveLoginBrowser(ctx context.Context, rec store.Sandbox) error {
	v.mu.Lock()
	v.removed = append(v.removed, rec.ID)
	v.mu.Unlock()
	return v.st.DeleteSandbox(ctx, rec.EnvironmentID, rec.ID)
}

// A login window's VM opens the sign-in's page in a fresh ephemeral profile, forwards the one
// port it is given, and on its end closes the session, which deletes the profile, drops the
// forward and goes with its disks. It never becomes a teammate's browser.
func TestLoginWindowVM(t *testing.T) {
	f := newFixture(t)
	vms := &fakeLoginVMs{st: f.st}
	f.svc.LoginVMs = vms
	vm, err := f.svc.StartLoginVM(f.ctx, f.env)
	if err != nil || vm.Kind != store.SandboxKindMCPLogin {
		t.Fatalf("started %+v, %v", vm, err)
	}
	if err := f.svc.OpenLogin(f.ctx, vm.ID, "https://auth.example.com/authorize?x=1", 43117); err != nil {
		t.Fatal(err)
	}
	cmds := f.fb.allCommands()
	if len(cmds) != 1 || !slices.Equal(cmds[0].Args, []string{"open", "https://auth.example.com/authorize?x=1"}) || cmds[0].Ephemeral != loginSlot || !cmds[0].Fresh || cmds[0].Logins {
		t.Fatalf("commands %+v", cmds)
	}
	f.fb.mu.Lock()
	fwd := f.fb.forwards[vm.ID]
	f.fb.mu.Unlock()
	if !slices.Equal(fwd, []int{43117}) {
		t.Fatalf("forwards %v", fwd)
	}
	f.svc.mu.Lock()
	n := len(f.svc.states)
	f.svc.mu.Unlock()
	if n != 0 {
		t.Fatalf("a login window made teammate state: %d", n)
	}

	if err := f.svc.EndLogin(f.ctx, f.sbAda); err == nil {
		t.Fatal("EndLogin took a computer")
	}
	if err := f.svc.EndLogin(f.ctx, vm); err != nil {
		t.Fatal(err)
	}
	cmds = f.fb.allCommands()
	if last := cmds[len(cmds)-1]; !slices.Equal(last.Args, []string{"close"}) || last.Ephemeral != loginSlot {
		t.Fatalf("the session wasn't closed: %+v", last)
	}
	f.fb.mu.Lock()
	fwd, had := f.fb.forwards[vm.ID]
	f.fb.mu.Unlock()
	if !had || len(fwd) != 0 {
		t.Fatalf("forwards after the end %v", fwd)
	}
	if !slices.Equal(vms.removed, []string{vm.ID}) {
		t.Fatalf("removed %v", vms.removed)
	}
	if _, err := f.st.LookupSandbox(f.ctx, vm.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("row after the end: %v", err)
	}
}

// A login window's forwarded connection goes to LoginForward with the VM it came from, and
// nowhere else: without LoginForward, and from any VM that isn't a browser, it is refused.
func TestLoginWindowForward(t *testing.T) {
	f := newFixture(t)
	vms := &fakeLoginVMs{st: f.st}
	f.svc.LoginVMs = vms
	vm, err := f.svc.StartLoginVM(f.ctx, f.env)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.DialForward(f.ctx, vm.ID, 43117); !errors.Is(err, ErrNoForward) {
		t.Fatalf("without LoginForward: %v", err)
	}
	var asked []string
	f.svc.LoginForward = func(_ context.Context, got store.Sandbox, port int) (net.Conn, error) {
		asked = append(asked, got.ID)
		if port != 43117 {
			return nil, ErrNoForward
		}
		a, b := net.Pipe()
		b.Close()
		return a, nil
	}
	c, err := f.svc.DialForward(f.ctx, vm.ID, 43117)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if _, err := f.svc.DialForward(f.ctx, vm.ID, 43118); !errors.Is(err, ErrNoForward) {
		t.Fatalf("another port: %v", err)
	}
	if _, err := f.svc.DialForward(f.ctx, f.sbAda.ID, 43117); !errors.Is(err, ErrNoForward) {
		t.Fatalf("from a computer: %v", err)
	}
	if !slices.Equal(asked, []string{vm.ID, vm.ID}) {
		t.Fatalf("LoginForward was asked for %v", asked)
	}
}

// The login window's live view streams the page and passes the user's input, which nobody
// else drives; the page's address reaches seen.
func TestRelayLogin(t *testing.T) {
	f := newFixture(t)
	got := make(chan string, 16)
	guest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		for _, m := range []string{`{"type":"frame","data":"AAAA","metadata":{}}`, `{"type":"url","url":"https://idp.example.org/sso"}`} {
			if err := c.Write(r.Context(), websocket.MessageText, []byte(m)); err != nil {
				return
			}
		}
		for {
			_, data, err := c.Read(r.Context())
			if err != nil {
				return
			}
			if string(data) != string(nudgeMessage) {
				got <- string(data)
			}
		}
	}))
	defer guest.Close()
	f.fb.dial = func(port int) (net.Conn, error) {
		if port != agentproto.BrowserStreamPort+loginSlot {
			t.Errorf("port %d", port)
		}
		return net.Dial("tcp", strings.TrimPrefix(guest.URL, "http://"))
	}
	pages := make(chan string, 4)
	ui := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		if err := f.svc.RelayLogin(r.Context(), "vm-login", c, func(p string) { pages <- p }); err != nil {
			t.Error(err)
		}
	}))
	defer ui.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(ui.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	for range 2 {
		if _, _, err := c.Read(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if p := <-pages; p != "https://idp.example.org/sso" {
		t.Fatalf("page %q", p)
	}
	click := `{"type":"input_mouse","eventType":"mousePressed","x":1,"y":2,"button":"left","clickCount":1}`
	if err := c.Write(ctx, websocket.MessageText, []byte(click)); err != nil {
		t.Fatal(err)
	}
	select {
	case m := <-got:
		if !strings.Contains(m, "mousePressed") {
			t.Fatalf("got %s", m)
		}
	case <-ctx.Done():
		t.Fatal("the user's input didn't pass")
	}
}

// Studio removes the login windows' VMs an earlier run left, and none it started since.
func TestSweepLogins(t *testing.T) {
	f := newFixture(t)
	vms := &fakeLoginVMs{st: f.st}
	f.svc.LoginVMs = vms
	old, err := f.svc.StartLoginVM(f.ctx, f.env)
	if err != nil {
		t.Fatal(err)
	}
	f.svc.sweepLogins(f.ctx, old.CreatedAt)
	if len(vms.removed) != 0 {
		t.Fatalf("removed a VM of this run: %v", vms.removed)
	}
	f.svc.sweepLogins(f.ctx, old.CreatedAt.Add(time.Second))
	if !slices.Equal(vms.removed, []string{old.ID}) {
		t.Fatalf("removed %v", vms.removed)
	}
}
