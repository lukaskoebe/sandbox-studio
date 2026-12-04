package gitreview

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

const (
	testTree   = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"
	testCommit = "tree " + testTree + "\nauthor Ada <ada@example.com> 1700000000 +0100\ncommitter Ada <ada@example.com> 1700000000 +0100\n\nFix the parser\n\nIt read one byte too many.\n"
	testTag    = "object " + testTree + "\ntype commit\ntag v1.0.0\ntagger Ada <Ada@Example.com> 1700000000 +0100\n\nRelease 1.0.0\n"
)

// signArgs is a git_sign call for data with key.
func signArgs(key, namespace, data string) string {
	b, _ := json.Marshal(map[string]any{"namespace": namespace, "publicKey": key, "data": []byte(data), "dir": "/workspace/app"})
	return string(b)
}

// checkSSHSig checks an armored SSH signature of data in git's namespace and returns its key.
func checkSSHSig(t *testing.T, armored string, data []byte) ssh.PublicKey {
	t.Helper()
	body, ok := strings.CutPrefix(armored, "-----BEGIN SSH SIGNATURE-----\n")
	body, ok2 := strings.CutSuffix(body, "-----END SSH SIGNATURE-----\n")
	if !ok || !ok2 {
		t.Fatalf("not armored: %q", armored)
	}
	for l := range strings.SplitSeq(strings.TrimSpace(body), "\n") {
		if len(l) > 70 {
			t.Fatalf("line of %d characters", len(l))
		}
	}
	blob, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(body, "\n", ""))
	if err != nil || !strings.HasPrefix(string(blob), "SSHSIG") {
		t.Fatalf("blob: %v", err)
	}
	var s struct {
		Version   uint32
		PublicKey []byte
		Namespace string
		Reserved  string
		Hash      string
		Signature []byte
	}
	if err := ssh.Unmarshal(blob[6:], &s); err != nil {
		t.Fatal(err)
	}
	if s.Version != 1 || s.Namespace != "git" || s.Hash != "sha512" {
		t.Fatalf("header %d %q %q", s.Version, s.Namespace, s.Hash)
	}
	pub, err := ssh.ParsePublicKey(s.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	var sig ssh.Signature
	if err := ssh.Unmarshal(s.Signature, &sig); err != nil {
		t.Fatal(err)
	}
	digest := sha512.Sum512(data)
	signed := append([]byte("SSHSIG"), ssh.Marshal(struct {
		Namespace, Reserved, Hash string
		Digest                    []byte
	}{"git", "", "sha512", digest[:]})...)
	if err := pub.Verify(signed, &sig); err != nil {
		t.Fatalf("signature doesn't verify: %v", err)
	}
	return pub
}

// sshKeygenVerifies checks the signature as git does, with ssh-keygen, where it is installed.
func sshKeygenVerifies(t *testing.T, key, principal, armored string, data []byte) {
	t.Helper()
	keygen, err := exec.LookPath("ssh-keygen")
	if err != nil {
		t.Log("no ssh-keygen; checked in Go only")
		return
	}
	dir := t.TempDir()
	allowed, sig := filepath.Join(dir, "allowed"), filepath.Join(dir, "sig")
	if err := os.WriteFile(allowed, []byte(principal+" "+key+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sig, []byte(armored), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(keygen, "-Y", "verify", "-f", allowed, "-I", principal, "-n", "git", "-s", sig)
	cmd.Stdin = strings.NewReader(string(data))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen -Y verify: %v\n%s", err, out)
	}
}

// Studio signs a commit or tag in the user's name with the chosen key of the host's agent,
// once the user turned signing on, and records each signature in Activity.
func TestSignSignsTheUsersCommitsWithTheAgent(t *testing.T) {
	h := newHarness(t)
	ring := agent.NewKeyring()
	serveAgent(t, ring)
	addAgentKey(t, ring, "laptop")
	key := addAgentKey(t, ring, "work")
	h.svc.HostEmail = func(ctx context.Context) string { return "ada@example.com" }
	bus := &events.Bus{}
	h.svc.Bus = bus
	sb, err := h.st.CreateSandbox(h.ctx, store.Sandbox{EnvironmentID: h.env.ID, Name: "api"})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := callTool(t, h, sb, "git_sign", signArgs(key, "git", testCommit)); !integrations.IsToolError(err) || !strings.Contains(err.Error(), "commit signing is off") {
		t.Fatalf("before it is on: %v", err)
	}
	if _, err := h.svc.SetSigning(h.ctx, h.env.ID, true, ""); !errors.Is(err, ErrSigningKey) {
		t.Fatalf("on without a key: %v", err)
	}
	if _, err := h.svc.SetSigning(h.ctx, h.env.ID, true, "SHA256:nope"); !errors.Is(err, ErrSigningKey) {
		t.Fatalf("a key the agent doesn't hold: %v", err)
	}
	pub, _, _, _, _ := ssh.ParseAuthorizedKey([]byte(key))
	ch, unsubscribe := bus.Subscribe()
	defer unsubscribe()
	set, err := h.svc.SetSigning(h.ctx, h.env.ID, true, ssh.FingerprintSHA256(pub))
	if err != nil {
		t.Fatal(err)
	}
	if set.PublicKey != key || set.Comment != "work" || !set.Enabled {
		t.Fatalf("setting = %+v", set)
	}
	if e := <-ch; e.Topic != events.TopicTeammates || e.EnvironmentID != h.env.ID {
		t.Fatalf("event = %+v, want the environment's teammates, so its sandboxes get their git config again", e)
	}
	if got := h.svc.SigningKey(h.ctx, h.env.ID); got != key {
		t.Fatalf("SigningKey = %q", got)
	}

	for _, data := range []string{testCommit, testTag} {
		out, err := callTool(t, h, sb, "git_sign", signArgs(key, "git", data))
		if err != nil {
			t.Fatalf("sign: %v", err)
		}
		var answer SignAnswer
		if err := json.Unmarshal([]byte(out), &answer); err != nil {
			t.Fatal(err)
		}
		if got := checkSSHSig(t, answer.Signature, []byte(data)); authorizedKey(got) != key {
			t.Fatalf("signed by %s", authorizedKey(got))
		}
		sshKeygenVerifies(t, key, "ada@example.com", answer.Signature, []byte(data))
	}

	as, err := h.st.Approvals(h.ctx, h.env.ID, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	var subjects []string
	for _, a := range as {
		if a.Kind != KindSign {
			continue
		}
		subjects = append(subjects, a.Subject)
		var p SignPayload
		if err := json.Unmarshal(a.Payload, &p); err != nil {
			t.Fatal(err)
		}
		if a.Status != store.StatusApproved || p.SandboxName != "api" || p.Dir != "/workspace/app" || p.Fingerprint != set.Fingerprint {
			t.Errorf("record %+v %+v", a, p)
		}
	}
	slices.Sort(subjects) // both in the same second: their order is the store's
	if strings.Join(subjects, "|") != `api signed the commit "Fix the parser"|api signed the tag "Release 1.0.0"` {
		t.Errorf("Activity = %q", subjects)
	}

	// Off again, it signs nothing and keeps the key for next time.
	if set, err := h.svc.SetSigning(h.ctx, h.env.ID, false, ""); err != nil || set.PublicKey != key {
		t.Fatalf("off: %+v %v", set, err)
	}
	if h.svc.SigningKey(h.ctx, h.env.ID) != "" {
		t.Fatal("a key while off")
	}
	if _, err := callTool(t, h, sb, "git_sign", signArgs(key, "git", testCommit)); !integrations.IsToolError(err) {
		t.Fatalf("while off: %v", err)
	}
}

// Studio signs only git's commits and tags, in the user's name, with the chosen key, for the
// user's own sandboxes and teammates that commit as the user.
func TestSignRefusesWhatIsNotTheUsersCommit(t *testing.T) {
	h := newHarness(t)
	ring := agent.NewKeyring()
	serveAgent(t, ring)
	key := addAgentKey(t, ring, "work")
	other := addAgentKey(t, ring, "other")
	h.svc.HostEmail = func(ctx context.Context) string { return "ada@example.com" }
	pub, _, _, _, _ := ssh.ParseAuthorizedKey([]byte(key))
	if _, err := h.svc.SetSigning(h.ctx, h.env.ID, true, ssh.FingerprintSHA256(pub)); err != nil {
		t.Fatal(err)
	}
	own, err := h.st.CreateTeammate(h.ctx, store.Teammate{EnvironmentID: h.env.ID, Name: "Iris", Harness: "claude", GitName: "Iris", GitEmail: "iris@agents.invalid"})
	if err != nil {
		t.Fatal(err)
	}
	asUser, err := h.st.CreateTeammate(h.ctx, store.Teammate{EnvironmentID: h.env.ID, Name: "Juno", Harness: "claude", UseHostGitIdentity: true})
	if err != nil {
		t.Fatal(err)
	}
	mine, _ := h.st.CreateSandbox(h.ctx, store.Sandbox{EnvironmentID: h.env.ID, Name: "mine"})
	irisBox, _ := h.st.CreateSandbox(h.ctx, store.Sandbox{EnvironmentID: h.env.ID, Name: "iris", TeammateID: own.ID})
	junoBox, _ := h.st.CreateSandbox(h.ctx, store.Sandbox{EnvironmentID: h.env.ID, Name: "juno", TeammateID: asUser.ID})

	irisCommit := strings.ReplaceAll(testCommit, "Ada <ada@example.com>", "Iris <iris@agents.invalid>")
	for _, c := range []struct {
		name string
		sb   store.Sandbox
		args string
		want string
	}{
		{"another namespace", mine, signArgs(key, "file", testCommit), `namespace "file"`},
		{"another key", mine, signArgs(other, "git", testCommit), "set user.signingkey back"},
		{"no key", mine, signArgs("", "git", testCommit), "set user.signingkey back"},
		{"not an object", mine, signArgs(key, "git", "hello\n"), "neither"},
		{"a push certificate", mine, signArgs(key, "git", "certificate version 0.1\npusher Ada <ada@example.com> 1 +0000\n\n"), "neither"},
		{"no committer", mine, signArgs(key, "git", "tree "+testTree+"\nauthor Ada <ada@example.com> 1 +0000\n\nx\n"), "no committer"},
		{"two committers", mine, signArgs(key, "git", "tree "+testTree+"\ncommitter Ada <ada@example.com> 1 +0000\ncommitter Eve <eve@example.com> 1 +0000\n\nx\n"), "two committers"},
		{"someone else's commit", mine, signArgs(key, "git", irisCommit), "<iris@agents.invalid>, not <ada@example.com>"},
		{"a teammate with its own name", irisBox, signArgs(key, "git", testCommit), "Iris commits under its own name"},
		{"too large", mine, signArgs(key, "git", testCommit+strings.Repeat("x", maxSignData)), "up to 512 KB"},
	} {
		if _, err := callTool(t, h, c.sb, "git_sign", c.args); !integrations.IsToolError(err) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want a refusal with %q", c.name, err, c.want)
		}
	}
	if _, err := callTool(t, h, junoBox, "git_sign", signArgs(key, "git", testCommit)); err != nil {
		t.Errorf("a teammate that commits as the user: %v", err)
	}

	// Without the user's email on the host, nothing is the user's.
	h.svc.HostEmail = func(ctx context.Context) string { return "" }
	if _, err := callTool(t, h, mine, "git_sign", signArgs(key, "git", testCommit)); !integrations.IsToolError(err) || !strings.Contains(err.Error(), "user.email") {
		t.Errorf("without a host email: %v", err)
	}

	// A key the agent no longer holds is the user's to fix on the host.
	h.svc.HostEmail = func(ctx context.Context) string { return "ada@example.com" }
	if err := ring.RemoveAll(); err != nil {
		t.Fatal(err)
	}
	if _, err := callTool(t, h, mine, "git_sign", signArgs(key, "git", testCommit)); !integrations.IsToolError(err) || !strings.Contains(err.Error(), "ssh-add") {
		t.Errorf("key gone from the agent: %v", err)
	}
	if as, _ := h.st.Approvals(h.ctx, h.env.ID, "", 50); len(as) != 1 {
		t.Errorf("%d records, want the one signature", len(as))
	}
}

// An RSA key signs with SHA-512, as ssh-keygen does.
func TestSSHSignatureRSA(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	ring := agent.NewKeyring()
	if err := ring.Add(agent.AddedKey{PrivateKey: priv}); err != nil {
		t.Fatal(err)
	}
	pub, _ := ssh.NewPublicKey(priv.Public())
	ext := ring.(agent.ExtendedAgent)
	armored, err := SSHSignature(func(msg []byte) (*ssh.Signature, error) {
		return ext.SignWithFlags(pub, msg, agent.SignatureFlagRsaSha512)
	}, pub, "git", []byte(testCommit))
	if err != nil {
		t.Fatal(err)
	}
	checkSSHSig(t, armored, []byte(testCommit))
	sshKeygenVerifies(t, authorizedKey(pub), "ada@example.com", armored, []byte(testCommit))
}
