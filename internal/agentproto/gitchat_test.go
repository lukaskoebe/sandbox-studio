package agentproto

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// git sends the chat's header to Studio's remote and to no other.
func TestGitChatConfig(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	header := func(url string) string {
		cmd := exec.Command("git", "config", "--get-urlmatch", "http.extraheader", url)
		cmd.Dir = t.TempDir()
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
			"GIT_CONFIG_PARAMETERS="+GitChatConfig("c0123-ab_C"))
		out, _ := cmd.Output()
		return strings.TrimSpace(string(out))
	}
	if got := header("https://" + GitHost + "/forge/owner/repo.git"); got != GitChatHeader+": c0123-ab_C" {
		t.Fatalf("header to Studio's remote = %q", got)
	}
	if got := header("https://github.com/owner/repo.git"); got != "" {
		t.Fatalf("header to another remote = %q", got)
	}
}
