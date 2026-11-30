package chat

import (
	"errors"
	"fmt"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/acp"
)

func TestFailureText(t *testing.T) {
	offline := "API Error: 502 Sandbox Studio could not reach api.anthropic.com: the machine Studio runs on seems to be offline (dial tcp: lookup api.anthropic.com: Temporary failure in name resolution). Try again once its network is back. This is a server-side issue, usually temporary — try again in a moment. If it persists, check status.claude.com."
	for _, c := range []struct {
		err  error
		want string
	}{
		{fmt.Errorf("prompt: %w", &acp.Error{Code: -32603, Message: offline}),
			"Sandbox Studio could not reach api.anthropic.com: the machine Studio runs on seems to be offline (dial tcp: lookup api.anthropic.com: Temporary failure in name resolution). Try again once its network is back."},
		{&acp.Error{Code: -32603, Message: "Internal error", Data: []byte(`{"details":"overloaded"}`)}, `Internal error {"details":"overloaded"}`},
		{errors.New("context deadline exceeded"), "context deadline exceeded"},
	} {
		if got := failureText(c.err); got != c.want {
			t.Errorf("failureText(%v)\n got %q\nwant %q", c.err, got, c.want)
		}
	}
}
