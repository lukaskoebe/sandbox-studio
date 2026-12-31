package envrepo

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/lukaskoebe/sandbox-studio/internal/configrepo"
	"github.com/lukaskoebe/sandbox-studio/internal/gitreview"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
)

// fakeFiles are the environment's settings rows, as the files that keep them.
type fakeFiles struct {
	mu      sync.Mutex
	rows    map[string][]byte
	applied []string // "path: old → new" by the first line of each
	fail    map[string]string
	during  func(ctx context.Context) // runs inside ApplyFile
}

func (f *fakeFiles) Export(context.Context, string) (map[string][]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string][]byte{}
	for p, b := range f.rows {
		out[p] = b
	}
	return out, nil
}

func (f *fakeFiles) ApplyFile(ctx context.Context, _ string, p string, old, new []byte) error {
	if f.during != nil {
		f.during(ctx)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.applied = append(f.applied, p+": "+firstRule(old)+" → "+firstRule(new))
	if why := f.fail[p]; why != "" {
		return errors.New(why)
	}
	if new == nil {
		delete(f.rows, p)
	} else {
		f.rows[p] = new
	}
	return nil
}

func (f *fakeFiles) Keep(_ string, _, after, _ []byte) []byte { return after }

func (f *fakeFiles) set(p string, b []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rows[p] = b
}

func (f *fakeFiles) take() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.applied
	f.applied = nil
	return out
}

// firstRule is the host of a rules file's first rule, for the test's records.
func firstRule(b []byte) string {
	if b == nil {
		return "none"
	}
	rules, _ := studiorepo.ParseEnvRules(b)
	if len(rules) == 0 {
		return "empty"
	}
	return rules[0].Host
}

func rules(hosts ...string) []byte {
	var rs []studiorepo.Rule
	for _, h := range hosts {
		rs = append(rs, studiorepo.Rule{Host: h, Ports: []int{443}})
	}
	return studiorepo.FormatEnvRules(rs)
}

type fixture struct {
	t     *testing.T
	ctx   context.Context
	st    *store.Store
	git   *gitreview.Service
	files *fakeFiles
	svc   *Service
	env   store.Environment
	tm    store.Teammate
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	env, err := st.CreateEnvironment(ctx, "work")
	if err != nil {
		t.Fatal(err)
	}
	tm, err := st.CreateTeammate(ctx, store.Teammate{EnvironmentID: env.ID, Name: "Iris", Harness: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	if tm, err = st.SetTeammateStudioRepo(ctx, env.ID, tm.ID, true); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.DiscardHandler)
	g := &gitreview.Service{Store: st, RepoDir: t.TempDir(), Log: log}
	files := &fakeFiles{rows: map[string][]byte{
		studiorepo.EnvNetworkFile: studiorepo.FormatEnv(studiorepo.EnvNetworkFile, studiorepo.EnvNetwork{Level: "guarded", Unknown: "ask"}),
		studiorepo.EnvRulesFile:   rules("api.example.com"),
		studiorepo.EnvSecretsFile: studiorepo.FormatEnv(studiorepo.EnvSecretsFile, studiorepo.EnvSecrets{Secrets: []studiorepo.EnvSecret{{Name: "API_TOKEN", Hosts: []string{"api.example.com"}}}}),
	}, fail: map[string]string{}}
	svc := &Service{Store: st, Repos: g, Files: files, Log: log}
	return &fixture{t: t, ctx: ctx, st: st, git: g, files: files, svc: svc, env: env, tm: tm}
}

func (f *fixture) move() {
	f.t.Helper()
	env, err := f.svc.Move(f.ctx, f.env)
	if err != nil {
		f.t.Fatal(err)
	}
	f.env = env
	f.files.take()
}

// main is the environment's main: a file's contents and the tip commit.
func (f *fixture) main(p string) (string, *object.Commit) {
	f.t.Helper()
	var content string
	var tip *object.Commit
	err := f.git.ReadEnvRepo(f.env.ID, func(repo *git.Repository) error {
		ref, err := repo.Reference(plumbing.NewBranchReferenceName("main"), true)
		if err != nil {
			return err
		}
		if tip, err = repo.CommitObject(ref.Hash()); err != nil {
			return err
		}
		if file, err := tip.File(p); err == nil {
			content, _ = file.Contents()
		}
		return nil
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return content, tip
}

// push lands files on main as the user's push would, and tells Studio.
func (f *fixture) push(files map[string][]byte) store.SettingsApplied {
	f.t.Helper()
	var a store.SettingsApplied
	err := f.git.WriteEnvRepo(f.env, func(repo *git.Repository, commit studiorepo.CommitFunc) error {
		sig := studiorepo.User
		if _, err := commit(studiorepo.CommitRequest{Files: files, Author: sig, Message: "The user's push", Gated: true}); err != nil {
			return err
		}
		var err error
		a, err = f.svc.Landed(studiorepo.WithLanding(f.ctx, studiorepo.Landing{By: studiorepo.ByUser}), f.env, repo)
		if err != nil && len(a.Pending) == 0 {
			return err
		}
		return nil
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return a
}

// Move commits the rows as files by Studio, flips the switch and marks them applied; the
// teammates get their copies, naming the commit.
func TestMove(t *testing.T) {
	f := newFixture(t)
	f.move()
	if f.env.SettingsStorage != store.SettingsInRepository {
		t.Fatalf("storage %q", f.env.SettingsStorage)
	}
	got, tip := f.main(studiorepo.EnvRulesFile)
	if !strings.Contains(got, "api.example.com") || tip.Author.Email != studiorepo.Studio.Email {
		t.Fatalf("main has %q by %s", got, tip.Author.Email)
	}
	a, err := f.svc.Applied(f.ctx, f.env.ID)
	if err != nil || a.Commit != tip.Hash.String() {
		t.Fatalf("applied %+v, %v; want %s", a, err, tip.Hash)
	}
	copies, err := f.git.ReadStudioFiles(f.tm, func(p string) bool { return strings.HasPrefix(p, "network/environment/") })
	if err != nil {
		t.Fatal(err)
	}
	if c := string(copies["network/environment/rules.yaml"]); !strings.Contains(c, "api.example.com") || !strings.Contains(c, "Studio copies this file") {
		t.Errorf("the teammate's copy: %q", c)
	}
	if _, ok := copies["network/environment/secrets.yaml"]; ok {
		t.Error("secrets.yaml was copied to a teammate")
	}
	// Moving back keeps the files; moving again changes nothing it doesn't need to.
	if f.env, err = f.svc.MoveBack(f.ctx, f.env); err != nil || f.env.SettingsStorage != store.SettingsInDatabase {
		t.Fatalf("move back: %v %q", err, f.env.SettingsStorage)
	}
	if got, _ := f.main(studiorepo.EnvRulesFile); got == "" {
		t.Error("moving back removed the files")
	}
}

// An edit in Studio commits the files it changed, by the user; what main had that the rows
// didn't is applied first, and Studio's own writes while it applies never commit.
func TestEdit(t *testing.T) {
	f := newFixture(t)
	f.move()
	err := f.svc.Edit(f.ctx, f.env.ID, &studiorepo.Answer{Approval: "card-1", Title: "Allow docs.example.com"}, func(context.Context) error {
		f.files.set(studiorepo.EnvRulesFile, rules("api.example.com", "docs.example.com"))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	got, tip := f.main(studiorepo.EnvRulesFile)
	if !strings.Contains(got, "docs.example.com") || tip.Author.Email != studiorepo.User.Email || !strings.Contains(tip.Message, "Allow docs.example.com") ||
		!strings.Contains(tip.Message, "Approval: card-1") {
		t.Fatalf("main: %q by %s: %q", got, tip.Author.Email, tip.Message)
	}
	stats, _ := tip.Stats()
	if len(stats) != 1 || stats[0].Name != studiorepo.EnvRulesFile {
		t.Errorf("the edit committed %v, want the rules alone", stats)
	}
	if a, _ := f.svc.Applied(f.ctx, f.env.ID); a.Commit != tip.Hash.String() {
		t.Errorf("applied %s, want the edit's %s", a.Commit, tip.Hash)
	}
	if applied := f.files.take(); len(applied) != 0 {
		t.Errorf("an edit applied %v", applied)
	}

	// Inside a landing, an edit only writes: no commit back.
	f.files.during = func(ctx context.Context) {
		if err := f.svc.Edit(ctx, f.env.ID, nil, func(context.Context) error {
			f.files.set(studiorepo.EnvNetworkFile, studiorepo.FormatEnv(studiorepo.EnvNetworkFile, studiorepo.EnvNetwork{Level: "locked", Unknown: "ask"}))
			return nil
		}); err != nil {
			t.Errorf("edit inside a landing: %v", err)
		}
	}
	f.push(map[string][]byte{studiorepo.EnvRulesFile: rules("docs.example.com")})
	f.files.during = nil
	_, after := f.main(studiorepo.EnvRulesFile)
	if strings.TrimSpace(after.Message) != "The user's push" {
		t.Errorf("Studio committed during a landing: %q", after.Message)
	}
}

// An edit whose files the checks refuse is undone: the rows go back to main's files.
func TestEditRefused(t *testing.T) {
	f := newFixture(t)
	f.move()
	bad := []byte("secrets:\n  - name: API_TOKEN\n    value: hunter2\n")
	err := f.svc.Edit(f.ctx, f.env.ID, nil, func(context.Context) error {
		f.files.set(studiorepo.EnvSecretsFile, bad)
		return nil
	})
	if !errors.Is(err, ErrRefused) || !errors.Is(err, configrepo.ErrRefused) {
		t.Fatalf("err %v, want refused", err)
	}
	rows, _ := f.files.Export(f.ctx, f.env.ID)
	if strings.Contains(string(rows[studiorepo.EnvSecretsFile]), "hunter2") {
		t.Error("the refused edit's rows stayed")
	}
	if got, _ := f.main(studiorepo.EnvSecretsFile); strings.Contains(got, "hunter2") {
		t.Error("a secret's value reached main")
	}
}

// A write that changes rows and then fails, such as a route that answers an error after it
// wrote, leaves the rows as main says, and commits nothing.
func TestEditWriteFails(t *testing.T) {
	f := newFixture(t)
	f.move()
	_, tip := f.main(studiorepo.EnvRulesFile)
	failed := errors.New("the route answered 502")
	err := f.svc.Edit(f.ctx, f.env.ID, nil, func(context.Context) error {
		f.files.set(studiorepo.EnvRulesFile, rules("half.example.com"))
		return failed
	})
	if !errors.Is(err, failed) {
		t.Fatalf("err %v", err)
	}
	rows, _ := f.files.Export(f.ctx, f.env.ID)
	if strings.Contains(string(rows[studiorepo.EnvRulesFile]), "half.example.com") {
		t.Error("the failed write's rows stayed")
	}
	if _, after := f.main(studiorepo.EnvRulesFile); after.Hash != tip.Hash {
		t.Error("a failed write committed")
	}
}

// A push applies the files it changed, from what Studio last applied: a file that doesn't apply
// waits, and is tried again from the same version with the next change.
func TestLandedPending(t *testing.T) {
	f := newFixture(t)
	f.move()
	f.files.fail[studiorepo.EnvRulesFile] = "not now"
	a := f.push(map[string][]byte{studiorepo.EnvRulesFile: rules("docs.example.com")})
	if len(a.Pending) != 1 || a.Pending[0] != studiorepo.EnvRulesFile || !strings.Contains(a.Problem, "not now") {
		t.Fatalf("applied %+v", a)
	}
	if got := f.files.take(); len(got) != 1 || got[0] != "network/rules.yaml: api.example.com → docs.example.com" {
		t.Fatalf("applied %v", got)
	}
	delete(f.files.fail, studiorepo.EnvRulesFile)
	a = f.push(map[string][]byte{studiorepo.EnvNotifyFile: []byte("what: needs\n")})
	if len(a.Pending) != 0 {
		t.Fatalf("still pending: %+v", a)
	}
	got := f.files.take()
	want := []string{"network/rules.yaml: api.example.com → docs.example.com", "notify.yaml: none → empty"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("applied %v, want %v", got, want)
	}
}

// Landed reads the switch again under the lock: a push that landed after the settings moved
// back, with the caller's older view of the environment, applies nothing.
func TestLandedAfterMoveBack(t *testing.T) {
	f := newFixture(t)
	f.move()
	if _, err := f.st.SetEnvironmentSettingsStorage(f.ctx, f.env.ID, store.SettingsInDatabase); err != nil {
		t.Fatal(err)
	}
	f.push(map[string][]byte{studiorepo.EnvRulesFile: rules("docs.example.com")}) // f.env still says the repository
	if got := f.files.take(); len(got) != 0 {
		t.Fatalf("applied after the move back: %v", got)
	}
}

// A teammate's approved proposal against its copy of a server's file is the user's commit in
// the environment's repository, naming the card, its comments left out; one against a file that
// changed since is stale.
func TestProposal(t *testing.T) {
	f := newFixture(t)
	server := []byte("title: Tickets\nfields:\n  PROJECT: internal-codename\ncomputers: all\ntools:\n  create:\n    policy: review\n")
	f.files.set("mcp/tickets.yaml", server)
	f.move()
	// The copy a teammate has: title and tools, no field value.
	var copyOf []byte
	err := f.git.ReadEnvRepo(f.env.ID, func(repo *git.Repository) error {
		tree, err := mainTree(repo)
		if err != nil {
			return err
		}
		copies, err := f.svc.CopiesFor(f.tm, tree, map[string]bool{"tickets": true})
		copyOf = copies["tools/mcp/tickets.yaml"]
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(copyOf), "policy: review") || strings.Contains(string(copyOf), "internal-codename") || strings.Contains(string(copyOf), "computers") {
		t.Fatalf("the teammate's copy:\n%s", copyOf)
	}
	proposed := []byte("title: Tickets\ntools:\n  create:\n    policy: allow # note (Iris, 2026-12-12): needed daily\n")
	commit, err := f.svc.Proposal(f.ctx, f.tm, "card-9", map[string][]byte{"mcp/tickets.yaml": proposed}, map[string][]byte{"mcp/tickets.yaml": copyOf})
	if err != nil {
		t.Fatal(err)
	}
	got, tip := f.main("mcp/tickets.yaml")
	if tip.Hash.String() != commit || !strings.Contains(got, "policy: allow") || strings.Contains(got, "needed daily") || !strings.Contains(tip.Message, "Approval: card-9") {
		t.Fatalf("main %s: %q, %q", tip.Hash, got, tip.Message)
	}
	// The rest of the server's file is the user's, as it was.
	if !strings.Contains(got, "PROJECT: internal-codename") || !strings.Contains(got, "computers: all") {
		t.Fatalf("the proposal replaced the server's setup:\n%s", got)
	}
	if applied := f.files.take(); len(applied) != 1 || !strings.HasPrefix(applied[0], "mcp/tickets.yaml") {
		t.Errorf("applied %v", applied)
	}
	if _, err := f.svc.Proposal(f.ctx, f.tm, "card-10", map[string][]byte{"mcp/tickets.yaml": proposed}, map[string][]byte{"mcp/tickets.yaml": copyOf}); !errors.Is(err, ErrStale) {
		t.Errorf("a stale proposal: %v", err)
	}
	if _, err := f.svc.Proposal(f.ctx, f.tm, "card-11", map[string][]byte{studiorepo.EnvRulesFile: rules("evil.example.com")}, nil); !errors.Is(err, ErrRefused) {
		t.Errorf("a proposal of the rules: %v", err)
	}
	// A new server is a request, not a file.
	fresh := []byte("title: Other\nserver:\n  name: other\ntarget: remote:0\ncomputers: all\n")
	if _, err := f.svc.Proposal(f.ctx, f.tm, "card-12", map[string][]byte{"mcp/other.yaml": fresh}, map[string][]byte{"mcp/other.yaml": nil}); !errors.Is(err, ErrRefused) {
		t.Errorf("a new server: %v", err)
	}
	// A copy proposes tools only: a field is refused.
	_, tip = f.main("mcp/tickets.yaml")
	var now []byte
	_ = f.git.ReadEnvRepo(f.env.ID, func(repo *git.Repository) error {
		tree, err := mainTree(repo)
		if err == nil {
			copies, _ := f.svc.CopiesFor(f.tm, tree, map[string]bool{"tickets": true})
			now = copies["tools/mcp/tickets.yaml"]
		}
		return err
	})
	withField := append(studiorepo.StripComments(now), []byte("fields:\n  PROJECT: other\n")...)
	if _, err := f.svc.Proposal(f.ctx, f.tm, "card-13", map[string][]byte{"mcp/tickets.yaml": withField}, map[string][]byte{"mcp/tickets.yaml": now}); !errors.Is(err, ErrRefused) {
		t.Errorf("a field: %v", err)
	}
	if _, after := f.main("mcp/tickets.yaml"); after.Hash != tip.Hash {
		t.Error("a refused proposal reached main")
	}
}

// A server's file older than the keys for extra settings and companion programs gets them from
// the rows at start, once, with the file's own comments kept.
func TestCatchUpFillsMCPFiles(t *testing.T) {
	f := newFixture(t)
	const p = "mcp/index.yaml"
	old := "# my note\ntitle: Index\ncomputers: all\n"
	f.files.rows[p] = []byte(old)
	f.move()
	f.files.rows[p] = studiorepo.FormatEnv(p, studiorepo.EnvMCP{Title: "Index", Computers: studiorepo.Computers{All: true},
		Extras: []studiorepo.EnvExtra{{Env: "LOG_LEVEL"}}, Companions: []studiorepo.EnvCompanion{{Name: "store", Program: "example-store"}}})
	f.svc.CatchUp(f.ctx)
	got, tip := f.main(p)
	if !strings.HasPrefix(got, old) || !strings.Contains(got, "- env: LOG_LEVEL") || !strings.Contains(got, "program: example-store") ||
		tip.Author.Email != studiorepo.Studio.Email {
		t.Fatalf("after catching up, by %s:\n%s", tip.Author.Email, got)
	}
	if a, _ := f.svc.Applied(f.ctx, f.env.ID); a.Commit != tip.Hash.String() || len(a.Pending) != 0 {
		t.Errorf("applied %+v, main %s", a, tip.Hash)
	}
	f.svc.CatchUp(f.ctx)
	if _, again := f.main(p); again.Hash != tip.Hash {
		t.Fatalf("filled in twice: %q", again.Message)
	}
	if len(f.files.applied) != 0 {
		t.Errorf("the commit applied to the rows it came from: %q", f.files.applied)
	}
}
