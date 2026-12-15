package remote

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/doctor"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// plainSealer seals by prefixing the AAD, enough to check the key goes through it.
type plainSealer struct{}

func (plainSealer) Seal(p, aad []byte) []byte { return append(append([]byte{}, aad...), p...) }
func (plainSealer) Unseal(s, aad []byte) ([]byte, error) {
	if !bytes.HasPrefix(s, aad) {
		return nil, errors.New("wrong AAD")
	}
	return s[len(aad):], nil
}

// fakeNet is the host's network as a test sets it: interfaces with addresses, each with its
// prefix length, and the sockets remote access asked for, each really a loopback socket.
type fakeNet struct {
	mu      sync.Mutex
	ifaces  map[string][]string
	asked   []string
	sockets map[string]net.Listener // by the address asked for
	dns     map[string]string       // more names the lookup resolves, each to an address
}

func (f *fakeNet) resolve(name, addr string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.dns == nil {
		f.dns = map[string]string{}
	}
	f.dns[name] = addr
}

func (f *fakeNet) set(name string, addrs ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ifaces[name] = addrs
}

func (f *fakeNet) interfaces(bindable func(netip.Addr) bool) ([]Interface, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Interface
	for name, addrs := range f.ifaces {
		var list []netip.Prefix
		for _, a := range addrs {
			list = append(list, netip.MustParsePrefix(a))
		}
		if i, ok := describe(name, list, bindable); ok {
			out = append(out, i)
		}
	}
	return out, nil
}

func (f *fakeNet) listen(addr string) (net.Listener, error) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, addr)
	f.sockets[addr] = l
	return l, nil
}

func (f *fakeNet) socket(addr string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if l, ok := f.sockets[addr]; ok {
		return l.Addr().String()
	}
	return ""
}

type testServer struct {
	*Server
	net  *fakeNet
	st   *store.Store
	port int
}

// newTestServer runs remote access on a fake network: wlan0 at 10.1.2.3 on 10.1.2.0/24, a
// Docker bridge, and a public address on eth9. Its name is testhost.lan.
func newTestServer(t *testing.T, app http.Handler, tier func(*http.Request) Tier) *testServer {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	fn := &fakeNet{ifaces: map[string][]string{"wlan0": {"10.1.2.3/24"}, "docker0": {"172.17.0.1/16"}, "eth9": {"203.0.113.5/24"}}, sockets: map[string]net.Listener{}}
	s := New(st, plainSealer{}, nil, slog.New(slog.DiscardHandler))
	s.DefaultPort = 17881
	s.Reserved = []int{17878, 17879, 17880}
	s.Interfaces = fn.interfaces
	s.listenHook = fn.listen
	s.Discover = func(context.Context) (string, []string) { return "TestHost", []string{"lan"} }
	s.Lookup = func(_ context.Context, host string) ([]netip.Addr, error) {
		if host == "testhost.lan" {
			fn.mu.Lock()
			defer fn.mu.Unlock()
			var out []netip.Addr
			for _, a := range fn.ifaces["wlan0"] {
				out = append(out, netip.MustParsePrefix(a).Addr())
			}
			return out, nil
		}
		fn.mu.Lock()
		defer fn.mu.Unlock()
		if a, ok := fn.dns[host]; ok {
			return []netip.Addr{netip.MustParseAddr(a)}, nil
		}
		return nil, nil
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := s.Run(ctx, app, tier); err != nil {
			t.Error(err)
		}
	}()
	t.Cleanup(func() {
		cancel()
		<-done
		st.Close()
	})
	for range 200 {
		s.mu.Lock()
		started := s.srv != nil
		s.mu.Unlock()
		if started {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	return &testServer{Server: s, net: fn, st: st, port: 17881}
}

func (ts *testServer) turnOn(t *testing.T) Access {
	t.Helper()
	suffix := "lan"
	v, err := ts.Update(context.Background(), Update{Settings: Settings{Networks: home}, Suffix: &suffix})
	if err != nil {
		t.Fatal(err)
	}
	if !v.On || v.URL != "https://testhost.lan:17881" {
		t.Fatalf("turned on: on %v, url %q, problems %v", v.On, v.URL, v.Problems)
	}
	return v
}

// home is wlan0's network in newTestServer.
var home = []Network{{Interface: "wlan0", Subnet: "10.1.2.0/24"}}

// client trusts the CA alone, and dials the fake network's socket on 10.1.2.3.
func (ts *testServer) client(t *testing.T) *http.Client {
	t.Helper()
	return ts.clientAt(t, "10.1.2.3")
}

// clientAt trusts the CA alone, and dials the fake network's socket on addr.
func (ts *testServer) clientAt(t *testing.T, addr string) *http.Client {
	t.Helper()
	ts.mu.Lock()
	roots := x509.NewCertPool()
	roots.AddCert(ts.ca.Cert)
	ts.mu.Unlock()
	return &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{RootCAs: roots},
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				socket := ts.net.socket(fmt.Sprintf("%s:%d", addr, ts.port))
				if socket == "" {
					return nil, errors.New("no socket")
				}
				return (&net.Dialer{}).DialContext(ctx, network, socket)
			},
		},
	}
}

const testOrigin = "https://testhost.lan:17881"

func request(t *testing.T, c *http.Client, method, path, cookie, body string) *http.Response {
	t.Helper()
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, testOrigin+path, r)
	if err != nil {
		t.Fatal(err)
	}
	if method != http.MethodGet {
		req.Header.Set("Origin", testOrigin)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func status(t *testing.T, c *http.Client, method, path, cookie string) int {
	t.Helper()
	resp := request(t, c, method, path, cookie, "")
	resp.Body.Close()
	return resp.StatusCode
}

func testApp() (http.Handler, func(*http.Request) Tier) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/whoami", func(w http.ResponseWriter, r *http.Request) {
		d, _ := DeviceFrom(r.Context())
		fmt.Fprint(w, d.Name)
	})
	mux.HandleFunc("GET /api/secret", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "hunter2") })
	mux.HandleFunc("GET /api/stream", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: hello\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "<html>") })
	tiers := map[string]Tier{"GET /api/whoami": Read, "GET /api/stream": Read, "/": Read}
	return mux, func(r *http.Request) Tier {
		_, pattern := mux.Handler(r)
		if t, ok := tiers[pattern]; ok {
			return t
		}
		return Local
	}
}

// pair pairs a phone through the HTTP endpoints, the host allowing it, and returns its cookie.
func pair(t *testing.T, ts *testServer, c *http.Client) string {
	t.Helper()
	p, err := ts.OpenPairing()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(p.URL, testOrigin+"/pair#") || !strings.Contains(p.QR, "<svg") {
		t.Fatalf("pairing: url %q, qr %d bytes", p.URL, len(p.QR))
	}
	resp := request(t, c, "POST", "/api/pair/claim", "", fmt.Sprintf(`{"code":%q,"name":"Test phone"}`, p.Code))
	var claim struct {
		Claim string   `json:"claim"`
		Words []string `json:"words"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&claim); err != nil || resp.StatusCode != 200 {
		t.Fatalf("claim: %d %v", resp.StatusCode, err)
	}
	resp.Body.Close()
	look := func() (string, []*http.Cookie) {
		resp := request(t, c, "POST", "/api/pair/status", "", fmt.Sprintf(`{"claim":%q}`, claim.Claim))
		defer resp.Body.Close()
		var s struct{ State string }
		_ = json.NewDecoder(resp.Body).Decode(&s)
		return s.State, resp.Cookies()
	}
	if state, cookies := look(); state != PairingClaimed || len(cookies) != 0 {
		t.Fatalf("before Allow: %s, cookies %v", state, cookies)
	}
	host, err := ts.Pairing(p.ID)
	if err != nil || host.Claim == nil || !slices.Equal(host.Claim.Words, claim.Words) || host.Claim.Name != "Test phone" {
		t.Fatalf("the host's view: %+v %v", host, err)
	}
	if _, err := ts.AllowPairing(context.Background(), p.ID); err != nil {
		t.Fatal(err)
	}
	state, cookies := look()
	if state != PairingAllowed || len(cookies) != 1 {
		t.Fatalf("after Allow: %s, cookies %v", state, cookies)
	}
	ck := cookies[0]
	if ck.Name != DeviceCookie || !ck.Secure || !ck.HttpOnly || ck.SameSite != http.SameSiteStrictMode || ck.Path != "/" || ck.Domain != "" {
		t.Fatalf("cookie %+v", ck)
	}
	return ck.Name + "=" + ck.Value
}

func TestServerPairAndRevoke(t *testing.T) {
	app, tier := testApp()
	ts := newTestServer(t, app, tier)
	ts.turnOn(t)
	c := ts.client(t)

	// Unpaired: the page loads, the API doesn't, and loopback's credentials count for nothing.
	if got := status(t, c, "GET", "/", ""); got != 200 {
		t.Fatalf("the page: %d", got)
	}
	for _, cookie := range []string{"", "studio_session=anything", DeviceCookie + "=nope.nope"} {
		if got := status(t, c, "GET", "/api/whoami", cookie); got != 401 {
			t.Fatalf("whoami with %q: %d, want 401", cookie, got)
		}
	}
	for _, path := range []string{"/api/auth/launch", "/api/auth/exchange", "/api/auth/quit"} {
		if got := status(t, c, "POST", path, ""); got != 404 {
			t.Fatalf("%s: %d, want 404", path, got)
		}
	}
	if got := status(t, c, "GET", "/ca.crt", ""); got != 200 {
		t.Fatalf("/ca.crt: %d", got)
	}

	cookie := pair(t, ts, c)
	resp := request(t, c, "GET", "/api/whoami", cookie, "")
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || string(body) != "Test phone" {
		t.Fatalf("whoami: %d %q", resp.StatusCode, body)
	}
	if got := status(t, c, "GET", "/api/secret", cookie); got != 403 {
		t.Fatalf("a local-only route: %d, want 403", got)
	}
	resp = request(t, c, "GET", "/api/auth/status", cookie, "")
	var st statusView
	_ = json.NewDecoder(resp.Body).Decode(&st)
	resp.Body.Close()
	if !st.Authenticated || !st.Remote || st.Tier != Steer || st.Device == nil {
		t.Fatalf("status: %+v", st)
	}

	// A stream, then a revoke from the host: the stream ends now, and so does the device.
	resp = request(t, c, "GET", "/api/stream", cookie, "")
	if resp.StatusCode != 200 {
		t.Fatalf("stream: %d", resp.StatusCode)
	}
	line, err := bufio.NewReader(resp.Body).ReadString('\n')
	if err != nil || line != "data: hello\n" {
		t.Fatalf("stream: %q %v", line, err)
	}
	ended := make(chan error, 1)
	go func() {
		_, err := io.Copy(io.Discard, resp.Body)
		ended <- err
	}()
	devices, _ := ts.Devices.List(context.Background())
	if len(devices) != 1 {
		t.Fatalf("devices: %v", devices)
	}
	if n, err := ts.Devices.Revoke(context.Background(), "on the host", devices[0].ID); err != nil || n != 1 {
		t.Fatalf("revoke: %d %v", n, err)
	}
	select {
	case <-ended:
	case <-time.After(3 * time.Second):
		t.Fatal("the stream is still open after the revoke")
	}
	resp.Body.Close()
	if got := status(t, c, "GET", "/api/whoami", cookie); got != 401 {
		t.Fatalf("after the revoke: %d, want 401", got)
	}
	log, _ := ts.st.RemoteLog(context.Background(), 10)
	var kinds []string
	for _, e := range log {
		kinds = append(kinds, e.Kind)
	}
	if !slices.Contains(kinds, LogPaired) || !slices.Contains(kinds, LogRevoked) || !slices.Contains(kinds, LogFailed) {
		t.Fatalf("log kinds: %v", kinds)
	}
}

func TestServerFailedChecksBlock(t *testing.T) {
	app, tier := testApp()
	ts := newTestServer(t, app, tier)
	ts.turnOn(t)
	c := ts.client(t)
	for i := range failedChecks + 1 {
		if got := status(t, c, "GET", "/api/whoami", DeviceCookie+"=x.y"); got != 401 && got != 429 {
			t.Fatalf("attempt %d: %d", i, got)
		}
	}
	if got := status(t, c, "GET", "/api/whoami", ""); got != 429 {
		t.Fatalf("after %d failed checks: %d, want 429", failedChecks+1, got)
	}
	if got := status(t, c, "GET", "/ca.crt", ""); got != 429 {
		t.Fatalf("blocked, /ca.crt: %d, want 429", got)
	}
}

// TestStaleCookieDoesNotBlockPairing: a revoked device's browser sends its old cookie with the
// page and each of its files. That doesn't count as failed checks, so the address can still
// pair again; and each answer clears the cookie. A stale cookie on the API still counts.
func TestStaleCookieDoesNotBlockPairing(t *testing.T) {
	app, tier := testApp()
	ts := newTestServer(t, app, tier)
	ts.turnOn(t)
	c := ts.client(t)
	cookie := pair(t, ts, c)
	ctx := context.Background()
	devices, _ := ts.Devices.List(ctx)
	if _, err := ts.Devices.Revoke(ctx, "on the host", devices[0].ID); err != nil {
		t.Fatal(err)
	}
	cleared := func(resp *http.Response) bool {
		for _, ck := range resp.Cookies() {
			if ck.Name == DeviceCookie && ck.Value == "" && ck.MaxAge < 0 && ck.Secure && ck.HttpOnly && ck.Path == "/" &&
				ck.SameSite == http.SameSiteStrictMode {
				return true
			}
		}
		return false
	}
	// index.html has about 30 modulepreloads.
	for i := range 3 * failedChecks {
		resp := request(t, c, "GET", fmt.Sprintf("/assets/m%d.js", i), cookie, "")
		resp.Body.Close()
		if resp.StatusCode != 200 || !cleared(resp) {
			t.Fatalf("asset %d with a revoked cookie: %d, cleared %v", i, resp.StatusCode, cleared(resp))
		}
	}
	for _, path := range []string{"/pair", "/ca.crt", "/api/pair/info"} {
		if got := status(t, c, "GET", path, cookie); got != 200 {
			t.Fatalf("%s after the page loaded with a revoked cookie: %d, want 200", path, got)
		}
	}
	resp := request(t, c, "GET", "/api/pair/info", cookie, "")
	resp.Body.Close()
	if !cleared(resp) {
		t.Fatalf("/api/pair/info kept the revoked cookie: %v", resp.Cookies())
	}
	// The API still counts a cookie that isn't valid.
	for range failedChecks + 1 {
		status(t, c, "GET", "/api/whoami", cookie)
	}
	if got := status(t, c, "GET", "/pair", ""); got != 429 {
		t.Fatalf("after %d API calls with a revoked cookie: %d, want 429", failedChecks+1, got)
	}
}

// TestExpiredCookieIsCleared: a device that wasn't seen for longer than deviceIdle gets its
// cookie cleared, without a failed check.
func TestExpiredCookieIsCleared(t *testing.T) {
	app, tier := testApp()
	ts := newTestServer(t, app, tier)
	ts.turnOn(t)
	c := ts.client(t)
	cookie := pair(t, ts, c)
	now := time.Now()
	ts.Devices.now = func() time.Time { return now.Add(deviceIdle + time.Hour) }
	for range failedChecks + 1 {
		resp := request(t, c, "GET", "/api/whoami", cookie, "")
		resp.Body.Close()
		if resp.StatusCode != 401 || len(resp.Cookies()) != 1 || resp.Cookies()[0].MaxAge >= 0 {
			t.Fatalf("expired cookie: %d, cookies %v", resp.StatusCode, resp.Cookies())
		}
	}
	if got := status(t, c, "GET", "/api/pair/info", ""); got != 200 {
		t.Fatalf("after an expired cookie: %d, want 200", got)
	}
}

// TestPairingSurvivesSlowAllow: the host takes 30 s to compare the words and Allow, while the
// phone asks for its claim's state every 1.5 s. The phone still gets its cookie.
func TestPairingSurvivesSlowAllow(t *testing.T) {
	app, tier := testApp()
	ts := newTestServer(t, app, tier)
	clk := &syncClock{t: time.Now()}
	ts.Devices.mu.Lock()
	ts.Devices.now = clk.now
	ts.Devices.mu.Unlock()
	ts.Pairings.now = clk.now
	ts.turnOn(t)
	c := ts.client(t)
	p, err := ts.OpenPairing()
	if err != nil {
		t.Fatal(err)
	}
	if got := status(t, c, "GET", "/api/pair/info", ""); got != 200 {
		t.Fatalf("info: %d", got)
	}
	resp := request(t, c, "POST", "/api/pair/claim", "", fmt.Sprintf(`{"code":%q,"name":"Phone"}`, p.Code))
	var claim struct{ Claim string }
	_ = json.NewDecoder(resp.Body).Decode(&claim)
	resp.Body.Close()
	if resp.StatusCode != 200 || claim.Claim == "" {
		t.Fatalf("claim: %d", resp.StatusCode)
	}
	look := func() (int, []*http.Cookie) {
		resp := request(t, c, "POST", "/api/pair/status", "", fmt.Sprintf(`{"claim":%q}`, claim.Claim))
		resp.Body.Close()
		return resp.StatusCode, resp.Cookies()
	}
	for i := range 20 {
		clk.add(1500 * time.Millisecond)
		if code, cookies := look(); code != 200 || len(cookies) != 0 {
			t.Fatalf("poll %d before Allow: %d, cookies %v", i, code, cookies)
		}
	}
	if _, err := ts.AllowPairing(context.Background(), p.ID); err != nil {
		t.Fatal(err)
	}
	clk.add(1500 * time.Millisecond)
	code, cookies := look()
	if code != 200 || len(cookies) != 1 || cookies[0].Name != DeviceCookie {
		t.Fatalf("after Allow 30 s on: %d, cookies %v", code, cookies)
	}
	if got := status(t, c, "GET", "/api/whoami", cookies[0].Name+"="+cookies[0].Value); got != 200 {
		t.Fatalf("the new cookie: %d", got)
	}
}

// TestPairLimitDoesNotCountRefused: a client that keeps asking at twice the limit gets
// through again once its counted requests leave the minute, rather than staying shut out.
func TestPairLimitDoesNotCountRefused(t *testing.T) {
	app, tier := testApp()
	ts := newTestServer(t, app, tier)
	clk := &syncClock{t: time.Now()}
	ts.Devices.mu.Lock()
	ts.Devices.now = clk.now
	ts.Devices.mu.Unlock()
	ts.turnOn(t)
	c := ts.client(t)
	var codes []int
	for range 3 * 60 / 3 { // every 3 s for 3 minutes
		codes = append(codes, status(t, c, "GET", "/api/pair/info", ""))
		clk.add(3 * time.Second)
	}
	ok := 0
	for _, code := range codes[20:] { // after the first minute
		if code == 200 {
			ok++
		}
	}
	if ok != 2*pairRequests || codes[pairRequests] != 429 {
		t.Fatalf("codes %v: %d answered after the first minute, want %d", codes, ok, 2*pairRequests)
	}
}

func TestServerPairLimit(t *testing.T) {
	app, tier := testApp()
	ts := newTestServer(t, app, tier)
	ts.turnOn(t)
	c := ts.client(t)
	last := 0
	for range pairRequests + 1 {
		last = status(t, c, "GET", "/api/pair/info", "")
	}
	if last != 429 {
		t.Fatalf("request %d to /api/pair: %d, want 429", pairRequests+1, last)
	}
}

// TestServerAddressChange: a new address rebinds the listener and issues a new certificate
// for it; a public address is never bound, nor 0.0.0.0.
func TestServerAddressChange(t *testing.T) {
	app, tier := testApp()
	ts := newTestServer(t, app, tier)
	ts.turnOn(t)
	ts.mu.Lock()
	first := ts.leaf
	ts.mu.Unlock()
	if !slices.ContainsFunc(first.Leaf.IPAddresses, func(ip net.IP) bool { return ip.Equal(net.ParseIP("10.1.2.3")) }) {
		t.Fatalf("leaf IPs %v, want 10.1.2.3", first.Leaf.IPAddresses)
	}
	if want := []string{"testhost.lan", "testhost.local"}; !slices.Equal(first.Leaf.DNSNames, want) {
		t.Fatalf("leaf names %v, want %v", first.Leaf.DNSNames, want)
	}

	// DHCP hands out another address on the same network, and a public one besides.
	ts.net.set("wlan0", "10.1.2.4/24", "198.51.100.7/24")
	ts.apply(context.Background())
	ts.mu.Lock()
	second, hosts := ts.leaf, slices.Clone(ts.names)
	ts.mu.Unlock()
	if second == first || !slices.ContainsFunc(second.Leaf.IPAddresses, func(ip net.IP) bool { return ip.Equal(net.ParseIP("10.1.2.4")) }) ||
		len(second.Leaf.IPAddresses) != 1 {
		t.Fatalf("after the address change: leaf IPs %v", second.Leaf.IPAddresses)
	}
	if slices.Contains(hosts, "10.1.2.3") || !slices.Contains(hosts, "10.1.2.4") {
		t.Fatalf("names %v", hosts)
	}
	ts.net.mu.Lock()
	asked := slices.Clone(ts.net.asked)
	ts.net.mu.Unlock()
	if !slices.Equal(asked, []string{"10.1.2.3:17881", "10.1.2.4:17881"}) {
		t.Fatalf("sockets asked for: %v", asked)
	}
	ts.mu.Lock()
	_, old := ts.listeners["10.1.2.3:17881"]
	ts.mu.Unlock()
	if old {
		t.Fatal("still listening on the old address")
	}

	// Nothing to bind: no listener, no fallback.
	ts.net.set("wlan0", "198.51.100.7/24")
	ts.apply(context.Background())
	if v, _ := ts.View(context.Background()); v.On || len(v.Listening) != 0 {
		t.Fatalf("with a public address only: on %v, listening %v", v.On, v.Listening)
	}

	// listen itself refuses what isn't private, before any socket.
	for _, addr := range []string{"0.0.0.0:17881", "198.51.100.7:17881", "127.0.0.1:17881", "10.1.2.3:17878"} {
		if _, err := ts.listen(addr); err == nil {
			t.Errorf("listen(%s) succeeded", addr)
		}
	}
	ts.net.mu.Lock()
	defer ts.net.mu.Unlock()
	if len(ts.net.asked) != 2 {
		t.Fatalf("sockets asked for: %v", ts.net.asked)
	}
}

func TestServerSettings(t *testing.T) {
	app, tier := testApp()
	ts := newTestServer(t, app, tier)
	ctx := context.Background()
	v, err := ts.View(ctx)
	if err != nil || v.On || v.CA != nil || v.SuggestedSuffix != "lan" || v.Hostname != "testhost" {
		t.Fatalf("off: %+v %v", v, err)
	}
	if v.Interfaces[0].Name != "wlan0" && v.Interfaces[0].Name != "eth9" {
		t.Fatalf("real networks first: %v", v.Interfaces)
	}
	bad := []Settings{
		{Networks: []Network{{Interface: "eth9", Subnet: "203.0.113.0/24"}}},            // public address only
		{Networks: []Network{{Interface: "nope", Subnet: "10.1.2.0/24"}}},               // no such interface
		{Networks: []Network{{Interface: "wlan0", Subnet: "10.5.0.0/24"}}},              // not on that network
		{Networks: []Network{{Interface: "docker0", Subnet: "10.1.2.0/24"}}},            // another interface's network
		{Networks: []Network{{Interface: "wlan0"}}},                                     // no subnet
		{Networks: []Network{{Interface: "wlan0", Subnet: "fd00::/64"}}},                // not IPv4
		{Networks: []Network{{Interface: "wlan0", Subnet: "10.1.2.0/24"}}, Port: 17878}, // Studio's own port
		{Networks: []Network{{Interface: "wlan0", Subnet: "10.1.2.0/24"}}, Port: 70000},
	}
	for _, set := range bad {
		if _, err := ts.Update(ctx, Update{Settings: set}); !errors.Is(err, ErrInvalid) {
			t.Errorf("Update(%+v): %v, want ErrInvalid", set, err)
		}
	}
	if _, err := ts.OpenPairing(); !errors.Is(err, ErrOff) {
		t.Fatalf("pairing while off: %v, want ErrOff", err)
	}
	v = ts.turnOn(t)
	if v.CA == nil || !slices.Contains(v.CA.Suffixes, "lan") || len(v.CA.Words) != 6 || v.CAQR == "" {
		t.Fatalf("CA: %+v", v.CA)
	}
	// A name outside the CA's suffixes is refused; one inside goes first.
	if _, err := ts.Update(ctx, Update{Settings: Settings{Networks: home, Name: "studio.example.com"}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a name the CA can't sign: %v", err)
	}
	v, err = ts.Update(ctx, Update{Settings: Settings{Networks: home, Name: "studio.home.arpa"}})
	if err != nil || v.URL != "https://studio.home.arpa:17881" || v.Names[1] != "testhost.lan" {
		t.Fatalf("with a name: %v, %+v", err, v)
	}
	// The settings survive a restart: a new server on the same store reads them and the CA.
	again := New(ts.st, plainSealer{}, nil, slog.New(slog.DiscardHandler))
	if err := again.load(ctx); err != nil {
		t.Fatal(err)
	}
	if again.settings.Name != "studio.home.arpa" || again.ca == nil || again.ca.Fingerprint() != v.CA.Fingerprint {
		t.Fatalf("after a restart: %+v", again.settings)
	}
	// Revoke all turns it off.
	v, err = ts.RevokeAll(ctx, "on the host")
	if err != nil || v.On || len(v.Settings.Networks) != 0 {
		t.Fatalf("revoke all: %v, %+v", err, v)
	}
}

// openStream opens an event stream through c and returns a channel that gets a value when it
// ends.
func openStream(t *testing.T, c *http.Client, cookie string) <-chan struct{} {
	t.Helper()
	resp := request(t, c, "GET", "/api/stream", cookie, "")
	if resp.StatusCode != 200 {
		t.Fatalf("stream: %d", resp.StatusCode)
	}
	if line, err := bufio.NewReader(resp.Body).ReadString('\n'); err != nil || line != "data: hello\n" {
		t.Fatalf("stream: %q %v", line, err)
	}
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
	}()
	return ended
}

func waitEnded(t *testing.T, ended <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ended:
	case <-time.After(3 * time.Second):
		t.Fatalf("the stream is still open %s", what)
	}
}

// TestListenerStaysOffOnANewNetwork: Wi-Fi ticked at home doesn't make Studio listen on a
// café's. The interface's new network shows unticked, what came in at home ends, and a tick of
// the new network is what makes Studio listen there.
func TestListenerStaysOffOnANewNetwork(t *testing.T) {
	app, tier := testApp()
	ts := newTestServer(t, app, tier)
	ctx := context.Background()
	ts.turnOn(t)
	c := ts.client(t)
	cookie := pair(t, ts, c)
	ended := openStream(t, c, cookie)

	// The laptop joins the café's Wi-Fi on the same interface.
	ts.net.set("wlan0", "10.9.0.5/24")
	ts.apply(ctx)
	waitEnded(t, ended, "after the computer left the ticked network")
	v, err := ts.View(ctx)
	if err != nil || v.On || len(v.Listening) != 0 {
		t.Fatalf("on a new network: on %v, listening %v, %v", v.On, v.Listening, err)
	}
	if !slices.Equal(v.Settings.Networks, home) {
		t.Fatalf("the home network stays ticked: %v", v.Settings.Networks)
	}
	at := slices.IndexFunc(v.Interfaces, func(i Interface) bool { return i.Name == "wlan0" })
	if at < 0 || !reflect.DeepEqual(v.Interfaces[at].Networks, []InterfaceNetwork{{Subnet: "10.9.0.0/24", Addrs: []string{"10.9.0.5"}, Bindable: true}}) {
		t.Fatalf("wlan0 on the new network: %+v", v.Interfaces)
	}
	ts.net.mu.Lock()
	asked := slices.Clone(ts.net.asked)
	ts.net.mu.Unlock()
	if slices.Contains(asked, "10.9.0.5:17881") {
		t.Fatalf("asked for a socket on the new network: %v", asked)
	}

	// Ticking the new network listens there, and keeps home ticked though it's absent.
	both := append(slices.Clone(home), Network{Interface: "wlan0", Subnet: "10.9.0.0/24"})
	if v, err = ts.Update(ctx, Update{Settings: Settings{Networks: both}}); err != nil || !slices.Equal(v.Listening, []string{"10.9.0.5:17881"}) {
		t.Fatalf("ticked the new network: %v, listening %v", err, v.Listening)
	}
	// An absent network that wasn't ticked before can't be ticked.
	if _, err := ts.Update(ctx, Update{Settings: Settings{Networks: append(slices.Clone(both), Network{Interface: "wlan0", Subnet: "10.5.0.0/24"})}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ticked a network it isn't on: %v", err)
	}

	// Unticking it ends what came in there too.
	away := ts.clientAt(t, "10.9.0.5")
	ended = openStream(t, away, cookie)
	if _, err := ts.Update(ctx, Update{Settings: Settings{Networks: home}}); err != nil {
		t.Fatal(err)
	}
	waitEnded(t, ended, "after its network was unticked")

	// Back home, it listens again.
	ts.net.set("wlan0", "10.1.2.3/24")
	ts.apply(ctx)
	if v, _ := ts.View(ctx); !slices.Equal(v.Listening, []string{"10.1.2.3:17881"}) {
		t.Fatalf("back home: listening %v", v.Listening)
	}
}

// TestTickWithoutSubnetIsUnticked: settings that tick an interface without its network, which
// no build writes, leave remote access off rather than listening on whatever network it's on.
func TestTickWithoutSubnetIsUnticked(t *testing.T) {
	app, tier := testApp()
	ts := newTestServer(t, app, tier)
	ctx := context.Background()
	ts.turnOn(t)
	for _, raw := range []string{`{"interfaces":["wlan0"]}`, `{"networks":[{"interface":"wlan0"}]}`, `{"networks":[{"interface":"wlan0","subnet":"wlan"}]}`} {
		if err := ts.st.SetSetting(ctx, settingsKey, []byte(raw)); err != nil {
			t.Fatal(err)
		}
		if err := ts.load(ctx); err != nil {
			t.Fatal(err)
		}
		ts.apply(ctx)
		v, err := ts.View(ctx)
		if err != nil || v.On || len(v.Listening) != 0 || len(v.Settings.Networks) != 0 {
			t.Fatalf("%s: on %v, listening %v, networks %v, %v", raw, v.On, v.Listening, v.Settings.Networks, err)
		}
	}
}

// TestViewWithoutDomains: on a network that hands out no DNS domain, as always on Windows, and
// on a host with no network, Settings gets empty lists, not null.
func TestViewWithoutDomains(t *testing.T) {
	app, tier := testApp()
	ts := newTestServer(t, app, tier)
	ts.Discover = func(context.Context) (string, []string) { return "TestHost", nil }
	ts.Interfaces = func(func(netip.Addr) bool) ([]Interface, error) { return nil, nil }
	v, err := ts.View(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(v)
	for _, want := range []string{`"domains":[]`, `"interfaces":[]`, `"names":[]`, `"suggestedSuffix":""`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("view %s: no %s", b, want)
		}
	}
	if got := cleanDomains([]string{"~.", "local", ""}); got == nil || len(got) != 0 {
		t.Errorf("cleanDomains: %#v, want an empty list", got)
	}
}

// TestRunCanceledWhileLoading: Run returns nil when Studio stops while it still loads its
// settings, as it does once it runs.
func TestRunCanceledWhileLoading(t *testing.T) {
	st, err := store.Open(context.Background(), ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	s := New(st, plainSealer{}, nil, slog.New(slog.DiscardHandler))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	app, tier := testApp()
	if err := s.Run(ctx, app, tier); err != nil {
		t.Fatalf("Run after its context ended: %v, want nil", err)
	}
}

// reresolve makes the next apply look the names up again, as resolveEvery does.
func (ts *testServer) reresolve(t *testing.T) {
	t.Helper()
	ts.mu.Lock()
	ts.resolvedOn = ""
	ts.mu.Unlock()
	ts.apply(context.Background())
}

func (ts *testServer) listenerNames() []string {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return slices.Clone(ts.names)
}

// TestRouterNameOutlivesItsSearchDomain: a DHCP lease without a search domain hides the
// router's name from discover, but the router still resolves it and paired devices open it:
// the listener keeps it, across a restart too, until it stops resolving to the listener.
func TestRouterNameOutlivesItsSearchDomain(t *testing.T) {
	app, tier := testApp()
	ts := newTestServer(t, app, tier)
	ctx := context.Background()
	ts.turnOn(t)

	ts.Discover = func(context.Context) (string, []string) { return "TestHost", nil }
	ts.reresolve(t)
	if names := ts.listenerNames(); len(names) == 0 || names[0] != "testhost.lan" {
		t.Fatalf("without a search domain: names %v", names)
	}
	if v, _ := ts.View(ctx); v.URL != "https://testhost.lan:17881" {
		t.Fatalf("URL %q", v.URL)
	}
	ts.mu.Lock()
	leaf := ts.leaf.Leaf.DNSNames
	ts.mu.Unlock()
	if !slices.Contains(leaf, "testhost.lan") || !slices.Contains(ts.Hosts(), "testhost.lan:17881") {
		t.Fatalf("leaf %v, hosts %v", leaf, ts.Hosts())
	}
	// A restart remembers it.
	again := New(ts.st, plainSealer{}, nil, slog.New(slog.DiscardHandler))
	if err := again.load(ctx); err != nil || !slices.Equal(again.knownNames, []string{"testhost.lan"}) {
		t.Fatalf("after a restart: %v, %v", again.knownNames, err)
	}

	// It stops resolving: no longer served, still remembered, as the router may answer again.
	lookup := ts.Lookup
	var amu sync.Mutex
	answer := map[string][]netip.Addr{"testhost.lan": nil}
	setAnswer := func(name string, addrs ...string) {
		amu.Lock()
		defer amu.Unlock()
		answer[name] = nil
		for _, a := range addrs {
			answer[name] = append(answer[name], netip.MustParseAddr(a))
		}
	}
	ts.Lookup = func(ctx context.Context, host string) ([]netip.Addr, error) {
		amu.Lock()
		a, ok := answer[host]
		amu.Unlock()
		if ok {
			return a, nil
		}
		return lookup(ctx, host)
	}
	ts.reresolve(t)
	if names := ts.listenerNames(); slices.Contains(names, "testhost.lan") || names[0] != "testhost.local" {
		t.Fatalf("unresolved: names %v", names)
	}
	ts.mu.Lock()
	known := slices.Clone(ts.knownNames)
	ts.mu.Unlock()
	if !slices.Equal(known, []string{"testhost.lan"}) {
		t.Fatalf("known %v", known)
	}
	knownNow := func() []string {
		ts.mu.Lock()
		defer ts.mu.Unlock()
		return slices.Clone(ts.knownNames)
	}
	// It leads to this computer's Docker bridge: still this computer, kept.
	setAnswer("testhost.lan", "172.17.0.1")
	for range forgetAfter + 1 {
		ts.reresolve(t)
	}
	if !slices.Equal(knownNow(), []string{"testhost.lan"}) {
		t.Fatalf("on another of this computer's networks: known %v", knownNow())
	}
	// It leads to another computer: kept through one stale answer, and an unanswered lookup
	// between starts the count over.
	setAnswer("testhost.lan", "10.1.2.99")
	for range forgetAfter - 1 {
		ts.reresolve(t)
	}
	setAnswer("testhost.lan")
	ts.reresolve(t)
	setAnswer("testhost.lan", "10.1.2.99")
	for range forgetAfter - 1 {
		ts.reresolve(t)
	}
	if !slices.Equal(knownNow(), []string{"testhost.lan"}) || slices.Contains(ts.listenerNames(), "testhost.lan") {
		t.Fatalf("elsewhere, not long enough: known %v, names %v", knownNow(), ts.listenerNames())
	}
	// forgetAfter answers in a row: forgotten.
	ts.reresolve(t)
	if len(knownNow()) != 0 {
		t.Fatalf("elsewhere: known %v", knownNow())
	}
}

// A slow DNS server holds up the listener's names by lookupWithin at most, not per name.
func TestSlowLookupsAreBounded(t *testing.T) {
	app, tier := testApp()
	ts := newTestServer(t, app, tier)
	ts.turnOn(t)
	ts.mu.Lock()
	ts.knownNames = []string{"a.lan", "b.lan", "c.lan", "d.lan"}
	ts.mu.Unlock()
	ts.Lookup = func(ctx context.Context, _ string) ([]netip.Addr, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	start := time.Now()
	ts.reresolve(t)
	if took := time.Since(start); took > lookupWithin+time.Second {
		t.Fatalf("a round of lookups took %v", took)
	}
	// Meanwhile applyMu is free: an apply doesn't hold it across its lookups.
	ts.mu.Lock()
	ts.resolvedOn = ""
	ts.mu.Unlock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		ts.apply(context.Background())
	}()
	time.Sleep(200 * time.Millisecond)
	t0 := time.Now()
	ts.applyMu.Lock()
	waited := time.Since(t0)
	ts.applyMu.Unlock()
	if waited > time.Second {
		t.Fatalf("applyMu waited %v on the lookups", waited)
	}
	<-done
}

// A name asked twice, as a kept router's name the network hands out again is, keeps its
// answer: one that came in before the second ask isn't wiped. Each round races its lookups, so
// many rounds catch a wipe.
func TestLookupManyKeepsARepeatedNamesAnswer(t *testing.T) {
	here := netip.MustParseAddr("10.1.2.3")
	s := &Server{Lookup: func(context.Context, string) ([]netip.Addr, error) { return []netip.Addr{here}, nil }}
	for i := range 2000 {
		got := s.lookupMany(context.Background(), []string{"testhost.lan", "a.lan", "b.lan", "testhost.local", "testhost.lan"})
		if !slices.Equal(got["testhost.lan"], []netip.Addr{here}) {
			t.Fatalf("round %d: testhost.lan answered %v", i, got["testhost.lan"])
		}
	}
}

// TestLocalNameElsewhereIsNotPreferred: <hostname>.local that resolves here to a Docker
// bridge's address only, as Avahi may announce it, comes after the addresses, so devices aren't
// sent there; the doctor says where the name leads.
func TestLocalNameElsewhereIsNotPreferred(t *testing.T) {
	app, tier := testApp()
	ts := newTestServer(t, app, tier)
	ctx := context.Background()
	ts.Discover = func(context.Context) (string, []string) { return "TestHost", nil }
	ts.Lookup = func(_ context.Context, host string) ([]netip.Addr, error) {
		if host == "testhost.local" {
			return []netip.Addr{netip.MustParseAddr("192.168.128.3")}, nil
		}
		return nil, nil
	}
	suffix := "lan"
	if _, err := ts.Update(ctx, Update{Settings: Settings{Networks: home}, Suffix: &suffix}); err != nil {
		t.Fatal(err)
	}
	names := ts.listenerNames()
	if want := []string{"10.1.2.3", "testhost.local"}; !slices.Equal(names, want) {
		t.Fatalf("names %v, want %v", names, want)
	}
	check := checkOf(ts.Checks(ctx), "remote-name")
	if check.Status != doctor.Warn || !strings.Contains(check.Message, "Devices use the address 10.1.2.3") {
		t.Fatalf("name check: %+v", check)
	}

	// Resolving to this computer, it is the name again, and the doctor says to which address.
	ts.Lookup = func(_ context.Context, host string) ([]netip.Addr, error) {
		if host == "testhost.local" {
			return []netip.Addr{netip.MustParseAddr("10.1.2.3"), netip.MustParseAddr("fd00::3"), netip.MustParseAddr("fe80::3")}, nil
		}
		return nil, nil
	}
	ts.reresolve(t)
	if names := ts.listenerNames(); names[0] != "testhost.local" {
		t.Fatalf("names %v", names)
	}
	check = checkOf(ts.Checks(ctx), "remote-name")
	if check.Status != doctor.OK || !strings.Contains(check.Message, "testhost.local resolves to 10.1.2.3, this computer.") ||
		!strings.Contains(check.Message, "also resolves to IPv6 addresses (fd00::3), which remote access doesn't listen on") || strings.Contains(check.Message, "fe80") {
		t.Fatalf("name check: %+v", check)
	}
	// A link-local IPv6 address only, as Avahi announces for every interface: no note.
	ts.Lookup = func(_ context.Context, host string) ([]netip.Addr, error) {
		if host == "testhost.local" {
			return []netip.Addr{netip.MustParseAddr("10.1.2.3"), netip.MustParseAddr("fe80::3")}, nil
		}
		return nil, nil
	}
	if check := checkOf(ts.Checks(ctx), "remote-name"); strings.Contains(check.Message, "IPv6") {
		t.Fatalf("name check: %+v", check)
	}
	// Resolving elsewhere while it is the name the owner chose: the doctor names both sides.
	if _, err := ts.Update(ctx, Update{Settings: Settings{Networks: home, Name: "studio.lan"}}); err != nil {
		t.Fatal(err)
	}
	ts.Lookup = func(_ context.Context, host string) ([]netip.Addr, error) {
		if host == "studio.lan" {
			return []netip.Addr{netip.MustParseAddr("192.168.128.3")}, nil
		}
		return nil, nil
	}
	check = checkOf(ts.Checks(ctx), "remote-name")
	if check.Status != doctor.Warn || !strings.Contains(check.Message, "studio.lan resolves to 192.168.128.3, which remote access doesn't listen on (it listens on 10.1.2.3)") {
		t.Fatalf("name check: %+v", check)
	}
}

// TestDoctorNamesTheUntickedNetwork: on but listening nowhere, as on a laptop that joined
// another Wi-Fi, the doctor and the view name the network it is on now.
func TestDoctorNamesTheUntickedNetwork(t *testing.T) {
	app, tier := testApp()
	ts := newTestServer(t, app, tier)
	ctx := context.Background()
	ts.turnOn(t)
	if list := ts.Unticked(); len(list) != 0 {
		t.Fatalf("listening: unticked %v", list)
	}
	ts.net.set("wlan0", "10.9.0.5/24")
	ts.apply(ctx)
	check := checkOf(ts.Checks(ctx), "remote-addresses")
	if check.Status != doctor.Warn ||
		check.Message != "Remote access is on but listens on no network now: this computer is on 10.9.0.0/24 (wlan0), which isn't ticked." ||
		!strings.Contains(check.Fix, "Tick it in Settings → Remote access") {
		t.Fatalf("addresses check: %+v", check)
	}
	list := ts.Unticked()
	if len(list) != 1 || list[0].Subnet != "10.9.0.0/24" || list[0].Interface != "wlan0" {
		t.Fatalf("unticked %+v", list)
	}
	// While an apply is under way, as the listener rebinds, Home hears nothing yet.
	ts.mu.Lock()
	ts.applying++
	ts.mu.Unlock()
	if list := ts.Unticked(); list != nil {
		t.Fatalf("mid-apply: unticked %+v", list)
	}
	ts.mu.Lock()
	ts.applying--
	ts.mu.Unlock()
	// Off the network altogether: nothing to tick.
	ts.net.set("wlan0")
	ts.apply(ctx)
	if check := checkOf(ts.Checks(ctx), "remote-addresses"); !strings.Contains(check.Message, "isn't on a ticked one (wlan0 10.1.2.0/24)") {
		t.Fatalf("addresses check: %+v", check)
	}
}

func checkOf(list []doctor.Check, id string) doctor.Check {
	for _, c := range list {
		if c.ID == id {
			return c
		}
	}
	return doctor.Check{}
}
