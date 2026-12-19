package api

import (
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/lukaskoebe/sandbox-studio/internal/envrepo"
	"github.com/lukaskoebe/sandbox-studio/internal/gateway"
	"github.com/lukaskoebe/sandbox-studio/internal/gitreview"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/remote"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
)

// TestEnvironmentSettingsRepository: the environment's settings move into its repository, a
// settings page's change is then the user's commit, an edit of a file applies only what it
// changed, a secret's value is refused, and the clone's route wants the host's password.
func TestEnvironmentSettingsRepository(t *testing.T) {
	h, s := newTestServer(t)
	ctx := context.Background()
	s.Git = &gitreview.Service{Store: s.Store, Secrets: s.Vault, Bus: s.Bus, Dir: t.TempDir(), RepoDir: t.TempDir(), Log: s.Log}
	s.EnvRepo = &envrepo.Service{Store: s.Store, Repos: s.Git, Files: EnvFiles{S: s}, Log: s.Log}
	s.Git.EnvLanded, s.Git.EnvProposal = s.EnvRepo.Landed, s.EnvRepo.Proposal
	env := newEnvironment(t, s, "work")
	base := testOrigin + "/api/environments/" + env.ID
	repo := base + "/settings/repository"
	file := func(p string) RepoFile {
		t.Helper()
		rec := do(h, "GET", repo+"/file?path="+p, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("read %s: %d %s", p, rec.Code, rec.Body)
		}
		return decode[RepoFile](t, rec)
	}
	ok := func(rec interface {
		Result() *http.Response
	}, what string, code int) {
		t.Helper()
		if c := rec.Result().StatusCode; c != code {
			t.Fatalf("%s: %d", what, c)
		}
	}
	ok(do(h, "POST", base+"/rules", `{"host":"api.example.com","ports":[443],"action":"allow"}`), "rule", http.StatusCreated)
	// A rule for a time stays the database's: a grant, not a setting.
	ok(do(h, "POST", base+"/rules", `{"host":"tmp.example.com","action":"allow","lifetime":"1h"}`), "timed rule", http.StatusCreated)
	ok(do(h, "POST", base+"/secrets", `{"name":"API_TOKEN","value":"hunter2","hosts":["api.example.com"]}`), "secret", http.StatusCreated)
	if rec := do(h, "GET", repo+"/tree", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("a tree before the move: %d", rec.Code)
	}

	rec := do(h, "PUT", base+"/settings/storage", `{"storage":"repository"}`)
	if rec.Code != http.StatusOK || decode[store.Environment](t, rec).SettingsStorage != store.SettingsInRepository {
		t.Fatalf("move: %d %s", rec.Code, rec.Body)
	}
	rules := file(studiorepo.EnvRulesFile).Text
	if !strings.Contains(rules, "api.example.com") || strings.Contains(rules, "tmp.example.com") {
		t.Fatalf("rules.yaml:\n%s", rules)
	}
	secrets := file(studiorepo.EnvSecretsFile).Text
	if !strings.Contains(secrets, "API_TOKEN") || strings.Contains(secrets, "hunter2") {
		t.Fatalf("secrets.yaml:\n%s", secrets)
	}

	// A settings page's change is the user's commit of the file it changed.
	ok(do(h, "PUT", base+"/unknown", `{"unknown":"deny"}`), "unknown", http.StatusOK)
	if got := file(studiorepo.EnvNetworkFile).Text; !strings.Contains(got, "unknown: deny") {
		t.Fatalf("settings.yaml:\n%s", got)
	}
	log := decode[RepoLog](t, do(h, "GET", repo+"/log", ""))
	if len(log.Commits) < 2 || log.Commits[0].By != "you" || !strings.Contains(log.Commits[0].Subject, "network/settings.yaml") {
		t.Fatalf("log: %+v", log.Commits)
	}
	ok(do(h, "POST", base+"/rules", `{"host":"docs.example.com","action":"allow"}`), "rule", http.StatusCreated)
	if got := file(studiorepo.EnvRulesFile).Text; !strings.Contains(got, "docs.example.com") {
		t.Fatalf("rules.yaml after a new rule:\n%s", got)
	}

	// An edit of the file: its plan, then the commit, which applies what it changed alone.
	f := file(studiorepo.EnvRulesFile)
	text := strings.Replace(f.Text, "  - host: docs.example.com\n", "", 1)
	body, _ := json.Marshal(map[string]string{"path": studiorepo.EnvRulesFile, "text": text})
	plan := decode[EnvPlan](t, do(h, "POST", repo+"/plan", string(body)))
	if len(plan.Items) != 1 || !strings.Contains(plan.Items[0].Text, "docs.example.com") || plan.Relaxes {
		t.Fatalf("plan: %+v", plan)
	}
	body, _ = json.Marshal(map[string]string{"path": studiorepo.EnvRulesFile, "text": text, "base": f.Blob})
	rec = do(h, "PUT", repo+"/file", string(body))
	if rec.Code != http.StatusOK {
		t.Fatalf("edit: %d %s", rec.Code, rec.Body)
	}
	list, err := s.Store.Rules(ctx, env.ID)
	if err != nil {
		t.Fatal(err)
	}
	var hosts []string
	for _, r := range list {
		hosts = append(hosts, r.Host)
	}
	if got := strings.Join(hosts, ","); strings.Contains(got, "docs.example.com") || !strings.Contains(got, "tmp.example.com") || !strings.Contains(got, "api.example.com") {
		t.Fatalf("rules after the edit: %s", got)
	}
	// The same base again is stale.
	if rec := do(h, "PUT", repo+"/file", string(body)); rec.Code != http.StatusConflict {
		t.Fatalf("a stale edit: %d %s", rec.Code, rec.Body)
	}

	// A secret's value is refused, and nothing changes.
	s2 := file(studiorepo.EnvSecretsFile)
	body, _ = json.Marshal(map[string]string{"path": studiorepo.EnvSecretsFile, "text": s2.Text + "  - name: OTHER\n    value: hunter3\n", "base": s2.Blob})
	if rec := do(h, "PUT", repo+"/file", string(body)); rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "never goes in a repository") {
		t.Fatalf("a secret's value: %d %s", rec.Code, rec.Body)
	}
	if got := file(studiorepo.EnvSecretsFile).Text; strings.Contains(got, "hunter3") {
		t.Fatal("a secret's value reached main")
	}

	// A file the layout knows and that isn't there is created, and one is deleted, each with its
	// plan first.
	planOf := func(body string) EnvPlan {
		t.Helper()
		rec := do(h, "POST", repo+"/plan", body)
		if rec.Code != http.StatusOK {
			t.Fatalf("plan: %d %s", rec.Code, rec.Body)
		}
		return decode[EnvPlan](t, rec)
	}
	put := func(p, text, base string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]string{"path": p, "text": text, "base": base})
		return do(h, "PUT", repo+"/file", string(body))
	}
	const spec, setup = "templates/web/template.yaml", "templates/web/setup.sh"
	if p := planOf(`{"path":"` + setup + `","text":"echo hi\n"}`); studiorepo.Errors(p.Problems) != 1 || !strings.Contains(p.Problems[0].Message, "template.yaml beside it") {
		t.Fatalf("a setup.sh alone: %+v", p)
	}
	if p := planOf(`{"path":"notes.yaml","text":"a: 1\n"}`); studiorepo.Errors(p.Problems) == 0 {
		t.Fatalf("a file outside the layout: %+v", p)
	}
	if rec := put("notes.yaml", "a: 1\n", ""); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a file outside the layout: %d %s", rec.Code, rec.Body)
	}
	ok(put(spec, "tools:\n  node: \"22\"\n", ""), "a new template", http.StatusOK)
	if p := planOf(`{"path":"` + setup + `","text":"echo hi\n"}`); len(p.Problems) != 0 || !p.Relaxes || len(p.Items) != 2 {
		t.Fatalf("a new setup.sh: %+v", p)
	}
	ok(put(setup, "echo hi\n", ""), "a new setup.sh", http.StatusOK)
	if rec := put(setup, "echo ho\n", ""); rec.Code != http.StatusConflict {
		t.Fatalf("a new file that is there: %d %s", rec.Code, rec.Body)
	}
	if log := decode[RepoLog](t, do(h, "GET", repo+"/log", "")); log.Commits[0].Subject != "Add "+setup || log.Commits[0].By != "you" {
		t.Fatalf("log: %+v", log.Commits[0])
	}
	del := func(p, base string) *httptest.ResponseRecorder {
		return do(h, "DELETE", repo+"/file?path="+url.QueryEscape(p)+"&base="+base, "")
	}
	specBlob, setupBlob := file(spec).Blob, file(setup).Blob
	if p := planOf(`{"path":"` + spec + `","remove":true}`); studiorepo.Errors(p.Problems) == 0 {
		t.Fatalf("deleting a template.yaml beside its setup.sh: %+v", p)
	}
	if rec := del(spec, specBlob); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("deleting a template.yaml beside its setup.sh: %d %s", rec.Code, rec.Body)
	}
	if rec := del(setup, specBlob); rec.Code != http.StatusConflict {
		t.Fatalf("a stale delete: %d %s", rec.Code, rec.Body)
	}
	ok(del(setup, setupBlob), "delete setup.sh", http.StatusOK)
	if p := planOf(`{"path":"` + spec + `","remove":true}`); len(p.Problems) != 0 || len(p.Items) != 1 || p.Relaxes {
		t.Fatalf("plan of the delete: %+v", p)
	}
	ok(del(spec, specBlob), "delete template.yaml", http.StatusOK)
	if list, err := s.Store.TemplateSources(ctx, env.ID); err != nil || len(list) != 0 {
		t.Fatalf("sources after the delete: %+v %v", list, err)
	}
	if rec := do(h, "POST", repo+"/plan", `{"path":"`+spec+`","remove":true}`); rec.Code != http.StatusNotFound {
		t.Fatalf("deleting what isn't there: %d %s", rec.Code, rec.Body)
	}
	if rec := del("README.md", file("README.md").Blob); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("deleting README.md: %d %s", rec.Code, rec.Body)
	}
	// The network's level stays without its file, and the next change writes it again.
	if p := planOf(`{"path":"` + studiorepo.EnvNetworkFile + `","remove":true}`); len(p.Items) != 1 || !strings.Contains(p.Items[0].Text, "stay as they are") || p.Relaxes {
		t.Fatalf("deleting the network settings: %+v", p)
	}
	ok(del(studiorepo.EnvNetworkFile, file(studiorepo.EnvNetworkFile).Blob), "delete network/settings.yaml", http.StatusOK)
	if e, _ := s.Store.Environment(ctx, env.ID); e.Unknown != store.UnknownDeny {
		t.Fatalf("unknown after the delete: %q", e.Unknown)
	}
	ok(do(h, "PUT", base+"/unknown", `{"unknown":"ask"}`), "unknown", http.StatusOK)
	ok(do(h, "PUT", base+"/unknown", `{"unknown":"deny"}`), "unknown", http.StatusOK)
	if got := file(studiorepo.EnvNetworkFile).Text; !strings.Contains(got, "unknown: deny") {
		t.Fatalf("settings.yaml after a change:\n%s", got)
	}

	// A file Studio writes isn't edited.
	readme := file("README.md")
	body, _ = json.Marshal(map[string]string{"path": "README.md", "text": "mine", "base": readme.Blob})
	if rec := do(h, "PUT", repo+"/file", string(body)); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("README.md: %d %s", rec.Code, rec.Body)
	}

	// The clone's route wants the clone's password, which the clone never holds: its command
	// sets up Studio's credential helper. A new password locks the old one out.
	refs := testOrigin + "/git/environments/" + env.ID + "/environment.git/info/refs?service=git-upload-pack"
	if rec := do(h, "GET", refs, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("the git route without a password: %d", rec.Code)
	}
	remoteOut := decode[EnvRepoRemote](t, do(h, "GET", repo+"/remote", ""))
	if strings.Contains(remoteOut.Command, `'\''`) || strings.Contains(remoteOut.URL, "@") || !strings.Contains(remoteOut.Command, "git-credential") || !strings.Contains(remoteOut.Command, "credential.useHttpPath=true") {
		t.Fatalf("the clone's remote: %+v", remoteOut)
	}
	pw, err := s.Git.EnvClonePassword(env.ID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(remoteOut.Command, pw) {
		t.Fatal("the clone command holds the password")
	}
	withPassword := func(pw string) int {
		r := httptest.NewRequest("GET", refs, nil)
		r.SetBasicAuth("studio", pw)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	if code := withPassword(pw); code != http.StatusOK {
		t.Fatalf("the clone's password: %d", code)
	}
	if rec := do(h, "POST", repo+"/remote/password", ""); rec.Code != http.StatusOK {
		t.Fatalf("a new password: %d %s", rec.Code, rec.Body)
	}
	if code := withPassword(pw); code != http.StatusUnauthorized {
		t.Fatalf("the old password after a new one: %d", code)
	}
	if TierOf("rotateEnvironmentRepositoryPassword") != remote.Local {
		t.Error("a device may change the clone's password")
	}

	// Moving back: the database is the truth, a page writes no files.
	ok(do(h, "PUT", base+"/settings/storage", `{"storage":"database"}`), "move back", http.StatusOK)
	before := file(studiorepo.EnvNetworkFile).Commit
	ok(do(h, "PUT", base+"/unknown", `{"unknown":"ask"}`), "unknown", http.StatusOK)
	time.Sleep(10 * time.Millisecond)
	if after := file(studiorepo.EnvNetworkFile).Commit; after != before {
		t.Fatal("a page committed after moving back")
	}
}

// A file of the environment's repository needs the tier of the routes that change what it holds:
// the local network list and this computer's ports are this computer's alone, so no paired
// device edits them, passkey or not; the clone's route is local only.
func TestEnvironmentFileTiers(t *testing.T) {
	for p, want := range map[string]remote.Tier{
		studiorepo.EnvPrivateHostsFile: remote.Local, studiorepo.EnvNetworkFile: remote.StepUp, studiorepo.EnvRulesFile: remote.StepUp,
		"mcp/tickets.yaml": remote.StepUp, studiorepo.EnvSecretsFile: remote.StepUp, studiorepo.EnvForgesFile: remote.StepUp,
		studiorepo.EnvNotifyFile: remote.StepUp, "templates/web/template.yaml": remote.StepUp, "templates/web/setup.sh": remote.StepUp,
		studiorepo.EnvPricingFile: remote.StepUp, "other.yaml": remote.Local,
	} {
		if got := envFileTier(p); got != want {
			t.Errorf("%s: %s, want %s", p, got, want)
		}
	}
	for _, f := range envFileOps {
		for _, op := range f.ops {
			if _, ok := opTiers[op]; !ok {
				t.Errorf("%s: no operation %s", f.prefix, op)
			}
		}
	}
	for _, m := range []string{"GET", "POST"} {
		if plainTiers[m+" /git/environments/{env}/environment.git/{rest...}"] != remote.Local {
			t.Errorf("%s of the clone's route isn't local only", m)
		}
	}
	if TierOf("setCurated") != remote.StepUp {
		t.Error("setCurated turns an entry on again without a passkey check")
	}

	h, s := newTestServer(t)
	s.Git = &gitreview.Service{Store: s.Store, Secrets: s.Vault, Bus: s.Bus, Dir: t.TempDir(), RepoDir: t.TempDir(), Log: s.Log}
	s.EnvRepo = &envrepo.Service{Store: s.Store, Repos: s.Git, Files: EnvFiles{S: s}, Log: s.Log}
	env := newEnvironment(t, s, "work")
	repo := testOrigin + "/api/environments/" + env.ID + "/settings/repository"
	if rec := do(h, "PUT", testOrigin+"/api/environments/"+env.ID+"/settings/storage", `{"storage":"repository"}`); rec.Code != http.StatusOK {
		t.Fatalf("move: %d %s", rec.Code, rec.Body)
	}
	f := decode[RepoFile](t, do(h, "GET", repo+"/file?path="+studiorepo.EnvPrivateHostsFile, ""))
	until := time.Now().Add(time.Minute)
	phone := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d := remote.Device{ID: "d1", Passkeys: []remote.Passkey{{ID: "k"}}, StepUpUntil: &until}
		h.ServeHTTP(w, r.WithContext(remote.WithDevice(r.Context(), d)))
	})
	body, _ := json.Marshal(map[string]string{"path": studiorepo.EnvPrivateHostsFile, "base": f.Blob,
		"text": "hosts:\n  - host: nas.example.local\nhost-ports: [22]\n"})
	if rec := do(phone, "PUT", repo+"/file", string(body)); rec.Code != http.StatusForbidden {
		t.Fatalf("a phone with a recent passkey check edited private-hosts.yaml: %d %s", rec.Code, rec.Body)
	}
	if ports, _ := s.Store.HostPorts(context.Background(), env.ID); len(ports) != 0 {
		t.Fatalf("host ports opened: %v", ports)
	}
	// On this computer it takes.
	if rec := do(h, "PUT", repo+"/file", string(body)); rec.Code != http.StatusOK {
		t.Fatalf("on this computer: %d %s", rec.Code, rec.Body)
	}
}

// An MCP server's file names a field's secret by name: only the environment's own secrets for
// everyone resolve. Studio's own, a computer's, a browser login and one only some teammates see
// would go to a server any computer may use, so a file can't name them, and a server that has
// one shows it as set in Studio.
func TestMCPFileSecretNames(t *testing.T) {
	_, s := newTestServer(t)
	ctx := context.Background()
	env := newEnvironment(t, s, "work")
	tm, err := s.Store.CreateTeammate(ctx, store.Teammate{EnvironmentID: env.ID, Name: "Iris", Harness: "claude", GitName: "Iris", GitEmail: "iris@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	for _, sec := range []store.Secret{
		{Name: "SHARED"}, {Name: "STUDIO_KEY", StudioOnly: true}, {Name: "IRIS_ONLY", TeammateIDs: []string{tm.ID}},
		{Name: "LOGIN", BrowserOnly: true, TeammateIDs: []string{tm.ID}},
	} {
		sec.ID, sec.EnvironmentID, sec.Sealed = store.NewID(), env.ID, []byte("sealed")
		sec.Placeholder = "sb_" + strings.ToLower(sec.Name)
		if _, err := s.Store.CreateSecret(ctx, sec); err != nil {
			t.Fatal(err)
		}
	}
	n, err := EnvFiles{S: s}.names(ctx, env.ID)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for name := range n.mcpSecretID {
		got = append(got, name)
	}
	if strings.Join(got, ",") != "SHARED" {
		t.Fatalf("an MCP file may name %v, want SHARED alone", got)
	}
}

// fakeRuleKind is an integration whose cards, allowed, add a rule for the environment.
type fakeRuleKind struct{ st *store.Store }

func (fakeRuleKind) ID() string                    { return "fake-rule" }
func (fakeRuleKind) Routes() []gateway.VirtualHost { return nil }
func (fakeRuleKind) Tools() []integrations.Tool    { return nil }
func (fakeRuleKind) Jobs() []integrations.Job      { return nil }
func (k fakeRuleKind) ApprovalKinds() []integrations.ApprovalKind {
	return []integrations.ApprovalKind{{Kind: "fake.rule", Decide: func(ctx context.Context, a store.Approval, d integrations.Decision) error {
		if _, err := k.st.CreateRule(ctx, store.Rule{EnvironmentID: a.EnvironmentID, Host: a.Subject, Ports: []int{443}, Action: "allow", Origin: "approval"}); err != nil {
			return err
		}
		return k.st.DecideApproval(ctx, a.EnvironmentID, a.ID, store.StatusApproved, "")
	}}}
}

// An allowed card whose change the environment's repository doesn't take waits again: its
// rows are put back, the card is pending, and the answer is an error.
func TestDecideUncommittedWaits(t *testing.T) {
	h, s := newTestServer(t)
	ctx := context.Background()
	s.Git = &gitreview.Service{Store: s.Store, Secrets: s.Vault, Bus: s.Bus, Dir: t.TempDir(), RepoDir: t.TempDir(), Log: s.Log}
	s.EnvRepo = &envrepo.Service{Store: s.Store, Repos: s.Git, Files: EnvFiles{S: s}, Log: s.Log}
	s.Integrations = integrations.Set{fakeRuleKind{st: s.Store}}
	env := newEnvironment(t, s, "work")
	base := testOrigin + "/api/environments/" + env.ID
	if rec := do(h, "PUT", base+"/settings/storage", `{"storage":"repository"}`); rec.Code != http.StatusOK {
		t.Fatalf("move: %d %s", rec.Code, rec.Body)
	}
	a, _, err := s.Store.RequestApproval(ctx, store.Approval{ID: store.NewID(), EnvironmentID: env.ID, Kind: "fake.rule", Subject: "api.example.com", Status: store.StatusPending})
	if err != nil {
		t.Fatal(err)
	}
	// The repository takes no new object: every commit fails.
	if runtime.GOOS == "windows" {
		t.Skip("folder modes")
	}
	objects := filepath.Join(s.Git.RepoDir, env.ID, "environment.git", "objects")
	var dirs []string
	_ = filepath.WalkDir(objects, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			dirs = append(dirs, p)
		}
		return nil
	})
	for _, d := range dirs {
		_ = os.Chmod(d, 0o555)
	}
	t.Cleanup(func() {
		for _, d := range dirs {
			_ = os.Chmod(d, 0o755)
		}
	})
	rec := do(h, "POST", base+"/approvals/"+a.ID+"/decide", `{"action":"allow"}`)
	if rec.Code < 400 {
		t.Fatalf("an answer the repository didn't take: %d %s", rec.Code, rec.Body)
	}
	if got, _ := s.Store.Approval(ctx, env.ID, a.ID); got.Status != store.StatusPending {
		t.Errorf("the card is %s, want pending", got.Status)
	}
	rules, _ := s.Store.Rules(ctx, env.ID)
	for _, r := range rules {
		if r.Host == "api.example.com" {
			t.Error("the answer's rule stayed")
		}
	}
}

// A route that holds the environment's lock, waiting on a server that never answers, is cut
// off at envEditBound: other edits don't wait on it for ever.
func TestEnvEditBounded(t *testing.T) {
	_, s := newTestServer(t)
	s.Git = &gitreview.Service{Store: s.Store, Secrets: s.Vault, Bus: s.Bus, Dir: t.TempDir(), RepoDir: t.TempDir(), Log: s.Log}
	s.EnvRepo = &envrepo.Service{Store: s.Store, Repos: s.Git, Files: EnvFiles{S: s}, Log: s.Log}
	env := newEnvironment(t, s, "work")
	if _, err := s.EnvRepo.Move(context.Background(), env); err != nil {
		t.Fatal(err)
	}
	was := envEditBound
	envEditBound = 100 * time.Millisecond
	t.Cleanup(func() { envEditBound = was })
	r := httptest.NewRequest("POST", "/api/environments/"+env.ID+"/mcp", nil)
	r.SetPathValue("env", env.ID)
	w := httptest.NewRecorder()
	hc := humago.NewContext(&huma.Operation{OperationID: "createMCPServer"}, r, w)
	start := time.Now()
	s.envEditMiddleware(nil)(hc, func(hc huma.Context) {
		select {
		case <-hc.Context().Done():
		case <-time.After(5 * time.Second):
		}
		hc.SetStatus(http.StatusUnprocessableEntity)
	})
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("the route held the lock %s", d)
	}
}
