package mcp

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

func TestCheckPage(t *testing.T) {
	p, err := checkPage(" https://auth.example.com/authorize?client_id=c&redirect_uri=http%3A%2F%2Flocalhost%3A43117%2Foauth%2Fcallback&state=s ")
	if err != nil || p.host != "auth.example.com" || p.port != 43117 || p.returnPath != "/oauth/callback" {
		t.Fatalf("got %+v, %v", p, err)
	}
	for raw, port := range map[string]int{
		"https://a.example/x?redirect_uri=http://127.0.0.1:8080":        8080,
		"https://a.example/x?redirect_uri=http://[::1]:9/cb":            9,
		"https://a.example/x?redirect_uri=https://localhost:8080/cb":    0, // the program can't serve https
		"https://a.example/x?redirect_uri=http://evil.example:8080/cb":  0,
		"https://a.example/x?redirect_uri=http://localhost/cb":          0, // no port to forward
		"http://a.example/device":                                       0,
		"https://a.example/x?redirect_uri=http://localhost:99999/cb":    0,
		"https://A.Example/x?redirect_uri=http://LOCALHOST:1234/a%2Fb/": 1234,
	} {
		p, err := checkPage(raw)
		if err != nil || p.port != port {
			t.Errorf("%s: port %d, %v", raw, p.port, err)
		}
	}
	for _, raw := range []string{
		"", "javascript:alert(1)", "file:///etc/passwd", "ftp://a.example/x", "data:text/html,hi", "vscode://auth/callback",
		"https://user:pw@a.example/", "http://localhost:8080/start", "http://127.0.0.1/", "http://[::1]:3000/", "https://app.localhost/",
		"https://mcp.studio.internal/x", "https://studio.internal/", "https:///nohost", "https://a.example/" + strings.Repeat("x", 9000),
	} {
		if _, err := checkPage(raw); err == nil {
			t.Errorf("%q passed", raw)
		}
	}
}

// brokerFixture is a package server with a process running for the fixture's computer.
func brokerFixture(t *testing.T) (*fixture, *fakeGuest, store.MCPServer, store.Sandbox) {
	t.Helper()
	f := newFixture(t, newFakeUpstream(t, "new"))
	_, guest := f.brokered()
	p, err := ParseCustom([]byte(trackerEntry))
	if err != nil {
		t.Fatal(err)
	}
	m, err := f.svc.Create(f.ctx, f.vault, Setup{EnvironmentID: f.sb.EnvironmentID, Parsed: p, AssignAll: true})
	if err != nil {
		t.Fatal(err)
	}
	m = f.waitInstall(m.ID)
	if _, err := f.svc.callForAgent(f.ctx, f.sb, "tracker", &sdk.CallToolParamsRaw{Name: "whoami"}); err != nil {
		t.Fatal(err)
	}
	broker, err := f.st.BrokerSandbox(f.ctx, f.sb.EnvironmentID, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	return f, guest, m, broker
}

func (f *fixture) loginCards() []LoginPayload {
	f.t.Helper()
	list, err := f.st.ApprovalsByKind(f.ctx, KindLogin, store.StatusPending, 50)
	if err != nil {
		f.t.Fatal(err)
	}
	var out []LoginPayload
	for _, a := range list {
		p, err := ReadLogin(a)
		if err != nil {
			f.t.Fatal(err)
		}
		out = append(out, *p)
	}
	return out
}

func openParams(u string) json.RawMessage {
	raw, _ := json.Marshal(map[string]string{"url": u})
	return raw
}

const authorizeURL = "https://auth.example.com/authorize?client_id=c&redirect_uri=http%3A%2F%2Flocalhost%3A43117%2Fcallback&state=s1"

// open-url from a server's process records an attempt bound to the server, the process's
// computer and the redirect URI's port, and raises one card; anything else in the VM, another
// server's process or another VM is refused; a server can't open pages without end.
func TestOpenURL(t *testing.T) {
	f, _, m, broker := brokerFixture(t)
	proc := "tracker/" + f.sb.ID
	for name, c := range map[string]struct {
		sb      store.Sandbox
		process string
	}{
		"no process":      {broker, ""},
		"another server":  {broker, "other/" + f.sb.ID},
		"no computer":     {broker, "tracker/"},
		"not a broker VM": {f.sb, proc},
	} {
		if _, err := f.svc.OpenURL(f.ctx, c.sb, c.process, openParams(authorizeURL)); err == nil {
			t.Errorf("%s: opened", name)
		}
	}
	if _, err := f.svc.OpenURL(f.ctx, broker, proc, openParams("file:///etc/passwd")); err == nil {
		t.Fatal("a file address was opened")
	}
	if cards := f.loginCards(); len(cards) != 0 {
		t.Fatalf("refused calls raised %+v", cards)
	}
	if _, err := f.svc.OpenURL(f.ctx, broker, proc, openParams(authorizeURL)); err != nil {
		t.Fatal(err)
	}
	cards := f.loginCards()
	if len(cards) != 1 || cards[0].Reason != "requested" || cards[0].Broker == nil {
		t.Fatalf("cards %+v", cards)
	}
	b := cards[0].Broker
	if b.Host != "auth.example.com" || b.Port != 43117 || b.Path != "/callback" || b.Computer != f.sb.ID || b.ComputerName != f.sb.Name || b.URL != authorizeURL {
		t.Fatalf("card %+v", b)
	}
	// The same page again is the same attempt, and no new card.
	if _, err := f.svc.OpenURL(f.ctx, broker, proc, openParams(authorizeURL)); err != nil {
		t.Fatal(err)
	}
	if cards := f.loginCards(); len(cards) != 1 || cards[0].Broker.Attempt != b.Attempt {
		t.Fatalf("again: %+v", cards)
	}
	if st, _ := f.svc.BrokerLoginOf(f.ctx, m); st == nil || st.Waiting == nil || st.Waiting.Attempt != b.Attempt || st.SignedInAt != nil {
		t.Fatalf("state %+v", st)
	}
	// A new page takes the process's old attempt's place, up to openURLMax in the window.
	for i := 1; i < openURLMax; i++ {
		if _, err := f.svc.OpenURL(f.ctx, broker, proc, openParams(fmt.Sprintf("https://auth.example.com/authorize?n=%d", i))); err != nil {
			t.Fatalf("page %d: %v", i, err)
		}
	}
	if f.svc.IsBrokerAttempt(m.ID, b.Attempt) {
		t.Fatal("the replaced attempt is still live")
	}
	if _, err := f.svc.OpenURL(f.ctx, broker, proc, openParams("https://auth.example.com/authorize?n=spam")); err == nil || !strings.Contains(err.Error(), "again later") {
		t.Fatalf("one page too many: %v", err)
	}
	if cards := f.loginCards(); len(cards) != 1 {
		t.Fatalf("%d cards", len(cards))
	}
	// After the window the server may ask again.
	f.svc.oauth.now = func() time.Time { return time.Now().Add(openURLWindow + time.Minute) }
	if _, err := f.svc.OpenURL(f.ctx, broker, proc, openParams("https://auth.example.com/authorize?n=later")); err != nil {
		t.Fatal(err)
	}
}

// callback is a program's loopback listener: it records each request and answers with status.
type callback struct {
	mu      sync.Mutex
	status  int
	lines   []string
	hosts   []string
	brokers []string
}

func (c *callback) serve(broker string, conn net.Conn) {
	req, err := http.ReadRequest(bufio.NewReader(conn))
	if err != nil {
		return
	}
	c.mu.Lock()
	c.lines = append(c.lines, req.Method+" "+req.RequestURI)
	c.hosts = append(c.hosts, req.Host)
	c.brokers = append(c.brokers, broker)
	status := c.status
	c.mu.Unlock()
	fmt.Fprintf(conn, "HTTP/1.1 %d X\r\nContent-Type: text/html\r\nConnection: close\r\n\r\n<html><head><title>t</title><style>p{}</style></head><body><h1>Signed in</h1><p>You can close&nbsp;this window.</p></body></html>", status)
}

// A replay goes only to the attempt's port in the attempt's broker VM, with the path and query
// exactly as pasted, only for an http address on localhost or 127.0.0.1 at the redirect URI's
// path, only while the attempt lasts and its process runs.
func TestReplay(t *testing.T) {
	f, guest, m, broker := brokerFixture(t)
	cb := &callback{status: 400}
	guest.set(func(g *fakeGuest) {
		g.ports = map[int]func(string, net.Conn){43117: cb.serve, 8080: cb.serve}
	})
	if _, err := f.svc.OpenURL(f.ctx, broker, "tracker/"+f.sb.ID, openParams(authorizeURL)); err != nil {
		t.Fatal(err)
	}
	attempt := f.loginCards()[0].Broker.Attempt
	for _, raw := range []string{
		"https://localhost:43117/callback?code=c",      // not http
		"http://example.com:43117/callback?code=c",     // not loopback
		"http://localhost.example.com:43117/callback",  // not loopback either
		"http://[::1]:43117/callback?code=c",           // only localhost and 127.0.0.1
		"http://localhost:8080/callback?code=c",        // another port
		"http://localhost/callback?code=c",             // no port
		"http://localhost:43117/other?code=c",          // another path
		"http://u:p@localhost:43117/callback?code=c",   // a user name
		"http://localhost:43117/callback#code=c",       // the answer in the fragment
		"http://localhost:43117/callback?code=a b",     // a space would split the request line
		"http://localhost:43117/callback?code=a\r\nX:", // and CR LF add headers
		"localhost:43117/callback?code=c",
	} {
		if _, err := f.svc.Replay(f.ctx, m, attempt, raw); err == nil {
			t.Errorf("%q was replayed", raw)
		}
	}
	if len(cb.lines) != 0 {
		t.Fatalf("refused replays reached the program: %q", cb.lines)
	}
	if _, err := f.svc.Replay(f.ctx, store.MCPServer{ID: "other", EnvironmentID: m.EnvironmentID}, attempt, "http://localhost:43117/callback?code=c"); err == nil {
		t.Fatal("another server's replay used the attempt")
	}
	// A program that refuses the answer: the attempt stays for another try.
	res, err := f.svc.Replay(f.ctx, m, attempt, "http://localhost:43117/callback?code=bad")
	if err != nil || res.Status != 400 || res.SignedIn || res.Text != "Signed in. You can close this window." {
		t.Fatalf("refused: %+v, %v", res, err)
	}
	cb.mu.Lock()
	cb.status = 200
	cb.mu.Unlock()
	exact := "/callback?code=a%2Fb%3D&state=s1+x&empty=&iss=https%3A%2F%2Fauth.example.com"
	res, err = f.svc.Replay(f.ctx, m, attempt, "  http://127.0.0.1:43117"+exact+"#ignored ")
	if err != nil || res.Status != 200 || !res.SignedIn {
		t.Fatalf("replay: %+v, %v", res, err)
	}
	cb.mu.Lock()
	if len(cb.lines) != 2 || cb.lines[1] != "GET "+exact || cb.hosts[1] != "127.0.0.1:43117" || cb.brokers[1] != broker.ID {
		t.Fatalf("the program got %q, host %q, in %q", cb.lines, cb.hosts, cb.brokers)
	}
	cb.mu.Unlock()
	if cards := f.loginCards(); len(cards) != 0 {
		t.Fatalf("cards left: %+v", cards)
	}
	if l, err := f.st.MCPBrokerLogin(f.ctx, m.ID); err != nil || l.Host != "auth.example.com" || l.Via != "paste" {
		t.Fatalf("sign-in %+v, %v", l, err)
	}
	if _, err := f.svc.Replay(f.ctx, m, attempt, "http://localhost:43117/callback?code=again"); !errors.Is(err, ErrLogin) {
		t.Fatalf("a used attempt replayed: %v", err)
	}

	// An attempt that ran out, or whose process stopped, replays nothing.
	if _, err := f.svc.OpenURL(f.ctx, broker, "tracker/"+f.sb.ID, openParams(strings.Replace(authorizeURL, "s1", "s2", 1))); err != nil {
		t.Fatal(err)
	}
	attempt = f.loginCards()[0].Broker.Attempt
	f.svc.oauth.now = func() time.Time { return time.Now().Add(loginTTL + time.Second) }
	if _, err := f.svc.Replay(f.ctx, m, attempt, "http://localhost:43117/callback?code=late"); !errors.Is(err, ErrLogin) {
		t.Fatalf("a stale attempt replayed: %v", err)
	}
	f.svc.oauth.now = nil
	if _, err := f.svc.OpenURL(f.ctx, broker, "tracker/"+f.sb.ID, openParams(strings.Replace(authorizeURL, "s1", "s3", 1))); err != nil {
		t.Fatal(err)
	}
	attempt = f.loginCards()[0].Broker.Attempt
	f.svc.closeServer(m.ID)
	if _, err := f.svc.Replay(f.ctx, m, attempt, "http://localhost:43117/callback?code=c"); err == nil || !strings.Contains(err.Error(), "stopped") {
		t.Fatalf("a replay to a stopped process: %v", err)
	}
	if len(cb.lines) != 2 {
		t.Fatalf("the program got %q", cb.lines)
	}
}

func TestParseDeviceCode(t *testing.T) {
	for log, want := range map[string]DeviceCode{
		"starting\nTo sign in, use a web browser to open the page https://microsoft.com/devicelogin and enter the code ABCDEFGHI to authenticate.\n": {
			URL: "https://microsoft.com/devicelogin", Host: "microsoft.com", Code: "ABCDEFGHI"},
		"! First copy your one-time code: 3A4B-C5D6\nPress Enter to open github.com in your browser...\nOpen https://github.com/login/device.\n": {
			URL: "https://github.com/login/device", Host: "github.com", Code: "3A4B-C5D6"},
		"Go to https://www.google.com/device\nEnter code: WDJB-MJHT\n": {URL: "https://www.google.com/device", Host: "www.google.com", Code: "WDJB-MJHT"},
		"old: open https://old.example/device code OLDOLD-OLD\n...\nVisit https://id.example.com/activate?user_code=NEWC-ODEX\nuser code: NEWC-ODEX\n": {
			URL: "https://id.example.com/activate?user_code=NEWC-ODEX", Host: "id.example.com", Code: "NEWC-ODEX"},
	} {
		got, ok := ParseDeviceCode(log)
		if !ok || *got != want {
			t.Errorf("%q: %+v %v", log, got, ok)
		}
	}
	for _, log := range []string{
		"", "listening on stdio", "open https://auth.example.com/authorize?x=1 to sign in",
		"enter the code ABCD-EFGH", // no page
		"exit code 1234567",        // digits only
		"open http://localhost:8080/device and enter code ABCD-EFGH",
		"the code is great, see https://example.com/docs", // no code
	} {
		if d, ok := ParseDeviceCode(log); ok {
			t.Errorf("%q: %+v", log, d)
		}
	}
}

// A device code a process prints shows on a card once, and on the process's attempt when it
// opened a page too.
func TestWatchDevices(t *testing.T) {
	f, guest, _, broker := brokerFixture(t)
	if err := f.svc.watchDevices(f.ctx); err != nil || len(f.loginCards()) != 0 {
		t.Fatalf("no code yet: %v %+v", err, f.loginCards())
	}
	guest.set(func(g *fakeGuest) {
		g.logs = map[string]string{f.sb.ID: "To sign in, use a web browser to open the page https://microsoft.com/devicelogin and enter the code ABCDEFGHI to authenticate."}
	})
	if err := f.svc.watchDevices(f.ctx); err != nil {
		t.Fatal(err)
	}
	cards := f.loginCards()
	if len(cards) != 1 || cards[0].Broker.Device == nil || cards[0].Broker.Device.Code != "ABCDEFGHI" || cards[0].Broker.Host != "microsoft.com" || cards[0].Broker.Port != 0 {
		t.Fatalf("cards %+v", cards)
	}
	first := cards[0].Broker.Attempt
	_ = f.svc.watchDevices(f.ctx)
	if cards := f.loginCards(); len(cards) != 1 || cards[0].Broker.Attempt != first {
		t.Fatalf("the code was shown again: %+v", cards)
	}
	// open-url finds the code the process printed.
	if _, err := f.svc.OpenURL(f.ctx, broker, "tracker/"+f.sb.ID, openParams("https://login.microsoftonline.com/common/oauth2/v2.0/authorize?x=1")); err != nil {
		t.Fatal(err)
	}
	if cards := f.loginCards(); len(cards) != 1 || cards[0].Broker.Device == nil || cards[0].Broker.Host != "login.microsoftonline.com" {
		t.Fatalf("after open-url %+v", cards)
	}
	// A new code open-url found as the process opened its page isn't raised again by the watch.
	guest.set(func(g *fakeGuest) {
		g.logs = map[string]string{f.sb.ID: "Go to https://www.google.com/device\nEnter code: WDJB-MJHT\n"}
	})
	if _, err := f.svc.OpenURL(f.ctx, broker, "tracker/"+f.sb.ID, openParams("https://accounts.google.com/o/oauth2/auth?x=2")); err != nil {
		t.Fatal(err)
	}
	_ = f.svc.watchDevices(f.ctx)
	list, err := f.st.ApprovalsByKind(f.ctx, KindLogin, store.StatusPending, 50)
	if err != nil || len(list) != 1 || list[0].Attempts != 1 {
		t.Fatalf("the code open-url showed was raised again: %+v, %v", list, err)
	}
	if p, err := ReadLogin(list[0]); err != nil || p.Broker.Device == nil || p.Broker.Device.Code != "WDJB-MJHT" {
		t.Fatalf("card %+v, %v", p, err)
	}
}

// Sign out removes the files the server's server.json names; Forget the sign-in resets the
// home. Either stops the server's processes first and forgets the sign-in.
func TestForgetSignIn(t *testing.T) {
	f, guest, m, _ := brokerFixture(t)
	if err := f.st.PutMCPBrokerLogin(f.ctx, store.MCPBrokerLogin{MCPID: m.ID, Host: "auth.example.com", Via: "paste", SignedInAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.ForgetSignIn(f.ctx, m, false); err == nil || !strings.Contains(err.Error(), "doesn't know where") {
		t.Fatalf("sign out without files: %v", err)
	}
	if _, err := f.svc.ForgetSignIn(f.ctx, m, true); err != nil {
		t.Fatal(err)
	}
	if f.svc.liveSession(m.ID) != nil {
		t.Fatal("the process still runs")
	}
	if _, err := f.st.MCPBrokerLogin(f.ctx, m.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the sign-in is remembered: %v", err)
	}
	withFiles := m
	withFiles.ServerJSON = json.RawMessage(`{"name":"io.example/tracker","_meta":{"` + signInMeta + `":{"files":["~/.config/tracker/token.json"]}}}`)
	if got := SignInFiles(withFiles); len(got) != 1 || got[0] != "~/.config/tracker/token.json" {
		t.Fatalf("files %q", got)
	}
	if _, err := f.svc.ForgetSignIn(f.ctx, withFiles, false); err != nil {
		t.Fatal(err)
	}
	guest.mu.Lock()
	forgets := guest.forgets
	guest.mu.Unlock()
	if len(forgets) != 2 || !forgets[0].Reset || len(forgets[0].Files) != 0 || forgets[1].Reset || forgets[1].Files[0] != "~/.config/tracker/token.json" {
		t.Fatalf("forgets %+v", forgets)
	}
	bad := m
	bad.ServerJSON = json.RawMessage(`{"_meta":{"` + signInMeta + `":{"files":["~/../../etc/passwd"]}}}`)
	if SignInFiles(bad) != nil {
		t.Fatal("a file outside the home counts")
	}
}

// The login window's forward reaches only the attempt's port, in the attempt's broker VM, only
// while the attempt lasts and its process runs.
func TestDialLoginForward(t *testing.T) {
	f, guest, m, broker := brokerFixture(t)
	cb := &callback{status: 200}
	guest.set(func(g *fakeGuest) {
		g.ports = map[int]func(string, net.Conn){43117: cb.serve, 8080: cb.serve}
	})
	if _, err := f.svc.OpenURL(f.ctx, broker, "tracker/"+f.sb.ID, openParams(authorizeURL)); err != nil {
		t.Fatal(err)
	}
	attempt := f.loginCards()[0].Broker.Attempt
	if _, err := f.svc.DialLoginForward(f.ctx, m, attempt, 8080); !errors.Is(err, ErrLogin) {
		t.Fatalf("another port was forwarded: %v", err)
	}
	if _, err := f.svc.DialLoginForward(f.ctx, store.MCPServer{ID: "other", EnvironmentID: m.EnvironmentID}, attempt, 43117); err == nil {
		t.Fatal("another server's forward used the attempt")
	}
	if _, err := f.svc.DialLoginForward(f.ctx, m, "nope", 43117); err == nil {
		t.Fatal("an unknown attempt was forwarded")
	}
	conn, err := f.svc.DialLoginForward(f.ctx, m, attempt, 43117)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(conn, "GET /callback?code=c&state=s1 HTTP/1.1\r\nHost: localhost:43117\r\n\r\n")
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("through the forward: %v, %v", resp, err)
	}
	conn.Close()
	cb.mu.Lock()
	if len(cb.lines) != 1 || cb.lines[0] != "GET /callback?code=c&state=s1" || cb.brokers[0] != broker.ID {
		t.Fatalf("the program got %q in %q", cb.lines, cb.brokers)
	}
	cb.mu.Unlock()

	// Out of time, or with its process stopped, the attempt forwards nothing.
	f.svc.oauth.now = func() time.Time { return time.Now().Add(loginTTL + time.Second) }
	if _, err := f.svc.DialLoginForward(f.ctx, m, attempt, 43117); !errors.Is(err, ErrLogin) {
		t.Fatalf("a stale attempt was forwarded: %v", err)
	}
	f.svc.oauth.now = nil
	if _, err := f.svc.OpenURL(f.ctx, broker, "tracker/"+f.sb.ID, openParams(strings.Replace(authorizeURL, "s1", "s2", 1))); err != nil {
		t.Fatal(err)
	}
	attempt = f.loginCards()[0].Broker.Attempt
	f.svc.closeServer(m.ID)
	if _, err := f.svc.DialLoginForward(f.ctx, m, attempt, 43117); err == nil || !strings.Contains(err.Error(), "stopped") {
		t.Fatalf("a forward to a stopped process: %v", err)
	}
}
