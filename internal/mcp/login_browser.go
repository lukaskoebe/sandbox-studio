package mcp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/gateway"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Studio's login window (docs/mcp.md#the-login-window), design path 2 of signing in to a local
// server. On a sign-in a program asked for (broker_login.go), the user may sign in here rather
// than in a browser of their own: Studio starts a browser VM for the one attempt and streams it
// in a window of Studio's own UI, which names the server and the provider's host. The page
// starts at the attempt's authorize URL. The VM reaches only the sites the sign-in goes
// through (gateway.LoginSites), and its localhost reaches the program in the broker on the
// attempt's port alone (DialLoginForward), so the provider's redirect to
// http://localhost:<port>/... lands where the program waits. When the program answers that
// redirect with a 2xx or 3xx, the sign-in is recorded as via "window" and the window ends.
// It also ends when the user closes it, when nobody watched it for windowIdle, and when the
// attempt runs out or goes. An ending window's session closes and its VM goes with its disks,
// so nothing of the sign-in's profile stays. Each attempt gets one window at most, and Studio
// runs maxWindows at once.

// LoginBrowsers runs the login windows' browsers (browser.Service).
type LoginBrowsers interface {
	StartLoginVM(ctx context.Context, envID string) (store.Sandbox, error)
	OpenLogin(ctx context.Context, vmID, rawURL string, port int) error
	RelayLogin(ctx context.Context, vmID string, client *websocket.Conn, seen func(page string)) error
	EndLogin(ctx context.Context, vm store.Sandbox) error
}

const (
	// maxWindows is how many login windows run at once, in all environments.
	maxWindows = 3
	// windowIdle ends a window nobody watched for this long.
	windowIdle = 2 * time.Minute
	// windowStart bounds booting a window's VM and opening its page.
	windowStart = 2 * time.Minute
	// windowSweep is how often Studio looks for windows to end.
	windowSweep = 5 * time.Second
	// windowKeep is how long an ended window is remembered after its attempt ran out.
	windowKeep = time.Minute
)

// windowLinger is how long a window stays after the program took the answer, so the user sees
// the program's page before the window closes.
var windowLinger = 2 * time.Second

// A login window's states, and why one ended.
const (
	WindowStarting = "starting"
	WindowOpen     = "open"
	WindowEnded    = "ended"

	WindowSignedIn = "signed-in"
	WindowClosed   = "closed"
	WindowExpired  = "expired"
	WindowIdle     = "idle"
	WindowFailed   = "failed"
)

var (
	// ErrNoWindow is a login window that isn't there, or no longer open.
	ErrNoWindow = errors.New("no login window is open for this sign-in")
	// ErrTooManyWindows is a window over maxWindows.
	ErrTooManyWindows = fmt.Errorf("%d login windows are open already: close one, or open the page in your own browser", maxWindows)
)

// LoginWindow is Studio's login window for a sign-in, as the API shows it.
type LoginWindow struct {
	Attempt string    `json:"attempt" doc:"The sign-in it serves"`
	Title   string    `json:"title" doc:"The server's name"`
	Host    string    `json:"host" doc:"The host of the page the sign-in started on: the provider"`
	Page    string    `json:"page,omitempty" doc:"The address its page shows now, as its browser last told"`
	Sites   []string  `json:"sites" doc:"The sites it may reach: the provider's, and those the sign-in went through"`
	State   string    `json:"state" enum:"starting,open,ended"`
	Ended   string    `json:"ended,omitempty" enum:"signed-in,closed,expired,idle,failed" doc:"Why it ended: the program took the answer, the user closed it, the sign-in ran out, nobody watched it, or its browser didn't start"`
	Problem string    `json:"problem,omitempty" doc:"Why it failed, when it did"`
	Expires time.Time `json:"expires" doc:"When it ends at the latest: when the sign-in runs out"`
}

// loginWindow is a login window Studio runs or ran for an attempt.
type loginWindow struct {
	attempt, envID, mcpID string
	title                 string
	host, path            string
	port                  int
	expires               time.Time
	sites                 *gateway.LoginSites
	done                  chan struct{} // closed when it ends

	// Guarded by windowState.mu.
	vm       store.Sandbox
	state    string
	ended    string
	problem  string
	page     string
	used     time.Time // when it started, last showed a page, or was last watched
	watchers int
	endedAt  time.Time
	signedIn bool
}

// windowState is the login windows, by attempt.
type windowState struct {
	mu        sync.Mutex
	byAttempt map[string]*loginWindow
}

func (w *loginWindow) viewLocked() LoginWindow {
	return LoginWindow{Attempt: w.attempt, Title: w.title, Host: w.host, Page: w.page, Sites: w.sites.Sites(), State: w.state, Ended: w.ended, Problem: w.problem, Expires: w.expires}
}

// OpenWindow opens Studio's login window for attempt attemptID of server m: it starts booting a
// browser VM for it, which then opens the attempt's page, and returns the window while it
// starts. An attempt whose window is open gets it back; one whose window ended gets none, so
// each attempt has one window at most.
func (s *Service) OpenWindow(m store.MCPServer, attemptID string) (LoginWindow, error) {
	a, ok := s.brokerAttempt(m.ID, attemptID)
	if !ok {
		return LoginWindow{}, errLoginState
	}
	if s.Windows == nil {
		return LoginWindow{}, loginErr("this Studio runs no login window: open the page in your own browser")
	}
	if a.Port == 0 {
		return LoginWindow{}, loginErr("%s waits for no answer on a port, so the login window couldn't hand one over: finish the sign-in where the page says", m.Title)
	}
	if agentproto.BrowserReservedPort(a.Port) {
		return LoginWindow{}, loginErr("%s waits on port %d, which the login window's browser keeps for itself: open the page in your own browser", m.Title, a.Port)
	}
	if u, err := url.Parse(a.URL); err != nil || u.Scheme != "https" {
		return LoginWindow{}, loginErr("Studio's login window opens only https pages: open this one in your own browser")
	}
	if !s.processLive(m.ID, a.Computer) {
		return LoginWindow{}, loginErr("the process that asked for the sign-in stopped: ask the agent to use the server again for a new one")
	}
	now := s.oauth.clock()
	w := &loginWindow{attempt: a.ID, envID: m.EnvironmentID, mcpID: m.ID, title: m.Title, host: a.Host, path: a.Path, port: a.Port, expires: a.expires(),
		sites: gateway.NewLoginSites(a.Host), done: make(chan struct{}), state: WindowStarting, used: now}
	ws := &s.windows
	ws.mu.Lock()
	if old := ws.byAttempt[a.ID]; old != nil {
		defer ws.mu.Unlock()
		if old.state != WindowEnded {
			return old.viewLocked(), nil
		}
		return LoginWindow{}, loginErr("this sign-in had its login window already: open the page in your own browser, or ask the agent to use the server again for a new sign-in")
	}
	live := 0
	for _, o := range ws.byAttempt {
		if o.state != WindowEnded {
			live++
		}
	}
	if live >= maxWindows {
		ws.mu.Unlock()
		return LoginWindow{}, ErrTooManyWindows
	}
	if ws.byAttempt == nil {
		ws.byAttempt = map[string]*loginWindow{}
	}
	ws.byAttempt[a.ID] = w
	ws.mu.Unlock()
	s.publish(m.EnvironmentID, m.ID)
	s.log().Info("opening a login window", "mcp", m.Slug, "host", a.Host, "port", a.Port)
	ws.mu.Lock()
	v := w.viewLocked()
	ws.mu.Unlock()
	go s.startWindow(w, a.URL)
	return v, nil
}

// startWindow boots a new login window's VM and opens the sign-in's page there.
func (s *Service) startWindow(w *loginWindow, page string) {
	ctx, cancel := context.WithTimeout(context.Background(), windowStart)
	defer cancel()
	vm, err := s.Windows.StartLoginVM(ctx, w.envID)
	if err != nil {
		s.endWindow(w, WindowFailed, "Studio couldn't start the login window's browser: "+err.Error())
		return
	}
	ws := &s.windows
	ws.mu.Lock()
	ended := w.state == WindowEnded
	if !ended {
		w.vm = vm
	}
	ws.mu.Unlock()
	if ended {
		// It was closed, or ran out, while its VM booted.
		s.removeWindowVM(vm)
		return
	}
	if err := s.Windows.OpenLogin(ctx, vm.ID, page, w.port); err != nil {
		s.endWindow(w, WindowFailed, "The login window's browser didn't open the page: "+err.Error())
		return
	}
	ws.mu.Lock()
	if w.state == WindowStarting {
		w.state, w.used = WindowOpen, s.oauth.clock()
	}
	ws.mu.Unlock()
	s.publish(w.envID, w.mcpID)
}

// Window returns the login window of attempt attemptID of server m, open or ended.
func (s *Service) Window(m store.MCPServer, attemptID string) (LoginWindow, error) {
	ws := &s.windows
	ws.mu.Lock()
	defer ws.mu.Unlock()
	w := ws.byAttempt[attemptID]
	if w == nil || w.mcpID != m.ID {
		return LoginWindow{}, ErrNoWindow
	}
	return w.viewLocked(), nil
}

// CloseWindow ends the login window of attempt attemptID of server m, as the user closed it.
// The attempt stays, for the user's own browser.
func (s *Service) CloseWindow(m store.MCPServer, attemptID string) error {
	w := s.window(m.ID, attemptID)
	if w == nil {
		return ErrNoWindow
	}
	s.endWindow(w, WindowClosed, "")
	return nil
}

// RelayWindow streams the login window of attempt attemptID of server m to the UI's socket
// until either ends, or the window does.
func (s *Service) RelayWindow(ctx context.Context, m store.MCPServer, attemptID string, client *websocket.Conn) error {
	w := s.window(m.ID, attemptID)
	ws := &s.windows
	ws.mu.Lock()
	if w == nil || w.state != WindowOpen {
		ws.mu.Unlock()
		return ErrNoWindow
	}
	vmID := w.vm.ID
	w.watchers++
	w.used = s.oauth.clock()
	ws.mu.Unlock()
	defer func() {
		ws.mu.Lock()
		w.watchers--
		w.used = s.oauth.clock()
		ws.mu.Unlock()
	}()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-w.done:
			client.Close(websocket.StatusNormalClosure, "the login window closed")
			cancel()
		case <-ctx.Done():
		}
	}()
	return s.Windows.RelayLogin(ctx, vmID, client, func(page string) {
		if len(page) > agentproto.MaxOpenURL {
			page = page[:agentproto.MaxOpenURL]
		}
		ws.mu.Lock()
		w.page, w.used = page, s.oauth.clock()
		ws.mu.Unlock()
	})
}

// LoginSites is gateway.Gateway.Login: the sites of the open login window whose VM sb is.
func (s *Service) LoginSites(sb store.Sandbox) *gateway.LoginSites {
	if w := s.windowOfVM(sb); w != nil {
		return w.sites
	}
	return nil
}

// errNotForwarded refuses a login window's connection to a port other than its attempt's.
var errNotForwarded = errors.New("nothing is forwarded to this port")

// DialWindowForward is browser.Service.LoginForward: a connection from login window VM vm to
// its loopback port reaches the program that waits for the attempt's answer, on the attempt's
// port alone, through DialLoginForward. The program's answer to the attempt's path decides
// whether the window signed in.
func (s *Service) DialWindowForward(ctx context.Context, vm store.Sandbox, port int) (net.Conn, error) {
	w := s.windowOfVM(vm)
	if w == nil || port != w.port {
		return nil, errNotForwarded
	}
	m, err := s.Store.MCPServer(ctx, w.envID, w.mcpID)
	if err != nil {
		return nil, errNotForwarded
	}
	conn, err := s.DialLoginForward(ctx, m, w.attempt, port)
	if err != nil {
		return nil, err
	}
	return &callbackConn{Conn: conn, path: w.path, answered: func() { s.windowAnswered(w, m) }}, nil
}

// window returns the login window of an attempt of server mcpID, if there is one.
func (s *Service) window(mcpID, attemptID string) *loginWindow {
	ws := &s.windows
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if w := ws.byAttempt[attemptID]; w != nil && w.mcpID == mcpID {
		return w
	}
	return nil
}

// windowOfVM returns the login window whose VM sb is, unless it ended.
func (s *Service) windowOfVM(sb store.Sandbox) *loginWindow {
	if sb.Kind != store.SandboxKindMCPLogin || sb.ID == "" {
		return nil
	}
	ws := &s.windows
	ws.mu.Lock()
	defer ws.mu.Unlock()
	for _, w := range ws.byAttempt {
		if w.vm.ID == sb.ID && w.envID == sb.EnvironmentID && w.state != WindowEnded {
			return w
		}
	}
	return nil
}

// windowAnswered records that the program took the window's answer, and ends the window a
// moment later.
func (s *Service) windowAnswered(w *loginWindow, m store.MCPServer) {
	ws := &s.windows
	ws.mu.Lock()
	first := !w.signedIn && w.state != WindowEnded
	w.signedIn = true
	ws.mu.Unlock()
	if !first {
		return
	}
	if a, ok := s.brokerAttempt(m.ID, w.attempt); ok {
		s.signedIn(context.Background(), m, a, "window")
	}
	s.log().Info("an MCP server's program took the sign-in from the login window", "mcp", m.Slug)
	time.AfterFunc(windowLinger, func() { s.endWindow(w, WindowSignedIn, "") })
}

// endWindow ends a login window, why says why: its session closes and its VM goes with its
// disks. A window ends once.
func (s *Service) endWindow(w *loginWindow, why, problem string) {
	ws := &s.windows
	ws.mu.Lock()
	if w.state == WindowEnded {
		ws.mu.Unlock()
		return
	}
	if w.signedIn {
		why = WindowSignedIn
	}
	w.state, w.ended, w.problem, w.endedAt = WindowEnded, why, problem, s.oauth.clock()
	vm := w.vm
	close(w.done)
	ws.mu.Unlock()
	s.publish(w.envID, w.mcpID)
	s.log().Info("a login window ended", "mcp", w.mcpID, "why", why)
	if vm.ID != "" {
		s.removeWindowVM(vm)
	}
}

// removeWindowVM ends a login window's VM.
func (s *Service) removeWindowVM(vm store.Sandbox) {
	ctx, cancel := context.WithTimeout(context.Background(), windowStart)
	defer cancel()
	if err := s.Windows.EndLogin(ctx, vm); err != nil {
		s.log().Warn("removing a login window's VM", "sandbox", vm.ID, "err", err)
	}
}

// sweepWindows ends the windows whose attempt ran out or went and those nobody watched for
// windowIdle, and forgets the ended windows whose attempt can't come back.
func (s *Service) sweepWindows(context.Context) error {
	now := s.oauth.clock()
	type ending struct {
		w   *loginWindow
		why string
	}
	var todo []ending
	var check []*loginWindow
	ws := &s.windows
	ws.mu.Lock()
	for id, w := range ws.byAttempt {
		switch {
		case w.state == WindowEnded:
			if now.Sub(w.expires) > windowKeep {
				delete(ws.byAttempt, id)
			}
		case w.signedIn:
			// It ends after windowLinger.
		case !now.Before(w.expires):
			todo = append(todo, ending{w, WindowExpired})
		case w.state == WindowOpen && w.watchers == 0 && now.Sub(w.used) >= windowIdle:
			todo = append(todo, ending{w, WindowIdle})
		default:
			check = append(check, w)
		}
	}
	ws.mu.Unlock()
	for _, w := range check {
		// The attempt went: the program signed in some other way, or asked again.
		if !s.IsBrokerAttempt(w.mcpID, w.attempt) {
			todo = append(todo, ending{w, WindowExpired})
		}
	}
	for _, e := range todo {
		s.endWindow(e.w, e.why, "")
	}
	return nil
}

// callbackConn is a login window's connection to the program. It reads the first request the
// browser sends and the first answer the program gives: an answer of 2xx or 3xx to the
// attempt's path means the program took the sign-in.
type callbackConn struct {
	net.Conn
	path     string
	answered func()

	mu       sync.Mutex
	req      []byte // the first request line, as far as it came
	resp     []byte // the first status line, as far as it came
	reqDone  bool
	respDone bool
}

// maxSniff bounds what callbackConn keeps of a first line.
const maxSniff = agentproto.MaxOpenURL + 64

func (c *callbackConn) Write(b []byte) (int, error) {
	c.mu.Lock()
	if !c.reqDone {
		c.req, c.reqDone = firstLine(c.req, b)
	}
	c.mu.Unlock()
	return c.Conn.Write(b)
}

func (c *callbackConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if n > 0 {
		c.mu.Lock()
		took := false
		if !c.respDone {
			c.resp, c.respDone = firstLine(c.resp, b[:n])
			took = c.respDone && c.reqDone && tookAnswer(c.req, c.resp, c.path)
		}
		c.mu.Unlock()
		if took {
			c.answered()
		}
	}
	return n, err
}

// firstLine adds b to line, the start of a first line, and reports whether it is whole now. A
// line longer than maxSniff counts as whole, and as nothing.
func firstLine(line, b []byte) ([]byte, bool) {
	if i := bytes.IndexByte(b, '\n'); i >= 0 {
		return append(line, b[:i]...), true
	}
	line = append(line, b...)
	if len(line) > maxSniff {
		return nil, true
	}
	return line, false
}

// tookAnswer reports whether a request line for path got a status line of 2xx or 3xx.
func tookAnswer(req, resp []byte, path string) bool {
	method, rest, ok := strings.Cut(strings.TrimSpace(string(req)), " ")
	target, _, _ := strings.Cut(rest, " ")
	if !ok || method != "GET" {
		return false
	}
	target, _, _ = strings.Cut(target, "?")
	if path != "" && target != path {
		return false
	}
	proto, rest, ok := strings.Cut(strings.TrimSpace(string(resp)), " ")
	if !ok || !strings.HasPrefix(proto, "HTTP/1.") {
		return false
	}
	code, _, _ := strings.Cut(rest, " ")
	status, err := strconv.Atoi(code)
	return err == nil && status >= 200 && status < 400
}
