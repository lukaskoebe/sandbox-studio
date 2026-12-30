package gitreview

import (
	"container/heap"
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/storer"
)

// A pushed tag waits for the user like a branch does (docs/git-review.md#tags): its card shows
// the tag, its message, the commit and what came since the last tag. A tag the forge has stays as
// it is.

// TagReview is the tag of a git.push approval that makes one.
type TagReview struct {
	Name      string     `json:"name"`
	Annotated bool       `json:"annotated,omitempty" doc:"The tag has a message and an author of its own; without, it only names the commit"`
	Message   string     `json:"message,omitempty"`
	Tagger    string     `json:"tagger,omitempty"`
	Email     string     `json:"email,omitempty"`
	When      *time.Time `json:"when,omitempty"`
	Previous  string     `json:"previous,omitempty" doc:"The newest tag before it in the commit's history, which the listed commits come after; empty for the first"`
	// Unpushed are commits no branch or tag of the forge has: nobody saw them pushed.
	Unpushed int `json:"unpushed,omitempty" doc:"How many of the commits the forge doesn't have yet: they reach it with the tag"`
}

const (
	maxTagMessage = 16 << 10
	// maxTagWalk is how many commits back the last tag is looked for, and new commits counted.
	maxTagWalk = 20000
)

// errTagTarget is a tag of something other than a commit, such as another tag.
var errTagTarget = errors.New("only tags of commits can be pushed through Sandbox Studio")

// taggedCommit is the commit tag h names, and its tag object if it is an annotated one.
func taggedCommit(r *git.Repository, h plumbing.Hash) (*object.Commit, *object.Tag, error) {
	t, err := r.TagObject(h)
	if errors.Is(err, plumbing.ErrObjectNotFound) {
		c, err := r.CommitObject(h)
		if err != nil {
			return nil, nil, errTagTarget
		}
		return c, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if t.TargetType != plumbing.CommitObject {
		return nil, nil, errTagTarget
	}
	c, err := t.Commit()
	return c, t, err
}

// reviewTag describes a pushed tag. objs are the objects the forge doesn't have.
func (s *Service) reviewTag(ctx context.Context, r *git.Repository, rm *remote, name string, h plumbing.Hash, objs []plumbing.Hash, upstream map[plumbing.ReferenceName]plumbing.Hash) (PushReview, error) {
	c, t, err := taggedCommit(r, h)
	if err != nil {
		return PushReview{}, err
	}
	tag := &TagReview{Name: name}
	if t != nil {
		msg, _, _ := strings.Cut(t.Message, "-----BEGIN SSH SIGNATURE-----")
		when := t.Tagger.When
		tag.Annotated, tag.Message = true, truncateUTF8(strings.TrimSpace(msg), maxTagMessage)
		tag.Tagger, tag.Email, tag.When = t.Tagger.Name, t.Tagger.Email, &when
	}
	// What the forge doesn't have yet is reviewed as a new branch's commits are, with its diff.
	rv := PushReview{Commits: []Commit{}}
	if r.Storer.HasEncodedObject(c.Hash) == nil && slices.Contains(objs, c.Hash) {
		if rv, err = s.review(ctx, r, rm, plumbing.ZeroHash, c.Hash, objs); err != nil {
			return rv, err
		}
		tag.Unpushed = len(rv.Commits) + rv.MoreCommits
	}
	previous, last, err := lastTag(ctx, r, c, upstream)
	if err != nil {
		return rv, err
	}
	tag.Previous = previous
	since, err := commitsSince(ctx, c, last)
	if err != nil {
		return rv, err
	}
	rv.Commits, rv.MoreCommits = []Commit{}, 0
	for i, c := range since {
		if i >= s.Limits.MaxCommits {
			rv.MoreCommits = len(since) - i
			break
		}
		rv.Commits = append(rv.Commits, commitOf(c))
	}
	rv.Tag, rv.New = tag, c.Hash.String()
	return rv, nil
}

// lastTag is the newest tag of the forge in c's history, c included, and its commit. Of several on
// one commit it is the last by name.
func lastTag(ctx context.Context, r *git.Repository, c *object.Commit, upstream map[plumbing.ReferenceName]plumbing.Hash) (string, *object.Commit, error) {
	tags := map[plumbing.Hash]string{}
	for name, h := range upstream {
		if !name.IsTag() {
			continue
		}
		if tc, _, err := taggedCommit(r, h); err == nil {
			tags[tc.Hash] = max(tags[tc.Hash], name.Short())
		}
	}
	if len(tags) == 0 {
		return "", nil, nil
	}
	var name string
	var at *object.Commit
	n := 0
	err := object.NewCommitIterCTime(c, nil, nil).ForEach(func(c *object.Commit) error {
		if t, ok := tags[c.Hash]; ok {
			name, at = t, c
			return storer.ErrStop
		}
		if n++; n >= maxTagWalk {
			return storer.ErrStop
		}
		return ctx.Err()
	})
	return name, at, err
}

// commitsSince lists the commits of c's history that last's doesn't have, newest first, at most
// maxTagWalk of them; without last, all of them. It walks both histories by date and stops once
// only last's is left, so it doesn't read the whole of either.
func commitsSince(ctx context.Context, c, last *object.Commit) ([]*object.Commit, error) {
	const isNew, isOld = 1, 2
	marks := map[plumbing.Hash]int{}
	q := &byDate{}
	pending := 0 // the new ones in q
	add := func(c *object.Commit, mark int) {
		was := marks[c.Hash]
		switch {
		case was == 0:
			heap.Push(q, c)
			if mark == isNew {
				pending++
			}
		case mark != isOld || was == isOld:
			return
		}
		marks[c.Hash] = mark
	}
	if last != nil {
		add(last, isOld)
	}
	add(c, isNew)
	var out []*object.Commit
	for pending > 0 && len(out) < maxTagWalk {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		c := heap.Pop(q).(*object.Commit)
		mark := marks[c.Hash]
		pending = 0
		for _, o := range *q {
			if marks[o.Hash] == isNew {
				pending++
			}
		}
		if mark == isNew {
			out = append(out, c)
		}
		err := c.Parents().ForEach(func(p *object.Commit) error { add(p, mark); return nil })
		if err != nil {
			return nil, err
		}
	}
	return slices.DeleteFunc(out, func(c *object.Commit) bool { return marks[c.Hash] == isOld }), nil
}

// byDate is a heap of commits, the newest first.
type byDate []*object.Commit

func (q byDate) Len() int           { return len(q) }
func (q byDate) Less(i, j int) bool { return q[i].Committer.When.After(q[j].Committer.When) }
func (q byDate) Swap(i, j int)      { q[i], q[j] = q[j], q[i] }
func (q *byDate) Push(x any)        { *q = append(*q, x.(*object.Commit)) }
func (q *byDate) Pop() any {
	old := *q
	c := old[len(old)-1]
	*q = old[:len(old)-1]
	return c
}
