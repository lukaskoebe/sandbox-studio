package gitreview

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

func TestPullRequestListShowsAnyonesPullRequests(t *testing.T) {
	svc, _, sb, ff := newReviewHarness(t)
	got, err := callReviewTool(t, svc.toolPullRequestList, sb, `{"repository":"acme/web"}`)
	if err != nil {
		t.Fatal(err)
	}
	prs := got["pullRequests"].([]any)
	first, second := prs[0].(map[string]any), prs[1].(map[string]any)
	if len(prs) != 2 || got["repository"] != "acme/web" || got["forge"] != "forge" ||
		first["number"] != float64(42) || first["author"] != "someone" || first["head"] != "feature/coupons" ||
		first["requestedReviewers"].([]any)[0] != "lukas" || first["labels"].([]any)[0] != "checkout" ||
		second["draft"] != true || second["author"] != "erin" {
		t.Fatalf("list: %v", got)
	}
	if ff.listed[0] != "limit=30&sort=recentupdate&state=open" {
		t.Fatalf("query: %q", ff.listed[0])
	}
	got, err = callReviewTool(t, svc.toolPullRequestList, sb, `{"repository":"acme/web","state":"all","limit":1}`)
	if err != nil || len(got["pullRequests"].([]any)) != 1 || ff.listed[1] != "limit=1&sort=recentupdate&state=all" {
		t.Fatalf("one of all: %v %v %q", got, err, ff.listed)
	}
	for args, want := range map[string]string{
		`{"repository":"acme/web","state":"merged"}`: "state is open, closed or all",
		`{"repository":"web"}`:                       "repository is owner/repo",
		`{"repository":"acme/web","forge":"nope"}`:   `no forge "nope"`,
	} {
		if _, err := callReviewTool(t, svc.toolPullRequestList, sb, args); !integrations.IsToolError(err) || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: %v, want %q", args, err, want)
		}
	}
}

func TestPullRequestReadShowsTheReviewsLineComments(t *testing.T) {
	svc, _, sb, _ := newReviewHarness(t)
	out, err := svc.toolPullRequestRead(context.Background(), sb, json.RawMessage(`{"repository":"acme/web","number":42}`))
	if err != nil {
		t.Fatal(err)
	}
	info := out.(PullRequestInfo)
	if len(info.Reviews) != 2 || len(info.LineComments) != 1 {
		t.Fatalf("reviews %+v, line comments %+v", info.Reviews, info.LineComments)
	}
	if c := info.LineComments[0]; c.Author != "carol" || c.Path != "web/coupon.ts" || c.Line != 21 || c.Side != "old" {
		t.Fatalf("line comment: %+v", c)
	}
}

func TestGitHubLineCommentsComeFromThePullRequest(t *testing.T) {
	var paths []string
	call := func(_ context.Context, _, _, p string, _, out any) error {
		paths = append(paths, p)
		var body string
		switch {
		case strings.HasSuffix(p, "/pulls/42"):
			body = `{"number":42,"user":{"login":"someone"}}`
		case strings.Contains(p, "/pulls/42/comments"):
			body = `[{"user":{"login":"carol"},"path":"a.go","line":null,"original_line":7,"side":"LEFT","body":"old"},
				{"user":{"login":"dave"},"path":"a.go","line":9,"original_line":8,"side":"RIGHT","body":"new"}]`
		default:
			body = `[]`
		}
		return json.Unmarshal([]byte(body), out)
	}
	info, err := readPullRequest(context.Background(), call, true, "t", "acme", "web", 42)
	if err != nil {
		t.Fatal(err)
	}
	want := []PRLineComment{{Author: "carol", Path: "a.go", Line: 7, Side: "old", Body: "old"}, {Author: "dave", Path: "a.go", Line: 9, Side: "new", Body: "new"}}
	if len(info.LineComments) != 2 || info.LineComments[0] != want[0] || info.LineComments[1] != want[1] {
		t.Fatalf("line comments %+v (%v)", info.LineComments, paths)
	}
}

// Reviews and comments come oldest first, a page at a time: a read keeps the newest and says
// older ones are left out. A list the forge answers whole is cut to its newest.
func TestPullRequestReadKeepsTheNewestReviewsAndComments(t *testing.T) {
	for _, tc := range []struct {
		total int
		paged bool
		more  bool
	}{{0, true, false}, {30, true, false}, {50, true, false}, {51, true, true}, {100, true, true}, {101, true, true}, {1234, true, true},
		{30, false, false}, {120, false, true}} {
		calls := 0
		call := func(_ context.Context, _, _, p string, _, out any) error {
			calls++
			u, err := url.Parse(p)
			if err != nil {
				return err
			}
			page, _ := strconv.Atoi(u.Query().Get("page"))
			size, _ := strconv.Atoi(u.Query().Get("per_page"))
			list := []int{}
			for i := range tc.total {
				if !tc.paged || i/size == page-1 {
					list = append(list, i)
				}
			}
			data, _ := json.Marshal(list)
			return json.Unmarshal(data, out)
		}
		got, more, err := newestOf[int](context.Background(), call, "t", "/list", tc.paged)
		want := []int{}
		for i := max(0, tc.total-pageSize); i < tc.total; i++ {
			want = append(want, i)
		}
		if err != nil || more != tc.more || fmt.Sprint(got) != fmt.Sprint(want) || calls > 22 {
			t.Errorf("%d items (paged %t): %v, more %t, %d calls, %v", tc.total, tc.paged, got, more, calls, err)
		}
	}

	// A busy pull request on GitHub: its newest comments are read.
	call := func(_ context.Context, _, _, p string, _, out any) error {
		u, _ := url.Parse(p)
		page, _ := strconv.Atoi(u.Query().Get("page"))
		body := `[]`
		switch {
		case strings.HasSuffix(u.Path, "/pulls/42"):
			body = `{"number":42,"user":{"login":"someone"}}`
		case strings.HasSuffix(u.Path, "/issues/42/comments") && page > 0:
			var list []string
			for i := (page - 1) * pageSize; i < min(page*pageSize, 120); i++ {
				list = append(list, fmt.Sprintf(`{"user":{"login":"bob"},"body":"comment %d"}`, i))
			}
			body = "[" + strings.Join(list, ",") + "]"
		}
		return json.Unmarshal([]byte(body), out)
	}
	info, err := readPullRequest(context.Background(), call, true, "t", "acme", "web", 42)
	if err != nil {
		t.Fatal(err)
	}
	if len(info.Comments) != pageSize || info.Comments[0].Body != "comment 70" || info.Comments[pageSize-1].Body != "comment 119" ||
		!info.MoreComments || info.MoreReviews || info.MoreLineComments {
		t.Fatalf("comments %d, from %q, more %t %t %t", len(info.Comments), info.Comments[0].Body, info.MoreComments, info.MoreReviews, info.MoreLineComments)
	}
}

func TestRepositoriesListsEachForge(t *testing.T) {
	svc, st, sb, _ := newReviewHarness(t)
	ctx := context.Background()
	if _, err := st.CreateForge(ctx, store.Forge{ID: store.NewID(), EnvironmentID: sb.EnvironmentID, Name: "plain", Kind: KindSSH,
		BaseURL: "ssh://git@git.example", Auth: store.ForgeAuthAgent}, store.Secret{}); err != nil {
		t.Fatal(err)
	}
	out, err := svc.toolRepositories(ctx, sb, json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	forges := out.(map[string]any)["forges"].([]forgeView)
	byName := map[string]forgeView{}
	for _, f := range forges {
		byName[f.Name] = f
	}
	fj, plain := byName["forge"], byName["plain"]
	if len(forges) != 2 || !fj.Reviews || fj.Remote != "https://"+Host+"/forge/" || len(fj.Repositories) != 2 || fj.Repositories[1].Path != "acme/api" {
		t.Fatalf("forgejo: %+v", fj)
	}
	if plain.Reviews || len(plain.Repositories) != 0 || !strings.Contains(plain.Note, "no list") {
		t.Fatalf("ssh: %+v", plain)
	}
	out, err = svc.toolRepositories(ctx, sb, json.RawMessage(`{"forge":"forge","query":"SHOP"}`))
	if err != nil {
		t.Fatal(err)
	}
	if f := out.(map[string]any)["forges"].([]forgeView); len(f) != 1 || len(f[0].Repositories) != 1 || f[0].Repositories[0].Path != "acme/web" {
		t.Fatalf("query: %+v", f)
	}
	if _, err := svc.toolRepositories(ctx, sb, json.RawMessage(`{"forge":"nope"}`)); !integrations.IsToolError(err) {
		t.Fatalf("unknown forge: %v", err)
	}
}

// An ssh forge with an API token lists its repositories and pull requests through the API,
// under its own name, and says why it can't once the token is gone.
func TestSSHForgeWithAnAPIServesThePullRequestTools(t *testing.T) {
	svc, st, sb, ff := newReviewHarness(t)
	ctx := context.Background()
	old, err := st.ForgeByName(ctx, sb.EnvironmentID, "forge")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteForge(ctx, sb.EnvironmentID, old.ID); err != nil {
		t.Fatal(err)
	}
	api := store.Secret{ID: store.NewID(), Name: "FORGE_CODEBERG_TOKEN", Sealed: []byte("sealed"), Hosts: []string{"127.0.0.1"}}
	f, err := st.CreateForgeWithAPI(ctx, store.Forge{ID: store.NewID(), EnvironmentID: sb.EnvironmentID, Name: "codeberg", Kind: KindSSH,
		BaseURL: "ssh://git@codeberg.org", Auth: store.ForgeAuthAgent, APIKind: KindForgejo, APIURL: ff.srv.URL}, store.Secret{}, api)
	if err != nil {
		t.Fatal(err)
	}
	svc.Secrets = fakeSecrets{sb.EnvironmentID + "/" + f.APISecretID: forgeToken}

	got, err := callReviewTool(t, svc.toolPullRequestList, sb, `{"repository":"acme/web"}`)
	if err != nil {
		t.Fatal(err)
	}
	if got["forge"] != "codeberg" || len(got["pullRequests"].([]any)) != 2 {
		t.Fatalf("list: %v", got)
	}
	out, err := svc.toolRepositories(ctx, sb, json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if v := out.(map[string]any)["forges"].([]forgeView); len(v) != 1 || !v[0].Reviews || v[0].API != KindForgejo || len(v[0].Repositories) != 2 {
		t.Fatalf("repositories: %+v", v)
	}

	// Testing the forge asks its API whose token it has.
	if c, err := svc.TestForge(ctx, f, ""); err != nil || c.User == "" {
		t.Fatalf("test: %+v, %v", c, err)
	}

	if err := st.RemoveForgeAPI(ctx, sb.EnvironmentID, f.ID); err != nil {
		t.Fatal(err)
	}
	for _, args := range []string{`{"repository":"acme/web"}`, `{"repository":"acme/web","forge":"codeberg"}`} {
		_, err := callReviewTool(t, svc.toolPullRequestList, sb, args)
		if !integrations.IsToolError(err) || !strings.Contains(err.Error(), "codeberg is an SSH forge without an API token; the user adds one to it in Settings → Git forges") {
			t.Fatalf("%s without the API: %v", args, err)
		}
	}
	if err := st.DeleteForge(ctx, sb.EnvironmentID, f.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := callReviewTool(t, svc.toolPullRequestList, sb, `{"repository":"acme/web"}`); !integrations.IsToolError(err) || !strings.Contains(err.Error(), "has no forges") {
		t.Fatalf("no forges: %v", err)
	}
}
