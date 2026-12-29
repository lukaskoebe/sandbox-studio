package gateway

import (
	"bufio"
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/ca"
)

// The upstream closes the kept connection as the next request arrives, as one that gave up on an
// idle connection does. The request goes again on a new one, body and all, and the sandbox never
// hears of it. A new connection that is hung up on isn't tried again.
func TestInterceptResendsOnAClosedConnection(t *testing.T) {
	h := newInterceptHarness(t)
	leaf, err := h.gw.CA.(*ca.Authority).Leaf(context.Background(), h.envID, "h1.example")
	if err != nil {
		t.Fatal(err)
	}
	h.gw.UpstreamRoots = h.envCA
	l, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{*leaf}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	var conns atomic.Int32
	var deaf atomic.Bool
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				br := bufio.NewReader(c)
				r, err := http.ReadRequest(br)
				if err != nil {
					return
				}
				conns.Add(1)
				body, _ := io.ReadAll(r.Body)
				if deaf.Load() {
					return
				}
				_, _ = io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Length: 7\r\n\r\n"+string(body))
				_, _ = br.Peek(1) // until the next request arrives
			}()
		}
	}()
	h.gw.Dial = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, l.Addr().String())
	}
	c := h.client(t, h.envCA)
	post := func(body string) (*http.Response, string) {
		req, err := http.NewRequest("POST", "https://h1.example/v1", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		return do(t, c, req)
	}
	for _, body := range []string{`{"a":1}`, `{"a":2}`, `{"a":3}`} {
		if resp, got := post(body); resp.StatusCode != 200 || got != body {
			t.Fatalf("%s: %d %q", body, resp.StatusCode, got)
		}
	}
	if n := conns.Load(); n != 3 {
		t.Errorf("%d connections answered, want 3", n)
	}

	deaf.Store(true)
	if resp, got := post(`{"a":4}`); resp.StatusCode != http.StatusBadGateway {
		t.Errorf("an upstream that always hangs up: %d %q", resp.StatusCode, got)
	}
	if n := conns.Load(); n != 4 {
		t.Errorf("%d connections took a request, want 4", n)
	}
}
