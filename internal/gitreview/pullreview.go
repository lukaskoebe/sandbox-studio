package gitreview

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Reviewer is what a forge needs for teammates to review its pull requests
// (docs/git-review.md#pull-request-reviews): Forgejo, Gitea and GitHub, whose REST APIs share
// the shapes used here, and GitLab's merge requests (gitlabreview.go).
type Reviewer interface {
	// ReadPullRequest returns a pull request with its commits, files, reviews and comments.
	ReadPullRequest(ctx context.Context, token, owner, repo string, number int) (PullRequestInfo, error)
	// PullRequestDiff returns the pull request's unified diff, cut at max bytes; truncated
	// says whether it was.
	PullRequestDiff(ctx context.Context, token, owner, repo string, number int, max int64) (diff string, truncated bool, err error)
	// ListPullRequests lists a repository's pull requests in state open, closed or all, most
	// recently updated first, at most limit of them.
	ListPullRequests(ctx context.Context, token, owner, repo, state string, limit int) ([]PRSummary, error)
	// PostReview posts a review and returns its web URL.
	PostReview(ctx context.Context, token, owner, repo string, number int, r ReviewPost) (string, error)
}

// PullRequestInfo is a pull request as git_pull_request_read answers it.
type PullRequestInfo struct {
	Number           int             `json:"number"`
	Title            string          `json:"title"`
	Body             string          `json:"body,omitempty"`
	State            string          `json:"state" doc:"open or closed"`
	Merged           bool            `json:"merged,omitempty"`
	URL              string          `json:"url,omitempty"`
	Author           string          `json:"author"`
	Base             PRBranch        `json:"base"`
	Head             PRBranch        `json:"head"`
	Commits          []PRCommit      `json:"commits"`
	MoreCommits      bool            `json:"moreCommits,omitempty" doc:"The pull request has more commits than listed"`
	Files            []PRFile        `json:"files"`
	MoreFiles        bool            `json:"moreFiles,omitempty" doc:"The pull request changes more files than listed"`
	Reviews          []PRReview      `json:"reviews" doc:"The newest reviews, oldest first"`
	MoreReviews      bool            `json:"moreReviews,omitempty" doc:"Older reviews aren't listed"`
	LineComments     []PRLineComment `json:"lineComments,omitempty" doc:"The reviews' newest comments on lines of the diff, oldest first"`
	MoreLineComments bool            `json:"moreLineComments,omitempty" doc:"Older line comments aren't listed"`
	Comments         []PRComment     `json:"comments" doc:"The newest comments on the pull request's conversation, oldest first"`
	MoreComments     bool            `json:"moreComments,omitempty" doc:"Older comments on the conversation aren't listed"`
	// threadErr is why the line comments have no threads, on a forge that has them.
	threadErr error
}

// PRBranch is a pull request's base or head.
type PRBranch struct {
	Ref string `json:"ref"`
	SHA string `json:"sha"`
}

// PRCommit is one commit of a pull request.
type PRCommit struct {
	SHA     string `json:"sha"`
	Subject string `json:"subject"`
	Author  string `json:"author"`
}

// PRFile is a file a pull request changes.
type PRFile struct {
	Path      string `json:"path"`
	Status    string `json:"status" doc:"added, modified, removed, renamed and so on, as the forge says"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
}

// PRReview is a review posted on a pull request.
type PRReview struct {
	Author string    `json:"author"`
	State  string    `json:"state" doc:"As the forge says, such as APPROVED, REQUEST_CHANGES or COMMENTED"`
	Body   string    `json:"body,omitempty"`
	When   time.Time `json:"when"`
}

// PRLineComment is a review's comment on a line of a pull request's diff.
type PRLineComment struct {
	Author string    `json:"author"`
	Path   string    `json:"path"`
	Line   int       `json:"line,omitempty" doc:"The line's number in the new file, or in the old one for side old"`
	Side   string    `json:"side" enum:"new,old"`
	Body   string    `json:"body"`
	When   time.Time `json:"when"`
	// Thread is the review thread the comment is in, on GitHub and GitLab: replies share it.
	Thread   string `json:"thread,omitempty" doc:"The review thread the comment is in, which git_pull_request_resolve takes; its replies share it"`
	Resolved bool   `json:"resolved,omitempty" doc:"The thread is resolved"`
	// id is the comment's ID on the forge, which finds its thread.
	id int64
}

// PRComment is a comment on a pull request's conversation.
type PRComment struct {
	Author string    `json:"author"`
	Body   string    `json:"body"`
	When   time.Time `json:"when"`
	// Thread is the resolvable thread the comment is in, on GitLab, where a comment on the
	// conversation can start one as a line comment does.
	Thread   string `json:"thread,omitempty" doc:"The resolvable thread the comment is in (GitLab), which git_pull_request_resolve takes; its replies share it"`
	Resolved bool   `json:"resolved,omitempty" doc:"The thread is resolved"`
	// id is the comment's ID on the forge, which finds its thread.
	id int64
}

// Review verdicts.
const (
	VerdictComment        = "comment"
	VerdictApprove        = "approve"
	VerdictRequestChanges = "request_changes"
)

// ReviewComment is a review's comment on one line of the diff.
type ReviewComment struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	Side string `json:"side" enum:"new,old" doc:"new: a line added or kept, numbered in the new file; old: a removed line, numbered in the old file"`
	Body string `json:"body"`
}

// ReviewPost is a review as Studio posts it.
type ReviewPost struct {
	Verdict  string
	Body     string
	CommitID string
	Comments []ReviewComment
}

// pageSize is how many commits, files, reviews and comments a read lists.
const pageSize = 50

// newestPage keeps a list's newest pageSize items; more says older ones are left out, as they
// are when older is.
func newestPage[T any](list []T, older bool) ([]T, bool) {
	if len(list) > pageSize {
		return list[len(list)-pageSize:], true
	}
	return list, older
}

// maxPage bounds the pages newestOf looks through for a list's last one.
const maxPage = 1 << 10

// newestOf reads a list a forge answers oldest first and keeps its newest pageSize items, oldest
// first; more says older ones were left out. A list the forge pages (paged), as GitHub does all
// of them and Forgejo its reviews, is read from its last pages, which doubling and then halving
// the page number finds; one it answers whole, as Forgejo its comments, is cut.
func newestOf[T any](ctx context.Context, call restAPI, token, path string, paged bool) (items []T, more bool, err error) {
	get := func(page int) ([]T, error) {
		var list []T
		// Forgejo pages with limit, GitHub with per_page; each ignores the other's.
		err := call(ctx, token, http.MethodGet, fmt.Sprintf("%s?limit=%d&per_page=%d&page=%d", path, pageSize, pageSize, page), nil, &list)
		return list, err
	}
	first, err := get(1)
	if err != nil {
		return nil, false, err
	}
	if !paged || len(first) != pageSize {
		items, more = newestPage(first, false)
		return items, more, nil
	}
	// full is a page known to be full; past one known not to be, the page after the last
	// full one once they meet.
	pages := map[int][]T{1: first}
	full, past := 1, 0
	for past == 0 {
		next := full * 2
		if next > maxPage {
			return pages[full], true, nil
		}
		list, err := get(next)
		if err != nil {
			return nil, false, err
		}
		pages[next] = list
		if len(list) >= pageSize {
			full = next
		} else {
			past = next
		}
	}
	for past-full > 1 {
		mid := (full + past) / 2
		list, err := get(mid)
		if err != nil {
			return nil, false, err
		}
		pages[mid] = list
		if len(list) >= pageSize {
			full = mid
		} else {
			past = mid
		}
	}
	items = append(append(items, pages[full]...), pages[past]...)
	return items[len(items)-pageSize:], full > 1 || len(pages[past]) > 0, nil
}

// restAPI is one call to a forge's REST API, as Forgejo and GitHub make it.
type restAPI func(ctx context.Context, token, method, path string, in, out any) error

func readPullRequest(ctx context.Context, call restAPI, github bool, token, owner, repo string, number int) (PullRequestInfo, error) {
	base := "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(repo)
	n := strconv.Itoa(number)
	type user struct {
		Login string `json:"login"`
	}
	var pr struct {
		Number  int    `json:"number"`
		Title   string `json:"title"`
		Body    string `json:"body"`
		State   string `json:"state"`
		Merged  bool   `json:"merged"`
		HTMLURL string `json:"html_url"`
		User    user   `json:"user"`
		Base    struct {
			Ref string `json:"ref"`
			SHA string `json:"sha"`
		} `json:"base"`
		Head struct {
			Ref string `json:"ref"`
			SHA string `json:"sha"`
		} `json:"head"`
	}
	if err := call(ctx, token, http.MethodGet, base+"/pulls/"+n, nil, &pr); err != nil {
		return PullRequestInfo{}, err
	}
	info := PullRequestInfo{Number: pr.Number, Title: pr.Title, Body: pr.Body, State: pr.State, Merged: pr.Merged, URL: pr.HTMLURL,
		Author: pr.User.Login, Base: PRBranch(pr.Base), Head: PRBranch(pr.Head),
		Commits: []PRCommit{}, Files: []PRFile{}, Reviews: []PRReview{}, LineComments: []PRLineComment{}, Comments: []PRComment{}}
	// Forgejo pages with limit, GitHub with per_page; each ignores the other's.
	page := fmt.Sprintf("?limit=%d&per_page=%d", pageSize+1, pageSize+1)

	var commits []struct {
		SHA    string `json:"sha"`
		Commit struct {
			Message string `json:"message"`
			Author  struct {
				Name string `json:"name"`
			} `json:"author"`
		} `json:"commit"`
	}
	if err := call(ctx, token, http.MethodGet, base+"/pulls/"+n+"/commits"+page, nil, &commits); err != nil {
		return info, err
	}
	for i, c := range commits {
		if i == pageSize {
			info.MoreCommits = true
			break
		}
		subject, _, _ := strings.Cut(c.Commit.Message, "\n")
		info.Commits = append(info.Commits, PRCommit{SHA: c.SHA, Subject: subject, Author: c.Commit.Author.Name})
	}

	var files []struct {
		Filename  string `json:"filename"`
		Status    string `json:"status"`
		Additions int    `json:"additions"`
		Deletions int    `json:"deletions"`
	}
	if err := call(ctx, token, http.MethodGet, base+"/pulls/"+n+"/files"+page, nil, &files); err != nil {
		return info, err
	}
	for i, f := range files {
		if i == pageSize {
			info.MoreFiles = true
			break
		}
		info.Files = append(info.Files, PRFile{Path: f.Filename, Status: f.Status, Additions: f.Additions, Deletions: f.Deletions})
	}

	// Reviews and comments come oldest first; a read keeps the newest.
	type review struct {
		ID          int64     `json:"id"`
		Comments    int       `json:"comments_count"`
		User        user      `json:"user"`
		State       string    `json:"state"`
		Body        string    `json:"body"`
		SubmittedAt time.Time `json:"submitted_at"`
	}
	reviews, more, err := newestOf[review](ctx, call, token, base+"/pulls/"+n+"/reviews", true)
	if err != nil {
		return info, err
	}
	info.MoreReviews = more
	for _, r := range reviews {
		info.Reviews = append(info.Reviews, PRReview{Author: r.User.Login, State: r.State, Body: r.Body, When: r.SubmittedAt})
	}

	// The reviews' line comments: GitHub lists them for the whole pull request, Forgejo per
	// review, so only reviews that have some are asked.
	type lineComment struct {
		ID           int64     `json:"id"`
		User         user      `json:"user"`
		Path         string    `json:"path"`
		Body         string    `json:"body"`
		CreatedAt    time.Time `json:"created_at"`
		Line         *int      `json:"line"`              // GitHub; null once the line is outdated
		OriginalLine int       `json:"original_line"`     // GitHub
		Side         string    `json:"side"`              // GitHub: LEFT or RIGHT
		Position     int       `json:"position"`          // Forgejo: the line in the new file
		OldPosition  int       `json:"original_position"` // Forgejo: the line in the old file
	}
	convert := func(list []lineComment) (out []PRLineComment) {
		for _, c := range list {
			lc := PRLineComment{Author: c.User.Login, Path: c.Path, Body: c.Body, When: c.CreatedAt, Side: "new", id: c.ID}
			switch {
			case github && c.Side == "LEFT":
				lc.Side = "old"
				fallthrough
			case github:
				lc.Line = c.OriginalLine
				if c.Line != nil {
					lc.Line = *c.Line
				}
			case c.Position > 0:
				lc.Line = c.Position
			default:
				lc.Line, lc.Side = c.OldPosition, "old"
			}
			out = append(out, lc)
		}
		return out
	}
	if github {
		list, more, err := newestOf[lineComment](ctx, call, token, base+"/pulls/"+n+"/comments", true)
		if err != nil {
			return info, err
		}
		info.LineComments, info.MoreLineComments = append(info.LineComments, convert(list)...), more
	} else {
		// Newest review first, until there are a page of comments.
		var newest []PRLineComment
		info.MoreLineComments = info.MoreReviews
		for i := len(reviews) - 1; i >= 0; i-- {
			if reviews[i].Comments == 0 {
				continue
			}
			if len(newest) >= pageSize {
				info.MoreLineComments = true
				break
			}
			var list []lineComment
			path := base + "/pulls/" + n + "/reviews/" + strconv.FormatInt(reviews[i].ID, 10) + "/comments"
			if err := call(ctx, token, http.MethodGet, path, nil, &list); err != nil {
				return info, err
			}
			newest = append(convert(list), newest...)
		}
		if len(newest) > pageSize {
			newest, info.MoreLineComments = newest[len(newest)-pageSize:], true
		}
		info.LineComments = append(info.LineComments, newest...)
	}

	type comment struct {
		User      user      `json:"user"`
		Body      string    `json:"body"`
		CreatedAt time.Time `json:"created_at"`
	}
	// Forgejo answers a conversation's comments whole.
	comments, more, err := newestOf[comment](ctx, call, token, base+"/issues/"+n+"/comments", github)
	if err != nil {
		return info, err
	}
	info.MoreComments = more
	for _, c := range comments {
		info.Comments = append(info.Comments, PRComment{Author: c.User.Login, Body: c.Body, When: c.CreatedAt})
	}
	return info, nil
}

// postReview posts a review. Forgejo and GitHub name the verdicts slightly differently and
// place a comment by side (GitHub) or by which position is set (Forgejo).
func postReview(ctx context.Context, call restAPI, github bool, token, owner, repo string, number int, r ReviewPost) (string, error) {
	event := map[string]string{VerdictComment: "COMMENT", VerdictApprove: "APPROVED", VerdictRequestChanges: "REQUEST_CHANGES"}[r.Verdict]
	if github && r.Verdict == VerdictApprove {
		event = "APPROVE"
	}
	if event == "" {
		return "", fmt.Errorf("unknown verdict %q", r.Verdict)
	}
	comments := []map[string]any{}
	for _, c := range r.Comments {
		m := map[string]any{"path": c.Path, "body": c.Body}
		switch {
		case github && c.Side == "old":
			m["line"], m["side"] = c.Line, "LEFT"
		case github:
			m["line"], m["side"] = c.Line, "RIGHT"
		case c.Side == "old":
			m["old_position"] = c.Line
		default:
			m["new_position"] = c.Line
		}
		comments = append(comments, m)
	}
	in := map[string]any{"event": event, "commit_id": r.CommitID, "comments": comments}
	// A review whose line comments say it all has no body; the key is left out then.
	if r.Body != "" {
		in["body"] = r.Body
	}
	var out struct {
		ID      int64  `json:"id"`
		HTMLURL string `json:"html_url"`
	}
	path := "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(repo) + "/pulls/" + strconv.Itoa(number) + "/reviews"
	if err := call(ctx, token, http.MethodPost, path, in, &out); err != nil {
		return "", err
	}
	return out.HTMLURL, nil
}

// callText fetches a text resource, such as a diff, cut at max bytes.
func callText(ctx context.Context, client *http.Client, auth, token, rawURL string, headers map[string]string, max int64) (string, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", false, err
	}
	req.Header.Set("Authorization", auth)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", false, errors.New(mask(err.Error(), token))
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		return "", false, err
	}
	if resp.StatusCode/100 != 2 {
		msg := strings.TrimSpace(string(data))
		if len(msg) > 300 {
			msg = msg[:300] + "..."
		}
		return "", false, fmt.Errorf("the forge answered %s: %s", resp.Status, mask(msg, token))
	}
	if int64(len(data)) > max {
		// Cut at the last whole line.
		data = data[:max]
		if i := strings.LastIndexByte(string(data), '\n'); i >= 0 {
			data = data[:i+1]
		}
		return string(data), true, nil
	}
	return string(data), false, nil
}

// --- Forgejo and GitHub ---------------------------------------------------------------------

func (f *Forgejo) ReadPullRequest(ctx context.Context, token, owner, repo string, number int) (PullRequestInfo, error) {
	return readPullRequest(ctx, f.call, false, token, owner, repo, number)
}

func (f *Forgejo) PullRequestDiff(ctx context.Context, token, owner, repo string, number int, max int64) (string, bool, error) {
	u := f.BaseURL + "/api/v1/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(repo) + "/pulls/" + strconv.Itoa(number) + ".diff"
	return callText(ctx, f.Client, "token "+token, token, u, nil, max)
}

func (f *Forgejo) PostReview(ctx context.Context, token, owner, repo string, number int, r ReviewPost) (string, error) {
	return postReview(ctx, f.call, false, token, owner, repo, number, r)
}

func (g *GitHub) rest(ctx context.Context, token, method, path string, in, out any) error {
	_, err := g.call(ctx, token, method, path, in, out)
	return err
}

func (g *GitHub) ReadPullRequest(ctx context.Context, token, owner, repo string, number int) (PullRequestInfo, error) {
	info, err := readPullRequest(ctx, g.rest, true, token, owner, repo, number)
	if err == nil && len(info.LineComments) > 0 {
		info.threadErr = g.threads(ctx, token, owner, repo, number, info.LineComments)
	}
	return info, err
}

func (g *GitHub) PullRequestDiff(ctx context.Context, token, owner, repo string, number int, max int64) (string, bool, error) {
	u := g.api() + "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(repo) + "/pulls/" + strconv.Itoa(number)
	return callText(ctx, g.Client, "Bearer "+token, token, u,
		map[string]string{"Accept": "application/vnd.github.diff", "X-GitHub-Api-Version": GitHubAPIVersion}, max)
}

func (g *GitHub) PostReview(ctx context.Context, token, owner, repo string, number int, r ReviewPost) (string, error) {
	return postReview(ctx, g.rest, true, token, owner, repo, number, r)
}

// --- the diff's lines ---------------------------------------------------------------------

// diffLines are the lines of a unified diff a review comment can be on, per file: new holds
// the added and kept lines by their number in the new file, old the removed ones by their
// number in the old file.
type diffLines struct {
	new, old map[string]map[int]bool
	// kept maps a kept line's number in the new file to its number in the old one, per new
	// path; GitLab places a comment on a kept line by both.
	kept map[string]map[int]int
	// oldPath is each new path's path in the old file, for renames.
	oldPath map[string]string
}

func parseDiffLines(diff string) diffLines {
	d := diffLines{new: map[string]map[int]bool{}, old: map[string]map[int]bool{}, kept: map[string]map[int]int{}, oldPath: map[string]string{}}
	var oldPath, newPath string
	var oldLine, newLine int
	add := func(m map[string]map[int]bool, path string, n int) {
		if m[path] == nil {
			m[path] = map[int]bool{}
		}
		m[path][n] = true
	}
	inHunk := false
	for _, line := range strings.Split(diff, "\n") {
		switch {
		case strings.HasPrefix(line, "diff --git "):
			inHunk = false
			// diff --git a/x b/y: the paths, until --- and +++ say them exactly.
			if o, n, ok := gitHeaderPaths(line[len("diff --git "):]); ok {
				oldPath, newPath = o, n
			}
			continue
		case !inHunk && strings.HasPrefix(line, "--- "):
			if p := diffPath(strings.TrimPrefix(line, "--- ")); p != "/dev/null" {
				oldPath = strings.TrimPrefix(p, "a/")
			}
			continue
		case !inHunk && strings.HasPrefix(line, "+++ "):
			if p := diffPath(strings.TrimPrefix(line, "+++ ")); p != "/dev/null" {
				newPath = strings.TrimPrefix(p, "b/")
			}
			continue
		case strings.HasPrefix(line, "@@ "):
			var o, n int
			// @@ -o[,c] +n[,c] @@
			fields := strings.Fields(line)
			if len(fields) >= 3 {
				o, _ = strconv.Atoi(strings.Split(strings.TrimPrefix(fields[1], "-"), ",")[0])
				n, _ = strconv.Atoi(strings.Split(strings.TrimPrefix(fields[2], "+"), ",")[0])
			}
			oldLine, newLine, inHunk = o, n, true
			d.oldPath[newPath] = oldPath
			continue
		}
		if !inHunk {
			continue
		}
		switch {
		case strings.HasPrefix(line, "+"):
			add(d.new, newPath, newLine)
			newLine++
		case strings.HasPrefix(line, "-"):
			add(d.old, oldPath, oldLine)
			oldLine++
		case strings.HasPrefix(line, " "):
			add(d.new, newPath, newLine)
			if d.kept[newPath] == nil {
				d.kept[newPath] = map[int]int{}
			}
			d.kept[newPath][newLine] = oldLine
			oldLine++
			newLine++
		}
	}
	return d
}

// diffPath is a path of a diff's header as git writes it, prefix included: on --- and +++
// lines ended by a tab when it holds a space, and C-quoted, with backslash escapes and octal
// bytes, when it holds a quote, a backslash, a control character or a non-ASCII byte.
func diffPath(s string) string {
	s = strings.TrimSuffix(s, "\t")
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		// Go's escapes are a superset of git's: \a \b \t \n \v \f \r \" \\ and \ooo.
		if u, err := strconv.Unquote(s); err == nil {
			return u
		}
	}
	return s
}

// gitHeaderPaths splits the two paths of a diff header line, either of which may be quoted.
// Unquoted names with spaces make it ambiguous unless both are the same; the --- and +++
// lines of a file with a hunk settle it.
func gitHeaderPaths(rest string) (oldPath, newPath string, ok bool) {
	var a, b string
	switch {
	case strings.HasPrefix(rest, `"`):
		end := 1
		for end < len(rest) && rest[end] != '"' {
			if rest[end] == '\\' {
				end++
			}
			end++
		}
		if end >= len(rest) {
			return "", "", false
		}
		a, b = rest[:end+1], strings.TrimPrefix(rest[end+1:], " ")
	case strings.HasSuffix(rest, `"`) && strings.LastIndex(rest, ` "`) > 0:
		// A quoted path holds no bare quote, so the last ` "` starts it.
		i := strings.LastIndex(rest, ` "`)
		a, b = rest[:i], rest[i+1:]
	default:
		// a/X b/X, as without a rename, splits in the middle.
		if n := len(rest); n%2 == 1 && n >= 5 {
			half := (n - 5) / 2
			if strings.HasPrefix(rest, "a/") && rest[half+2:half+5] == " b/" && rest[2:half+2] == rest[half+5:] {
				return rest[2 : half+2], rest[half+5:], true
			}
		}
		i := strings.Index(rest, " b/")
		if i < 0 {
			return "", "", false
		}
		a, b = rest[:i], rest[i+1:]
	}
	return strings.TrimPrefix(diffPath(a), "a/"), strings.TrimPrefix(diffPath(b), "b/"), true
}

// has reports whether a comment's line is one the diff shows.
func (d diffLines) has(c ReviewComment) bool {
	if c.Side == "old" {
		return d.old[c.Path][c.Line]
	}
	return d.new[c.Path][c.Line]
}

// file reports whether the diff shows any line of path.
func (d diffLines) file(path string) bool {
	return len(d.new[path]) > 0 || len(d.old[path]) > 0
}
