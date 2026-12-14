package studiorepo

import (
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/memory"
)

// Claude Code's sign-in is a credential to the Studio repository's checks and to memory, so a
// push to ~/studio or a memory write that carries one is refused.
func TestClaudeSignInIsASecret(t *testing.T) {
	for _, token := range []string{"sk-ant-oat01-AAAAAAAAAAAAAAAAAAAAAAAAAAAA", "sk-ant-ort01-BBBBBBBBBBBBBBBBBBBBBBBBBBBB"} {
		if ds := CheckSecretText("notes/x.md", []byte("keep "+token+"\n")); len(ds) != 1 || ds[0].Code != CodeSecret {
			t.Errorf("%s: %+v", token, ds)
		}
		if !memory.LooksSecret("remember " + token) {
			t.Errorf("%s: memory keeps it", token)
		}
	}
}
