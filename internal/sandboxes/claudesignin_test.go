package sandboxes

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

func TestParseClaudeAuthStatus(t *testing.T) {
	s := ParseClaudeAuthStatus("Logged in with a Claude subscription\nSign-in ends: between 2027-02-12 and 2027-02-15\n", 0)
	if !s.SignedIn || s.Ends != "between 2027-02-12 and 2027-02-15" || s.EndsBy == nil || !s.EndsBy.Equal(time.Date(2027, 2, 12, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("signed in: %+v", s)
	}
	if s := ParseClaudeAuthStatus("Logged in\nSign-in ends: between Feb 12, 2027 and Feb 15, 2027\n", 0); s.EndsBy == nil || s.EndsBy.Day() != 12 {
		t.Fatalf("a written date: %+v", s)
	}
	if s := ParseClaudeAuthStatus("Logged in\nSign-in ends: soon\n", 0); !s.SignedIn || s.Ends != "soon" || s.EndsBy != nil {
		t.Fatalf("an unread date: %+v", s)
	}
	for text, exit := range map[string]int{"Not logged in. Run claude to sign in.\n": 0, "whatever\n": 1} {
		if s := ParseClaudeAuthStatus(text, exit); s.SignedIn {
			t.Fatalf("%q %d: %+v", text, exit, s)
		}
	}
}

func TestSignInURL(t *testing.T) {
	text := "Browser didn't open? Use the url below to sign in (c to copy)\n\n" +
		"https://claude.com/cai/oauth/authorize?code=true&client_id=9d1c\n" +
		"&response_type=code&scope=user%3Aprofile\n\nPaste code here if prompted >\n"
	if got := SignInURL(text); got != "https://claude.com/cai/oauth/authorize?code=true&client_id=9d1c&response_type=code&scope=user%3Aprofile" {
		t.Fatalf("got %q", got)
	}
	if got := SignInURL("see https://example.com/oauth/authorize\n"); got != "" {
		t.Fatalf("another host: %q", got)
	}

	// Lines after the address that look like part of it are not: after a blank line, after
	// a shorter last line, or after the state, the address's last parameter.
	const first = "https://claude.ai/oauth/authorize?code=true&client_id=9d1c&scope=x"
	for name, tc := range map[string]struct{ text, want string }{
		"blank line":      {first + "\n\nAbC123-pasted#code\n", first},
		"short last line": {first + "\n" + strings.Repeat("a", len(first)) + "\n&tail=1\nAbC123#code\n", first + strings.Repeat("a", len(first)) + "&tail=1"},
		"complete state": {"https://claude.ai/oauth/authorize?code=true&state=" + strings.Repeat("s", 43) + "\nAbC123#code\n",
			"https://claude.ai/oauth/authorize?code=true&state=" + strings.Repeat("s", 43)},
		"longer line": {first + "\n" + strings.Repeat("b", len(first)+1) + "\n", first},
		"indented":    {"  " + first + "\n  &more=1\n", first + "&more=1"},
	} {
		if got := SignInURL(tc.text); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

// Every fork is asked to delete its copy of Claude Code's sign-in, whoever owns it, and a fork
// whose guest couldn't is told of, not only logged.
func TestForkSignsClaudeOut(t *testing.T) {
	f := newCheckpointFixture(t)
	tf := newTransferFake(f)
	tf.guestBoots = true
	tf.setWorkspace(VMName(f.sandbox), "files")
	var kept []string
	f.manager.ForkSignInKept = func(_ context.Context, fork store.Sandbox, err error) {
		kept = append(kept, fork.Name+": "+err.Error())
	}
	fork := func(name string) {
		t.Helper()
		answered, err := f.manager.Fork(f.ctx, f.env.ID, f.sandbox.ID, name, ForkOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if err := f.manager.Wait(f.ctx, answered.ID); err != nil {
			t.Fatal(err)
		}
	}
	before := guestSignOuts.Load()
	fork("copy")
	if guestSignOuts.Load() != before+1 || len(kept) != 0 {
		t.Fatalf("sign-outs %d, kept %v", guestSignOuts.Load()-before, kept)
	}
	guestSignOutFails.Store(true)
	t.Cleanup(func() { guestSignOutFails.Store(false) })
	fork("again")
	if len(kept) != 1 || !strings.Contains(kept[0], "again: ") || !strings.Contains(kept[0], "injected") {
		t.Fatalf("kept %v", kept)
	}
}
