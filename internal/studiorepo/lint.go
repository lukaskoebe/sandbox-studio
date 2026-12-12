package studiorepo

import (
	"errors"
	"fmt"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// ErrBadLint is a lint request Studio can't check: a base it doesn't have, a bad path.
var ErrBadLint = errors.New("bad lint request")

// LintInput is the Input of a `studio lint` call: req's files on top of its base commit in
// repo, as one step.
func LintInput(repo *git.Repository, req agentproto.LintRequest) (Input, error) {
	in := Input{Branch: req.Branch}
	if in.Branch == "" {
		in.Branch = Branch
	}
	if len(req.Files) > agentproto.MaxLintFiles {
		return in, fmt.Errorf("%w: at most %d files at once", ErrBadLint, agentproto.MaxLintFiles)
	}
	var base *object.Tree
	if req.Base != "" {
		h := plumbing.NewHash(req.Base)
		if len(req.Base) != 40 || h.IsZero() {
			return in, fmt.Errorf("%w: base %q is not a commit", ErrBadLint, req.Base)
		}
		c, err := repo.CommitObject(h)
		if err != nil {
			return in, fmt.Errorf("%w: Studio doesn't have commit %s; git fetch, and lint again", ErrBadLint, req.Base)
		}
		if base, err = c.Tree(); err != nil {
			return in, err
		}
	}
	baseTree := TreeOf(base)
	changes := make([]Change, 0, len(req.Files))
	for _, f := range req.Files {
		if !cleanPath(f.Path) {
			return in, fmt.Errorf("%w: path %q", ErrBadLint, f.Path)
		}
		ch := Change{Path: f.Path, Deleted: f.Deleted, Size: f.Size, Unread: f.Unread && !f.Deleted}
		if old, ok := baseTree.Read(f.Path); ok {
			ch.Old = old
		}
		if !f.Deleted && !f.Unread {
			ch.New = []byte(f.Content)
			ch.Size = int64(len(ch.New))
		}
		if f.Deleted && ch.Old == nil {
			if file, _ := baseTree.Stat(f.Path); !file {
				continue // removed, and never was in the repository
			}
		}
		changes = append(changes, ch)
	}
	in.Commits = []Commit{{Changes: changes}}
	in.Final = changes
	in.Tip = Overlay(baseTree, changes)
	return in, nil
}
