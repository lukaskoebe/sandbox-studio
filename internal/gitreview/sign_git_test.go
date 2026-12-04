//go:build !windows

package gitreview

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/lukaskoebe/sandbox-studio/internal/agentcall"
	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	guestharness "github.com/lukaskoebe/sandbox-studio/internal/harness"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// signProgramEnv makes the test binary git's signing program: it runs as the guest agent does
// when git calls it as ssh-keygen, with the call socket the test serves.
const signProgramEnv = "STUDIO_TEST_SIGN_SOCKET"

func init() {
	sock := os.Getenv(signProgramEnv)
	if sock == "" || len(os.Args) < 2 || os.Args[1] != "-Y" {
		return
	}
	err := agentcall.RunSSHKeygen(context.Background(), agentcall.SocketCaller{Path: sock}, os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			os.Exit(exit.ExitCode())
		}
		os.Stderr.WriteString(err.Error() + "\n")
		os.Exit(1)
	}
	os.Exit(0)
}

// serveCalls answers the guest's call socket with sb's tools, as the connect daemon and the hub
// do together.
func serveCalls(t *testing.T, h *harness, sb store.Sandbox) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "sc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "call.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Skipf("no unix sockets: %v", err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				var call agentproto.Call
				if err := agentproto.ReadJSONLineLimit(bufio.NewReader(c), &call, agentproto.MaxCallLine); err != nil {
					return
				}
				var reply agentproto.CallReply
				for _, tool := range h.svc.Tools() {
					if tool.Def.Name == call.Method {
						res, err := tool.Handle(h.ctx, sb, call.Params)
						if err != nil {
							reply.Error = err.Error()
						} else {
							reply.Result, _ = json.Marshal(res)
						}
					}
				}
				_ = agentproto.WriteJSONLine(c, reply)
			}()
		}
	}()
	return sock
}

// git commits signed through the sandbox's git config: git runs the agent as ssh-keygen, which
// has Studio sign with the user's key in the host's agent, and git verifies the signature with
// the key.
func TestSignGitCommitsThroughTheGuestConfig(t *testing.T) {
	gitBin, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git")
	}
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("no ssh-keygen, which git verifies with")
	}
	h := newHarness(t)
	ring := agent.NewKeyring()
	serveAgent(t, ring)
	key := addAgentKey(t, ring, "work")
	h.svc.HostEmail = func(ctx context.Context) string { return "ada@example.com" }
	sb, _ := h.st.CreateSandbox(h.ctx, store.Sandbox{EnvironmentID: h.env.ID, Name: "mine"})
	if _, err := h.svc.SetSigning(h.ctx, h.env.ID, true, mustFingerprint(t, key)); err != nil {
		t.Fatal(err)
	}
	sock := serveCalls(t, h, sb)

	// The sandbox's global git config and signing files, with the test binary where the agent
	// would be. git finds the included file and the allowed signers under ~.
	home := t.TempDir()
	who := guestharness.Teammate{GitName: "Ada", GitEmail: "ada@example.com", SigningKey: h.svc.SigningKey(h.ctx, h.env.ID)}
	self, _ := os.Executable()
	if err := os.MkdirAll(filepath.Join(home, ".config", "git"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range append([]guestharness.GuestFile{guestharness.GitConfig(who, nil)}, guestharness.SigningFiles(who)...) {
		content := strings.ReplaceAll(f.Content, guestharness.AgentPath, self)
		if err := os.WriteFile(filepath.Join(home, filepath.FromSlash(f.Path)), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	repo := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(gitBin, args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "HOME="+home, "XDG_CONFIG_HOME="+filepath.Join(home, ".config"), "GIT_CONFIG_NOSYSTEM=1",
			signProgramEnv+"="+sock)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return string(out)
	}
	git("init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "a.txt")
	git("commit", "-q", "-m", "Add a")
	if out := git("verify-commit", "-v", "HEAD"); !strings.Contains(out, `Good "git" signature for ada@example.com`) {
		t.Fatalf("verify-commit:\n%s", out)
	}
	git("tag", "-s", "-m", "First", "v1")
	git("verify-tag", "v1")
	// A plain tag stays a plain tag: signing every tag would make each one annotated.
	git("tag", "light")
	if out := git("cat-file", "-t", "light"); strings.TrimSpace(out) != "commit" {
		t.Fatalf("light is a %s", out)
	}
	if out := git("log", "--show-signature", "-1"); !strings.Contains(out, "Good") {
		t.Fatalf("log --show-signature:\n%s", out)
	}
	as, _ := h.st.Approvals(h.ctx, h.env.ID, "", 10)
	if len(as) != 2 {
		t.Fatalf("%d Activity records, want the commit's and the tag's", len(as))
	}
}

func mustFingerprint(t *testing.T, key string) string {
	t.Helper()
	pub, _, _, _, err := ssh.ParseAuthorizedKey([]byte(key))
	if err != nil {
		t.Fatal(err)
	}
	return ssh.FingerprintSHA256(pub)
}
