package sandboxes

import (
	"testing"
	"time"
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
}
