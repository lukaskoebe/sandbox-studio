package gateway

import (
	"io"
	"slices"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/policy"
)

// While Studio updates a coding agent by itself, the computer reaches that one's download hosts
// without asking and nothing else is asked; before and after, all is as usual.
func TestUpdatingACodingAgentAsksNothing(t *testing.T) {
	h := newHarness(t, "")
	updating := ""
	h.gw.Updating = func(id string) string {
		if id != "sb1" {
			t.Errorf("asked about %q", id)
		}
		return updating
	}
	ask := func() policy.Request {
		c, err := h.dial(t, Password([]byte("key"), "sb1"), "192.0.2.1:80")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.Write([]byte("GET / HTTP/1.1\r\nHost: unknown.example\r\n\r\n")); err != nil {
			t.Fatal(err)
		}
		_, _ = io.ReadAll(c)
		c.Close()
		h.policy.mu.Lock()
		defer h.policy.mu.Unlock()
		return h.policy.asked[len(h.policy.asked)-1]
	}
	if req := ask(); req.Unasked || len(req.Preapproved) != 0 {
		t.Fatalf("before: %+v", req)
	}
	updating = "opencode"
	if req := ask(); !req.Unasked || !slices.Equal(req.Preapproved, policy.HarnessHosts("opencode")) {
		t.Fatalf("meanwhile: %+v", req)
	}
	updating = ""
	if req := ask(); req.Unasked || len(req.Preapproved) != 0 {
		t.Fatalf("after: %+v", req)
	}
}
