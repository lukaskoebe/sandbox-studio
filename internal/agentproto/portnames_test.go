package agentproto

import (
	"strings"
	"testing"
)

func TestPortNames(t *testing.T) {
	n := PortNames{Names: map[int]string{3000: "Shop", 4000: " \n"}, Jobs: map[int]string{3000: "dev", 4000: "api"}}
	for port, want := range map[int]string{3000: "Shop", 4000: "api", 5000: ""} {
		if got := n.Of(port); got != want {
			t.Errorf("port %d: %q, want %q", port, got, want)
		}
	}
	// No line breaks, escapes or characters that turn the text around.
	if got := CleanPortName(" Shop\n\x1b[31m \u202efront  end"); got != "Shop [31m front end" {
		t.Errorf("cleaned to %q", got)
	}
	if got := CleanPortName(strings.Repeat("é", 100)); len([]rune(got)) != MaxPortName {
		t.Errorf("%d characters", len([]rune(got)))
	}
}
