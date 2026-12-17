package agentcall

import (
	"os"
	"path/filepath"
	"testing"
)

// A page goes to the terminals that show the session, and only a web page's address does: what
// a program passes must not end the sequence and write one of its own.
func TestOpenInTerminal(t *testing.T) {
	tty := filepath.Join(t.TempDir(), "tty")
	if err := os.WriteFile(tty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := openInTerminal([]string{filepath.Join(t.TempDir(), "gone"), tty}, "https://example.com/a?b=c"); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(tty)
	if err != nil || string(got) != "\x1b]7470;open;https://example.com/a?b=c\a" {
		t.Fatalf("wrote %q, %v", got, err)
	}
	if err := openInTerminal(nil, "https://example.com/"); err == nil {
		t.Fatal("a page nobody sees the terminal of opened")
	}
	for _, bad := range []string{"file:///etc/passwd", "javascript:alert(1)", "example.com", "https://example.com/\x07\x1b]52;c;eA==\x07"} {
		if err := openInTerminal([]string{tty}, bad); err == nil {
			t.Errorf("%q opened", bad)
		}
	}
}
