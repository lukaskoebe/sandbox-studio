package tui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/api"
	"github.com/lukaskoebe/sandbox-studio/internal/remote"
	"github.com/lukaskoebe/sandbox-studio/internal/remoteclient"
	"github.com/lukaskoebe/sandbox-studio/internal/runtime"
)

// Remote access from a terminal, end to end (docs/design/remote-access.md, stage 3): a test
// Studio's remote listener on loopback, which a terminal pairs with as `studio pair` does, and
// then reaches as the paired device, as `studio -connect` does. Nothing here touches the OS
// keychain or a real network.

// testSealer seals by prefixing the AAD, as internal/remote's tests do.
type testSealer struct{}

func (testSealer) Seal(p, aad []byte) []byte { return append(append([]byte{}, aad...), p...) }
func (testSealer) Unseal(s, aad []byte) ([]byte, error) {
	if !bytes.HasPrefix(s, aad) {
		return nil, errors.New("wrong AAD")
	}
	return s[len(aad):], nil
}

// memKeychain stands in for the OS keychain.
type memKeychain struct {
	mu    sync.Mutex
	items map[string][]byte
}

func (k *memKeychain) Get(account string) ([]byte, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	v, ok := k.items[account]
	if !ok {
		return nil, remoteclient.ErrNoItem
	}
	return v, nil
}

func (k *memKeychain) Set(account string, value []byte) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.items[account] = value
	return nil
}

func (k *memKeychain) Delete(account string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	delete(k.items, account)
	return nil
}

// waitFor waits until Pair has written text to the terminal (syncBuffer is terminal_test.go's).
func (b *syncBuffer) waitFor(t *testing.T, text string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(b.String(), text) {
		if time.Now().After(deadline) {
			t.Fatalf("the terminal never showed %q; it shows:\n%s", text, b.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// remoteStudio is a test Studio with remote access on: its listener is on 127.0.0.1, standing
// in for wlan0, under the name studio-host.fritz.box.
type remoteStudio struct {
	*testStudio
	Remote *remote.Server
	Origin string                // https://studio-host.fritz.box:<port>
	Dial   remoteclient.DialFunc // to the listener's loopback socket, whatever the name
}

func startRemoteStudio(t *testing.T) *remoteStudio {
	t.Helper()
	ts, s, auth := newTestStudio(t)
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	loop := netip.MustParseAddr("127.0.0.1")
	rs := remote.New(ts.Store, testSealer{}, ts.Bus, ts.Log)
	rs.DefaultPort = port
	rs.CanBind = func(a netip.Addr) bool { return a == loop }
	rs.Interfaces = func(func(netip.Addr) bool) ([]remote.Interface, error) {
		a := loop.String()
		return []remote.Interface{{Name: "wlan0", Label: "Wi-Fi", Real: true, Addrs: []string{a}, Bindable: []string{a},
			Networks: []remote.InterfaceNetwork{{Subnet: "127.0.0.0/8", Addrs: []string{a}, Bindable: true}}}}, nil
	}
	rs.Discover = func(context.Context) (string, []string) { return "studio-host", []string{"fritz.box"} }
	rs.Lookup = func(_ context.Context, host string) ([]netip.Addr, error) {
		if host == "studio-host.fritz.box" {
			return []netip.Addr{loop}, nil
		}
		return nil, nil
	}
	s.Remote = rs
	mux := http.NewServeMux()
	doc := s.Register(mux).OpenAPI()
	local := httptest.NewServer(api.Guard(auth.Middleware(mux)))
	t.Cleanup(local.Close)
	ts.Addr = strings.TrimPrefix(local.URL, "http://")

	ctx, cancel := context.WithCancel(context.Background())
	suffix := "fritz.box"
	if _, err := rs.Update(ctx, remote.Update{Settings: remote.Settings{Networks: []remote.Network{{Interface: "wlan0", Subnet: "127.0.0.0/8"}}}, Suffix: &suffix}); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := rs.Run(ctx, mux, api.RouteTiers(mux, doc)); err != nil {
			t.Error(err)
		}
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	socket := net.JoinHostPort(loop.String(), strconv.Itoa(port))
	for deadline := time.Now().Add(5 * time.Second); ; {
		if c, err := net.DialTimeout("tcp", socket, 100*time.Millisecond); err == nil {
			c.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the remote listener doesn't listen on %s", socket)
		}
		time.Sleep(10 * time.Millisecond)
	}
	want := fmt.Sprintf("https://studio-host.fritz.box:%d", port)
	if got := rs.URL(); got != want {
		t.Fatalf("remote access's address is %q, want %q", got, want)
	}
	return &remoteStudio{testStudio: ts, Remote: rs, Origin: want,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, socket)
		}}
}

// pairTerminal pairs as `studio pair` does, answering its questions as the owner would, and
// allowing the claim on the host.
func pairTerminal(t *testing.T, rs *remoteStudio, name string) remoteclient.Paired {
	t.Helper()
	ctx := context.Background()
	in, answer := io.Pipe()
	t.Cleanup(func() { answer.Close() })
	out := &syncBuffer{}
	type result struct {
		p   remoteclient.Paired
		err error
	}
	paired := make(chan result, 1)
	go func() {
		p, err := remoteclient.Pair(ctx, remoteclient.PairOptions{Origin: rs.Origin, Name: name, UserAgent: remoteclient.UserAgent("test"),
			In: in, Out: out, Dial: rs.Dial, Poll: 20 * time.Millisecond})
		paired <- result{p, err}
	}()

	// The terminal shows the CA's words, which Settings shows on the host.
	access, err := rs.Remote.View(ctx)
	if err != nil || access.CA == nil {
		t.Fatalf("remote access has no CA: %v", err)
	}
	out.waitFor(t, "Are they the same? [y/N]")
	if words := strings.Join(access.CA.Words, " "); !strings.Contains(out.String(), words) {
		t.Fatalf("the terminal doesn't show the CA's words %q:\n%s", words, out.String())
	}
	_, _ = io.WriteString(answer, "y\n")

	// The host opens a pairing; a wrong code is asked again, and the right one in lower case
	// claims it.
	out.waitFor(t, "Code: ")
	p, err := rs.Remote.OpenPairing()
	if err != nil {
		t.Fatal(err)
	}
	wrong := "0000-0000"
	if p.Code == wrong {
		wrong = "1111-1111"
	}
	_, _ = io.WriteString(answer, wrong+"\n")
	out.waitFor(t, "That code is wrong")
	_, _ = io.WriteString(answer, strings.ToLower(p.Code)+"\n")

	var claim *remote.Claim
	for deadline := time.Now().Add(10 * time.Second); claim == nil; {
		v, err := rs.Remote.Pairing(p.ID)
		if err != nil {
			t.Fatal(err)
		}
		if v.State == remote.PairingClaimed {
			claim = v.Claim
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the pairing is %s, not claimed; the terminal shows:\n%s", v.State, out.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if claim.Name != name || !strings.HasPrefix(claim.UserAgent, "SandboxStudio-Terminal/test (") {
		t.Errorf("the host sees the claim as %q with %q", claim.Name, claim.UserAgent)
	}
	out.waitFor(t, strings.Join(claim.Words, " ")) // the match words, on both
	if _, err := rs.Remote.AllowPairing(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-paired:
		if r.err != nil {
			t.Fatalf("pairing failed: %v\n%s", r.err, out.String())
		}
		if r.p.Cookie == "" || r.p.CA == nil || r.p.Origin != rs.Origin || r.p.Name != name {
			t.Fatalf("paired as %+v", r.p)
		}
		return r.p
	case <-time.After(10 * time.Second):
		t.Fatalf("pairing doesn't end after the host's Allow; the terminal shows:\n%s", out.String())
	}
	return remoteclient.Paired{}
}

// TestRemoteTerminal pairs a terminal and uses the remote Studio as the paired device: it reads
// and steers, is told where to do what needs a passkey or the host, and is told to pair again
// once the host revokes it.
func TestRemoteTerminal(t *testing.T) {
	rs := startRemoteStudio(t)
	sb := rs.addSandbox(t, "api", runtime.StatusRunning)
	ctx := context.Background()
	p := pairTerminal(t, rs, "Sam's laptop")

	pairings := &remoteclient.Store{Keychain: &memKeychain{items: map[string][]byte{}}, Index: filepath.Join(t.TempDir(), "remotes.json")}
	if err := pairings.Save(p, time.Now()); err != nil {
		t.Fatal(err)
	}
	origin, err := pairings.Resolve("studio-host") // -connect's short form
	if err != nil || origin != rs.Origin {
		t.Fatalf("studio-host resolves to %q (%v), want %q", origin, err, rs.Origin)
	}
	saved, err := pairings.Load(origin)
	if err != nil {
		t.Fatal(err)
	}
	transport, err := remoteclient.Transport(origin, saved.CA, rs.Dial)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var rotated []string
	connect := func(cookie string) (*Client, error) {
		return ConnectRemote(ctx, Remote{URL: origin, Cookie: cookie, Transport: transport, UserAgent: remoteclient.UserAgent("test"),
			Rotated: func(v string) {
				mu.Lock()
				rotated = append(rotated, v)
				mu.Unlock()
				if err := pairings.SetCookie(origin, v); err != nil {
					t.Error(err)
				}
			}})
	}
	c, err := connect(saved.Cookie)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(ctx)
	if !c.Remote() || c.URL() != origin {
		t.Fatalf("client of %q, remote %v", c.URL(), c.Remote())
	}

	// Reads, and the event stream, over TLS that trusts the pinned CA alone.
	list, err := c.Sandboxes(ctx, rs.Env.ID)
	if err != nil || len(list) != 1 || list[0].Name != "api" {
		t.Fatalf("sandboxes: %+v, %v", list, err)
	}
	streamCtx, stopStream := context.WithCancel(ctx)
	defer stopStream()
	if _, err := c.Subscribe(streamCtx); err != nil {
		t.Fatalf("the event stream: %v", err)
	}
	// Steering: stopping a computer.
	if v, err := c.Lifecycle(ctx, rs.Env.ID, sb.ID, "stop"); err != nil || v.Status != runtime.StatusStopped {
		t.Fatalf("stop: %+v, %v", v, err)
	}
	// A terminal's WebSocket gets past the listener's guards, which want the origin: Studio
	// itself answers, as the computer has no agent.
	if conn, err := c.Attach(ctx, rs.Env.ID, sb.ID, "main", 80, 24); err == nil {
		conn.CloseNow()
	} else {
		t.Logf("attach: %v", err)
		var apiErr *APIError
		if errors.As(err, &apiErr) && (apiErr.Status == http.StatusForbidden || apiErr.Status == http.StatusMisdirectedRequest || apiErr.Status == http.StatusUnauthorized) {
			t.Fatalf("the remote listener refused the terminal: %d %s", apiErr.Status, apiErr.Detail)
		}
	}

	// Deleting needs a passkey check, which a terminal can't make.
	err = c.DeleteSandbox(ctx, rs.Env.ID, sb.ID)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Detail != terminalStepUp {
		t.Fatalf("delete: %v", err)
	}
	// Adding a device is the host's alone.
	err = c.Do(ctx, http.MethodPost, "/api/remote/pairings", nil, nil)
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusForbidden || !strings.Contains(apiErr.Detail, terminalHostOnly) {
		t.Fatalf("opening a pairing: %v", err)
	}
	// Closing a device's session doesn't sign it out: that would revoke it.
	c.Close(ctx)
	if _, err := c.Sandboxes(ctx, rs.Env.ID); err != nil {
		t.Fatalf("after Close: %v", err)
	}

	// The host revokes the device: the next request says to pair again, and the cookie the
	// listener cleared is dropped, so it isn't sent again.
	devices, err := rs.Remote.Devices.List(ctx)
	if err != nil || len(devices) != 1 || devices[0].Name != "Sam's laptop" {
		t.Fatalf("devices: %+v, %v", devices, err)
	}
	if _, err := rs.Remote.Devices.Revoke(ctx, "test", devices[0].ID); err != nil {
		t.Fatal(err)
	}
	_, err = c.Sandboxes(ctx, rs.Env.ID)
	if !errors.Is(err, ErrUnpaired) || !strings.Contains(err.Error(), "studio pair "+origin) {
		t.Fatalf("after the revoke: %v", err)
	}
	mu.Lock()
	got := rotated
	mu.Unlock()
	if len(got) != 1 || got[0] != "" {
		t.Fatalf("cookie changes %q, want the clear", got)
	}
	if _, err := pairings.Load(origin); !errors.Is(err, remoteclient.ErrNotPaired) {
		t.Fatalf("the pairing after the revoke: %v", err)
	}
	if _, err := connect(saved.Cookie); !errors.Is(err, ErrUnpaired) {
		t.Fatalf("connecting with the revoked cookie: %v", err)
	}
}

// TestRemotePairWordsDiffer: an owner who says the words differ pairs nothing, and the code is
// never asked for.
func TestRemotePairWordsDiffer(t *testing.T) {
	rs := startRemoteStudio(t)
	out := &syncBuffer{}
	_, err := remoteclient.Pair(context.Background(), remoteclient.PairOptions{Origin: rs.Origin, UserAgent: "test",
		In: strings.NewReader("n\n"), Out: out, Dial: rs.Dial})
	if err == nil || !strings.Contains(err.Error(), "not paired") || strings.Contains(out.String(), "Code:") {
		t.Fatalf("pair with words that differ: %v\n%s", err, out.String())
	}
}

// TestRemoteSignOutAndNewCA: signing out ends the pairing at the host, and a terminal whose
// Studio made a new CA is told to check it and pair again, never sending its cookie to a
// certificate the pinned CA didn't sign.
func TestRemoteSignOutAndNewCA(t *testing.T) {
	rs := startRemoteStudio(t)
	ctx := context.Background()
	p := pairTerminal(t, rs, "Terminal on test")
	transport, err := remoteclient.Transport(p.Origin, p.CA, rs.Dial)
	if err != nil {
		t.Fatal(err)
	}
	c, err := ConnectRemote(ctx, Remote{URL: p.Origin, Cookie: p.Cookie, Transport: transport, UserAgent: "test"})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.SignOut(ctx); err != nil {
		t.Fatal(err)
	}
	// Studio answers first and revokes just after, since the revoke ends this very request.
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		devices, err := rs.Remote.Devices.List(ctx)
		if err == nil && len(devices) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("devices after signing out: %+v, %v", devices, err)
		}
	}

	p = pairTerminal(t, rs, "Terminal on test")
	if _, err := rs.Remote.NewCA(ctx, "fritz.box"); err != nil {
		t.Fatal(err)
	}
	transport, err = remoteclient.Transport(p.Origin, p.CA, rs.Dial)
	if err != nil {
		t.Fatal(err)
	}
	var lastErr error
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		transport.CloseIdleConnections()
		_, lastErr = ConnectRemote(ctx, Remote{URL: p.Origin, Cookie: p.Cookie, Transport: transport, UserAgent: "test"})
		if lastErr != nil && strings.Contains(lastErr.Error(), "pinned at pairing didn't sign") {
			return
		}
	}
	t.Fatalf("connecting after a new CA: %v", lastErr)
}
