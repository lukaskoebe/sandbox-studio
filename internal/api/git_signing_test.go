package api

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/lukaskoebe/sandbox-studio/internal/gitreview"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Commit signing is off until the user chooses a key of the host's agent; then the git config
// of the user's own computers and of teammates that commit as the user signs with it, and the
// others' doesn't. Signatures show in Activity.
func TestCommitSigningReachesTheGitConfig(t *testing.T) {
	h, s := newTestServer(t)
	ctx := context.Background()
	s.HostGit = func(context.Context) GitIdentity { return GitIdentity{Name: "Lukas", Email: "lukas@example.com"} }
	ring := agent.NewKeyring()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	if err := ring.Add(agent.AddedKey{PrivateKey: priv, Comment: "laptop"}); err != nil {
		t.Fatal(err)
	}
	pub, _ := ssh.NewPublicKey(priv.Public())
	key := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub)))
	s.Git = &gitreview.Service{Store: s.Store, Secrets: s.Vault, Bus: s.Bus, Dir: t.TempDir(),
		Agent: func(context.Context) (net.Conn, error) {
			c, srv := net.Pipe()
			go func() { _ = agent.ServeAgent(ring, srv); srv.Close() }()
			return c, nil
		}}

	env := newEnvironment(t, s, "work")
	prov := createProvider(t, h, env, `{"name":"Anthropic","kind":"anthropic_api","apiKey":"`+providerKey+`"}`)
	teammates := testOrigin + "/api/environments/" + env.ID + "/teammates"
	newTeammate := func(body string) store.Teammate {
		t.Helper()
		rec := do(h, "POST", teammates, body)
		if rec.Code != http.StatusCreated {
			t.Fatalf("teammate: %d %s", rec.Code, rec.Body)
		}
		return decode[store.Teammate](t, rec)
	}
	asUser := newTeammate(`{"name":"Juno","harness":"claude","providerId":"` + prov.ID + `","model":"claude-sonnet-4-5","useHostGitIdentity":true}`)
	own := newTeammate(`{"name":"Iris","harness":"claude","providerId":"` + prov.ID + `","model":"claude-sonnet-4-5","gitName":"Iris","gitEmail":"iris@agents.invalid"}`)
	box := func(name, teammate string) store.Sandbox {
		sb, err := s.Store.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: name, CPUs: 1, TeammateID: teammate})
		if err != nil {
			t.Fatal(err)
		}
		return sb
	}
	mine, juno, iris := box("mine", ""), box("juno", asUser.ID), box("iris", own.ID)
	// gitConfig is sb's git config with the signing setup it includes.
	gitConfig := func(sb store.Sandbox) string {
		t.Helper()
		files, _, err := s.HarnessConfig(ctx, sb)
		if err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		for _, f := range files {
			if strings.HasPrefix(f.Path, ".config/git/") {
				b.WriteString(f.Content)
			}
		}
		if b.Len() == 0 {
			t.Fatal("no git config")
		}
		return b.String()
	}
	signs := `signingkey = "key::` + key + `"`

	path := testOrigin + "/api/environments/" + env.ID + "/git-signing"
	if got := decode[gitreview.Signing](t, do(h, "GET", path, "")); got.Enabled || got.PublicKey != "" {
		t.Fatalf("at first: %+v", got)
	}
	for _, sb := range []store.Sandbox{mine, juno, iris} {
		if got := gitConfig(sb); strings.Contains(got, "signingkey") {
			t.Fatalf("%s signs while it's off:\n%s", sb.Name, got)
		}
	}
	if rec := do(h, "PUT", path, `{"enabled":true}`); rec.Code != http.StatusConflict {
		t.Fatalf("on without a key: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "PUT", path, `{"enabled":true,"fingerprint":"SHA256:elsewhere"}`); rec.Code != http.StatusConflict {
		t.Fatalf("a key the agent doesn't hold: %d %s", rec.Code, rec.Body)
	}
	rec := do(h, "PUT", path, `{"enabled":true,"fingerprint":"`+ssh.FingerprintSHA256(pub)+`"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("on: %d %s", rec.Code, rec.Body)
	}
	if got := decode[gitreview.Signing](t, rec); !got.Enabled || got.PublicKey != key || got.Comment != "laptop" {
		t.Fatalf("on: %+v", got)
	}
	if got := gitConfig(mine); !strings.Contains(got, signs) || !strings.Contains(got, "gpgsign = true") {
		t.Fatalf("the user's own computer doesn't sign:\n%s", got)
	}
	if got := gitConfig(juno); !strings.Contains(got, signs) {
		t.Fatalf("a teammate that commits as the user doesn't sign:\n%s", got)
	}
	if got := gitConfig(iris); strings.Contains(got, "signingkey") {
		t.Fatalf("a teammate with its own name signs:\n%s", got)
	}
	if rec := do(h, "PUT", path, `{"enabled":false}`); rec.Code != http.StatusOK {
		t.Fatalf("off: %d %s", rec.Code, rec.Body)
	}
	if got := gitConfig(mine); strings.Contains(got, "signingkey") {
		t.Fatalf("signs once off:\n%s", got)
	}

	raw, _ := json.Marshal(gitreview.SignPayload{SandboxID: mine.ID, SandboxName: "mine", Object: "commit", Summary: "Fix it", Fingerprint: ssh.FingerprintSHA256(pub)})
	if _, err := s.Store.RecordDecided(ctx, store.Approval{EnvironmentID: env.ID, SandboxID: mine.ID, Kind: gitreview.KindSign, Subject: "mine signed", Payload: raw}, store.StatusApproved, ""); err != nil {
		t.Fatal(err)
	}
	views := decode[[]ApprovalView](t, do(h, "GET", testOrigin+"/api/environments/"+env.ID+"/approvals?status=all", ""))
	if len(views) != 1 || views[0].GitSign == nil || views[0].GitSign.Summary != "Fix it" {
		t.Fatalf("Activity: %+v", views)
	}
}
