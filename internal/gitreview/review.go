package gitreview

import (
	"container/heap"
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/revlist"
	"github.com/go-git/go-git/v5/plumbing/storer"
)

// PushReview is the payload of a git.push approval: what the reviewer sees.
type PushReview struct {
	Teammate    string   `json:"teammate,omitempty" doc:"The teammate owning the sandbox; empty for unowned sandboxes"`
	Sandbox     string   `json:"sandbox" doc:"The sandbox's name"`
	Forge       string   `json:"forge"`
	Owner       string   `json:"owner" doc:"The repository path before its last segment; may contain slashes or be empty"`
	Repo        string   `json:"repo"`
	Upstream    string   `json:"upstream,omitempty" doc:"How Studio pushes once approved, such as over SSH to ssh://git@host/repo with the pinned host key"`
	Branch      string   `json:"branch"`
	Old         string   `json:"old" doc:"The branch on the forge before the push; empty for a new branch"`
	New         string   `json:"new"`
	Commits     []Commit `json:"commits" doc:"New commits, newest first"`
	MoreCommits int      `json:"moreCommits" doc:"New commits not listed"`
	Files       int      `json:"files" doc:"Files changed"`
	Additions   int      `json:"additions"`
	Deletions   int      `json:"deletions"`
	Diff        string   `json:"diff" doc:"Unified diff from the branch's previous state (or where a new or rewritten branch forked) to the push"`
	Base        string   `json:"base,omitempty" doc:"For a new or rewritten branch, the forge's commit the diff starts from"`
	BaseBranch  string   `json:"baseBranch,omitempty" doc:"The forge's branch whose tip Base is, if any"`
	// A forced push rewrites a branch the forge has; it drops commits.
	Forced        bool     `json:"forced,omitempty" doc:"The push rewrites the branch: Old is not an ancestor of New. Approving it takes force"`
	Dropped       []Commit `json:"dropped,omitempty" doc:"For a forced push, the commits on the branch that New doesn't contain, newest first"`
	MoreDropped   int      `json:"moreDropped,omitempty" doc:"Dropped commits not listed"`
	TipFiles      []string `json:"tipFiles,omitempty" doc:"For a forced push, the files whose content differs between Old and New"`
	MoreTipFiles  int      `json:"moreTipFiles,omitempty" doc:"Files that differ between Old and New, not listed"`
	DiffTruncated bool     `json:"diffTruncated"`
	// The pull request approving can open along with the push, and the one it updates.
	PullRequest        *PullRequest `json:"pullRequest,omitempty" doc:"The pull request the push can open: set for a branch other than the repository's default, on a forge with an API, when none is open from it"`
	PullRequestWritten bool         `json:"pullRequestWritten,omitempty" doc:"The agent wrote the pull request's title and description; otherwise they come from the commits"`
	OpenPullRequest    string       `json:"openPullRequest,omitempty" doc:"Web URL of the open pull request from the branch, which the push updates"`
	// CheckedOut: git refuses a push to the branch a working copy has checked out.
	// Tag is set when the push makes a tag: Branch then names it as "tag <name>".
	Tag *TagReview `json:"tag,omitempty" doc:"The tag the push makes; branch is then \"tag \" and its name, new the commit it names and commits what came since the last tag"`
	// Action is what the push counts as for the repository's rules (rules.go).
	Action     string   `json:"action,omitempty" enum:"push_branch,push_default,push_tag,force_push" doc:"What the push counts as for the repository's rules"`
	CIFiles    []string `json:"ciFiles,omitempty" doc:"The CI files, such as .github/workflows, that the push's commits change: what they say runs with the repository's secrets"`
	Asks       string   `json:"asks,omitempty" doc:"Why the push asks although the repository's rules allow what it does"`
	CheckedOut bool     `json:"checkedOut,omitempty" doc:"The push goes to the branch a working copy on this computer has checked out (a local forge): approving it updates the copy's files too, unless updateCheckedOut is false"`
}

// Commit is one commit of a push.
type Commit struct {
	SHA     string    `json:"sha"`
	Author  string    `json:"author"`
	Email   string    `json:"email"`
	When    time.Time `json:"when"`
	Subject string    `json:"subject"`
	Body    string    `json:"body,omitempty"`
	// ReplacedBy, for a dropped commit, is the new commit with its subject and author.
	ReplacedBy string `json:"replacedBy,omitempty" doc:"For a dropped commit, the pushed commit with the same subject and author, as a rebase leaves it"`
}

// maxTipFiles is how many files differing between a rewritten branch's tips a review lists.
const maxTipFiles = 20

const truncMarker = "\n[... diff truncated by Sandbox Studio: %s ...]\n"

// review describes the commits a push adds on top of what the forge has, and their diff.
// newObjs are the objects reachable from the pushed commit but not from the forge's refs.
// rm fetches the changed files a partial mirror lacks.
func (s *Service) review(ctx context.Context, r *git.Repository, rm *remote, old, newHash plumbing.Hash, newObjs []plumbing.Hash) (PushReview, error) {
	var rv PushReview
	inNew := make(map[plumbing.Hash]bool, len(newObjs))
	var commits []*object.Commit
	for _, h := range newObjs {
		c, err := r.CommitObject(h)
		if err != nil {
			continue // a tree or blob
		}
		inNew[h] = true
		commits = append(commits, c)
	}
	if err := checkNames(r, newObjs, commits); err != nil {
		return rv, err
	}
	commits = newestFirst(commits)
	for i, c := range commits {
		if i >= s.Limits.MaxCommits {
			rv.MoreCommits = len(commits) - i
			break
		}
		rv.Commits = append(rv.Commits, commitOf(c))
	}

	// The diff base is the branch's previous state, or for a new branch the first commit
	// down the first-parent chain that the forge already has.
	newCommit, err := r.CommitObject(newHash)
	if err != nil {
		return rv, err
	}
	var base *object.Commit
	if !old.IsZero() {
		base, err = r.CommitObject(old)
		if err != nil {
			return rv, err
		}
	} else {
		c := newCommit
		for steps := 0; inNew[c.Hash] && steps < 100000; steps++ {
			if c.NumParents() == 0 {
				c = nil
				break
			}
			if c, err = c.Parent(0); err != nil {
				return rv, err
			}
		}
		base = c
		if base != nil {
			rv.Base = base.Hash.String()
		}
	}
	to, err := newCommit.Tree()
	if err != nil {
		return rv, err
	}
	from := &object.Tree{}
	if base != nil {
		if from, err = base.Tree(); err != nil {
			return rv, err
		}
	}
	d, err := s.treeDiff(ctx, r, rm, from, to)
	if err != nil {
		return rv, err
	}
	rv.Files, rv.Additions, rv.Deletions, rv.Diff, rv.DiffTruncated = d.Files, d.Additions, d.Deletions, d.Diff, d.DiffTruncated
	return rv, nil
}

// TreeDiff is the unified diff from one tree to another, cut at the diff limit.
type TreeDiff struct {
	Files         int    `json:"files" doc:"Files changed"`
	Additions     int    `json:"additions"`
	Deletions     int    `json:"deletions"`
	Diff          string `json:"diff"`
	DiffTruncated bool   `json:"diffTruncated"`
}

// treeDiff diffs two trees of r. rm, if not nil, fetches the changed files a partial
// mirror lacks first (partial.go).
func (s *Service) treeDiff(ctx context.Context, r *git.Repository, rm *remote, from, to *object.Tree) (TreeDiff, error) {
	var d TreeDiff
	if err := s.fetchChanged(ctx, rm, r, from, to); err != nil {
		return d, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	changes, err := diffChanges(ctx, r, from, to)
	if err != nil {
		return d, err
	}
	d.Files = len(changes)
	var diff strings.Builder
	for i, ch := range changes {
		if int64(diff.Len()) >= s.Limits.MaxDiff {
			d.DiffTruncated = true
			fmt.Fprintf(&diff, truncMarker, fmt.Sprintf("%d more files not shown", len(changes)-i))
			break
		}
		text, add, del := s.changeDiff(ctx, r, ch)
		d.Additions += add
		d.Deletions += del
		if room := s.Limits.MaxDiff - int64(diff.Len()); int64(len(text)) > room {
			text = text[:room]
			if k := strings.LastIndexByte(text, '\n'); k > 0 {
				text = text[:k+1]
			}
			diff.WriteString(text)
			d.DiffTruncated = true
			fmt.Fprintf(&diff, truncMarker, fmt.Sprintf("diff larger than %d KiB", s.Limits.MaxDiff>>10))
			if rest := len(changes) - i - 1; rest > 0 {
				fmt.Fprintf(&diff, "[%d more files not shown]\n", rest)
			}
			break
		}
		diff.WriteString(text)
	}
	d.Diff = diff.String()
	return d, nil
}

func commitOf(c *object.Commit) Commit {
	subject, body, _ := strings.Cut(strings.TrimSpace(c.Message), "\n")
	return Commit{
		SHA: c.Hash.String(), Author: c.Author.Name, Email: c.Author.Email, When: c.Author.When,
		Subject: subject, Body: truncate(strings.TrimSpace(body), 4<<10),
	}
}

// rewrite describes what a forced push drops: the commits of old that newHash doesn't
// contain, each with the pushed commit that replaces it where a rebase kept its subject and
// author, and the files whose content differs between the two tips.
func (s *Service) rewrite(ctx context.Context, r *git.Repository, rv *PushReview, old, newHash plumbing.Hash, newObjs []plumbing.Hash) error {
	rv.Forced = true
	dropped, err := revlist.Objects(r.Storer, []plumbing.Hash{old}, []plumbing.Hash{newHash})
	if err != nil {
		return err
	}
	type key struct{ subject, email string }
	replaced := map[key]string{}
	for _, h := range newObjs {
		if c, err := r.CommitObject(h); err == nil {
			cm := commitOf(c)
			replaced[key{cm.Subject, cm.Email}] = cm.SHA
		}
	}
	isDropped := map[plumbing.Hash]bool{}
	for _, h := range dropped {
		if _, err := r.Storer.EncodedObject(plumbing.CommitObject, h); err == nil {
			isDropped[h] = true
		}
	}
	// In the order git log lists them from the old tip, which keeps a parent after its child.
	want := min(len(isDropped), s.Limits.MaxCommits)
	iter, err := r.Log(&git.LogOptions{From: old})
	if err != nil {
		return err
	}
	err = iter.ForEach(func(c *object.Commit) error {
		if len(rv.Dropped) >= want {
			return storer.ErrStop
		}
		if isDropped[c.Hash] {
			cm := commitOf(c)
			cm.ReplacedBy = replaced[key{cm.Subject, cm.Email}]
			rv.Dropped = append(rv.Dropped, cm)
		}
		return nil
	})
	iter.Close()
	if err != nil {
		return err
	}
	rv.MoreDropped = len(isDropped) - len(rv.Dropped)

	oldCommit, err := r.CommitObject(old)
	if err != nil {
		return err
	}
	newCommit, err := r.CommitObject(newHash)
	if err != nil {
		return err
	}
	from, err := oldCommit.Tree()
	if err != nil {
		return err
	}
	to, err := newCommit.Tree()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	changes, err := diffChanges(ctx, r, from, to)
	if err != nil {
		return err
	}
	for i, ch := range changes {
		if i >= maxTipFiles {
			rv.MoreTipFiles = len(changes) - i
			break
		}
		name := ch.To.Name
		if name == "" {
			name = ch.From.Name
		}
		rv.TipFiles = append(rv.TipFiles, name)
	}
	return nil
}

// controlNameError is a push whose new trees name a file with a control character, such as a
// newline. go-git writes names into a diff as they are, so such a name could fake lines of the
// review's diff.
type controlNameError struct{ path string }

func (e *controlNameError) Error() string {
	return "the push names a file with a control character: " + strconv.Quote(e.path)
}

// hasControl reports whether a name holds a control character, which git C-quotes in a diff.
func hasControl(name string) bool {
	return strings.IndexFunc(name, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0
}

// checkNames refuses a push whose new trees, those of commits among newObjs, name a file
// with a control character. Trees the forge has already are not walked.
func checkNames(r *git.Repository, newObjs []plumbing.Hash, commits []*object.Commit) error {
	isNew := make(map[plumbing.Hash]bool, len(newObjs))
	for _, h := range newObjs {
		isNew[h] = true
	}
	seen := map[plumbing.Hash]bool{}
	var walk func(h plumbing.Hash, dir string) error
	walk = func(h plumbing.Hash, dir string) error {
		if seen[h] || !isNew[h] {
			return nil
		}
		seen[h] = true
		t, err := r.TreeObject(h)
		if err != nil {
			return err
		}
		for _, e := range t.Entries {
			p := dir + e.Name
			if hasControl(e.Name) {
				return &controlNameError{path: p}
			}
			if e.Mode == filemode.Dir {
				if err := walk(e.Hash, p+"/"); err != nil {
					return err
				}
			}
		}
		return nil
	}
	for _, c := range commits {
		if err := walk(c.TreeHash, ""); err != nil {
			return err
		}
	}
	return nil
}

// changeDiff renders one file's change, summarizing large files and submodules. A name with a
// control character, which a push can't bring but the forge may have, is shown quoted, without
// its content, as go-git would write it into the diff as it is.
func (s *Service) changeDiff(ctx context.Context, r *git.Repository, ch *object.Change) (string, int, int) {
	name := ch.To.Name
	if name == "" {
		name = ch.From.Name
	}
	if hasControl(ch.From.Name) || hasControl(ch.To.Name) {
		q := strconv.Quote(name)
		return fmt.Sprintf("diff --git %s %s\n[%s: a file name with a control character; not shown]\n",
			strconv.Quote("a/"+name), strconv.Quote("b/"+name), q[1:len(q)-1]), 0, 0
	}
	for _, e := range []object.ChangeEntry{ch.From, ch.To} {
		if e.Name == "" {
			continue
		}
		if e.TreeEntry.Mode == filemode.Submodule {
			return fmt.Sprintf("diff --git a/%s b/%s\n[submodule %s changed]\n", name, name, name), 0, 0
		}
		if r.Storer.HasEncodedObject(e.TreeEntry.Hash) != nil {
			// Left out of a partial mirror's fetch (fetchBlobs), or of the push itself.
			return fmt.Sprintf("diff --git a/%s b/%s\n[%s: not shown: Sandbox Studio does not have this file's content; it may be larger than %d KiB]\n", name, name, name, s.Limits.MaxBlob>>10), 0, 0
		}
		if size, err := r.Storer.EncodedObjectSize(e.TreeEntry.Hash); err == nil && size > s.Limits.MaxBlob {
			return fmt.Sprintf("diff --git a/%s b/%s\n[%s: %d bytes, larger than %d KiB; not shown]\n", name, name, name, size, s.Limits.MaxBlob>>10), 0, 0
		}
	}
	p, err := ch.PatchContext(ctx)
	if err != nil {
		return fmt.Sprintf("diff --git a/%s b/%s\n[could not diff: %v]\n", name, name, err), 0, 0
	}
	add, del := 0, 0
	for _, st := range p.Stats() {
		add += st.Addition
		del += st.Deletion
	}
	return p.String(), add, del
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// prProposal derives a pull request from a push's review.
func prProposal(rv PushReview, base string) PullRequest {
	pr := PullRequest{Head: rv.Branch, Base: base, Title: rv.Branch}
	if len(rv.Commits) == 1 && rv.MoreCommits == 0 {
		pr.Title = rv.Commits[0].Subject
		pr.Body = rv.Commits[0].Body
	} else {
		var b strings.Builder
		for i := len(rv.Commits) - 1; i >= 0; i-- {
			fmt.Fprintf(&b, "- %s (%s)\n", rv.Commits[i].Subject, short(rv.Commits[i].SHA))
		}
		if rv.MoreCommits > 0 {
			fmt.Fprintf(&b, "- and %d earlier commits\n", rv.MoreCommits)
		}
		pr.Body = b.String()
	}
	pr.Body = strings.TrimSpace(pr.Body)
	pr.Attribution = pushedBy(rv.Teammate, rv.Sandbox)
	pr.Title = truncate(pr.Title, 200)
	return pr
}

// newestFirst orders commits as git log does: a commit before its parents, and the newest
// first of those whose children have all gone. Commit times alone leave commits made in the
// same second in any order.
func newestFirst(commits []*object.Commit) []*object.Commit {
	in := make(map[plumbing.Hash]*object.Commit, len(commits))
	for _, c := range commits {
		in[c.Hash] = c
	}
	children := make(map[plumbing.Hash]int, len(commits))
	for _, c := range commits {
		for _, p := range c.ParentHashes {
			if in[p] != nil {
				children[p]++
			}
		}
	}
	ready := &byNewest{}
	for _, c := range commits {
		if children[c.Hash] == 0 {
			heap.Push(ready, c)
		}
	}
	out := make([]*object.Commit, 0, len(commits))
	for ready.Len() > 0 {
		c := heap.Pop(ready).(*object.Commit)
		out = append(out, c)
		for _, p := range c.ParentHashes {
			if in[p] == nil {
				continue
			}
			if children[p]--; children[p] == 0 {
				heap.Push(ready, in[p])
			}
		}
	}
	return out
}

// byNewest is a heap of commits, the latest committed on top.
type byNewest []*object.Commit

func (h byNewest) Len() int           { return len(h) }
func (h byNewest) Less(i, j int) bool { return h[i].Committer.When.After(h[j].Committer.When) }
func (h byNewest) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *byNewest) Push(x any)        { *h = append(*h, x.(*object.Commit)) }
func (h *byNewest) Pop() any {
	old := *h
	c := old[len(old)-1]
	*h = old[:len(old)-1]
	return c
}
