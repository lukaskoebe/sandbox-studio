package mcp

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// fakeWindows runs login windows' VMs as store rows and records what they were told.
type fakeWindows struct {
	st       *store.Store
	mu       sync.Mutex
	opened   []string // page@port
	ended    []string // VM IDs
	startErr error
	hold     chan struct{} // StartLoginVM waits for it, when set
}

func (w *fakeWindows) StartLoginVM(ctx context.Context, envID string) (store.Sandbox, error) {
	w.mu.Lock()
	err, hold := w.startErr, w.hold
	w.mu.Unlock()
	if hold != nil {
		<-hold
	}
	if err != nil {
		return store.Sandbox{}, err
	}
	return w.st.CreateLoginSandbox(ctx, store.Sandbox{EnvironmentID: envID, CPUs: 2, MemoryMiB: 2048, WorkspaceMiB: 2048, DockerMiB: 256})
}

func (w *fakeWindows) OpenLogin(_ context.Context, _, rawURL string, port int) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.opened = append(w.opened, fmt.Sprintf("%s@%d", rawURL, port))
	return nil
}

func (w *fakeWindows) RelayLogin(ctx context.Context, _ string, _ *websocket.Conn, _ func(string)) error {
	<-ctx.Done()
	return nil
}

func (w *fakeWindows) EndLogin(ctx context.Context, vm store.Sandbox) error {
	w.mu.Lock()
	w.ended = append(w.ended, vm.ID)
	w.mu.Unlock()
	return w.st.DeleteSandbox(ctx, vm.EnvironmentID, vm.ID)
}

func (w *fakeWindows) endedVMs() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.ended)
}

// windowFixture is brokerFixture with login windows and a sign-in the program asked for, whose
// program answers cb on the attempt's port 43117 and on 8080.
func windowFixture(t *testing.T) (*fixture, *fakeWindows, store.MCPServer, string, *callback) {
	t.Helper()
	f, guest, m, broker := brokerFixture(t)
	cb := &callback{status: 200}
	guest.set(func(g *fakeGuest) {
		g.ports = map[int]func(string, net.Conn){43117: cb.serve, 8080: cb.serve}
	})
	fw := &fakeWindows{st: f.st}
	f.svc.Windows = fw
	old := windowLinger
	windowLinger = 10 * time.Millisecond
	t.Cleanup(func() { windowLinger = old })
	if _, err := f.svc.OpenURL(f.ctx, broker, "tracker/"+f.sb.ID, openParams(authorizeURL)); err != nil {
		t.Fatal(err)
	}
	return f, fw, m, f.loginCards()[0].Broker.Attempt, cb
}

// waitWindow waits until the attempt's window is in state.
func waitWindow(t *testing.T, s *Service, m store.MCPServer, attempt, state string) LoginWindow {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		w, err := s.Window(m, attempt)
		if err == nil && w.State == state {
			return w
		}
		if time.Now().After(deadline) {
			t.Fatalf("the window is %+v, %v; want %s", w, err, state)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// windowVM is the VM of the attempt's open window.
func windowVM(t *testing.T, s *Service, attempt string) store.Sandbox {
	t.Helper()
	s.windows.mu.Lock()
	defer s.windows.mu.Unlock()
	return s.windows.byAttempt[attempt].vm
}

// callThrough sends the browser's request for target over the window's forward and returns the
// program's status.
func callThrough(t *testing.T, conn net.Conn, target string) int {
	t.Helper()
	fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: localhost:43117\r\n\r\n", target)
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

// The window starts at the attempt's page with the attempt's port forwarded, and reaches the
// provider's site. Its localhost reaches the program on that port alone, from its own VM
// alone. When the program takes the answer, the sign-in is recorded via the window, the card
// closes, and the window ends: its VM goes, and its browser reaches nothing more.
func TestLoginWindowSignsIn(t *testing.T) {
	f, fw, m, attempt, cb := windowFixture(t)
	w, err := f.svc.OpenWindow(m, attempt)
	if err != nil || w.Host != "auth.example.com" || w.State != WindowStarting {
		t.Fatalf("opened %+v, %v", w, err)
	}
	w = waitWindow(t, f.svc, m, attempt, WindowOpen)
	if !slices.Equal(w.Sites, []string{"example.com"}) {
		t.Fatalf("sites %v", w.Sites)
	}
	fw.mu.Lock()
	opened := slices.Clone(fw.opened)
	fw.mu.Unlock()
	if !slices.Equal(opened, []string{authorizeURL + "@43117"}) {
		t.Fatalf("opened %v", opened)
	}
	vm := windowVM(t, f.svc, attempt)
	if f.svc.LoginSites(vm) == nil {
		t.Fatal("the gateway doesn't know the window's sites")
	}
	// Opening it again gives the same window.
	if again, err := f.svc.OpenWindow(m, attempt); err != nil || again.State != WindowOpen {
		t.Fatalf("again %+v, %v", again, err)
	}
	if n := len(fw.opened); n != 1 {
		t.Fatalf("%d windows for one attempt", n)
	}

	// Its localhost on another port, the same port from another VM, and the port of a VM that
	// isn't a login window reach nothing.
	if _, err := f.svc.DialWindowForward(f.ctx, vm, 8080); err == nil {
		t.Fatal("another port was forwarded")
	}
	other := vm
	other.ID = "someone-else"
	if _, err := f.svc.DialWindowForward(f.ctx, other, 43117); err == nil {
		t.Fatal("another VM's forward reached the program")
	}
	if _, err := f.svc.DialWindowForward(f.ctx, f.sb, 43117); err == nil {
		t.Fatal("a computer's forward reached the program")
	}
	// A page of its own on that port that the program refuses signs nothing in.
	conn, err := f.svc.DialWindowForward(f.ctx, vm, 43117)
	if err != nil {
		t.Fatal(err)
	}
	cb.mu.Lock()
	cb.status = 404
	cb.mu.Unlock()
	if got := callThrough(t, conn, "/favicon.ico"); got != 404 {
		t.Fatalf("status %d", got)
	}
	conn.Close()
	cb.mu.Lock()
	cb.status = 200
	cb.mu.Unlock()
	if w := waitWindow(t, f.svc, m, attempt, WindowOpen); w.Ended != "" {
		t.Fatalf("window %+v", w)
	}

	conn, err = f.svc.DialWindowForward(f.ctx, vm, 43117)
	if err != nil {
		t.Fatal(err)
	}
	if got := callThrough(t, conn, "/callback?code=c&state=s1"); got != 200 {
		t.Fatalf("status %d", got)
	}
	conn.Close()
	w = waitWindow(t, f.svc, m, attempt, WindowEnded)
	if w.Ended != WindowSignedIn {
		t.Fatalf("ended %+v", w)
	}
	cb.mu.Lock()
	lines, brokers := slices.Clone(cb.lines), slices.Clone(cb.brokers)
	cb.mu.Unlock()
	if !slices.Equal(lines, []string{"GET /favicon.ico", "GET /callback?code=c&state=s1"}) || brokers[1] == "" {
		t.Fatalf("the program got %q", lines)
	}
	l, err := f.st.MCPBrokerLogin(f.ctx, m.ID)
	if err != nil || l.Via != "window" || l.Host != "auth.example.com" {
		t.Fatalf("recorded %+v, %v", l, err)
	}
	if cards := f.loginCards(); len(cards) != 0 {
		t.Fatalf("cards left %+v", cards)
	}
	list, _ := f.st.ApprovalsByKind(f.ctx, KindLogin, store.StatusApproved, 10)
	if len(list) != 1 {
		t.Fatalf("closed cards %d", len(list))
	}
	if p, _ := ReadLogin(list[0]); p.State != "signed-in" || p.Broker.Via != "window" {
		t.Fatalf("closed card %+v", p)
	}
	// The window ends first, then its VM goes.
	waitFor(t, func() bool { return slices.Equal(fw.endedVMs(), []string{vm.ID}) })
	if f.svc.LoginSites(vm) != nil {
		t.Fatal("an ended window still has sites")
	}
	if _, err := f.svc.DialWindowForward(f.ctx, vm, 43117); err == nil {
		t.Fatal("an ended window's forward reached the program")
	}
	if _, err := f.st.LookupSandbox(f.ctx, vm.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the window's VM stayed: %v", err)
	}
}

// A window ends when the user closes it, when the attempt runs out or goes, and when nobody
// watched it for windowIdle; each time its VM goes. An attempt never gets a second window.
func TestLoginWindowEnds(t *testing.T) {
	for _, why := range []string{WindowClosed, WindowExpired, "attempt gone", WindowIdle} {
		t.Run(why, func(t *testing.T) {
			f, fw, m, attempt, _ := windowFixture(t)
			if _, err := f.svc.OpenWindow(m, attempt); err != nil {
				t.Fatal(err)
			}
			waitWindow(t, f.svc, m, attempt, WindowOpen)
			vm := windowVM(t, f.svc, attempt)
			want := why
			switch why {
			case WindowClosed:
				if err := f.svc.CloseWindow(m, attempt); err != nil {
					t.Fatal(err)
				}
				if !f.svc.IsBrokerAttempt(m.ID, attempt) {
					t.Fatal("closing the window ended the sign-in")
				}
			case WindowExpired:
				f.svc.oauth.now = func() time.Time { return time.Now().Add(loginTTL + time.Second) }
				_ = f.svc.sweepWindows(f.ctx)
			case "attempt gone":
				f.svc.endAttempts(m.ID)
				_ = f.svc.sweepWindows(f.ctx)
				want = WindowExpired
			case WindowIdle:
				_ = f.svc.sweepWindows(f.ctx)
				if w, _ := f.svc.Window(m, attempt); w.State != WindowOpen {
					t.Fatalf("ended early: %+v", w)
				}
				f.svc.oauth.now = func() time.Time { return time.Now().Add(windowIdle + time.Second) }
				_ = f.svc.sweepWindows(f.ctx)
			}
			w := waitWindow(t, f.svc, m, attempt, WindowEnded)
			if w.Ended != want {
				t.Fatalf("ended %+v, want %s", w, want)
			}
			waitFor(t, func() bool { return slices.Equal(fw.endedVMs(), []string{vm.ID}) })
			if f.svc.LoginSites(vm) != nil {
				t.Fatal("an ended window still has sites")
			}
			if _, err := f.svc.DialWindowForward(f.ctx, vm, 43117); err == nil {
				t.Fatal("an ended window's forward reached the program")
			}
			if why == WindowClosed {
				if _, err := f.svc.OpenWindow(m, attempt); !errors.Is(err, ErrLogin) || !strings.Contains(err.Error(), "had its login window") {
					t.Fatalf("a second window: %v", err)
				}
				if err := f.svc.CloseWindow(m, attempt); err != nil {
					t.Fatal(err)
				}
				if got := fw.endedVMs(); len(got) != 1 {
					t.Fatalf("ended twice: %v", got)
				}
			}
		})
	}
}

// A window closed while its VM boots ends that VM once it booted.
func TestLoginWindowClosedWhileStarting(t *testing.T) {
	f, fw, m, attempt, _ := windowFixture(t)
	fw.hold = make(chan struct{})
	if _, err := f.svc.OpenWindow(m, attempt); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.CloseWindow(m, attempt); err != nil {
		t.Fatal(err)
	}
	close(fw.hold)
	deadline := time.Now().Add(5 * time.Second)
	for len(fw.endedVMs()) != 1 {
		if time.Now().After(deadline) {
			t.Fatal("the VM of a window closed while it started stayed")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if rows, _ := f.st.LoginSandboxes(f.ctx); len(rows) != 0 {
		t.Fatalf("VMs left %+v", rows)
	}
}

// What gets no window: an attempt that isn't live or waits on no port, a page that isn't
// https, a port the browser keeps, one over the cap, and a browser that doesn't start.
func TestLoginWindowRefused(t *testing.T) {
	f, fw, m, attempt, _ := windowFixture(t)
	if _, err := f.svc.OpenWindow(m, "nope"); err == nil {
		t.Fatal("an unknown attempt got a window")
	}
	if _, err := f.svc.OpenWindow(store.MCPServer{ID: "other", EnvironmentID: m.EnvironmentID}, attempt); err == nil {
		t.Fatal("another server's attempt got a window")
	}
	set := func(fn func(a *brokerAttempt)) {
		f.svc.oauth.mu.Lock()
		fn(f.svc.oauth.brokerAttempts[attempt])
		f.svc.oauth.mu.Unlock()
	}
	for name, c := range map[string]struct {
		fn   func(a *brokerAttempt)
		want string
	}{
		"no port":       {func(a *brokerAttempt) { a.Port = 0 }, "on a port"},
		"reserved port": {func(a *brokerAttempt) { a.Port = 9222 }, "keeps for itself"},
		"http page":     {func(a *brokerAttempt) { a.URL = strings.Replace(authorizeURL, "https:", "http:", 1) }, "only https"},
	} {
		orig := *f.svc.oauth.brokerAttempts[attempt]
		set(c.fn)
		if _, err := f.svc.OpenWindow(m, attempt); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
		set(func(a *brokerAttempt) { *a = orig })
	}
	// The cap counts windows in every environment.
	f.svc.windows.mu.Lock()
	f.svc.windows.byAttempt = map[string]*loginWindow{}
	for i := range maxWindows {
		f.svc.windows.byAttempt[fmt.Sprint("busy", i)] = &loginWindow{mcpID: "x", state: WindowOpen}
	}
	f.svc.windows.mu.Unlock()
	if _, err := f.svc.OpenWindow(m, attempt); !errors.Is(err, ErrTooManyWindows) {
		t.Fatalf("over the cap: %v", err)
	}
	f.svc.windows.mu.Lock()
	f.svc.windows.byAttempt = nil
	f.svc.windows.mu.Unlock()

	fw.mu.Lock()
	fw.startErr = errors.New("no room")
	fw.mu.Unlock()
	if _, err := f.svc.OpenWindow(m, attempt); err != nil {
		t.Fatal(err)
	}
	w := waitWindow(t, f.svc, m, attempt, WindowEnded)
	if w.Ended != WindowFailed || !strings.Contains(w.Problem, "no room") {
		t.Fatalf("failed window %+v", w)
	}
	if !f.svc.IsBrokerAttempt(m.ID, attempt) {
		t.Fatal("a window that failed ended the sign-in")
	}
}

func TestTookAnswer(t *testing.T) {
	for _, c := range []struct {
		req, resp, path string
		want            bool
	}{
		{"GET /callback?code=c HTTP/1.1", "HTTP/1.1 200 OK", "/callback", true},
		{"GET /callback HTTP/1.1", "HTTP/1.1 302 Found", "/callback", true},
		{"GET /callback?code=c HTTP/1.1", "HTTP/1.1 400 Bad Request", "/callback", false},
		{"GET /favicon.ico HTTP/1.1", "HTTP/1.1 200 OK", "/callback", false},
		{"POST /callback HTTP/1.1", "HTTP/1.1 200 OK", "/callback", false},
		{"GET /anything HTTP/1.1", "HTTP/1.1 204 No Content", "", true},
		{"GET /callback HTTP/1.1", "SSH-2.0-OpenSSH", "/callback", false},
		{"GET /callback HTTP/1.1", "HTTP/1.1 abc", "/callback", false},
	} {
		if got := tookAnswer([]byte(c.req), []byte(c.resp), c.path); got != c.want {
			t.Errorf("%q → %q: %v", c.req, c.resp, got)
		}
	}
	if line, whole := firstLine(nil, []byte(strings.Repeat("x", maxSniff+1))); !whole || line != nil {
		t.Fatal("an endless first line counted")
	}
}
