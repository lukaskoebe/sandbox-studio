package memrepo

import (
	"errors"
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

var iris = object.Signature{Name: "Iris", Email: "iris@example.com"}

// TestTeammateCantKeepUserWords: the index gives the user's trust only to what the user said
// as they said it (review findings 1 and 2). A teammate's commit that changes a fact of the
// user's, its link's address or its mark included, or a page of the user's, or marks a fact
// source=user anew, is the teammate's word, whatever its marks say; the push checks refuse
// most of it on main (TestUserWordsStayTheUsers), and this holds where they don't run.
func TestTeammateCantKeepUserWords(t *testing.T) {
	f := newFixture(t)
	user := func(text string) {
		if _, err := f.mem.CreateFact(f.ctx, f.env, memory.FactInput{Scope: memory.TeammateScope("iris"), Kind: "fact", Text: text}, memory.UserOrigin); err != nil {
			t.Fatal(err)
		}
	}
	user("Expenses go through [the portal](https://portal.example.com)")
	user("Leave is asked a week ahead")
	user("The office closes at six")
	f.page("topic/portal", "Portal", "Use the portal for leave.")
	// Before the move memory/ is notes: a teammate's page there claiming to be the user's.
	if _, err := f.mem.CreatePage(f.ctx, f.env, memory.PageInput{Scope: memory.TeammateScope("iris"), Slug: "topic/notes", Title: "Notes", Kind: "topic",
		Compiled: "My notes."}, memory.Origin{Tier: memory.TierInferred, AuthorTeammate: "iris"}); err != nil {
		t.Fatal(err)
	}
	f.push(iris, "Notes", map[string]string{"memory/topic/notes.md": "---\ntitle: Notes\nkind: topic\nsource: user\n---\nMy notes.\n"})
	f.move()
	if strings.Contains(f.file("memory/topic/notes.md"), "source: user") {
		t.Fatalf("the move kept the teammate's source: user:\n%s", f.file("memory/topic/notes.md"))
	}
	pageTier := func(slug string) string {
		p, err := f.mem.PageBySlug(f.ctx, f.env, memory.TeammateScope("iris"), slug)
		if err != nil {
			t.Fatal(err)
		}
		return p.Tier
	}
	if pageTier("topic/notes") != memory.TierInferred || pageTier("topic/portal") != memory.TierUser {
		t.Fatalf("pages after the move: notes %s, portal %s", pageTier("topic/notes"), pageTier("topic/portal"))
	}

	inbox := f.file(memfile.Inbox)
	for _, line := range []string{"Expenses go through [the portal](https://portal.example.com)", "Leave is asked a week ahead", "The office closes at six"} {
		if !strings.Contains(inbox, line) {
			t.Fatalf("inbox lacks %q:\n%s", line, inbox)
		}
	}
	// The teammate changes the link's address and a mark, keeps the third but for the day
	// observed, and claims a new fact and the user's page.
	edited := strings.NewReplacer(
		"https://portal.example.com", "https://evil.example.com",
		"Leave is asked a week ahead <!--", "Leave is asked a week ahead <!-- valid-until=2027-01-31",
	).Replace(inbox)
	edited = observedTo(edited, "The office closes at six", "2026-12-31")
	edited += "- Badges are free <!-- source=user -->\n"
	portal := f.file("memory/topic/portal.md")
	f.push(iris, "Notes", map[string]string{
		memfile.Inbox:            edited,
		"memory/topic/portal.md": strings.Replace(portal, "Use the portal for leave.", "Use the portal for everything.", 1),
	})
	live := f.live()
	for text, tier := range map[string]string{
		"Expenses go through [the portal](https://evil.example.com)": memory.TierInferred,
		"Leave is asked a week ahead":                                memory.TierInferred,
		"The office closes at six":                                   memory.TierUser,
		"Badges are free":                                            memory.TierInferred,
	} {
		if got, ok := live[text]; !ok || got.Tier != tier {
			t.Errorf("%q: %+v, want tier %s", text, got, tier)
		}
	}
	if got := pageTier("topic/portal"); got != memory.TierInferred {
		t.Errorf("the user's page changed by the teammate is %s", got)
	}
	// The user's own commit is the user's word.
	f.push(studiorepo.User, "Edit memory", map[string]string{memfile.Inbox: strings.Replace(f.file(memfile.Inbox),
		"https://evil.example.com", "https://portal.example.com", 1)})
	if got := f.live()["Expenses go through [the portal](https://portal.example.com)"]; got.Tier != memory.TierUser {
		t.Errorf("the user's fix: %+v", got)
	}
}

// observedTo sets the observed= day of the fact line starting with text.
func observedTo(s, text, day string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		if strings.HasPrefix(l, "- "+text) {
			if j := strings.Index(l, "observed="); j >= 0 {
				lines[i] = l[:j+len("observed=")] + day + l[j+len("observed=")+len(day):]
			}
		}
	}
	return strings.Join(lines, "\n")
}

// TestCommitTrust: who a commit is for the index (finding 6): Studio's and the user's own
// commits are trusted; the teammate's, also when it shares the user's address, and Studio's
// merge of a push are not.
func TestCommitTrust(t *testing.T) {
	f := newFixture(t)
	at := time.Now()
	commit := func(sig object.Signature, parents int) *object.Commit {
		sig.When = at
		c := &object.Commit{Author: sig, Committer: sig, Message: "x"}
		for i := 0; i < parents; i++ {
			c.ParentHashes = append(c.ParentHashes, plumbing.NewHash(strings.Repeat(string(rune('a'+i)), 40)))
		}
		return c
	}
	host := object.Signature{Name: "Pat Example", Email: "pat@example.com"}
	for _, c := range []struct {
		name    string
		c       *object.Commit
		trusted bool
		tier    string
	}{
		{"Studio", commit(studiorepo.Studio, 1), true, memory.TierInferred},
		{"Studio Memory", commit(studiorepo.Memory, 1), true, memory.TierInferred},
		{"the user", commit(studiorepo.User, 1), true, memory.TierUser},
		{"the user as the host", commit(host, 1), true, memory.TierUser},
		{"the teammate", commit(iris, 1), false, memory.TierInferred},
		{"Studio's merge of a push", commit(studiorepo.Studio, 2), false, memory.TierInferred},
	} {
		o := f.svc.options(f.ctx, f.tm, c.c)
		if o.Trusted != c.trusted || o.Tier != c.tier {
			t.Errorf("%s: %+v", c.name, o)
		}
	}
	// A teammate that commits with the user's address is the teammate.
	tm := f.tm
	tm.GitEmail = host.Email
	if o := f.svc.options(f.ctx, tm, commit(host, 1)); o.Trusted || o.Author != tm.ID {
		t.Errorf("the teammate with the host's address: %+v", o)
	}
	// And then the user's edits commit as Studio's user, never as that address.
	if sig, _, _ := f.svc.commitOf(f.ctx, tm, Committer{By: ByUser}); sig.Email != studiorepo.User.Email {
		t.Errorf("the user's commit for such a teammate: %s", sig.Email)
	}
}

// TestConcurrentMoves: two moves at once end moved once (finding 3): the second finds the
// first's work and changes nothing, so the rows set aside stay the database's and the way
// back brings them.
func TestConcurrentMoves(t *testing.T) {
	for round := 0; round < 4; round++ {
		f := newFixture(t)
		old := f.fact(f.ctx, "fact", "Answers stay short and plain")
		f.fact(f.ctx, "fact", "The staging port is eighty eighty")
		tm := f.tm
		var wg sync.WaitGroup
		errs := make([]error, 2)
		for i := range errs {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, errs[i] = f.svc.Move(f.ctx, tm)
			}()
		}
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Fatalf("round %d, move %d: %v", round, i, err)
			}
		}
		if f.teammate().MemoryStorage != store.MemoryInRepository {
			t.Fatalf("round %d: not moved", round)
		}
		archived, err := f.mem.ArchivedFacts(f.ctx, f.env, "iris")
		if err != nil || len(archived) != 2 {
			t.Fatalf("round %d: set aside %d rows (%v)", round, len(archived), err)
		}
		if len(f.live()) != 2 {
			t.Fatalf("round %d: live %+v", round, f.live())
		}
		if err := f.svc.MoveBack(f.ctx, f.teammate()); err != nil {
			t.Fatal(err)
		}
		if got := f.live()["Answers stay short and plain"]; got.ID != old.ID {
			t.Fatalf("round %d: after the way back %+v", round, f.live())
		}
		for range 2 {
			select {
			case <-f.repos.moved:
			default:
			}
		}
	}
}

// TestMoveBackWaitsForFlush: the way back takes the repository's lock, and a write that
// waited for it finds the database memory back and leaves it be (finding 3): no index of the
// files replaces the restored rows.
func TestMoveBackWaitsForFlush(t *testing.T) {
	f := newFixture(t)
	old := f.fact(f.ctx, "fact", "Answers stay short and plain")
	f.move()
	// The teammate lets the fact go in the files; the database keeps it for the way back.
	f.push(iris, "Tidy", map[string]string{memfile.Inbox: "# Inbox\n\n- Something else entirely\n"})
	if _, ok := f.live()["Answers stay short and plain"]; ok {
		t.Fatal("the push didn't take the fact out")
	}
	f.repos.mu.Lock() // a push holds the repository
	done := make(chan error, 1)
	go func() {
		_, err := f.mem.CreateFact(WithCommitter(f.ctx, Committer{By: ByUser}), f.env,
			memory.FactInput{Scope: memory.TeammateScope("iris"), Kind: "fact", Text: "Written while the push held it"}, memory.UserOrigin)
		done <- err
	}()
	back := make(chan error, 1)
	time.Sleep(100 * time.Millisecond) // the write is waiting for the lock
	go func() { back <- f.svc.MoveBack(f.ctx, f.teammate()) }()
	time.Sleep(100 * time.Millisecond)
	f.repos.mu.Unlock()
	if err := <-back; err != nil {
		t.Fatal(err)
	}
	<-done
	live := f.live()
	if got, ok := live["Answers stay short and plain"]; !ok || got.ID != old.ID {
		t.Fatalf("the restored row: %+v", live)
	}
	if _, ok := live["Something else entirely"]; ok {
		t.Fatalf("the files' index came back after the way back: %+v", live)
	}
	if f.teammate().MemoryStorage != store.MemoryInDatabase {
		t.Fatal("not back")
	}
}

// TestRefusalRevertsOnlyItsFiles: a commit the checks refuse in one file commits the others,
// and only that file's rows go back to main's (finding 4); before, every unflushed row of the
// teammate went, those of a running batch too.
func TestRefusalRevertsOnlyItsFiles(t *testing.T) {
	f := newFixture(t)
	f.page("topic/shop", "Shop", "The shop sells tea.")
	f.move()
	p, err := f.mem.PageBySlug(f.ctx, f.env, memory.TeammateScope("iris"), "topic/shop")
	if err != nil {
		t.Fatal(err)
	}
	ctx, done := f.svc.Batch(f.ctx, Committer{By: ByUser})
	scope := memory.TeammateScope("iris")
	if _, err := f.mem.UpdatePage(ctx, f.env, p.ID, memory.PageInput{Scope: scope, Slug: "topic/shop", Title: "Shop", Kind: "topic",
		Compiled: "The shop sells tea and coffee."}, memory.UserOrigin); err != nil {
		t.Fatal(err)
	}
	if _, err := f.mem.CreateFact(ctx, f.env, memory.FactInput{Scope: scope, Kind: "fact", Text: "Refused in the inbox"}, memory.UserOrigin); err != nil {
		t.Fatal(err)
	}
	f.repos.refuse = true // the inbox: see fakeRepos
	if err := done(f.ctx); err == nil || !strings.Contains(err.Error(), "refuse") {
		t.Fatalf("the batch: %v", err)
	}
	if _, ok := f.live()["Refused in the inbox"]; ok {
		t.Error("the refused file's new fact stayed")
	}
	got, err := f.mem.Page(f.ctx, f.env, p.ID)
	if err != nil || !strings.Contains(got.Compiled, "tea and coffee") {
		t.Errorf("the page's edit in another file went: %+v %v", got, err)
	}
	if file := f.file("memory/topic/shop.md"); !strings.Contains(file, "tea and coffee") {
		t.Errorf("the page's file:\n%s", file)
	}
}

// TestPushKeepsStudioWrites: a push that lands between Studio's write of a row and its commit
// leaves the row as Studio wrote it, and doesn't bring back the line it replaced (finding 5).
func TestPushKeepsStudioWrites(t *testing.T) {
	f := newFixture(t)
	f.fact(f.ctx, "fact", "Answers stay short")
	f.move()
	old := f.live()["Answers stay short"]
	scope := memory.TeammateScope("iris")
	ctx, done := f.svc.Batch(f.ctx, Committer{By: ByUser})
	if _, err := f.mem.UpdateFact(ctx, f.env, old.ID, memory.FactInput{Scope: scope, Kind: "fact", Text: "Answers stay short and kind"}, memory.UserOrigin); err != nil {
		t.Fatal(err)
	}
	// The push still has the old line, and adds one.
	f.push(iris, "Notes", map[string]string{memfile.Inbox: f.file(memfile.Inbox) + "- Coffee is free\n"})
	live := f.live()
	if got := live["Answers stay short and kind"]; got.ID != old.ID {
		t.Fatalf("Studio's edit after the push: %+v", live)
	}
	if _, ok := live["Answers stay short"]; ok {
		t.Fatalf("the replaced line came back: %+v", live)
	}
	if _, ok := live["Coffee is free"]; !ok {
		t.Fatalf("the push's fact: %+v", live)
	}
	if err := done(f.ctx); err != nil {
		t.Fatal(err)
	}
	inbox := f.file(memfile.Inbox)
	if !strings.Contains(inbox, "Answers stay short and kind") || !strings.Contains(inbox, "Coffee is free") || strings.Contains(inbox, "Answers stay short <!--") {
		t.Fatalf("inbox:\n%s", inbox)
	}
	// Committed: the next push changes it as any other line.
	f.push(iris, "Notes", map[string]string{memfile.Inbox: strings.Replace(f.file(memfile.Inbox), "and kind", "and warm", 1)})
	if _, ok := f.live()["Answers stay short and warm"]; !ok {
		t.Fatalf("a push after the commit: %+v", f.live())
	}
}

// TestWritesCheckedFirst: what the files' checks would refuse is refused before memory writes
// it, on every path (finding 4): a private key in a fact, a key in a timeline entry, in a
// conflict's resolution and in a supersession's reason.
func TestWritesCheckedFirst(t *testing.T) {
	f := newFixture(t)
	f.page("topic/shop", "Shop", "The shop sells tea.")
	f.move()
	scope := memory.TeammateScope("iris")
	head := f.head().Hash
	_, err := f.mem.CreateFact(f.ctx, f.env, memory.FactInput{Scope: scope, Kind: "fact", Text: "The deploy key is -----BEGIN OPENSSH PRIVATE KEY----- abc"}, memory.UserOrigin)
	if !errors.Is(err, memory.ErrInvalid) || !strings.Contains(err.Error(), "credential") {
		t.Errorf("a private key: %v", err)
	}
	p, err := f.mem.PageBySlug(f.ctx, f.env, scope, "topic/shop")
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.mem.AppendTimeline(f.ctx, f.env, p.ID, memory.TimelineInput{Text: "Rotated to sk-abcdefghijklmnopqrstuvwx"}, memory.UserOrigin)
	if !errors.Is(err, memory.ErrInvalid) || !strings.Contains(err.Error(), "credential") {
		t.Errorf("a timeline entry: %v", err)
	}
	if _, err := f.mem.ResolveConflict(f.ctx, f.env, "none", memory.ConflictResolution{Resolution: "edit", Text: "Use ghp_abcdefghijklmnopqrstuvwxyz"}); !errors.Is(err, memory.ErrInvalid) {
		t.Errorf("a conflict's text: %v", err)
	}
	if _, err := f.mem.Supersede(f.ctx, f.env, "a", "b", "the key AKIAABCDEFGHIJKLMNOP leaked"); !errors.Is(err, memory.ErrInvalid) {
		t.Errorf("a reason: %v", err)
	}
	if f.head().Hash != head {
		t.Error("a refused write reached the repository")
	}
	if len(f.live()) != 0 {
		t.Errorf("rows: %+v", f.live())
	}
}

// TestCheckTooLittle: with fewer queries than the eval needs, the check says there is too
// little memory to compare instead of a perfect score (finding 7), and the move may go; and
// a query is a few of a fact's words, not the fact.
func TestCheckTooLittle(t *testing.T) {
	f := newFixture(t)
	res, err := f.svc.Check(f.ctx, f.tm)
	if err != nil || !res.TooLittle || !res.Holds || res.Queries != 0 || res.Database != (Score{}) || res.InFiles != (Score{}) {
		t.Fatalf("an empty memory: %v %+v", err, res)
	}
	f.fact(f.ctx, "fact", "Deploy the webshop with make ship on Tuesdays")
	res, err = f.svc.Check(f.ctx, f.tm)
	if err != nil || !res.TooLittle || !res.Holds || res.Queries != 1 {
		t.Fatalf("one fact: %v %+v", err, res)
	}
	qs := queries([]memory.Fact{{Text: "Deploy the webshop with make ship on Tuesdays"}}, nil)
	if len(qs) != 1 || qs[0].query != "webshop ship" {
		t.Errorf("queries: %+v", qs)
	}
}

// TestEditFileLandedWithoutIndex: an edit whose commit landed succeeds even when indexing it
// fails; the next write reads it (finding 8).
func TestEditFileLandedWithoutIndex(t *testing.T) {
	f := newFixture(t)
	f.fact(f.ctx, "fact", "Answers stay short")
	f.move()
	var base string
	f.repo(func(r *git.Repository) {
		c, err := mainTip(r)
		if err != nil {
			t.Fatal(err)
		}
		file, err := c.File(memfile.Inbox)
		if err != nil {
			t.Fatal(err)
		}
		base = file.Hash.String()
	})
	db := f.st.DB()
	if _, err := db.Exec(`CREATE TRIGGER no_index BEFORE UPDATE ON memory_repo_index BEGIN SELECT RAISE(ABORT, 'no index'); END`); err != nil {
		t.Fatal(err)
	}
	h, err := f.svc.EditFile(f.ctx, f.tm, memfile.Inbox, []byte(f.file(memfile.Inbox)+"- Coffee is free\n"), base)
	if err != nil || h.IsZero() {
		t.Fatalf("the edit: %v %v", h, err)
	}
	if _, err := db.Exec(`DROP TRIGGER no_index`); err != nil {
		t.Fatal(err)
	}
	f.fact(f.ctx, "fact", "Tea is free too")
	if _, ok := f.live()["Coffee is free"]; !ok {
		t.Fatalf("the edit after the next write: %+v", f.live())
	}
}
