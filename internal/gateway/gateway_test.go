package gateway

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/proxy"

	"github.com/lukaskoebe/sandbox-studio/internal/policy"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

type fakePolicy struct {
	mu         sync.Mutex
	asked      []policy.Request
	rules      map[string]store.Rule // by host
	errs       map[string]error      // by host: the connection's answer is this error
	terminates map[string]bool       // by host: some rule names a method or path for it
	refused    map[string]store.Rule // by host: lookups of the host are refused by this deny rule
	resolvable map[string]error      // by host: lookups of the host may leave Studio, unless it holds an error
	lookups    []policy.Request      // what Refused was asked
}

// Terminates is true for the hosts in terminates.
func (p *fakePolicy) Terminates(_ context.Context, req policy.Request) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.terminates[req.Host]
}

func (p *fakePolicy) Decide(_ context.Context, req policy.Request) (store.Rule, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.asked = append(p.asked, req)
	if err := p.errs[req.Host]; err != nil {
		return store.Rule{}, err
	}
	if r, ok := p.rules[req.Host]; ok {
		return r, nil
	}
	if req.Deferred && req.HTTP == nil {
		return store.Rule{}, policy.ErrPerRequest
	}
	return store.Rule{}, policy.ErrUndecided
}

// Resolvable is true for the hosts in resolvable.
func (p *fakePolicy) Resolvable(_ context.Context, req policy.Request) (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	err, ok := p.resolvable[req.Host]
	return ok && err == nil, err
}

// Refused is the deny rule the fake gives a lookup, by host; nothing else is refused.
func (p *fakePolicy) Refused(_ context.Context, req policy.Request) (store.Rule, bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.lookups = append(p.lookups, req)
	r, ok := p.refused[req.Host]
	return r, ok, nil
}

type fakeNames map[netip.Addr]string

func (n fakeNames) Lookup(ip netip.Addr) (string, bool) { name, ok := n[ip]; return name, ok }

type harness struct {
	gw     *Gateway
	addr   string
	policy *fakePolicy
	mu     sync.Mutex
	dialed []string
}

// newHarness runs a gateway whose upstream dials all reach an in-process server that
// sends banner on connect (if any) and then echoes.
func newHarness(t *testing.T, banner string) *harness {
	t.Helper()
	h := &harness{policy: &fakePolicy{rules: map[string]store.Rule{
		"allowed.example": {ID: "r1", Action: store.ActionAllow},
		"github.com":      {ID: "r2", Action: store.ActionAllow},
		"denied.example":  {ID: "r3", Action: store.ActionDeny},
		"203.0.113.9":     {ID: "r4", Action: store.ActionAllow},
	}}}
	h.gw = &Gateway{
		Key:    []byte("key"),
		Policy: h.policy,
		Sandbox: func(_ context.Context, id string) (store.Sandbox, error) {
			if id != "sb1" {
				return store.Sandbox{}, store.ErrNotFound
			}
			return store.Sandbox{ID: "sb1", EnvironmentID: "env", Name: "dev"}, nil
		},
		names: func(string) Names { return fakeNames{netip.MustParseAddr("192.0.2.7"): "github.com"} },
		Log:   slog.New(slog.DiscardHandler),
		Conns: &ConnLog{},
		Dial: func(_ context.Context, _, addr string) (net.Conn, error) {
			h.mu.Lock()
			h.dialed = append(h.dialed, addr)
			h.mu.Unlock()
			client, server := net.Pipe()
			go func() {
				defer server.Close()
				_, _ = server.Write([]byte(banner))
				_, _ = io.Copy(server, server) // echoes until the gateway hangs up
			}()
			return client, nil
		},
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() { _ = h.gw.Serve(l) }() // ends when the listener closes
	h.addr = l.Addr().String()
	return h
}

func (h *harness) dial(t *testing.T, password, target string) (net.Conn, error) {
	t.Helper()
	d, err := proxy.SOCKS5("tcp", h.addr, &proxy.Auth{User: "sb1", Password: password}, proxy.Direct)
	if err != nil {
		t.Fatal(err)
	}
	c, err := d.Dial("tcp", target)
	if c != nil {
		c.SetDeadline(time.Now().Add(5 * time.Second))
	}
	return c, err
}

func (h *harness) lastDial() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.dialed) == 0 {
		return ""
	}
	return h.dialed[len(h.dialed)-1]
}

func clientHello(t testing.TB, serverName string) []byte {
	t.Helper()
	a, b := net.Pipe()
	// Only the ClientHello is wanted: the handshake fails when the pipe closes.
	go func() { _ = tls.Client(a, &tls.Config{ServerName: serverName}).Handshake() }()
	defer a.Close()
	buf := make([]byte, peekSize)
	n, err := b.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	return buf[:n]
}

func TestAuthentication(t *testing.T) {
	h := newHarness(t, "")
	if _, err := h.dial(t, "wrong", "192.0.2.1:443"); err == nil {
		t.Fatal("wrong password accepted")
	}
	if c, err := h.dial(t, Password([]byte("key"), "sb1"), "192.0.2.1:443"); err != nil {
		t.Fatalf("right password refused: %v", err)
	} else {
		c.Close()
	}
}

func TestTLSIsNamedBySNIAndDialedByName(t *testing.T) {
	h := newHarness(t, "")
	c, err := h.dial(t, Password([]byte("key"), "sb1"), "192.0.2.1:443")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	hello := clientHello(t, "Allowed.Example")
	if _, err := c.Write(hello); err != nil {
		t.Fatal(err)
	}
	echo := make([]byte, len(hello))
	if _, err := io.ReadFull(c, echo); err != nil || string(echo) != string(hello) {
		t.Fatalf("ClientHello not replayed upstream: %v", err)
	}
	if got := h.lastDial(); got != "allowed.example:443" {
		t.Fatalf("dialed %q, want the SNI name", got)
	}
}

func TestServerFirstProtocolUsesDNSName(t *testing.T) {
	h := newHarness(t, "SSH-2.0-test\r\n")
	start := time.Now()
	c, err := h.dial(t, Password([]byte("key"), "sb1"), "192.0.2.7:22")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	line, err := bufio.NewReader(c).ReadString('\n')
	if err != nil || line != "SSH-2.0-test\r\n" {
		t.Fatalf("banner: %q %v", line, err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("server-first connection waited %v", time.Since(start))
	}
	if got := h.lastDial(); got != "github.com:22" {
		t.Fatalf("dialed %q", got)
	}
}

func TestHTTPRefusals(t *testing.T) {
	h := newHarness(t, "")
	for _, tc := range []struct{ host, want string }{
		{"denied.example", "blocked by a Sandbox Studio network rule"},
		{"unknown.example", "waiting for approval"},
	} {
		host, want := tc.host, tc.want
		c, err := h.dial(t, Password([]byte("key"), "sb1"), "192.0.2.1:80")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.Write([]byte("GET / HTTP/1.1\r\nHost: " + host + ":80\r\nUser-Agent: test\r\n\r\n")); err != nil {
			t.Fatal(err)
		}
		resp, _ := io.ReadAll(c)
		c.Close()
		if !strings.HasPrefix(string(resp), "HTTP/1.1 403 ") || !strings.Contains(string(resp), want) {
			t.Errorf("%s: got %q", host, resp)
		}
	}
	log := h.gw.Conns.List("sb1")
	if len(log) != 2 || log[0].Host != "unknown.example" || log[0].Verdict != VerdictUndecided || log[1].Verdict != VerdictDenied || log[1].Source != "http" {
		t.Fatalf("connection log: %+v", log)
	}
}

// A connection Studio didn't ask about, because the sandbox has too many cards waiting, is
// refused with why, and the log keeps it as undecided.
func TestHTTPRefusalWhenTooManyWait(t *testing.T) {
	h := newHarness(t, "")
	h.policy.errs = map[string]error{"busy.example": store.ErrTooManyAsks}
	c, err := h.dial(t, Password([]byte("key"), "sb1"), "192.0.2.1:80")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Write([]byte("GET / HTTP/1.1\r\nHost: busy.example:80\r\nUser-Agent: test\r\n\r\n")); err != nil {
		t.Fatal(err)
	}
	resp, _ := io.ReadAll(c)
	c.Close()
	if want := "100 of this sandbox's requests already wait for approval"; !strings.HasPrefix(string(resp), "HTTP/1.1 403 ") || !strings.Contains(string(resp), want) {
		t.Errorf("got %q", resp)
	}
	if log := h.gw.Conns.List("sb1"); len(log) != 1 || log[0].Verdict != VerdictUndecided {
		t.Fatalf("connection log: %+v", log)
	}
}

// A connection refused at once as part of a scan tells the agent so in the body of its refused
// HTTP request, and the connection log says which scan.
func TestHTTPRefusalOfAScan(t *testing.T) {
	h := newHarness(t, "")
	scan := policy.ScanView{Kind: policy.ScanAddresses, Host: "198.18.0.0/24", Port: 8080}
	h.policy.errs = map[string]error{"198.18.0.31": &policy.ScanError{Scan: scan}}
	c, err := h.dial(t, Password([]byte("key"), "sb1"), "198.18.0.31:8080")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Write([]byte("GET / HTTP/1.1\r\nHost: 198.18.0.31:8080\r\nUser-Agent: test\r\n\r\n")); err != nil {
		t.Fatal(err)
	}
	resp, _ := io.ReadAll(c)
	c.Close()
	want := "Studio refused this as part of a scan of 198.18.0.0/24 port 8080. Say what you are looking for, or suggest a rule with `studio suggest rule-add`."
	if !strings.HasPrefix(string(resp), "HTTP/1.1 403 ") || !strings.Contains(string(resp), want) {
		t.Errorf("got %q", resp)
	}
	if log := h.gw.Conns.List("sb1"); len(log) != 1 || log[0].Verdict != VerdictDenied || log[0].Error != "part of a scan of 198.18.0.0/24 port 8080" {
		t.Fatalf("connection log: %+v", log)
	}
}

// A sandbox has at most MaxConns connections open: the next one fails at the SOCKS reply and is
// logged, and once one closes there is room again.
func TestASandboxHasAtMostMaxConnsOpen(t *testing.T) {
	h := newHarness(t, "hi")
	h.gw.connsMu.Lock()
	h.gw.MaxConns = 2
	h.gw.connsMu.Unlock()
	open := func() (net.Conn, error) {
		// A named target waits only briefly for the client to speak first.
		c, err := h.dial(t, Password([]byte("key"), "sb1"), "github.com:9418")
		if err != nil {
			return nil, err
		}
		buf := make([]byte, 2)
		if _, err := io.ReadFull(c, buf); err != nil {
			c.Close()
			return nil, err
		}
		return c, nil
	}
	first, err := open()
	if err != nil {
		t.Fatal(err)
	}
	second, err := open()
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if c, err := open(); err == nil {
		c.Close()
		t.Fatal("a third connection opened past the limit of 2")
	}
	// The client can read the refusal before the gateway has logged it.
	log := h.gw.Conns.List("sb1")
	for wait := time.Now().Add(2 * time.Second); len(log) < 3 && time.Now().Before(wait); log = h.gw.Conns.List("sb1") {
		time.Sleep(5 * time.Millisecond)
	}
	if len(log) != 3 || log[0].Verdict != VerdictFailed || log[0].Error != "too many connections open" {
		t.Fatalf("connection log: %+v", log)
	}
	first.Close()
	deadline := time.Now().Add(5 * time.Second)
	for {
		c, err := open()
		if err == nil {
			c.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no room after a connection closed: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// failingListener fails to accept a number of times, then says it is closed.
type failingListener struct {
	net.Listener
	failures, calls int
}

func (l *failingListener) Accept() (net.Conn, error) {
	l.calls++
	if l.calls <= l.failures {
		return nil, errors.New("accept: too many open files")
	}
	return nil, net.ErrClosed
}

// Serve waits out failures to accept, backing off, and stops only when its listener closes.
func TestServeWaitsOutAcceptFailures(t *testing.T) {
	g := &Gateway{Log: slog.New(slog.DiscardHandler)}
	l := &failingListener{failures: 3}
	start := time.Now()
	if err := g.Serve(l); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	if l.calls != 4 {
		t.Fatalf("%d accepts, want 3 failures and the close", l.calls)
	}
	if d := time.Since(start); d < 35*time.Millisecond {
		t.Fatalf("retried after %v; want 5, 10 and 20 ms of backoff", d)
	}
}

func TestIPWithoutNameAndDomainTargets(t *testing.T) {
	h := newHarness(t, "hi")
	c, err := h.dial(t, Password([]byte("key"), "sb1"), "203.0.113.9:5432")
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 2)
	if _, err := io.ReadFull(c, buf); err != nil {
		t.Fatal(err)
	}
	c.Close()
	if got := h.lastDial(); got != "203.0.113.9:5432" {
		t.Fatalf("dialed %q", got)
	}
	// A SOCKS domain target (as curl --socks5-hostname sends) names the connection too.
	c, err = h.dial(t, Password([]byte("key"), "sb1"), "github.com:9418")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(c, buf); err != nil {
		t.Fatal(err)
	}
	c.Close()
	if got := h.lastDial(); got != "github.com:9418" {
		t.Fatalf("dialed %q", got)
	}
	h.policy.mu.Lock()
	defer h.policy.mu.Unlock()
	if last := h.policy.asked[len(h.policy.asked)-1]; last.SandboxName != "dev" || last.EnvironmentID != "env" || last.Port != 9418 {
		t.Fatalf("policy request: %+v", last)
	}
}

func TestSniffHelpers(t *testing.T) {
	if got := serverName(clientHello(t, "registry.npmjs.org")[5:]); got != "registry.npmjs.org" {
		t.Errorf("SNI: %q", got)
	}
	// A hello cut short (one record of a larger message) still names the server.
	if got := serverName(clientHello(t, "example.com")[5:300]); got != "example.com" {
		t.Errorf("truncated hello: %q", got)
	}
	if got := serverName([]byte{1, 0, 0, 200, 3, 3}); got != "" {
		t.Errorf("truncated hello: %q", got)
	}
	for head, want := range map[string]string{
		"GET / HTTP/1.1\r\nHost: example.com\r\n\r\n":          "example.com",
		"GET / HTTP/1.1\r\nhost:  Example.com:8080 \r\n\r\n":   "Example.com",
		"GET / HTTP/1.1\r\nHost: [2001:db8::1]:80\r\n\r\n":     "2001:db8::1",
		"GET / HTTP/1.1\r\nX: y\r\n\r\nHost: smuggled.example": "",
	} {
		if got := httpHost([]byte(head)); got != want {
			t.Errorf("%q: got %q, want %q", head, got, want)
		}
	}
	// Client names are kept only in the form the policy stores, never trimmed into one.
	for name, want := range map[string]string{
		"Example.COM.": "example.com", " example.com": "", "example.com ": "", "example.com..": "",
		"*.example.com": "", "exa mple.com": "", "10.0.0.1": "10.0.0.1",
	} {
		if got := clientHost(name); got != want {
			t.Errorf("clientHost(%q): got %q, want %q", name, got, want)
		}
	}
}

func TestPublicAddresses(t *testing.T) {
	for addr, want := range map[string]bool{
		"1.1.1.1": true, "2606:4700::1111": true,
		"127.0.0.1": false, "::1": false, "10.1.2.3": false, "192.168.178.1": false, "169.254.169.254": false,
		"100.100.1.1": false, "198.18.0.1": false, "0.0.0.0": false, "::ffff:127.0.0.1": false, "fd00::1": false,
		"224.0.0.1": false, "255.255.255.255": false,
		"192.0.2.1": false, "198.51.100.1": false, "203.0.113.1": false,
		"192.88.99.2": false, "::ffff:192.0.2.1": false,
		"100::1": false, "2001:2::1": false, "2001:db8::1": false,
		"2002:7f00:1::1": false, "3fff::1": false, "5f00::1": false,
		"64:ff9b::7f00:1": false, "4000::1": false,
		"::ffff:1.1.1.1": true, "2001:4860:4860::8888": true,
	} {
		if got := public(netip.MustParseAddr(addr)); got != want {
			t.Errorf("%s: got %v", addr, got)
		}
	}
	_, err := publicDialer.DialContext(context.Background(), "tcp", "127.0.0.1:1")
	if err == nil || !strings.Contains(err.Error(), "non-public") {
		t.Fatalf("loopback dial: %v", err)
	}
	var opErr *net.OpError
	if !errors.As(err, &opErr) {
		t.Fatalf("unexpected error type %T", err)
	}
}

// A browser VM's connections are decided as the sandbox driving it; a driver in another
// environment is ignored.
func TestDriverDecides(t *testing.T) {
	h := newHarness(t, "")
	driver := store.Sandbox{ID: "agent1", EnvironmentID: "env", Name: "agent"}
	h.gw.Driver = func(_ context.Context, sb store.Sandbox) store.Sandbox {
		if sb.ID != "sb1" {
			t.Errorf("driver asked for %s", sb.ID)
		}
		return driver
	}
	ask := func() policy.Request {
		c, err := h.dial(t, Password([]byte("key"), "sb1"), "192.0.2.1:80")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.Write([]byte("GET / HTTP/1.1\r\nHost: unknown.example\r\n\r\n")); err != nil {
			t.Fatal(err)
		}
		_, _ = io.ReadAll(c) // until the gateway hangs up
		c.Close()
		h.policy.mu.Lock()
		defer h.policy.mu.Unlock()
		return h.policy.asked[len(h.policy.asked)-1]
	}
	if req := ask(); req.SandboxID != "agent1" || req.SandboxName != "agent" {
		t.Fatalf("decided as %+v", req)
	}
	driver = store.Sandbox{ID: "other", EnvironmentID: "env2"}
	if req := ask(); req.SandboxID != "sb1" {
		t.Fatalf("cross-environment driver used: %+v", req)
	}
	if log := h.gw.Conns.List("sb1"); len(log) != 2 {
		t.Fatalf("connections are logged for the browser VM: %+v", log)
	}
}

// A request denied for its one connection gets a 403 that says so, and no rule is involved.
func TestDeniedOnce(t *testing.T) {
	h := newHarness(t, "")
	h.policy.errs = map[string]error{"refused.example": policy.ErrDenied}
	c, err := h.dial(t, Password([]byte("key"), "sb1"), "192.0.2.1:80")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Write([]byte("GET / HTTP/1.1\r\nHost: refused.example:80\r\nUser-Agent: test\r\n\r\n")); err != nil {
		t.Fatal(err)
	}
	resp, _ := io.ReadAll(c)
	c.Close()
	if !strings.HasPrefix(string(resp), "HTTP/1.1 403 ") || !strings.Contains(string(resp), "The user denied the request to connect to refused.example:80.") {
		t.Errorf("got %q", resp)
	}
	if log := h.gw.Conns.List("sb1"); len(log) != 1 || log[0].Verdict != VerdictDenied {
		t.Fatalf("connection log: %+v", log)
	}
}

func TestLANAndHostNamesAreDecidedAndDialed(t *testing.T) {
	h := newHarness(t, "SSH-2.0-test\r\n")
	h.policy.rules["192.168.178.20"] = store.Rule{ID: "r5", Action: store.ActionAllow}
	h.policy.rules["host.studio.internal"] = store.Rule{ID: "r6", Action: store.ActionAllow}
	buf := make([]byte, 4)
	for _, tc := range []struct{ target, want string }{
		// A local network address is named by its address, so rules and approvals name it.
		{"192-168-178-20.lan.studio.internal:22", "192.168.178.20:22"},
		// This computer goes through the rules like any host, not to Studio's own services.
		{"host.studio.internal:22", "host.studio.internal:22"},
	} {
		target, want := tc.target, tc.want
		c, err := h.dial(t, Password([]byte("key"), "sb1"), target)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.ReadFull(c, buf); err != nil {
			t.Fatalf("%s: %v", target, err)
		}
		c.Close()
		if got := h.lastDial(); got != want {
			t.Fatalf("%s: dialed %q, want %q", target, got, want)
		}
	}
	log := h.gw.Conns.List("sb1")
	if len(log) != 2 || log[1].Host != "192.168.178.20" || log[0].Host != "host.studio.internal" { // newest first
		t.Fatalf("connection log: %+v", log)
	}
}

// TestClosedHostPortIsExplained answers an HTTP client whose connection to a port of this
// computer the environment didn't open with a refusal that says so, not a dropped connection.
func TestClosedHostPortIsExplained(t *testing.T) {
	h := newHarness(t, "")
	h.policy.rules["host.studio.internal"] = store.Rule{ID: "r6", Action: store.ActionAllow}
	h.gw.Dial = func(context.Context, string, string) (net.Conn, error) { return nil, HostPortError{Port: 8000} }
	c, err := h.dial(t, Password([]byte("key"), "sb1"), "host.studio.internal:8000")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := io.WriteString(c, "GET /api/ HTTP/1.1\r\nHost: host.studio.internal:8000\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		t.Fatalf("no answer: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(string(body), "Port 8000") || !strings.Contains(string(body), "Ports and LAN") {
		t.Fatalf("got %d %q", resp.StatusCode, body)
	}
}
