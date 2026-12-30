package gitreview

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

const mergeArgs = `{"repository":"acme/web","number":42}`

func TestAMergeWaitsAndMergesTheCommitSeen(t *testing.T) {
	svc, st, sb, ff := newReviewHarness(t)
	ctx := t.Context()
	got, err := callReviewTool(t, svc.toolPullRequestMerge, sb, mergeArgs)
	if err != nil || got["status"] != "awaiting approval" || got["checks"] != "failure" {
		t.Fatalf("ask: %v %v", got, err)
	}
	a, _ := st.Approval(ctx, sb.EnvironmentID, got["approval"].(string))
	d, err := MergeDetail(a)
	if err != nil || d.PullRequest.Head.SHA != "abc123" || d.Method != MethodSquash || !slices.Equal(d.Methods, []string{MethodSquash, MethodMerge}) ||
		d.Ready != ReadyYes || d.Diff == "" || d.Account != "sam" || len(d.Checks) != 2 {
		t.Fatalf("card: %+v %v", d, err)
	}
	allow := func(o MergeOptions) error {
		a, _ = st.Approval(ctx, sb.EnvironmentID, a.ID)
		return svc.decideMerge(ctx, a, integrations.Decision{Action: integrations.Allow, Options: integrations.Options(o)})
	}
	if err := allow(MergeOptions{Method: MethodRebase}); !errors.Is(err, integrations.ErrAction) {
		t.Fatalf("a method the repository doesn't allow: %v", err)
	}

	// Pushed to since the card was drawn: nothing merges, and the card shows the new commit.
	ff.mu.Lock()
	ff.head = "def456"
	ff.mu.Unlock()
	if err := allow(MergeOptions{Head: "abc123"}); !errors.Is(err, ErrMoved) {
		t.Fatalf("a pull request that moved: %v", err)
	}
	a, _ = st.Approval(ctx, sb.EnvironmentID, a.ID)
	if d, _ = MergeDetail(a); a.Status != store.StatusPending || d.PullRequest.Head.SHA != "def456" || len(ff.merges) != 0 {
		t.Fatalf("after it moved: %s %+v, merges %v", a.Status, d, ff.merges)
	}
	// A page that still shows the old commit doesn't merge the new one.
	if err := allow(MergeOptions{Head: "abc123"}); !errors.Is(err, ErrMoved) || len(ff.merges) != 0 {
		t.Fatalf("an old page: %v, merges %v", err, ff.merges)
	}
	if err := allow(MergeOptions{Method: MethodMerge, Head: "def456"}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ff.merges, []string{"merge def456"}) {
		t.Fatalf("merges: %v", ff.merges)
	}
	a, _ = st.Approval(ctx, sb.EnvironmentID, a.ID)
	if out, settled, err := svc.mergeOutcome(ctx, a); err != nil || !settled || out["status"] != MergeDone || out["method"] != MethodMerge {
		t.Fatalf("outcome: %v %v %v", out, settled, err)
	}
	if got, err := callReviewTool(t, svc.toolPullRequestMerge, sb, mergeArgs); err != nil || got["status"] != MergeDone {
		t.Fatalf("asked again once merged: %v %v", got, err)
	}
}

func TestADeclinedMergeMergesNothing(t *testing.T) {
	svc, st, sb, ff := newReviewHarness(t)
	got, err := callReviewTool(t, svc.toolPullRequestMerge, sb, mergeArgs)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := st.Approval(t.Context(), sb.EnvironmentID, got["approval"].(string))
	if err := svc.decideMerge(t.Context(), a, integrations.Decision{Action: integrations.Deny, Note: "After the release"}); err != nil {
		t.Fatal(err)
	}
	a, _ = st.Approval(t.Context(), sb.EnvironmentID, a.ID)
	if out, _, _ := svc.mergeOutcome(t.Context(), a); out["status"] != "declined" || out["note"] != "After the release" || len(ff.merges) != 0 {
		t.Fatalf("outcome: %v, merges %v", out, ff.merges)
	}
}

func TestAMergeThatConflictsIsntAskedFor(t *testing.T) {
	svc, st, sb, ff := newReviewHarness(t)
	ff.conflict = true
	got, err := callReviewTool(t, svc.toolPullRequestMerge, sb, mergeArgs)
	if err != nil || got["status"] != "awaiting approval" {
		t.Fatalf("Forgejo doesn't say it is a conflict, so the user sees it: %v %v", got, err)
	}
	a, _ := st.Approval(t.Context(), sb.EnvironmentID, got["approval"].(string))
	if d, _ := MergeDetail(a); d.Ready != ReadyNo || d.Why == "" {
		t.Fatalf("card: %+v", d)
	}
}

func TestAnAllowedMergeNeedsPassedChecks(t *testing.T) {
	svc, st, sb, ff := newReviewHarness(t)
	ctx := t.Context()
	if err := svc.SetRule(ctx, sb.EnvironmentID, "", "", ActionMerge, RuleAllow); err != nil {
		t.Fatal(err)
	}
	got, err := callReviewTool(t, svc.toolPullRequestMerge, sb, mergeArgs)
	if err != nil || got["status"] != "awaiting approval" || !strings.Contains(got["asks"].(string), "a check failed") {
		t.Fatalf("with a failed check: %v %v", got, err)
	}
	ff.passed, ff.file = true, ".forgejo/workflows/ci.yml"
	if got, err = callReviewTool(t, svc.toolPullRequestMerge, sb, mergeArgs); err != nil || !strings.Contains(got["asks"].(string), "CI files") {
		t.Fatalf("with a CI file: %v %v", got, err)
	}
	// The card that waits is the one that the rule then settles.
	ff.file = ""
	id := got["approval"].(string)
	if got, err = callReviewTool(t, svc.toolPullRequestMerge, sb, mergeArgs); err != nil || got["status"] != MergeDone || !slices.Equal(ff.merges, []string{"squash abc123"}) {
		t.Fatalf("with passed checks: %v %v, merges %v", got, err, ff.merges)
	}
	if a, _ := st.Approval(ctx, sb.EnvironmentID, id); a.Status != store.StatusApproved || !a.ByRule {
		t.Fatalf("approval: %+v", a)
	}
}

func TestAlwaysAllowAMergeIsTheRepositorysRule(t *testing.T) {
	svc, st, sb, _ := newReviewHarness(t)
	got, err := callReviewTool(t, svc.toolPullRequestMerge, sb, mergeArgs)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := st.Approval(t.Context(), sb.EnvironmentID, got["approval"].(string))
	if err := svc.decideMerge(t.Context(), a, integrations.Decision{Action: integrations.Allow, Lifetime: approvals.Lifetime{Kind: approvals.Always}}); err != nil {
		t.Fatal(err)
	}
	d, _ := MergeDetail(a)
	if rule, _ := svc.ruleFor(t.Context(), sb.EnvironmentID, d.ForgeID, "acme/web", ActionMerge); rule != RuleAllow {
		t.Fatalf("rule: %s", rule)
	}
	if rule, _ := svc.ruleFor(t.Context(), sb.EnvironmentID, d.ForgeID, "acme/other", ActionMerge); rule != RuleAsk {
		t.Fatalf("another repository's rule: %s", rule)
	}
}

func TestRecoverFailsAMergeStudioStoppedInTheMiddleOf(t *testing.T) {
	svc, st, sb, _ := newReviewHarness(t)
	got, err := callReviewTool(t, svc.toolPullRequestMerge, sb, mergeArgs)
	if err != nil {
		t.Fatal(err)
	}
	id := got["approval"].(string)
	if err := st.DecideApproval(t.Context(), sb.EnvironmentID, id, store.StatusApproved, ""); err != nil {
		t.Fatal(err)
	}
	if err := svc.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	a, _ := st.Approval(t.Context(), sb.EnvironmentID, id)
	if d, _ := MergeDetail(a); d.State != MergeFailed || d.Result != stoppedMerging {
		t.Fatalf("draft: %s %s", d.State, d.Result)
	}
}

func TestMergeOnGitHubAndGitLab(t *testing.T) {
	var sent []string
	answers := map[string]string{
		"GET /api/v3/repos/acme/web":                              `{"allow_merge_commit":false,"allow_squash_merge":true,"allow_rebase_merge":true}`,
		"GET /api/v3/repos/acme/web/pulls/7":                      `{"state":"open","mergeable":true,"mergeable_state":"clean","head":{"sha":"h7"},"base":{"ref":"main"}}`,
		"GET /api/v3/repos/acme/web/pulls/8":                      `{"state":"open","mergeable":false,"mergeable_state":"dirty","head":{"sha":"h8"},"base":{"ref":"main"}}`,
		"GET /api/v3/repos/acme/web/pulls/9":                      `{"state":"open","mergeable":null,"mergeable_state":"unknown","head":{"sha":"h9"},"base":{"ref":"main"}}`,
		"PUT /api/v3/repos/acme/web/pulls/7/merge":                `{"sha":"m7","merged":true}`,
		"GET /api/v4/projects/group%2Fweb":                        `{"merge_method":"ff","squash_option":"default_off"}`,
		"GET /api/v4/projects/group%2Fweb/merge_requests/7":       `{"state":"opened","sha":"h7","target_branch":"main","detailed_merge_status":"mergeable"}`,
		"GET /api/v4/projects/group%2Fweb/merge_requests/8":       `{"state":"opened","sha":"h8","target_branch":"main","detailed_merge_status":"ci_must_pass"}`,
		"PUT /api/v4/projects/group%2Fweb/merge_requests/7/merge": `{"state":"merged","squash_commit_sha":"s7"}`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Method + " " + r.URL.EscapedPath()
		if r.Method == http.MethodPut {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			b, _ := json.Marshal(body)
			sent = append(sent, string(b))
		}
		if a, ok := answers[key]; ok {
			_, _ = w.Write([]byte(a))
			return
		}
		t.Errorf("unexpected %s", key)
		http.NotFound(w, r)
	}))
	defer srv.Close()
	ctx := t.Context()
	gh, err := adapter(store.Forge{Kind: KindGitHub, BaseURL: srv.URL}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	gl, err := adapter(store.Forge{Kind: KindGitLab, BaseURL: srv.URL}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		m         Merger
		owner     string
		number    int
		ready     string
		conflicts bool
		methods   []string
	}{
		{gh.(Merger), "acme", 7, ReadyYes, false, []string{MethodSquash, MethodRebase}},
		{gh.(Merger), "acme", 8, ReadyNo, true, []string{MethodSquash, MethodRebase}},
		{gh.(Merger), "acme", 9, ReadyUnknown, false, []string{MethodSquash, MethodRebase}},
		{gl.(Merger), "group", 7, ReadyYes, false, []string{MethodRebase, MethodSquash}},
		{gl.(Merger), "group", 8, ReadyNo, false, []string{MethodRebase, MethodSquash}},
	} {
		info, err := c.m.MergeInfo(ctx, "tok", c.owner, "web", c.number)
		if err != nil || info.Ready != c.ready || info.Conflicts != c.conflicts || !slices.Equal(info.Methods, c.methods) || info.Base != "main" || !info.Open {
			t.Errorf("%s %d: %+v %v", c.owner, c.number, info, err)
		}
	}
	if sha, err := gh.(Merger).Merge(ctx, "tok", "acme", "web", 7, MethodSquash, "h7"); err != nil || sha != "m7" {
		t.Errorf("GitHub merge: %s %v", sha, err)
	}
	if sha, err := gl.(Merger).Merge(ctx, "tok", "group", "web", 7, MethodSquash, "h7"); err != nil || sha != "s7" {
		t.Errorf("GitLab merge: %s %v", sha, err)
	}
	if want := []string{`{"merge_method":"squash","sha":"h7"}`, `{"sha":"h7","squash":true}`}; !slices.Equal(sent, want) {
		t.Errorf("sent %v", sent)
	}
}
