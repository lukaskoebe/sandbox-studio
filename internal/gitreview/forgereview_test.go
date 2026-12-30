package gitreview

import (
	"cmp"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

const prDiff = `diff --git a/web/coupon.ts b/web/coupon.ts
--- a/web/coupon.ts
+++ b/web/coupon.ts
@@ -20,4 +20,5 @@ export async function applyCoupon(cart: Cart, code: string) {
 export async function applyCoupon(cart: Cart, code: string) {
-  const total = await finalTotal(cart)
+  const total = cart.subtotal
+  const coupon = await validateCoupon(code, total)
   if (!coupon) throw new CouponError("unknown code")
 }
`

// reviewForge is a Forgejo stand-in for the pull request API: pull request 42 of acme/web,
// opened by author, and the reviews posted to it.
type reviewForge struct {
	srv      *httptest.Server
	author   string
	head     string
	mu       sync.Mutex
	posted   []map[string]any
	listed   []string // the queries of pull request lists
	comments []string // the conversation comments posted
	fork     bool     // the pull request list starts with a fork's from feature/coupons too
	passed   bool     // the checks passed; else one failed
	conflict bool     // it can't be merged
	file     string   // the file it changes, if not web/coupon.ts
	merges   []string // the merges asked for: how and which commit
	merged   bool
}

func newReviewForge(t *testing.T) *reviewForge {
	f := &reviewForge{author: "someone", head: "abc123"}
	f.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "token "+forgeToken {
			http.Error(w, `{"message":"bad token"}`, http.StatusUnauthorized)
			return
		}
		p := strings.TrimPrefix(r.URL.Path, "/api/v1")
		send := func(v any) { _ = json.NewEncoder(w).Encode(v) }
		switch {
		case p == "/user":
			send(map[string]string{"login": "sam"})
		case p == "/repos/acme/web/pulls/42" && r.Method == http.MethodGet:
			f.mu.Lock()
			send(map[string]any{"number": 42, "title": "Apply coupon codes", "state": map[bool]string{true: "closed", false: "open"}[f.merged], "html_url": "https://forge.example/acme/web/pulls/42",
				"merged": f.merged, "mergeable": !f.conflict,
				"user": map[string]string{"login": f.author}, "base": map[string]string{"ref": "main", "sha": "base1"},
				"head": map[string]string{"ref": "feature/coupons", "sha": f.head}})
			f.mu.Unlock()
		case p == "/repos/acme/web/pulls/42.diff":
			_, _ = io.WriteString(w, prDiff)
		case p == "/repos/acme/web/pulls/42/commits":
			commits := []map[string]any{{"sha": "abc123", "commit": map[string]any{"message": "Apply coupons\n\nbody", "author": map[string]string{"name": "Ada"}}}}
			f.mu.Lock()
			switch f.head {
			case "def456":
				commits = append(commits, map[string]any{"sha": "def456", "commit": map[string]any{"message": "Round the total"}})
			case "fff000":
				commits = []map[string]any{{"sha": "fff000", "commit": map[string]any{"message": "Apply coupons, squashed"}}}
			}
			f.mu.Unlock()
			send(commits)
		case p == "/repos/acme/web/pulls/42/files":
			f.mu.Lock()
			file := cmp.Or(f.file, "web/coupon.ts")
			f.mu.Unlock()
			send([]map[string]any{{"filename": file, "status": "modified", "additions": 2, "deletions": 1}})
		case p == "/repos/acme/web/pulls/42/reviews" && r.Method == http.MethodGet:
			send([]map[string]any{{"id": 3, "comments_count": 1, "user": map[string]string{"login": "carol"}, "state": "COMMENT", "body": "A question"},
				{"id": 4, "comments_count": 0, "user": map[string]string{"login": "dave"}, "state": "APPROVED"}})
		case p == "/repos/acme/web/pulls/42/reviews/3/comments":
			send([]map[string]any{{"user": map[string]string{"login": "carol"}, "path": "web/coupon.ts", "body": "Why the subtotal?",
				"position": 0, "original_position": 21}})
		case p == "/repos/acme/web/pulls" && r.Method == http.MethodGet:
			f.mu.Lock()
			f.listed = append(f.listed, r.URL.RawQuery)
			fork := f.fork
			f.mu.Unlock()
			repo := func(name string) map[string]any { return map[string]any{"full_name": name} }
			list := []map[string]any{
				{"number": 42, "title": "Apply coupon codes", "state": "open", "user": map[string]string{"login": f.author},
					"base": map[string]any{"ref": "main", "repo": repo("acme/web")}, "head": map[string]any{"ref": "feature/coupons", "repo": repo("Acme/Web")},
					"requested_reviewers": []map[string]string{{"login": "sam"}}, "labels": []map[string]string{{"name": "checkout"}},
					"html_url": "https://forge.example/acme/web/pulls/42"},
				{"number": 41, "title": "WIP: Gift cards", "state": "open", "draft": true, "user": map[string]string{"login": "erin"},
					"base": map[string]string{"ref": "main"}, "head": map[string]string{"ref": "gift-cards"}},
			}
			if fork {
				list = append([]map[string]any{{"number": 43, "title": "Coupons, my way", "state": "open", "user": map[string]string{"login": "mallory"},
					"base": map[string]any{"ref": "main", "repo": repo("acme/web")}, "head": map[string]any{"ref": "feature/coupons", "repo": repo("mallory/web")}}}, list...)
			}
			send(list)
		case p == "/user/repos":
			send([]map[string]any{{"full_name": "acme/web", "description": "The shop"}, {"full_name": "acme/api", "private": true}})
		case p == "/repos/acme/web/pulls/42/reviews" && r.Method == http.MethodPost:
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.mu.Lock()
			f.posted = append(f.posted, body)
			f.mu.Unlock()
			send(map[string]any{"id": 7, "html_url": "https://forge.example/acme/web/pulls/42#review-7"})
		case p == "/repos/acme/web":
			send(map[string]any{"allow_merge_commits": true, "allow_squash_merge": true, "allow_rebase": false, "default_merge_style": "squash"})
		case p == "/repos/acme/web/pulls/42/merge" && r.Method == http.MethodPost:
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.mu.Lock()
			defer f.mu.Unlock()
			if body["head_commit_id"] != f.head {
				http.Error(w, `{"message":"head out of date"}`, http.StatusConflict)
				return
			}
			f.merges, f.merged = append(f.merges, body["Do"]+" "+body["head_commit_id"]), true
		case p == "/repos/acme/web/commits/"+f.head+"/status" && f.passed:
			send(map[string]any{"state": "success", "statuses": []map[string]any{{"context": "ci/test", "status": "success"}}})
		case p == "/repos/acme/web/commits/"+f.head+"/status":
			send(map[string]any{"state": "failure", "statuses": []map[string]any{
				{"context": "ci/test", "status": "failure", "description": "2 tests failed", "target_url": "https://forge.example/acme/web/actions/runs/5",
					"created_at": "2026-11-12T09:00:00Z", "updated_at": "2026-11-12T09:04:00Z"},
				{"context": "ci/lint", "status": "success"},
			}})
		case p == "/repos/acme/web/issues/42/comments" && r.Method == http.MethodPost:
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.mu.Lock()
			f.comments = append(f.comments, body["body"].(string))
			f.mu.Unlock()
			send(map[string]any{"id": 9, "html_url": "https://forge.example/acme/web/pulls/42#issuecomment-9"})
		case p == "/repos/acme/web/issues/42/comments":
			send([]map[string]any{{"user": map[string]string{"login": "bob"}, "body": "LGTM?"}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func newReviewHarness(t *testing.T) (*Service, *store.Store, store.Sandbox, *reviewForge) {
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
	ff := newReviewForge(t)
	sec := store.Secret{ID: store.NewID(), Name: "FORGE_TOKEN", Sealed: []byte("sealed"), Hosts: []string{"127.0.0.1"}}
	f, err := st.CreateForge(ctx, store.Forge{ID: store.NewID(), EnvironmentID: env.ID, Name: "forge", Kind: KindForgejo, BaseURL: ff.srv.URL}, sec)
	if err != nil {
		t.Fatal(err)
	}
	sb, err := st.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: "webshop"})
	if err != nil {
		t.Fatal(err)
	}
	svc := &Service{Store: st, Secrets: fakeSecrets{env.ID + "/" + f.SecretID: forgeToken}, Dir: t.TempDir(), Client: ff.srv.Client()}
	svc.httpClient()
	return svc, st, sb, ff
}

func callReviewTool(t *testing.T, handle func(context.Context, store.Sandbox, json.RawMessage) (any, error), sb store.Sandbox, args string) (map[string]any, error) {
	t.Helper()
	out, err := handle(context.Background(), sb, json.RawMessage(args))
	if err != nil {
		return nil, err
	}
	b, _ := json.Marshal(out)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return m, nil
}

func TestPullRequestReadAnswersWithoutTheDiff(t *testing.T) {
	svc, _, sb, _ := newReviewHarness(t)
	got, err := callReviewTool(t, svc.toolPullRequestRead, sb, `{"repository":"acme/web","number":42}`)
	if err != nil {
		t.Fatal(err)
	}
	if got["title"] != "Apply coupon codes" || got["author"] != "someone" {
		t.Fatalf("read: %v", got)
	}
	commits := got["commits"].([]any)
	if len(commits) != 1 || commits[0].(map[string]any)["subject"] != "Apply coupons" {
		t.Fatalf("commits: %v", commits)
	}
	if files := got["files"].([]any); len(files) != 1 || got["diff"] != nil {
		t.Fatalf("files %v, diff %v", files, got["diff"])
	}
	if c := got["comments"].([]any); len(c) != 1 {
		t.Fatalf("comments: %v", c)
	}
}

func TestReviewDraftWaitsForApprovalAndPostsTheEdits(t *testing.T) {
	svc, st, sb, ff := newReviewHarness(t)
	ctx := context.Background()
	// A line outside the diff is refused before the card exists.
	_, err := callReviewTool(t, svc.toolPullRequestReview, sb, `{"repository":"acme/web","number":42,"verdict":"request_changes","summary":"x",
		"comments":[{"path":"web/coupon.ts","line":90,"body":"here"}]}`)
	if !integrations.IsToolError(err) || !strings.Contains(err.Error(), "not in the pull request's diff") {
		t.Fatalf("outside the diff: %v", err)
	}
	draft := `{"repository":"acme/web","number":42,"verdict":"request_changes","summary":"Validate against the final total.",
		"comments":[{"path":"web/coupon.ts","line":21,"body":"Use finalTotal(cart)"},{"path":"web/coupon.ts","line":21,"side":"old","body":"This was right"}]}`
	got, err := callReviewTool(t, svc.toolPullRequestReview, sb, draft)
	if err != nil || got["status"] != "awaiting approval" || got["approval"] == "" {
		t.Fatalf("draft: %v %v", got, err)
	}
	// A second draft replaces the first.
	keyed := strings.Replace(draft, `"number":42,`, `"number":42,"idempotency_key":"k1",`, 1)
	second, err := callReviewTool(t, svc.toolPullRequestReview, sb, keyed)
	if err != nil {
		t.Fatal(err)
	}
	pending, err := st.Approvals(ctx, sb.EnvironmentID, store.StatusPending, 10)
	if err != nil || len(pending) != 1 || pending[0].Kind != KindReview || pending[0].ID != second["approval"] {
		t.Fatalf("pending: %v %v", pending, err)
	}
	// Asked again with its key, as after a timeout, the draft answers instead of being replaced.
	again, err := callReviewTool(t, svc.toolPullRequestReview, sb, keyed)
	if err != nil || again["approval"] != second["approval"] || again["status"] != "awaiting approval" {
		t.Fatalf("again: %v %v", again, err)
	}
	if pending, _ = st.Approvals(ctx, sb.EnvironmentID, store.StatusPending, 10); len(pending) != 1 || pending[0].ID != second["approval"] {
		t.Fatalf("the keyed call drafted again: %v", pending)
	}
	a := pending[0]
	if res, settled, err := svc.reviewOutcome(ctx, a); err != nil || settled || res != nil {
		t.Fatalf("outcome while pending: %v %v %v", res, settled, err)
	}
	detail, err := svc.ReviewDetail(ctx, a)
	if err != nil || detail.Draft.Account != "sam" || detail.Draft.Own || len(detail.Draft.Comments) != 2 || detail.Review.HeadSHA != "abc123" {
		t.Fatalf("detail: %+v %v", detail, err)
	}
	status, _ := callReviewTool(t, svc.toolReviewStatus, sb, `{"repository":"acme/web","number":42}`)
	if status["status"] != "awaiting approval" {
		t.Fatalf("status: %v", status)
	}

	// The user drops a comment, rewords the summary and keeps the attribution line.
	edit := &ReviewEdit{Verdict: VerdictRequestChanges, Summary: "Check the final total.", Attribution: true,
		Comments: []ReviewEditComment{{Path: "web/coupon.ts", Line: 21, Body: "Use finalTotal(cart)"}}}
	if err := svc.decideReview(ctx, a, integrations.Decision{Action: integrations.Allow, Options: integrations.Options(ReviewOptions{Review: edit})}); err != nil {
		t.Fatal(err)
	}
	if len(ff.posted) != 1 {
		t.Fatalf("posted: %v", ff.posted)
	}
	p := ff.posted[0]
	if p["event"] != "REQUEST_CHANGES" || p["commit_id"] != "abc123" || !strings.HasPrefix(p["body"].(string), "Check the final total.") ||
		!strings.HasSuffix(p["body"].(string), "— Review by an agent in webshop") {
		t.Fatalf("post: %v", p)
	}
	comments := p["comments"].([]any)
	if len(comments) != 1 || comments[0].(map[string]any)["new_position"] != float64(21) {
		t.Fatalf("comments: %v", comments)
	}
	status, _ = callReviewTool(t, svc.toolReviewStatus, sb, `{"repository":"acme/web","number":42}`)
	if status["status"] != "posted" || status["url"] != "https://forge.example/acme/web/pulls/42#review-7" {
		t.Fatalf("status: %v", status)
	}
	if res, settled, err := svc.reviewOutcome(ctx, a); err != nil || !settled || res["status"] != "posted" {
		t.Fatalf("outcome once posted: %v %v %v", res, settled, err)
	}
	if again, _ = callReviewTool(t, svc.toolPullRequestReview, sb, keyed); again["status"] != "posted" {
		t.Fatalf("again once posted: %v", again)
	}
	note, done, err := svc.PromptNote(ctx, sb.EnvironmentID, sb.ID, "")
	if err != nil || !strings.Contains(note, "your review of acme/web#42 on forge was posted: https://forge.example/acme/web/pulls/42#review-7") {
		t.Fatalf("prompt note: %q %v", note, err)
	}
	done()
	if note, _, _ := svc.PromptNote(ctx, sb.EnvironmentID, sb.ID, ""); note != "" {
		t.Fatalf("the note repeats: %q", note)
	}
}

func TestAVerdictOnYourOwnPullRequestPostsAsAComment(t *testing.T) {
	svc, st, sb, ff := newReviewHarness(t)
	ff.author = "Sam"
	ctx := context.Background()
	got, err := callReviewTool(t, svc.toolPullRequestReview, sb, `{"forge":"forge","repository":"acme/web","number":42,"verdict":"approve","summary":"Looks good."}`)
	if err != nil || got["note"] == nil {
		t.Fatalf("draft: %v %v", got, err)
	}
	pending, _ := st.Approvals(ctx, sb.EnvironmentID, store.StatusPending, 10)
	if err := svc.decideReview(ctx, pending[0], integrations.Decision{Action: integrations.Allow}); err != nil {
		t.Fatal(err)
	}
	if p := ff.posted[0]; p["event"] != "COMMENT" || p["body"] != "**Approved.**\n\nLooks good." {
		t.Fatalf("post: %v", p)
	}
}

func TestADiscardedReviewTellsTheAgentWithTheNote(t *testing.T) {
	svc, st, sb, ff := newReviewHarness(t)
	ctx := context.Background()
	if _, err := callReviewTool(t, svc.toolPullRequestReview, sb, `{"repository":"acme/web","number":42,"verdict":"comment","summary":"Nits."}`); err != nil {
		t.Fatal(err)
	}
	pending, _ := st.Approvals(ctx, sb.EnvironmentID, store.StatusPending, 10)
	if err := svc.decideReview(ctx, pending[0], integrations.Decision{Action: integrations.Deny, Note: "Too picky"}); err != nil {
		t.Fatal(err)
	}
	if len(ff.posted) != 0 {
		t.Fatalf("a discarded review was posted: %v", ff.posted)
	}
	text, sent, err := svc.ReviewFeedback(ctx, sb.EnvironmentID, pending[0].ID, "Too picky")
	if err != nil || !strings.Contains(text, "I discarded it") || !strings.HasSuffix(text, "Too picky") {
		t.Fatalf("feedback: %q %v", text, err)
	}
	sent()
	if note, _, _ := svc.PromptNote(ctx, sb.EnvironmentID, sb.ID, ""); note != "" {
		t.Fatalf("the prompt repeats what the feedback said: %q", note)
	}
}

func TestAReviewNeedsASummaryOnlyWithoutLineComments(t *testing.T) {
	svc, _, sb, _ := newReviewHarness(t)
	_, err := callReviewTool(t, svc.toolPullRequestReview, sb, `{"repository":"acme/web","number":42,"verdict":"comment"}`)
	if !integrations.IsToolError(err) || !strings.Contains(err.Error(), "write a summary or a comment on a line") {
		t.Fatalf("no summary, no comments: %v", err)
	}
	for _, verdict := range []string{"comment", "request_changes"} {
		got, err := callReviewTool(t, svc.toolPullRequestReview, sb, `{"repository":"acme/web","number":42,"verdict":"`+verdict+`",
			"comments":[{"path":"web/coupon.ts","line":21,"body":"Use finalTotal(cart)"}]}`)
		if err != nil || got["status"] != "awaiting approval" {
			t.Fatalf("%s with only a line comment: %v %v", verdict, got, err)
		}
	}
	// GitHub gets no body key at all for it.
	var in map[string]any
	call := func(_ context.Context, _, _, _ string, body, _ any) error {
		b, _ := json.Marshal(body)
		return json.Unmarshal(b, &in)
	}
	if _, err := postReview(context.Background(), call, true, "t", "acme", "web", 42, ReviewPost{Verdict: VerdictComment, CommitID: "abc",
		Comments: []ReviewComment{{Path: "a.go", Line: 4, Side: "new", Body: "y"}}}); err != nil {
		t.Fatal(err)
	}
	if _, ok := in["body"]; ok || in["event"] != "COMMENT" {
		t.Fatalf("posted %v", in)
	}
}

func TestReviewDiffLines(t *testing.T) {
	d := parseDiffLines(prDiff)
	for _, c := range []struct {
		c    ReviewComment
		want bool
	}{
		{ReviewComment{Path: "web/coupon.ts", Line: 20, Side: "new"}, true},
		{ReviewComment{Path: "web/coupon.ts", Line: 22, Side: "new"}, true},
		{ReviewComment{Path: "web/coupon.ts", Line: 24, Side: "new"}, true},
		{ReviewComment{Path: "web/coupon.ts", Line: 25, Side: "new"}, false},
		{ReviewComment{Path: "web/coupon.ts", Line: 21, Side: "old"}, true},
		{ReviewComment{Path: "web/coupon.ts", Line: 22, Side: "old"}, false},
		{ReviewComment{Path: "other.ts", Line: 20, Side: "new"}, false},
	} {
		if got := d.has(c.c); got != c.want {
			t.Errorf("%+v: %v, want %v", c.c, got, c.want)
		}
	}
}

// TestReviewDiffLinesReadQuotedPaths: git ends a name with a space by a tab on the --- and
// +++ lines, and C-quotes one with a non-ASCII byte, a quote or a control character.
func TestReviewDiffLinesReadQuotedPaths(t *testing.T) {
	header := "diff " + "--git "
	diff := header + "a/my notes.txt b/my notes.txt\n" +
		"index 1111111..2222222 100644\n" +
		"--- a/my notes.txt\t\n" +
		"+++ b/my notes.txt\t\n" +
		"@@ -1,2 +1,2 @@\n" +
		" kept\n" +
		"-old\n" +
		"+new\n" +
		header + `"a/caf\303\251.txt" "b/caf\303\251.txt"` + "\n" +
		"new file mode 100644\n" +
		"--- /dev/null\n" +
		`+++ "b/caf\303\251.txt"` + "\n" +
		"@@ -0,0 +1 @@\n" +
		"+bonjour\n" +
		header + `a/plain.txt "b/say \"hi\".txt"` + "\n" +
		"similarity index 90%\n" +
		"rename from plain.txt\n" +
		`rename to "say \"hi\".txt"` + "\n" +
		"--- a/plain.txt\n" +
		`+++ "b/say \"hi\".txt"` + "\n" +
		"@@ -1 +1 @@\n" +
		"-a\n" +
		"+b\n" +
		header + `"a/gone\tnow.txt" "b/gone\tnow.txt"` + "\n" +
		"deleted file mode 100644\n" +
		`--- "a/gone\tnow.txt"` + "\n" +
		"+++ /dev/null\n" +
		"@@ -1 +0,0 @@\n" +
		"-bye\n"
	d := parseDiffLines(diff)
	for _, c := range []struct {
		c    ReviewComment
		want bool
	}{
		{ReviewComment{Path: "my notes.txt", Line: 2, Side: "new"}, true},
		{ReviewComment{Path: "my notes.txt", Line: 2, Side: "old"}, true},
		{ReviewComment{Path: "my notes.txt\t", Line: 2, Side: "new"}, false},
		{ReviewComment{Path: "café.txt", Line: 1, Side: "new"}, true},
		{ReviewComment{Path: `say "hi".txt`, Line: 1, Side: "new"}, true},
		{ReviewComment{Path: "plain.txt", Line: 1, Side: "old"}, true},
		{ReviewComment{Path: "gone\tnow.txt", Line: 1, Side: "old"}, true},
	} {
		if got := d.has(c.c); got != c.want {
			t.Errorf("%q line %d %s: %v, want %v", c.c.Path, c.c.Line, c.c.Side, got, c.want)
		}
	}
	if d.oldPath[`say "hi".txt`] != "plain.txt" || d.oldPath["café.txt"] != "café.txt" {
		t.Errorf("old paths = %q", d.oldPath)
	}
	for _, c := range []struct{ line, old, new string }{
		{"a/x y b/x y", "x y", "x y"},
		{"a/a b/c b/a b/c", "a b/c", "a b/c"},
		{"a/old b/new", "old", "new"},
		{`"a/\"q\"" b/plain`, `"q"`, "plain"},
	} {
		o, n, ok := gitHeaderPaths(c.line)
		if !ok || o != c.old || n != c.new {
			t.Errorf("%q: %q %q %v, want %q %q", c.line, o, n, ok, c.old, c.new)
		}
	}
}

func TestGitHubReviewsNameTheirSides(t *testing.T) {
	var got map[string]any
	var path string
	call := func(_ context.Context, _, _, p string, in, out any) error {
		path = p
		b, _ := json.Marshal(in)
		_ = json.Unmarshal(b, &got)
		return nil
	}
	_, err := postReview(context.Background(), call, true, "t", "acme", "web", 42, ReviewPost{Verdict: VerdictApprove, Body: "ok", CommitID: "abc",
		Comments: []ReviewComment{{Path: "a.go", Line: 3, Side: "old", Body: "x"}, {Path: "a.go", Line: 4, Side: "new", Body: "y"}}})
	if err != nil {
		t.Fatal(err)
	}
	c := got["comments"].([]any)
	if path != "/repos/acme/web/pulls/42/reviews" || got["event"] != "APPROVE" ||
		c[0].(map[string]any)["side"] != "LEFT" || c[1].(map[string]any)["side"] != "RIGHT" || c[1].(map[string]any)["line"] != float64(4) {
		t.Fatalf("%s %v", path, got)
	}
}

func TestReviewHeadCountsTheCommitsSinceTheDraft(t *testing.T) {
	svc, st, sb, ff := newReviewHarness(t)
	ctx := context.Background()
	got, err := callReviewTool(t, svc.toolPullRequestReview, sb, `{"repository":"acme/web","number":42,"verdict":"comment","summary":"Looks fine."}`)
	if err != nil {
		t.Fatal(err)
	}
	r, err := st.LatestGitReview(ctx, sb.EnvironmentID, sb.ID, "forge", "acme", "web", 42)
	pending := []store.GitReview{r}
	if err != nil || len(pending) != 1 {
		t.Fatalf("pending %v, %v (answer %v)", pending, err, got)
	}
	id := pending[0].ApprovalID
	for _, c := range []struct {
		head      string
		commits   int
		rewritten bool
	}{{"abc123", 0, false}, {"def456", 1, false}, {"fff000", 0, true}} {
		ff.mu.Lock()
		ff.head = c.head
		ff.mu.Unlock()
		h, err := svc.ReviewHead(ctx, sb.EnvironmentID, id)
		if err != nil {
			t.Fatal(err)
		}
		if h.SHA != c.head || h.NewCommits != c.commits || h.Rewritten != c.rewritten {
			t.Errorf("head %s: %+v", c.head, h)
		}
	}
}

// A read clips each text to maxReadBody and says where the whole is; ~/forge keeps the whole,
// so the info it was given stays as it is.
func TestPullRequestReadClipsBodies(t *testing.T) {
	long := strings.Repeat("b", maxReadBody+100)
	info := PullRequestInfo{Body: long, Reviews: []PRReview{{Body: long}}, LineComments: []PRLineComment{{Body: "short"}},
		Comments: []PRComment{{Body: long}}}
	got := clipBodies(info, "see ~/forge")
	for _, b := range []string{got.Body, got.Reviews[0].Body, got.Comments[0].Body} {
		if len(b) > maxReadBody+100 || !strings.HasSuffix(b, "…(truncated, 100 more characters; see ~/forge)") {
			t.Fatalf("clipped: %d bytes, %q", len(b), b[len(b)-60:])
		}
	}
	if got.LineComments[0].Body != "short" {
		t.Fatalf("short: %q", got.LineComments[0].Body)
	}
	if info.Reviews[0].Body != long || info.Comments[0].Body != long {
		t.Fatal("the read changed what ~/forge keeps")
	}
}
