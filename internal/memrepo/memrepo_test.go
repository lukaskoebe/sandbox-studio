package memrepo

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/lukaskoebe/sandbox-studio/internal/memfile"
	"github.com/lukaskoebe/sandbox-studio/internal/memory"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
)

// fakeRepos keeps one repository per teammate on disk, as gitreview does.
type fakeRepos struct {
	dir    string
	mu     sync.Mutex
	refuse bool // the next commit is refused, as by a check
	moved  chan string
}

func (f *fakeRepos) WriteStudioRepo(tm store.Teammate, write func(*git.Repository, studiorepo.CommitFunc) error) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	repo, err := studiorepo.Init(filepath.Join(f.dir, tm.ID+".git"), tm.Name, time.Now())
	if err != nil {
		return err
	}
	return write(repo, func(req studiorepo.CommitRequest) (plumbing.Hash, error) {
		if f.refuse {
			f.refuse = false
			return plumbing.ZeroHash, &studiorepo.Refused{Diagnostics: []studiorepo.Diagnostic{
				{Path: memfile.Inbox, Severity: studiorepo.Error, Code: "secret", Message: "refused"}}}
		}
		return studiorepo.CommitChecked(repo, req, nil)
	})
}

func (f *fakeRepos) StudioMemoryMoved(_ context.Context, tm store.Teammate) { f.moved <- tm.ID }

type fixture struct {
	t     *testing.T
	ctx   context.Context
	st    *store.Store
	mem   *memory.Service
	svc   *Service
	repos *fakeRepos
	env   string
	tm    store.Teammate
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	return newFixtureWith(t, nil)
}

// newFixtureWith has emb embed memory, as Studio's model does: the live rows' and the check's.
func newFixtureWith(t *testing.T, emb memory.Embedder) *fixture {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	e, err := st.CreateEnvironment(ctx, "work")
	if err != nil {
		t.Fatal(err)
	}
	db := st.DB()
	if _, err := db.Exec(`INSERT INTO providers (id, environment_id, name, kind, created_at, updated_at)
		VALUES ('prov', ?, 'prov', 'claude_subscription', 0, 0)`, e.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO teammates (id, environment_id, name, harness, provider_id, git_name, git_email, studio_repo, created_at, updated_at)
		VALUES ('iris', ?, 'Iris', 'claude', 'prov', 'Iris', 'iris@example.com', 1, 0, 0)`, e.ID); err != nil {
		t.Fatal(err)
	}
	mem := memory.New(db, emb, nil)
	repos := &fakeRepos{dir: t.TempDir(), moved: make(chan string, 8)}
	svc := &Service{Store: st, Mem: mem, Repos: repos, Embedder: emb,
		HostIdentity: func(context.Context) (string, string) { return "Pat Example", "pat@example.com" }}
	mem.SetRepoHook(svc)
	f := &fixture{t: t, ctx: ctx, st: st, mem: mem, svc: svc, repos: repos, env: e.ID}
	f.tm = f.teammate()
	return f
}

func (f *fixture) teammate() store.Teammate {
	f.t.Helper()
	tm, err := f.st.Teammate(f.ctx, f.env, "iris")
	if err != nil {
		f.t.Fatal(err)
	}
	return tm
}

func (f *fixture) fact(ctx context.Context, kind, text string, mod ...func(*memory.FactInput)) memory.Fact {
	f.t.Helper()
	in := memory.FactInput{Scope: memory.TeammateScope("iris"), Kind: kind, Text: text}
	for _, m := range mod {
		m(&in)
	}
	fact, err := f.mem.CreateFact(ctx, f.env, in, memory.Origin{Tier: memory.TierInferred})
	if err != nil {
		f.t.Fatal(err)
	}
	return fact
}

func (f *fixture) page(slug, title, compiled string) memory.Page {
	f.t.Helper()
	p, err := f.mem.CreatePage(f.ctx, f.env, memory.PageInput{Scope: memory.TeammateScope("iris"), Slug: slug, Title: title, Kind: "topic", Compiled: compiled}, memory.UserOrigin)
	if err != nil {
		f.t.Fatal(err)
	}
	return p
}

// repo runs fn on the teammate's repository.
func (f *fixture) repo(fn func(*git.Repository)) {
	f.t.Helper()
	if err := f.repos.WriteStudioRepo(f.tm, func(r *git.Repository, _ studiorepo.CommitFunc) error { fn(r); return nil }); err != nil {
		f.t.Fatal(err)
	}
}

// file is a file at main, "" when there is none.
func (f *fixture) file(p string) string {
	f.t.Helper()
	var out string
	f.repo(func(r *git.Repository) {
		c, err := mainTip(r)
		if err != nil {
			f.t.Fatal(err)
		}
		if file, err := c.File(p); err == nil {
			out, _ = file.Contents()
		}
	})
	return out
}

// head is main's last commit.
func (f *fixture) head() *object.Commit {
	f.t.Helper()
	var c *object.Commit
	f.repo(func(r *git.Repository) {
		var err error
		if c, err = mainTip(r); err != nil {
			f.t.Fatal(err)
		}
	})
	return c
}

// push commits files on main as sig and tells the index, as a landed push does.
func (f *fixture) push(sig object.Signature, msg string, files map[string]string) {
	f.t.Helper()
	f.repo(func(r *git.Repository) {
		tip, err := mainTip(r)
		if err != nil {
			f.t.Fatal(err)
		}
		content := map[string][]byte{}
		for p, c := range files {
			if c == "<deleted>" {
				content[p] = nil
			} else {
				content[p] = []byte(c)
			}
		}
		sig.When = time.Now()
		h, err := studiorepo.CommitFiles(r.Storer, tip.Hash, content, sig, msg)
		if err != nil {
			f.t.Fatal(err)
		}
		if err := r.Storer.SetReference(plumbing.NewHashReference(plumbing.NewBranchReferenceName(studiorepo.Branch), h)); err != nil {
			f.t.Fatal(err)
		}
		f.svc.Landed(f.ctx, f.teammate(), r)
	})
}

func (f *fixture) live() map[string]memory.Fact {
	f.t.Helper()
	facts, err := f.mem.LiveFacts(f.ctx, f.env, memory.TeammateScope("iris"))
	if err != nil {
		f.t.Fatal(err)
	}
	out := map[string]memory.Fact{}
	for _, x := range facts {
		out[x.Text] = x
	}
	return out
}

func (f *fixture) pageTitles() map[string]string {
	f.t.Helper()
	pages, err := f.mem.Pages(f.ctx, f.env, memory.TeammateScope("iris"))
	if err != nil {
		f.t.Fatal(err)
	}
	out := map[string]string{}
	for _, p := range pages {
		out[p.Slug] = p.Title
	}
	return out
}

// move moves the teammate's memory into the repository.
func (f *fixture) move() CheckResult {
	f.t.Helper()
	res, err := f.svc.Move(f.ctx, f.tm)
	if err != nil {
		f.t.Fatalf("move: %v (%+v)", err, res)
	}
	f.tm = f.teammate()
	if f.tm.MemoryStorage != store.MemoryInRepository {
		f.t.Fatal("not switched")
	}
	select {
	case <-f.repos.moved:
	case <-time.After(5 * time.Second):
		f.t.Fatal("the computers weren't told")
	}
	return res
}

func TestMoveRoundTrip(t *testing.T) {
	f := newFixture(t)
	before := f.fact(f.ctx, "procedure", "Deploy the shop with make ship", func(in *memory.FactInput) { in.EntityIDs = []string{"shop"} })
	f.fact(f.ctx, "preference", "Answers stay short")
	f.fact(f.ctx, "fact", "The staging port is 8080", func(in *memory.FactInput) { in.Context = "staging" })
	pg := f.page("topic/shop", "Shop", "The shop sells tea. See [[topic/shop|the shop]].")
	opened := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if _, err := f.mem.AppendTimeline(f.ctx, f.env, pg.ID, memory.TimelineInput{At: &opened, Text: "Opened"}, memory.UserOrigin); err != nil {
		t.Fatal(err)
	}

	res := f.move()
	if !res.Holds || res.Facts != 3 || res.Pages != 1 || res.Queries == 0 {
		t.Fatalf("check: %+v", res)
	}
	if c := f.head(); c.Author.Email != studiorepo.Studio.Email || !strings.HasPrefix(c.Message, "Move Iris's memory into the repository") {
		t.Fatalf("move commit by %s: %s", c.Author.Email, c.Message)
	}
	shop := f.file("memory/topic/shop.md")
	for _, want := range []string{"title: Shop", "kind: topic", "source: user", "The shop sells tea. See [the shop](shop.md).",
		"- Deploy the shop with make ship <!-- kind=procedure source=inferred observed=", "## Timeline", "- 2026-12-01: Opened"} {
		if !strings.Contains(shop, want) {
			t.Errorf("want %q in:\n%s", want, shop)
		}
	}
	inbox := f.file(memfile.Inbox)
	if !strings.Contains(inbox, "- The staging port is 8080 <!-- kind=fact source=inferred observed=") || !strings.Contains(inbox, "context=staging") {
		t.Errorf("inbox:\n%s", inbox)
	}
	// The index is the files: the same facts, their statistics carried over, in their files.
	live := f.live()
	if len(live) != 3 {
		t.Fatalf("live: %v", live)
	}
	got := live["Deploy the shop with make ship"]
	if got.ID == before.ID || got.RepoPath != "memory/topic/shop.md" || !got.CreatedAt.Equal(before.CreatedAt) || got.Kind != "procedure" {
		t.Errorf("indexed fact: %+v", got)
	}
	if live["The staging port is 8080"].Context != "staging" {
		t.Error("context lost")
	}
	// The rows of before wait aside.
	archived, err := f.mem.ArchivedFacts(f.ctx, f.env, "iris")
	if err != nil || len(archived) != 3 {
		t.Fatalf("archived: %d %v", len(archived), err)
	}
	// A second render changes nothing: the files are what memory has.
	f.repo(func(r *git.Repository) {
		out, err := f.svc.render(f.ctx, f.tm, r, false)
		if err != nil || len(out.Files) != 0 {
			t.Errorf("render after the move: %v %v", out.Files, err)
		}
	})
}

func TestCommitters(t *testing.T) {
	f := newFixture(t)
	f.move()
	// A memory tool: one commit by the teammate, with the session.
	ctx := WithCommitter(f.ctx, Committer{By: ByTeammate, Session: "s1", Message: "Remember"})
	fact := f.fact(ctx, "fact", "The office closes at six")
	c := f.head()
	if c.Author.Email != "iris@example.com" || c.Message != "Remember\n\nSession: s1\n" {
		t.Fatalf("tool commit by %s: %q", c.Author.Email, c.Message)
	}
	if !strings.Contains(f.file(memfile.Inbox), "- The office closes at six <!-- kind=fact source=inferred") {
		t.Fatalf("inbox:\n%s", f.file(memfile.Inbox))
	}
	if got := f.live()["The office closes at six"]; got.ID != fact.ID || got.RepoPath != memfile.Inbox {
		t.Fatalf("the row: %+v", got)
	}
	// The user, in the UI.
	ctx = WithCommitter(f.ctx, Committer{By: ByUser})
	if _, err := f.mem.UpdateFact(ctx, f.env, fact.ID, memory.FactInput{Kind: "fact", Text: "The office closes at seven"}, memory.UserOrigin); err != nil {
		t.Fatal(err)
	}
	if c := f.head(); c.Author.Email != "pat@example.com" || c.Message != "Edit memory\n" {
		t.Fatalf("user commit by %s: %q", c.Author.Email, c.Message)
	}
	// Extraction: one commit for the run, never one per fact.
	before := f.head().Hash
	ctx, done := f.svc.Batch(f.ctx, Committer{By: ByMemory, Session: "s2", Source: SourceInferred})
	for _, text := range []string{"Lunch is at noon", "The printer is on floor two", "Tea is in the kitchen"} {
		f.fact(ctx, "fact", text)
	}
	if f.head().Hash != before {
		t.Fatal("a batch committed before it ended")
	}
	if err := done(f.ctx); err != nil {
		t.Fatal(err)
	}
	c = f.head()
	if c.Author.Email != studiorepo.Memory.Email || c.Message != "Remember what a session taught\n\nSession: s2\nSource: inferred\n" {
		t.Fatalf("extraction commit by %s: %q", c.Author.Email, c.Message)
	}
	if p, _ := c.Parent(0); p.Hash != before {
		t.Fatal("more than one commit for the run")
	}
	// A dream's run says consolidation.
	ctx, done = f.svc.Batch(f.ctx, Committer{By: ByMemory, Source: SourceConsolidation})
	if _, err := f.mem.SetFactStatus(ctx, f.env, fact.ID, memory.StatusRetracted); err != nil {
		t.Fatal(err)
	}
	if err := done(f.ctx); err != nil {
		t.Fatal(err)
	}
	if c := f.head(); c.Message != "Tidy memory\n\nSource: consolidation\n" || strings.Contains(f.file(memfile.Inbox), "seven") {
		t.Fatalf("dream commit: %q\n%s", c.Message, f.file(memfile.Inbox))
	}
}

func TestPushReindexesChangedFiles(t *testing.T) {
	f := newFixture(t)
	f.fact(f.ctx, "fact", "Answers stay short")
	f.page("topic/shop", "Shop", "The shop sells tea.")
	f.move()
	// Tamper with the row of a file the push won't touch: a full scan would set it back.
	if _, err := f.st.DB().Exec("UPDATE memory_pages SET title = 'Tampered' WHERE slug = 'topic/shop'"); err != nil {
		t.Fatal(err)
	}
	teammate := object.Signature{Name: "Iris", Email: "iris@example.com"}
	f.push(teammate, "Notes\n\nSession: s9", map[string]string{
		memfile.Inbox:             "# Inbox\n\n- Answers stay short and kind\n- Coffee is free <!-- kind=decision -->\n",
		"memory/topic/deploys.md": "---\ntitle: Deploys\nkind: topic\n---\nWe ship on Tuesdays.\n\n- Ship with make ship <!-- kind=procedure source=verified -->\n",
	})
	live := f.live()
	if _, ok := live["Answers stay short"]; ok {
		t.Error("the changed fact kept its old text")
	}
	coffee := live["Coffee is free"]
	if coffee.Kind != "decision" || coffee.Tier != memory.TierInferred || coffee.AuthorTeammate != "iris" || coffee.RepoPath != memfile.Inbox {
		t.Errorf("pushed fact: %+v", coffee)
	}
	if ship := live["Ship with make ship"]; ship.Tier != memory.TierVerified || ship.RepoPath != "memory/topic/deploys.md" {
		t.Errorf("page fact: %+v", ship)
	}
	if titles := f.pageTitles(); titles["topic/shop"] != "Tampered" || titles["topic/deploys"] != "Deploys" {
		t.Errorf("pages: %v", titles)
	}
	// The user's commit: what it adds without a source= is the user's word.
	f.push(studiorepo.User, "Edit memory", map[string]string{memfile.Inbox: "# Inbox\n\n- Coffee is free <!-- kind=decision -->\n- Tea is free too\n"})
	if tea := f.live()["Tea is free too"]; tea.Tier != memory.TierUser {
		t.Errorf("user's fact: %+v", tea)
	}
	if _, ok := f.live()["Answers stay short and kind"]; ok {
		t.Error("a removed line stayed in memory")
	}
	// Removing a page file drops its page; its facts leave with the file.
	f.push(teammate, "Drop", map[string]string{"memory/topic/deploys.md": "<deleted>"})
	if _, ok := f.pageTitles()["topic/deploys"]; ok {
		t.Error("the page stayed after its file went")
	}
	if _, ok := f.live()["Ship with make ship"]; ok {
		t.Error("the page's fact stayed")
	}
}

func TestRefusedCommitReverts(t *testing.T) {
	f := newFixture(t)
	f.move()
	f.repos.refuse = true
	_, err := f.mem.CreateFact(f.ctx, f.env, memory.FactInput{Scope: memory.TeammateScope("iris"), Kind: "fact", Text: "Refused fact"}, memory.UserOrigin)
	if !errors.Is(err, memory.ErrInvalid) || !strings.Contains(err.Error(), "refuse") {
		t.Fatalf("err: %v", err)
	}
	if _, ok := f.live()["Refused fact"]; ok {
		t.Fatal("the refused fact stayed in memory")
	}
}

func TestMoveGate(t *testing.T) {
	if !Holds(Score{RecallAt5: 0.9, MRR: 0.8}, Score{RecallAt5: 0.89, MRR: 0.78}) {
		t.Error("within the slack holds")
	}
	if Holds(Score{RecallAt5: 0.9, MRR: 0.8}, Score{RecallAt5: 0.88, MRR: 0.8}) {
		t.Error("more than the slack holds")
	}
	if !Holds(Score{RecallAt5: 1, MRR: 1}, Score{RecallAt5: 1, MRR: 0.962}) {
		t.Error("a near tie in MRR blocks the move")
	}

	f := newFixture(t)
	for _, text := range []string{"Deploy the shop with make ship", "Answers stay short and plain", "The staging port is eighty eighty",
		"Lunch happens at noon daily", "Printer stands on floor two", "Backups finish before sunrise every night",
		"Invoices leave on the first Monday", "Visitors sign in at reception desk", "Plants get water every Thursday",
		"Parking spots belong to the night shift"} {
		f.fact(f.ctx, "fact", text)
	}
	// A fact the files can't hold: credential-like text, which the database took. The files
	// lose it, so recall doesn't hold.
	f.fact(f.ctx, "fact", "Token sk-abcdefghijklmnopqrstuvwx opens the vault")
	res, err := f.svc.Move(f.ctx, f.tm)
	if !errors.Is(err, ErrDoesNotHold) || res.Holds || res.TooLittle || res.InFiles.RecallAt5 >= res.Database.RecallAt5 {
		t.Fatalf("move: %v %+v", err, res)
	}
	if len(res.Notes) != 1 || !strings.Contains(res.Notes[0], "1 fact looks like credentials") {
		t.Errorf("notes: %q", res.Notes)
	}
	if f.teammate().MemoryStorage != store.MemoryInDatabase || strings.HasPrefix(f.head().Message, "Move") {
		t.Fatal("a failed check moved")
	}
	last, err := f.svc.LastCheck(f.ctx, f.tm)
	if err != nil || last == nil || last.Holds || last.Queries != res.Queries {
		t.Fatalf("last check: %+v %v", last, err)
	}
	t.Logf("not holding: database R@5 %.3f MRR %.3f, files R@5 %.3f MRR %.3f, misses %+v",
		res.Database.RecallAt5, res.Database.MRR, res.InFiles.RecallAt5, res.InFiles.MRR, res.Misses)

	// An open conflict keeps it from moving too.
	if _, err := f.st.DB().Exec(`DELETE FROM memory_facts WHERE text LIKE 'Token%'`); err != nil {
		t.Fatal(err)
	}
	a := f.fact(f.ctx, "fact", "The shop opens at nine", func(in *memory.FactInput) { in.Attribute = "shop.opens" })
	b := f.fact(f.ctx, "fact", "The shop opens at ten", func(in *memory.FactInput) { in.Attribute = "shop.opens" })
	if _, err := f.st.DB().Exec(`INSERT INTO memory_conflicts (id, environment_id, fact_a, fact_b, verdict, status, created_at)
		VALUES ('c1', ?, ?, ?, 'contradiction', 'open', 0)`, f.env, a.ID, b.ID); err != nil {
		t.Fatal(err)
	}
	res, err = f.svc.Check(f.ctx, f.tm)
	if err != nil || res.Holds || len(res.Problems) != 1 || !strings.Contains(res.Problems[0], "open conflict") {
		t.Fatalf("check with a conflict: %v %+v", err, res)
	}
}

func TestMoveBack(t *testing.T) {
	f := newFixture(t)
	old := f.fact(f.ctx, "fact", "Answers stay short")
	f.move()
	f.fact(WithCommitter(f.ctx, Committer{By: ByUser}), "fact", "Learned after the move")
	if err := f.svc.MoveBack(f.ctx, f.teammate()); err != nil {
		t.Fatal(err)
	}
	f.tm = f.teammate()
	if f.tm.MemoryStorage != store.MemoryInDatabase {
		t.Fatal("not switched back")
	}
	live := f.live()
	if len(live) != 1 || live["Answers stay short"].ID != old.ID {
		t.Fatalf("after the way back: %+v", live)
	}
	// The files stay, as notes; a write no longer commits.
	head := f.head().Hash
	f.fact(f.ctx, "fact", "Back in the database")
	if f.head().Hash != head || !strings.Contains(f.file(memfile.Inbox), "Learned after the move") {
		t.Fatal("the files changed after the way back")
	}
	// And forward again: the files become what the database has now.
	f.move()
	inbox := f.file(memfile.Inbox)
	if strings.Contains(inbox, "Learned after the move") || !strings.Contains(inbox, "Back in the database") {
		t.Fatalf("inbox after moving again:\n%s", inbox)
	}
}

func TestSharedCopy(t *testing.T) {
	f := newFixture(t)
	if _, err := f.mem.CreateFact(f.ctx, f.env, memory.FactInput{Scope: memory.SharedScope, Kind: "fact", Text: "The team meets on Mondays"}, memory.UserOrigin); err != nil {
		t.Fatal(err)
	}
	if _, err := f.mem.CreatePage(f.ctx, f.env, memory.PageInput{Scope: memory.SharedScope, Slug: "topic/team", Title: "Team", Kind: "topic", Compiled: "Five people."}, memory.UserOrigin); err != nil {
		t.Fatal(err)
	}
	f.move()
	if err := f.svc.RefreshShared(f.ctx, f.tm); err != nil {
		t.Fatal(err)
	}
	c := f.head()
	if c.Author.Email != studiorepo.Studio.Email || !strings.Contains(f.file("memory/shared/topic/team.md"), "Five people.") ||
		!strings.Contains(f.file("memory/shared/inbox.md"), "The team meets on Mondays") {
		t.Fatalf("shared copy by %s", c.Author.Email)
	}
	if err := f.svc.RefreshShared(f.ctx, f.tm); err != nil || f.head().Hash != c.Hash {
		t.Fatalf("a second refresh committed: %v", err)
	}
	// Nobody else may change it.
	var refused *studiorepo.Refused
	f.repo(func(r *git.Repository) {
		_, err := studiorepo.CommitChecked(r, studiorepo.CommitRequest{Files: map[string][]byte{"memory/shared/inbox.md": []byte("x\n")},
			Author: object.Signature{Name: "Iris", Email: "iris@example.com", When: time.Now()}, Message: "x", Memory: true}, nil)
		if !errors.As(err, &refused) {
			t.Errorf("edit of the shared copy: %v", err)
		}
	})
}
