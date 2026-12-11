package memory

import (
	"os"
	"strings"
	"testing"
)

// TestMain lets the test binary run the embedding child as Studio's does: in a process of
// itself, with EmbedChildCommand. A library directory named fake-… runs a stand-in that
// behaves as its name says (fakeEmbedChild).
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == EmbedChildCommand {
		if len(os.Args) == 4 && strings.HasPrefix(os.Args[2], "fake-") {
			os.Exit(fakeEmbedChild(os.Stdin, os.Stdout, os.Args[2], os.Args[3]))
		}
		os.Exit(RunEmbedChild(os.Stdin, os.Stdout, os.Args[2:]))
	}
	os.Exit(m.Run())
}
