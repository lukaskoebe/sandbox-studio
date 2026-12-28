package gitreview

import (
	"errors"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

const (
	hint     = "studio pr create --branch feature"
	proposal = `{"branch":"feature","title":"Add a, tested","body":"Adds a."}`
)

// onCard is the one waiting push and its review.
func onCard(t *testing.T, h *harness) (store.Approval, PushReview) {
	t.Helper()
	pending := h.approvals(t, KindPush, store.StatusPending)
	if len(pending) != 1 {
		t.Fatalf("waiting pushes = %d, want 1", len(pending))
	}
	d, err := h.svc.GitDetail(h.ctx, pending[0])
	if err != nil {
		t.Fatal(err)
	}
	return pending[0], *d.Review
}

func decidePush(t *testing.T, h *harness, a store.Approval, c *PullRequestChoice) error {
	t.Helper()
	k, _ := integrations.Set{h.svc}.Kind(KindPush)
	return k.Decide(h.ctx, a, integrations.Decision{Action: integrations.Allow, Options: integrations.Options(PushOptions{PullRequest: c})})
}

// The pull request an agent proposes while its push waits is on the push's card, stays there when
// the branch is pushed again, and opens with the push as the user saw or edited it.
func TestPullRequestProposedWithItsPush(t *testing.T) {
	h := newHarness(t)
	g := h.guest(t, h.env.ID, "one")
	repo := g.clone(t)
	commitFile(t, repo, "a.txt", "a\n", "Add a")
	if err := push(repo, "refs/heads/main:refs/heads/feature", false); err != nil {
		t.Fatal(err)
	}
	a, rv := onCard(t, h)
	if rv.PullRequestWritten || !strings.Contains(proposeHint(rv), hint) {
		t.Fatalf("a new branch's push: hint %q, review %+v", proposeHint(rv), rv)
	}
	out, err := callTool(t, h, g.sb, "git_pull_request_create", proposal)
	if err != nil || !strings.Contains(out, `"status":"awaiting approval"`) || !strings.Contains(out, `"approval":"`+a.ID+`"`) {
		t.Fatalf("proposed = %s, %v", out, err)
	}
	if len(h.approvals(t, KindPR, "")) != 0 {
		t.Fatal("it raised a card of its own")
	}
	a, rv = onCard(t, h)
	if pr := rv.PullRequest; !rv.PullRequestWritten || pr.Title != "Add a, tested" || pr.Body != "Adds a." || pr.Base != "main" {
		t.Fatalf("on the card = %+v", rv.PullRequest)
	}
	out, err = callTool(t, h, g.sb, "git_pull_request_status", `{"branch":"feature"}`)
	if err != nil || !strings.Contains(out, `"approval":"`+a.ID+`"`) || !strings.Contains(out, `"status":"awaiting approval"`) {
		t.Fatalf("status = %s, %v", out, err)
	}
	if _, err := callTool(t, h, g.sb, "git_pull_request_create", `{"branch":"feature","title":"x","base":"feature"}`); !integrations.IsToolError(err) {
		t.Fatalf("into itself = %v, want a tool error", err)
	}

	// Pushed again, the agent's words stay and nothing asks for them again.
	commitFile(t, repo, "b.txt", "b\n", "Add b")
	if err := push(repo, "refs/heads/main:refs/heads/feature", false); err != nil {
		t.Fatal(err)
	}
	a, rv = onCard(t, h)
	if !rv.PullRequestWritten || rv.PullRequest.Title != "Add a, tested" || proposeHint(rv) != "" {
		t.Fatalf("after another push = %+v, hint %q", rv.PullRequest, proposeHint(rv))
	}

	// A decision on a card that showed another branch to merge into is refused, and nothing goes up.
	if err := decidePush(t, h, a, &PullRequestChoice{Open: true, Base: "release"}); !errors.Is(err, integrations.ErrAction) {
		t.Fatalf("another base = %v", err)
	}
	if h.approvals(t, KindPush, store.StatusPending)[0].ID != a.ID || !h.forge.head(t, "feature").IsZero() {
		t.Fatal("the refused decision settled the push")
	}
	edited := "Adds a and b."
	if err := decidePush(t, h, a, &PullRequestChoice{Open: true, Title: rv.PullRequest.Title, Body: &edited, Base: "main"}); err != nil {
		t.Fatal(err)
	}
	if len(h.forge.pulls) != 1 || h.forge.pulls[0].Title != "Add a, tested" || h.forge.pulls[0].Body != edited {
		t.Fatalf("opened = %+v", h.forge.pulls)
	}
	// It is open now: the next push asks for none, and a call answers with it.
	commitFile(t, repo, "c.txt", "c\n", "Add c")
	if err := push(repo, "refs/heads/main:refs/heads/feature", false); err != nil {
		t.Fatal(err)
	}
	if _, rv = onCard(t, h); proposeHint(rv) != "" {
		t.Fatalf("hint for a branch with an open pull request: %q", proposeHint(rv))
	}
	out, err = callTool(t, h, g.sb, "git_pull_request_create", proposal)
	if err != nil || !strings.Contains(out, `"status":"opened"`) {
		t.Fatalf("with one open = %s, %v", out, err)
	}
}

// Approved without it, the agent's pull request is not opened, which the agent hears.
func TestPushApprovedWithoutItsProposedPullRequest(t *testing.T) {
	h := newHarness(t)
	g := h.guest(t, h.env.ID, "one")
	repo := g.clone(t)
	commitFile(t, repo, "a.txt", "a\n", "Add a")
	if err := push(repo, "refs/heads/main:refs/heads/feature", false); err != nil {
		t.Fatal(err)
	}
	if _, err := callTool(t, h, g.sb, "git_pull_request_create", proposal); err != nil {
		t.Fatal(err)
	}
	a, _ := onCard(t, h)
	if err := decidePush(t, h, a, &PullRequestChoice{}); err != nil {
		t.Fatal(err)
	}
	if len(h.forge.pulls) != 0 || len(h.approvals(t, KindPR, "")) != 0 || h.forge.head(t, "feature").IsZero() {
		t.Fatal("pushing without the pull request did not just push")
	}
	out, err := callTool(t, h, g.sb, "git_pull_request_status", `{"branch":"feature"}`)
	if err != nil || !strings.Contains(out, `"status":"not opened"`) {
		t.Fatalf("status = %s, %v", out, err)
	}
	// Pushed again, the branch exists: Studio doesn't ask for one the user left out.
	commitFile(t, repo, "b.txt", "b\n", "Add b")
	if err := push(repo, "refs/heads/main:refs/heads/feature", false); err != nil {
		t.Fatal(err)
	}
	if _, rv := onCard(t, h); rv.PullRequest == nil || proposeHint(rv) != "" {
		t.Fatalf("hint for a branch pushed before: %q (%+v)", proposeHint(rv), rv.PullRequest)
	}
}

// A push to the default branch has no pull request to propose.
func TestNoPullRequestWithAPushToTheDefaultBranch(t *testing.T) {
	h := newHarness(t)
	g := h.guest(t, h.env.ID, "one")
	repo := g.clone(t)
	commitFile(t, repo, "a.txt", "a\n", "Add a")
	if err := push(repo, "refs/heads/main:refs/heads/main", false); err != nil {
		t.Fatal(err)
	}
	if _, rv := onCard(t, h); proposeHint(rv) != "" {
		t.Fatalf("hint = %q", proposeHint(rv))
	}
	if _, err := callTool(t, h, g.sb, "git_pull_request_create", `{"branch":"main","title":"x"}`); !integrations.IsToolError(err) {
		t.Fatalf("proposed = %v, want a tool error", err)
	}
}
