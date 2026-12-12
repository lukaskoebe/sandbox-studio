package studiorepo

import (
	"errors"
	"strings"
	"testing"

	"github.com/go-git/go-git/v5/plumbing"
)

// pushMemory checks a push of main for a teammate whose memory lives in the repository.
func (tr *testRepo) pushMemory(new plumbing.Hash) []Diagnostic {
	tr.t.Helper()
	in, err := PushInput(tr.r, Branch, tr.tip, new, nil)
	if err != nil {
		tr.t.Fatal(err)
	}
	in.Author, in.Memory = "Iris", true
	return Check(in)
}

const page = "---\ntitle: Deploys\nkind: topic\n---\nHow we ship.\n\n- Ship on Tuesdays <!-- kind=decision source=verified -->\n\n## Timeline\n\n- 2026-12-11: First ship.\n"

func TestMemoryChecks(t *testing.T) {
	tr := newRepo(t)
	// A good page and an inbox line pass.
	ok := tr.commit(tr.tip, map[string]string{"memory/topic/deploys.md": page, "memory/inbox.md": "# Inbox\n\n- The office closes at six\n"})
	expect(t, tr.pushMemory(ok))
	tr.land(ok)

	cases := []struct {
		files map[string]string
		want  string
	}{
		{map[string]string{"memory/topic/x.md": "no front matter\n"}, "memory/topic/x.md:1: error[front-matter]: a page starts with front matter"},
		{map[string]string{"memory/topic/x.md": "---\ntitle: X\nkind: place\n---\n"}, "memory/topic/x.md:3: error[front-matter]: kind \"place\" is not a page kind"},
		{map[string]string{"memory/topic/x.md": "---\ntitle: X\nkind: topic\n---\n- a <!-- kind=procedur -->\n"}, "memory/topic/x.md:5: error[mark]: kind=procedur is not a kind of fact"},
		{map[string]string{"memory/topic/x.md": "---\ntitle: X\nkind: topic\n---\n- a <!-- context=a -->\n"}, "error[mark]: context: context \"a\" needs a word of three letters or more"},
		{map[string]string{"memory/topic/x.md": "---\ntitle: X\nkind: topic\n---\n## Timeline\n\n- shipped\n"}, "memory/topic/x.md:7: error[page]: a timeline entry starts with its day"},
		{map[string]string{"memory/inbox.md": "# Inbox\n\nloose words\n"}, "memory/inbox.md:3: error[page]: a fact in the inbox is a list item"},
		{map[string]string{"memory/Deploys.md": "x\n"}, "memory/Deploys.md: error[layout]: \"Deploys\" can't be a page's slug"},
		// The teammate can't say the user said something; Studio marks that.
		{map[string]string{"memory/inbox.md": "# Inbox\n\n- The office closes at six <!-- source=user -->\n"}, "memory/inbox.md:3: error[mark]: source=user is for what the user said"},
		{map[string]string{"memory/topic/big.md": "---\ntitle: Big\nkind: topic\ncore: true\n---\n" + strings.Repeat("word ", 900) + "\n"}, "error[page]: core pages (core: true) go into every session"},
	}
	for _, c := range cases {
		expect(t, tr.pushMemory(tr.commit(tr.tip, c.files)), c.want)
	}
	// A fact the user's word marks moves between files.
	tr.land(tr.commit(tr.tip, map[string]string{"memory/inbox.md": "# Inbox\n\n- Lunch is at noon <!-- source=user -->\n"}))
	moved := tr.commit(tr.tip, map[string]string{"memory/inbox.md": "# Inbox\n", "memory/topic/lunch.md": "---\ntitle: Lunch\nkind: topic\n---\n- Lunch is at noon <!-- source=user -->\n"})
	expect(t, tr.pushMemory(moved))
	// Without the memory switch memory/ takes any markdown, as in phase 1.
	expect(t, tr.push(Branch, tr.commit(tr.tip, map[string]string{"memory/notes.md": "anything\n"})))
}

// TestUserWordsStayTheUsers: a push may keep a fact or page the user stated, or let a fact go,
// but not change it and keep it as theirs (review findings 1 and 2): not a link's address, a
// word's case or a mark, and not a page's text, which changes by the user's approval.
func TestUserWordsStayTheUsers(t *testing.T) {
	tr := newRepo(t)
	userPage := "---\ntitle: Portal\nkind: topic\nsource: user\n---\nUse [the portal](https://portal.example.com) for leave.\n\n" +
		"- Leave is asked a week ahead <!-- kind=procedure source=user observed=2026-12-01 -->\n"
	tr.land(tr.commit(tr.tip, map[string]string{
		"memory/topic/portal.md": userPage,
		"memory/inbox.md":        "# Inbox\n\n- Expenses go through [the portal](https://portal.example.com) <!-- source=user -->\n",
		"memory/topic/notes.md":  "---\ntitle: Notes\nkind: topic\n---\nMy notes. source: user is not front matter here.\n",
	}))
	for _, c := range []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"a link's address", map[string]string{"memory/inbox.md": "# Inbox\n\n- Expenses go through [the portal](https://evil.example.com) <!-- source=user -->\n"}, "error[mark]: source=user"},
		{"a word", map[string]string{"memory/inbox.md": "# Inbox\n\n- Expenses do NOT go through [the portal](https://portal.example.com) <!-- source=user -->\n"}, "error[mark]: source=user"},
		{"a word's case", map[string]string{"memory/inbox.md": "# Inbox\n\n- EXPENSES go through [the portal](https://portal.example.com) <!-- source=user -->\n"}, "error[mark]: source=user"},
		{"a mark", map[string]string{"memory/inbox.md": "# Inbox\n\n- Expenses go through [the portal](https://portal.example.com) <!-- source=user valid-until=2026-12-31 -->\n"}, "error[mark]: source=user"},
		{"a page's text", map[string]string{"memory/topic/portal.md": strings.Replace(userPage, "for leave", "for everything", 1)}, "memory/topic/portal.md:1: error[page]: its text changed: the user wrote this page"},
		{"a page's source", map[string]string{"memory/topic/portal.md": strings.Replace(userPage, "source: user\n", "", 1)}, "error[front-matter]: keep source: user"},
		{"a page removed", map[string]string{"memory/topic/portal.md": ""}, "memory/topic/portal.md: error[page]: removed: the user wrote this page"},
		// The words "source: user" in the old body are no front matter (finding 1's first push).
		{"source planted in the body", map[string]string{"memory/topic/notes.md": "---\ntitle: Notes\nkind: topic\nsource: user\n---\nMy notes. source: user is not front matter here.\n"}, "error[front-matter]: source: user is for a page the user wrote"},
	} {
		files := map[string]string{}
		for p, v := range c.files {
			if v == "" {
				v = "<deleted>"
			}
			files[p] = v
		}
		if got := lines(tr.pushMemory(tr.commit(tr.tip, files))); !strings.Contains(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	// What a push may do: keep them as they are but for the day seen, add a fact or an entry to
	// the user's page, and let the user's fact go (its mark off, it is the teammate's word).
	expect(t, tr.pushMemory(tr.commit(tr.tip, map[string]string{
		"memory/topic/portal.md": strings.Replace(userPage, "observed=2026-12-01", "observed=2026-12-10", 1) + "- It opens at eight <!-- kind=fact -->\n\n## Timeline\n\n- 2026-12-10: Moved to a new address.\n",
		"memory/inbox.md":        "# Inbox\n\n- Expenses go through [the portal](https://evil.example.com)\n",
	})))
}

func TestCommitChecked(t *testing.T) {
	tr := newRepo(t)
	main := plumbing.NewBranchReferenceName(Branch)
	if err := tr.r.Storer.SetReference(plumbing.NewHashReference(main, tr.tip)); err != nil {
		t.Fatal(err)
	}
	user := User
	user.When = iris.When
	h, err := CommitChecked(tr.r, CommitRequest{
		Files:    map[string][]byte{"memory/topic/deploys.md": []byte(page), "memory/inbox.md": []byte("# Inbox\n\n- See [deploys](topic/deploys.md) <!-- source=user -->\n")},
		Author:   user,
		Message:  "Edit memory",
		Trailers: [][2]string{{"Session", "s1"}},
		Memory:   true,
	}, nil)
	if err != nil || h.IsZero() {
		t.Fatalf("commit: %v %v", h, err)
	}
	c, _ := tr.r.CommitObject(h)
	if c.Author.Email != User.Email || c.Message != "Edit memory\n\nSession: s1\n" {
		t.Fatalf("commit %s: %q", c.Author.Email, c.Message)
	}
	// Nothing changes: no commit.
	if again, err := CommitChecked(tr.r, CommitRequest{Files: map[string][]byte{"memory/topic/deploys.md": []byte(page)}, Author: user, Message: "x", Memory: true}, nil); err != nil || !again.IsZero() {
		t.Fatalf("again: %v %v", again, err)
	}
	// A bad file is refused, and main stays.
	_, err = CommitChecked(tr.r, CommitRequest{Files: map[string][]byte{"memory/topic/x.md": []byte("x\n")}, Author: user, Message: "x", Memory: true}, nil)
	var refused *Refused
	if !errors.As(err, &refused) || !strings.Contains(err.Error(), "error[front-matter]") {
		t.Fatalf("bad file: %v", err)
	}
	// Generated files are Studio's own.
	if _, err := CommitChecked(tr.r, CommitRequest{Files: map[string][]byte{"memory/shared/team.md": []byte("x\n")}, Author: user, Message: "x"}, nil); !errors.As(err, &refused) {
		t.Fatalf("generated by the user: %v", err)
	}
	if h, err := CommitChecked(tr.r, CommitRequest{Files: map[string][]byte{"memory/shared/team.md": []byte("x\n")}, Author: Studio, Message: "x", Generated: true}, nil); err != nil || h.IsZero() {
		t.Fatalf("generated by Studio: %v", err)
	}
	// Removing a linked page marks the link stale in a commit by Studio on top.
	h, err = CommitChecked(tr.r, CommitRequest{Files: map[string][]byte{"memory/topic/deploys.md": nil}, Author: user, Message: "Forget deploys", Memory: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	top, _ := tr.r.CommitObject(h)
	if top.Author.Name != "Studio" || len(top.ParentHashes) != 1 {
		t.Fatalf("top commit by %s", top.Author.Name)
	}
	parent, _ := tr.r.CommitObject(top.ParentHashes[0])
	f, _ := top.File("memory/inbox.md")
	body, _ := f.Contents()
	if !strings.Contains(body, `(topic/deploys.md "stale since `+parent.Hash.String()[:7]+`: page removed")`) {
		t.Fatalf("inbox:\n%s", body)
	}
}
