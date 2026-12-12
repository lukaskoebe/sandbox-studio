package memrepo

import (
	"strings"
	"testing"
	"time"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/lukaskoebe/sandbox-studio/internal/memfile"
	"github.com/lukaskoebe/sandbox-studio/internal/memory"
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
