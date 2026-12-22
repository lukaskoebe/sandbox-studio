package gitreview

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// callTool runs one of the git tools for sb and returns its result as JSON text.
func callTool(t *testing.T, h *harness, sb store.Sandbox, name, args string) (string, error) {
	t.Helper()
	for _, tool := range h.svc.Tools() {
		if tool.Def.Name != name {
			continue
		}
		res, err := tool.Handle(h.ctx, sb, json.RawMessage(args))
		if err != nil {
			return "", err
		}
		b, _ := json.Marshal(res)
		return string(b), nil
	}
	t.Fatalf("no tool %s", name)
	return "", nil
}

func TestPushStatusFollowsTheReview(t *testing.T) {
	h := newHarness(t)
	g := h.guest(t, h.env.ID, "one")
	repo := g.clone(t)
	commitFile(t, repo, "x.txt", "x\n", "Add x")
	if err := push(repo, "refs/heads/main:refs/heads/main", false); err != nil {
		t.Fatalf("push: %v", err)
	}
	out, err := callTool(t, h, g.sb, "git_push_status", `{}`)
	if err != nil || !strings.Contains(out, `"state":"pending"`) || !strings.Contains(out, `"branch":"main"`) || !strings.Contains(out, `"repository":"owner/repo"`) {
		t.Fatalf("push status while pending = %s, %v", out, err)
	}
	a := h.approvals(t, KindPush, store.StatusPending)[0]
	h.decide(t, a, integrations.Deny, "please add tests")
	out, err = callTool(t, h, g.sb, "git_push_status", `{"limit":1}`)
	if err != nil || !strings.Contains(out, `"state":"rejected"`) || !strings.Contains(out, `"note":"please add tests"`) {
		t.Fatalf("push status after rejection = %s, %v", out, err)
	}
	// Another sandbox of the environment sees none of these pushes.
	other := h.guest(t, h.env.ID, "two")
	out, err = callTool(t, h, other.sb, "git_push_status", `{}`)
	if err != nil || out != `{"pushes":[]}` {
		t.Fatalf("another sandbox's push status = %s, %v", out, err)
	}
	if _, err := callTool(t, h, g.sb, "git_push_status", `{"sandbox":"two"}`); !integrations.IsToolError(err) {
		t.Fatalf("an unknown argument = %v, want a tool error", err)
	}
}

func TestPullRequestStatusReadsTheStoredRecord(t *testing.T) {
	h := newHarness(t)
	g := h.guest(t, h.env.ID, "one")
	repo := g.clone(t)
	commitFile(t, repo, "a.txt", "a\n", "Add a")
	if _, err := callTool(t, h, g.sb, "git_pull_request_status", `{"branch":"feature"}`); !integrations.IsToolError(err) {
		t.Fatalf("status of a branch never pushed = %v, want a tool error", err)
	}
	if err := push(repo, "refs/heads/main:refs/heads/feature", false); err != nil {
		t.Fatalf("push: %v", err)
	}
	out, err := callTool(t, h, g.sb, "git_pull_request_status", `{"branch":"feature"}`)
	if err != nil || !strings.Contains(out, `"pushState":"pending"`) || !strings.Contains(out, `"pullRequest":{"status":"none"}`) {
		t.Fatalf("status while the push waits = %s, %v", out, err)
	}
	h.decide(t, h.approvals(t, KindPush, store.StatusPending)[0], integrations.Allow, "")
	out, err = callTool(t, h, g.sb, "git_pull_request_status", `{"branch":"feature"}`)
	if err != nil || !strings.Contains(out, `"status":"awaiting approval"`) {
		t.Fatalf("status while the pull request waits = %s, %v", out, err)
	}
	h.decide(t, h.approvals(t, KindPR, store.StatusPending)[0], integrations.Allow, "")
	out, err = callTool(t, h, g.sb, "git_pull_request_status", `{"branch":"feature","repository":"owner/repo"}`)
	if err != nil || !strings.Contains(out, `"status":"opened"`) || !strings.Contains(out, `"url":"`) {
		t.Fatalf("status once opened = %s, %v", out, err)
	}
	if _, err := callTool(t, h, g.sb, "git_pull_request_status", `{"branch":"feature","forge":"elsewhere"}`); !integrations.IsToolError(err) {
		t.Fatalf("status for another forge = %v, want a tool error", err)
	}
}

func TestPullRequestCreateProposesOneForAPushedBranch(t *testing.T) {
	h := newHarness(t)
	g := h.guest(t, h.env.ID, "one")
	repo := g.clone(t)
	commitFile(t, repo, "a.txt", "a\n", "Add a")
	args := `{"branch":"feature","title":"Add a, tested","body":"Adds a."}`
	if _, err := callTool(t, h, g.sb, "git_pull_request_create", args); !integrations.IsToolError(err) {
		t.Fatalf("a branch never pushed = %v, want a tool error", err)
	}
	if err := push(repo, "refs/heads/main:refs/heads/feature", false); err != nil {
		t.Fatalf("push: %v", err)
	}
	if _, err := callTool(t, h, g.sb, "git_pull_request_create", args); !integrations.IsToolError(err) {
		t.Fatalf("a push waiting for review = %v, want a tool error", err)
	}
	// Pushed, and its own proposal declined: the agent proposes another.
	h.decide(t, h.approvals(t, KindPush, store.StatusPending)[0], integrations.Allow, "")
	out, err := callTool(t, h, g.sb, "git_pull_request_create", args)
	if err != nil || !strings.Contains(out, `"status":"awaiting approval"`) {
		t.Fatalf("while the push's own proposal waits = %s, %v", out, err)
	}
	h.decide(t, h.approvals(t, KindPR, store.StatusPending)[0], integrations.Deny, "")
	out, err = callTool(t, h, g.sb, "git_pull_request_create", args)
	if err != nil || !strings.Contains(out, `"status":"awaiting approval"`) || !strings.Contains(out, `"repository":"owner/repo"`) {
		t.Fatalf("a new proposal = %s, %v", out, err)
	}
	pending := h.approvals(t, KindPR, store.StatusPending)
	if len(pending) != 1 {
		t.Fatalf("pending proposals = %d, want 1", len(pending))
	}
	if !strings.Contains(out, `"approval":"`+pending[0].ID+`"`) {
		t.Fatalf("the answer names no approval: %s", out)
	}
	h.decide(t, pending[0], integrations.Allow, "")
	if res, settled, err := h.svc.prOutcome(h.ctx, pending[0]); err != nil || !settled || res["status"] != "opened" {
		t.Fatalf("outcome = %v %v %v", res, settled, err)
	}
	if len(h.forge.pulls) != 1 || h.forge.pulls[0].Title != "Add a, tested" || h.forge.pulls[0].Head != "feature" ||
		h.forge.pulls[0].Base != "main" || !strings.HasPrefix(h.forge.pulls[0].Body, "Adds a.") {
		t.Fatalf("opened = %+v", h.forge.pulls)
	}
	out, err = callTool(t, h, g.sb, "git_pull_request_create", args)
	if err != nil || !strings.Contains(out, `"status":"opened"`) {
		t.Fatalf("once opened = %s, %v", out, err)
	}
	if len(h.forge.pulls) != 1 {
		t.Fatalf("a second pull request was opened: %+v", h.forge.pulls)
	}
	if _, err := callTool(t, h, g.sb, "git_pull_request_create", `{"branch":"feature"}`); !integrations.IsToolError(err) {
		t.Fatalf("no title = %v, want a tool error", err)
	}
}

// proposed pushes a branch, approves the push without a word on its pull request, and proposes one
// with the given title.
func proposed(t *testing.T, h *harness, g *guest, title string) store.Approval {
	t.Helper()
	if _, err := callTool(t, h, g.sb, "git_pull_request_create", `{"branch":"feature","title":"`+title+`","body":"Adds a."}`); err != nil {
		t.Fatal(err)
	}
	pending := h.approvals(t, KindPR, store.StatusPending)
	if len(pending) != 1 || !strings.Contains(string(pending[0].Payload), title) {
		t.Fatalf("waiting proposals = %+v, want the one titled %q", pending, title)
	}
	return pending[0]
}

// A branch pushed again while its pull request waits has two pushes under one proposal: a decision
// settles both, so the agent's wait ends and it can propose again.
func TestPullRequestDecisionSettlesEveryPushOfItsBranch(t *testing.T) {
	for _, tc := range []struct{ action, status string }{{integrations.Deny, "not opened"}, {integrations.Allow, "opened"}} {
		t.Run(tc.action, func(t *testing.T) {
			h := newHarness(t)
			g := h.guest(t, h.env.ID, "one")
			repo := g.clone(t)
			for _, name := range []string{"a.txt", "b.txt"} {
				commitFile(t, repo, name, "x\n", "Add "+name)
				if err := push(repo, "refs/heads/main:refs/heads/feature", false); err != nil {
					t.Fatalf("push: %v", err)
				}
				h.decide(t, h.approvals(t, KindPush, store.StatusPending)[0], integrations.Allow, "")
			}
			// Studio's own proposals of both pushes are one card.
			card := h.approvals(t, KindPR, store.StatusPending)
			if len(card) != 1 {
				t.Fatalf("proposals = %d, want 1", len(card))
			}
			h.decide(t, card[0], tc.action, "drop the last bullet")
			a, err := h.st.Approval(h.ctx, h.env.ID, card[0].ID)
			if err != nil {
				t.Fatal(err)
			}
			res, settled, err := h.svc.prOutcome(h.ctx, a)
			if err != nil || !settled || res["status"] != tc.status || res["note"] != "drop the last bullet" {
				t.Fatalf("outcome = %v %v %v", res, settled, err)
			}
			out, err := callTool(t, h, g.sb, "git_pull_request_status", `{"branch":"feature"}`)
			if err != nil || !strings.Contains(out, `"status":"`+tc.status+`"`) || !strings.Contains(out, "drop the last bullet") {
				t.Fatalf("status = %s, %v", out, err)
			}
			if tc.action == integrations.Deny {
				if again := proposed(t, h, g, "Without the bullet"); again.ID == a.ID {
					t.Fatal("the declined proposal came back")
				}
			}
		})
	}
}

// Asked again with other words, or for a later push, a waiting proposal gives way to the new one;
// asked again the same, it stays.
func TestPullRequestCreateReplacesAWaitingProposal(t *testing.T) {
	h := newHarness(t)
	g := h.guest(t, h.env.ID, "one")
	repo := g.clone(t)
	pushed := func(name string) {
		t.Helper()
		commitFile(t, repo, name, "x\n", "Add "+name)
		if err := push(repo, "refs/heads/main:refs/heads/feature", false); err != nil {
			t.Fatalf("push: %v", err)
		}
		h.decide(t, h.approvals(t, KindPush, store.StatusPending)[0], integrations.Allow, "")
	}
	pushed("a.txt")
	first := proposed(t, h, g, "First")
	if same := proposed(t, h, g, "First"); same.ID != first.ID {
		t.Fatal("the same words made another card")
	}
	second := proposed(t, h, g, "Second")
	if second.ID == first.ID {
		t.Fatal("other words kept the card")
	}
	pushed("b.txt") // Studio's own wording leaves the agent's card
	if a := h.approvals(t, KindPR, store.StatusPending); len(a) != 1 || a[0].ID != second.ID {
		t.Fatalf("after a second push: %+v", a)
	}
	pushed("c.txt")
	third := proposed(t, h, g, "Third")
	for _, id := range []string{first.ID, second.ID} {
		old, err := h.st.Approval(h.ctx, h.env.ID, id)
		if err != nil || !store.Replaced(old) {
			t.Fatalf("the old card = %+v, %v", old, err)
		}
	}
	h.decide(t, third, integrations.Allow, "")
	if len(h.forge.pulls) != 1 || h.forge.pulls[0].Title != "Third" {
		t.Fatalf("opened = %+v", h.forge.pulls)
	}
}

// A branch has one card, whatever branch it is to merge into: another base replaces the one that
// waits, and without a base the one that waits keeps its own.
func TestPullRequestCreateWithAnotherBase(t *testing.T) {
	h := newHarness(t)
	g := h.guest(t, h.env.ID, "one")
	repo := g.clone(t)
	pushed := func(name string) {
		t.Helper()
		commitFile(t, repo, name, "x\n", "Add "+name)
		if err := push(repo, "refs/heads/main:refs/heads/feature", false); err != nil {
			t.Fatalf("push: %v", err)
		}
		h.decide(t, h.approvals(t, KindPush, store.StatusPending)[0], integrations.Allow, "")
	}
	create := func(args string) store.Approval {
		t.Helper()
		if _, err := callTool(t, h, g.sb, "git_pull_request_create", `{"branch":"feature","body":"Adds a.",`+args+`}`); err != nil {
			t.Fatal(err)
		}
		a := h.approvals(t, KindPR, store.StatusPending)
		if len(a) != 1 {
			t.Fatalf("waiting proposals = %d, want 1", len(a))
		}
		return a[0]
	}
	pushed("a.txt")
	first := create(`"title":"First"`)
	next := create(`"title":"First","base":"next"`)
	if next.ID == first.ID || !strings.HasSuffix(next.Subject, "->next") {
		t.Fatalf("with another base = %s", next.Subject)
	}
	if same := create(`"title":"First"`); same.ID != next.ID {
		t.Fatal("without a base the card was replaced")
	}
	pushed("b.txt") // Studio's own proposal, to the default branch, leaves the agent's
	if a := h.approvals(t, KindPR, store.StatusPending); len(a) != 1 || a[0].ID != next.ID {
		t.Fatalf("after a second push: %+v", a)
	}
	worded := create(`"title":"Second"`)
	if !strings.HasSuffix(worded.Subject, "->next") {
		t.Fatalf("other words changed the base: %s", worded.Subject)
	}
	// Allowed, it is being opened: asked again, there is no second card.
	if err := h.st.DecideApproval(h.ctx, h.env.ID, worded.ID, store.StatusApproved, ""); err != nil {
		t.Fatal(err)
	}
	out, err := callTool(t, h, g.sb, "git_pull_request_create", `{"branch":"feature","title":"Third"}`)
	if err != nil || !strings.Contains(out, worded.ID) || len(h.approvals(t, KindPR, store.StatusPending)) != 0 {
		t.Fatalf("while it opens = %s, %v", out, err)
	}
}

// A pull request opened by hand while a proposal of the branch waits closes the proposal's card.
func TestPullRequestCreateClosesTheCardOfOneOpenAlready(t *testing.T) {
	h := newHarness(t)
	g := h.guest(t, h.env.ID, "one")
	repo := g.clone(t)
	commitFile(t, repo, "a.txt", "a\n", "Add a")
	if err := push(repo, "refs/heads/main:refs/heads/feature", false); err != nil {
		t.Fatalf("push: %v", err)
	}
	h.decide(t, h.approvals(t, KindPush, store.StatusPending)[0], integrations.Allow, "")
	card := proposed(t, h, g, "First")
	h.forge.mu.Lock()
	h.forge.pulls = []PullRequest{{Head: "feature", Base: "main"}}
	h.forge.mu.Unlock()
	out, err := callTool(t, h, g.sb, "git_pull_request_create", `{"branch":"feature","title":"Second"}`)
	if err != nil || !strings.Contains(out, "/pulls/1") {
		t.Fatalf("answer = %s, %v", out, err)
	}
	if a := h.approvals(t, KindPR, store.StatusPending); len(a) != 0 {
		t.Fatalf("still waiting: %+v", a)
	}
	if old, err := h.st.Approval(h.ctx, h.env.ID, card.ID); err != nil || !store.Replaced(old) {
		t.Fatalf("the old card = %+v, %v", old, err)
	}
}

// Studio before v0.51.0 settled only the push a proposal was made for: a start settles the others.
func TestRecoverSettlesPushesOfADecidedProposal(t *testing.T) {
	h := newHarness(t)
	g := h.guest(t, h.env.ID, "one")
	repo := g.clone(t)
	commitFile(t, repo, "a.txt", "a\n", "Add a")
	if err := push(repo, "refs/heads/main:refs/heads/feature", false); err != nil {
		t.Fatalf("push: %v", err)
	}
	h.decide(t, h.approvals(t, KindPush, store.StatusPending)[0], integrations.Allow, "")
	a := h.approvals(t, KindPR, store.StatusPending)[0]
	if err := h.st.DecideApproval(h.ctx, h.env.ID, a.ID, store.StatusDenied, ""); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.Recover(h.ctx); err != nil {
		t.Fatal(err)
	}
	if p, err := h.st.GitPushByApproval(h.ctx, h.env.ID, a.ID); err != nil || p.PRResult != "not opened: denied" {
		t.Fatalf("push = %+v, %v", p, err)
	}
}
