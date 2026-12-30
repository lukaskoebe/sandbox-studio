package gitreview

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

func (h *harness) rule(t *testing.T, repository, action, rule string) {
	t.Helper()
	forge := h.f.ID
	if repository == "" {
		forge = ""
	}
	if err := h.svc.SetRule(h.ctx, h.env.ID, forge, repository, action, rule); err != nil {
		t.Fatalf("set %s to %s: %v", action, rule, err)
	}
}

func (h *harness) lastPush(t *testing.T) store.GitPush {
	t.Helper()
	all, err := h.st.Approvals(h.ctx, h.env.ID, "", 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range all {
		if a.Kind == KindPush {
			p, err := h.st.GitPushByApproval(h.ctx, h.env.ID, a.ID)
			if err != nil {
				t.Fatal(err)
			}
			return p
		}
	}
	t.Fatal("no push")
	return store.GitPush{}
}

func TestAnAllowedPushReachesTheForgeWithoutAsking(t *testing.T) {
	h := newHarness(t)
	g := h.guest(t, h.env.ID, "one")
	repo := g.clone(t)
	h.rule(t, "", ActionPushBranch, RuleAllow)
	c1 := commitFile(t, repo, "a.txt", "a\n", "Add a")
	if err := push(repo, "refs/heads/main:refs/heads/feature", false); err != nil {
		t.Fatalf("push: %v", err)
	}
	if h.forge.head(t, "feature") != c1 {
		t.Fatal("the push didn't reach the forge")
	}
	if !strings.Contains(g.seen(), "rules allow it without asking") || strings.Contains(g.seen(), "queued for review") {
		t.Fatalf("the agent heard: %s", g.seen())
	}
	pushed := h.approvals(t, KindPush, store.StatusApproved)
	if len(pushed) != 1 || !pushed[0].ByRule || len(h.approvals(t, KindPush, store.StatusPending)) != 0 {
		t.Fatalf("approvals: %+v", pushed)
	}
	// Its pull request is another action, and still the agent's to ask for.
	if n := len(h.approvals(t, KindPR, "")); n != 0 {
		t.Fatalf("%d pull requests proposed", n)
	}
	// The default branch isn't a work branch.
	if err := push(repo, "refs/heads/main:refs/heads/main", false); err != nil {
		t.Fatalf("push to main: %v", err)
	}
	if h.forge.head(t, "main") == c1 || len(h.approvals(t, KindPush, store.StatusPending)) != 1 {
		t.Fatal("a push to the default branch went through on the rule of work branches")
	}
	h.assertTokenHidden(t, g)
}

func TestARepositorysRuleGoesBeforeTheDefault(t *testing.T) {
	h := newHarness(t)
	g := h.guest(t, h.env.ID, "one")
	repo := g.clone(t)
	h.rule(t, "", ActionPushBranch, RuleAllow)
	h.rule(t, "Owner/Repo", ActionPushBranch, RuleDeny)
	commitFile(t, repo, "a.txt", "a\n", "Add a")
	err := push(repo, "refs/heads/main:refs/heads/feature", false)
	if err == nil || !strings.Contains(err.Error(), "rules don't let agents push to work branches") {
		t.Fatalf("a denied push: %v", err)
	}
	if n := len(h.approvals(t, KindPush, "")); n != 0 {
		t.Fatalf("a denied push raised %d approvals", n)
	}
	h.rule(t, "owner/repo", ActionPushBranch, "")
	if err := push(repo, "refs/heads/main:refs/heads/feature", false); err != nil {
		t.Fatalf("push by the default: %v", err)
	}
	if h.forge.head(t, "feature").IsZero() {
		t.Fatal("the default didn't hold again")
	}
}

func TestAPushThatChangesCIAsksAnyway(t *testing.T) {
	h := newHarness(t)
	g := h.guest(t, h.env.ID, "one")
	repo := g.clone(t)
	h.rule(t, "", ActionPushBranch, RuleAllow)
	commitFile(t, repo, ".github/workflows/ci.yml", "on: push\n", "Add CI")
	// Taken back in a later commit, it is still in the history that the forge gets.
	wt, _ := repo.Worktree()
	if _, err := wt.Remove(".github/workflows/ci.yml"); err != nil {
		t.Fatal(err)
	}
	commitFile(t, repo, "a.txt", "a\n", "Remove CI, add a")
	if err := push(repo, "refs/heads/main:refs/heads/feature", false); err != nil {
		t.Fatalf("push: %v", err)
	}
	pending := h.approvals(t, KindPush, store.StatusPending)
	if len(pending) != 1 || !h.forge.head(t, "feature").IsZero() {
		t.Fatalf("pending = %d", len(pending))
	}
	d, err := h.svc.GitDetail(h.ctx, pending[0])
	if err != nil || !slices.Equal(d.Review.CIFiles, []string{".github/workflows/ci.yml"}) || !strings.Contains(d.Review.Asks, "ci.yml") {
		t.Fatalf("review: %+v, %v", d.Review, err)
	}
	if !strings.Contains(g.seen(), "it changes CI files") {
		t.Fatalf("the agent heard: %s", g.seen())
	}
}

func TestARewriteIsNeverAllowedForGood(t *testing.T) {
	h := newHarness(t)
	g := h.guest(t, h.env.ID, "one")
	repo := g.clone(t)
	if err := h.svc.SetRule(h.ctx, h.env.ID, "", "", ActionForcePush, RuleAllow); !errors.Is(err, ErrRule) {
		t.Fatalf("allow force pushes: %v", err)
	}
	h.rule(t, "", ActionPushBranch, RuleAllow)
	base := h.forge.head(t, "main")
	commitFile(t, repo, "a.txt", "a\n", "Add a")
	if err := push(repo, "refs/heads/main:refs/heads/feature", false); err != nil {
		t.Fatal(err)
	}
	rewrite := func(content string) error {
		wt, _ := repo.Worktree()
		if err := wt.Reset(&git.ResetOptions{Commit: base, Mode: git.HardReset}); err != nil {
			t.Fatal(err)
		}
		commitFile(t, repo, "a.txt", content, "Add a, better")
		return push(repo, "+refs/heads/main:refs/heads/feature", true)
	}
	if err := rewrite("b\n"); err != nil {
		t.Fatal(err)
	}
	pending := h.approvals(t, KindPush, store.StatusPending)
	if len(pending) != 1 {
		t.Fatalf("a rewrite went through: %d wait", len(pending))
	}
	k, _ := integrations.Set{h.svc}.Kind(KindPush)
	if l := k.For(pending[0]).Lifetimes; len(l) != 0 {
		t.Fatalf("lifetimes of a rewrite: %v", l)
	}
	if err := h.svc.decidePush(h.ctx, pending[0], integrations.Decision{Action: integrations.Allow, Lifetime: approvals.Lifetime{Kind: approvals.Always}}); err == nil {
		t.Fatal("a rewrite was allowed for good")
	}
	h.rule(t, "owner/repo", ActionForcePush, RuleDeny)
	if err := rewrite("c\n"); err == nil || !strings.Contains(err.Error(), "rewrite branches") {
		t.Fatalf("a denied rewrite: %v", err)
	}
}

func TestAlwaysAllowMakesTheRepositorysRule(t *testing.T) {
	h := newHarness(t)
	g := h.guest(t, h.env.ID, "one")
	repo := g.clone(t)
	commitFile(t, repo, "a.txt", "a\n", "Add a")
	if err := push(repo, "refs/heads/main:refs/heads/feature", false); err != nil {
		t.Fatal(err)
	}
	a := h.approvals(t, KindPush, store.StatusPending)[0]
	if err := h.svc.decidePush(h.ctx, a, integrations.Decision{Action: integrations.Allow, Lifetime: approvals.Lifetime{For: time.Hour}}); err != nil {
		t.Fatal(err)
	}
	c2 := commitFile(t, repo, "b.txt", "b\n", "Add b")
	if err := push(repo, "refs/heads/main:refs/heads/feature", false); err != nil || h.forge.head(t, "feature") != c2 {
		t.Fatalf("a push within the hour: %v", err)
	}
	var grants []approvals.Grant
	for _, src := range h.svc.GrantSources() {
		list, err := src.Grants(h.ctx, h.env.ID)
		if err != nil {
			t.Fatal(err)
		}
		grants = append(grants, list...)
	}
	if len(grants) != 1 {
		t.Fatalf("standing answers: %+v", grants)
	}
	if err := h.svc.GrantSources()[0].RevokeGrant(h.ctx, h.env.ID, grants[0].ID); err != nil {
		t.Fatal(err)
	}
	commitFile(t, repo, "c.txt", "c\n", "Add c")
	if err := push(repo, "refs/heads/main:refs/heads/feature", false); err != nil || h.forge.head(t, "feature") != c2 {
		t.Fatalf("a push after it was revoked: %v", err)
	}
	if n := len(h.approvals(t, KindPush, store.StatusPending)); n != 1 {
		t.Fatalf("%d wait", n)
	}
}

func TestAFailedAllowedPushSaysSoAtOnce(t *testing.T) {
	h := newHarness(t)
	g := h.guest(t, h.env.ID, "one")
	repo := g.clone(t)
	h.rule(t, "", ActionPushBranch, RuleAllow)
	h.forge.mu.Lock()
	h.forge.readOnly = true
	h.forge.mu.Unlock()
	commitFile(t, repo, "a.txt", "a\n", "Add a")
	if err := push(repo, "refs/heads/main:refs/heads/feature", false); err == nil || !strings.Contains(err.Error(), "the forge did not take it") {
		t.Fatalf("push: %v", err)
	}
	if p := h.lastPush(t); p.State != store.PushFailed {
		t.Fatalf("push: %+v", p)
	}
}

func TestATagIsReviewedAndPushed(t *testing.T) {
	h := newHarness(t)
	g := h.guest(t, h.env.ID, "one")
	first := h.forge.head(t, "main")
	if _, err := h.forge.repo.CreateTag("v1.0.0", first, nil); err != nil {
		t.Fatal(err)
	}
	head := commitFile(t, h.forge.repo, "up.txt", "up\n", "Coupons")
	repo := g.clone(t)
	who := &object.Signature{Name: "Ada", Email: "ada@example.com", When: time.Now()}
	ref, err := repo.CreateTag("v1.1.0", head, &git.CreateTagOptions{Tagger: who, Message: "Coupons at the checkout\n"})
	if err != nil {
		t.Fatal(err)
	}
	if err := push(repo, "refs/tags/v1.1.0:refs/tags/v1.1.0", false); err != nil {
		t.Fatalf("push a tag: %v", err)
	}
	pending := h.approvals(t, KindPush, store.StatusPending)
	if len(pending) != 1 || !strings.HasSuffix(pending[0].Subject, ":tag v1.1.0") {
		t.Fatalf("pending: %+v", pending)
	}
	d, err := h.svc.GitDetail(h.ctx, pending[0])
	if err != nil {
		t.Fatal(err)
	}
	rv := d.Review
	if rv.Tag == nil || rv.Tag.Name != "v1.1.0" || !rv.Tag.Annotated || !strings.Contains(rv.Tag.Message, "Coupons at the checkout") ||
		rv.Tag.Previous != "v1.0.0" || rv.Tag.Unpushed != 0 || rv.New != head.String() || len(rv.Commits) != 1 || rv.PullRequest != nil {
		t.Fatalf("review: %+v, tag %+v", rv, rv.Tag)
	}
	if rv.Sandbox != "one" || rv.Forge != "forge" || rv.Repo != "repo" || rv.Upstream == "" {
		t.Fatalf("whose push it is: %+v", rv)
	}
	h.decide(t, pending[0], integrations.Allow, "")
	got, err := h.forge.repo.Reference(plumbing.NewTagReferenceName("v1.1.0"), false)
	if err != nil || got.Hash() != ref.Hash() {
		t.Fatalf("the forge's tag: %v, %v", got, err)
	}
	if n := len(h.approvals(t, KindPR, "")); n != 0 {
		t.Fatalf("a tag proposed %d pull requests", n)
	}

	// It never moves and never goes.
	commitFile(t, repo, "b.txt", "b\n", "Add b")
	if err := repo.DeleteTag("v1.1.0"); err != nil {
		t.Fatal(err)
	}
	now, _ := repo.Head()
	if _, err := repo.CreateTag("v1.1.0", now.Hash(), nil); err != nil {
		t.Fatal(err)
	}
	if err := push(repo, "+refs/tags/v1.1.0:refs/tags/v1.1.0", true); err == nil || !strings.Contains(err.Error(), "doesn't move tags") {
		t.Fatalf("move a tag: %v", err)
	}
	if err := push(repo, ":refs/tags/v1.1.0", false); err == nil {
		t.Fatal("a tag was deleted")
	}
}

func TestAnAllowedTagOfUnseenCommitsAsks(t *testing.T) {
	h := newHarness(t)
	g := h.guest(t, h.env.ID, "one")
	repo := g.clone(t)
	h.rule(t, "owner/repo", ActionPushTag, RuleAllow)
	tag := func(name string, at plumbing.Hash) error {
		if _, err := repo.CreateTag(name, at, nil); err != nil {
			t.Fatal(err)
		}
		return push(repo, "refs/tags/"+name+":refs/tags/"+name, false)
	}
	if err := tag("seen", h.forge.head(t, "main")); err != nil {
		t.Fatal(err)
	}
	if _, err := h.forge.repo.Reference("refs/tags/seen", false); err != nil {
		t.Fatalf("an allowed tag: %v", err)
	}
	if err := tag("unseen", commitFile(t, repo, "a.txt", "a\n", "Add a")); err != nil {
		t.Fatal(err)
	}
	if _, err := h.forge.repo.Reference("refs/tags/unseen", false); err == nil || len(h.approvals(t, KindPush, store.StatusPending)) != 1 {
		t.Fatal("a tag took commits nobody saw to the forge")
	}
}

func TestIsDefaultBranch(t *testing.T) {
	h := plumbing.NewHash("1111111111111111111111111111111111111111")
	has := func(names ...plumbing.ReferenceName) map[plumbing.ReferenceName]plumbing.Hash {
		m := map[plumbing.ReferenceName]plumbing.Hash{}
		for _, n := range names {
			m[n] = h
		}
		return m
	}
	for _, c := range []struct {
		branch, known string
		upstream      map[plumbing.ReferenceName]plumbing.Hash
		want          bool
	}{
		{"trunk", "trunk", has(), true}, {"main", "trunk", has(plumbing.Main), false}, {"topic", "main", has(plumbing.Main), false},
		{"main", "", has(plumbing.Main), true}, {"topic", "", has(plumbing.Main), false}, {"topic", "", has(plumbing.Master), false},
		{"topic", "", has("refs/heads/trunk"), true}, {"topic", "", has(), true},
	} {
		if got := isDefaultBranch(c.branch, c.known, c.upstream); got != c.want {
			t.Errorf("%s with default %q and %v: %v", c.branch, c.known, c.upstream, got)
		}
	}
}

func TestIsCIFile(t *testing.T) {
	for name, want := range map[string]bool{".github/workflows/ci.yml": true, ".GitHub/Workflows/ci.yml": true, ".gitlab-ci.yml": true, "Jenkinsfile": true,
		".github/CODEOWNERS": false, "docs/.gitlab-ci.yml": false, "main.go": false} {
		if isCIFile(name) != want {
			t.Errorf("%s: %v", name, !want)
		}
	}
}

func TestAnAllowedCommentIsPostedAtOnce(t *testing.T) {
	svc, st, sb, ff := newReviewHarness(t)
	ctx := t.Context()
	if err := svc.SetRule(ctx, sb.EnvironmentID, "", "", ActionPullRequest, RuleAllow); err != nil {
		t.Fatal(err)
	}
	got, err := callReviewTool(t, svc.toolPullRequestComment, sb, `{"repository":"acme/web","number":42,"body":"Fixed."}`)
	if err != nil || got["status"] != "posted" || len(ff.comments) != 1 {
		t.Fatalf("comment: %v %v, posted %q", got, err, ff.comments)
	}
	got, err = callReviewTool(t, svc.toolPullRequestReview, sb, `{"repository":"acme/web","number":42,"verdict":"comment","summary":"Looks right."}`)
	if err != nil || got["status"] != "posted" || len(ff.posted) != 1 {
		t.Fatalf("review: %v %v", got, err)
	}
	if pending, _ := st.Approvals(ctx, sb.EnvironmentID, store.StatusPending, 10); len(pending) != 0 {
		t.Fatalf("pending: %+v", pending)
	}
	if err := svc.SetRule(ctx, sb.EnvironmentID, "", "", ActionPullRequest, RuleDeny); err != nil {
		t.Fatal(err)
	}
	if _, err := callReviewTool(t, svc.toolPullRequestComment, sb, `{"repository":"acme/web","number":42,"body":"More"}`); !integrations.IsToolError(err) || len(ff.comments) != 1 {
		t.Fatalf("a denied comment: %v", err)
	}
}

func TestASecondCommentGetsItsOwnCard(t *testing.T) {
	svc, st, sb, _ := newReviewHarness(t)
	for _, body := range []string{"One", "Two", "One"} {
		if _, err := callReviewTool(t, svc.toolPullRequestComment, sb, `{"repository":"acme/web","number":42,"body":"`+body+`"}`); err != nil {
			t.Fatal(err)
		}
	}
	pending, _ := st.Approvals(t.Context(), sb.EnvironmentID, store.StatusPending, 10)
	if len(pending) != 2 {
		t.Fatalf("%d comments wait", len(pending))
	}
}
