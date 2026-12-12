package gitreview

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// CommitDiff is one commit of a push with its own changes: from its first parent, as a
// forge shows a commit.
type CommitDiff struct {
	Commit Commit `json:"commit"`
	TreeDiff
}

// CommitDiff reads one of the commits a push review lists from the push's staging
// repository. A commit the review doesn't list, or one the repository no longer has, is
// not found. The files it changes come from the forge where the repository is a partial
// mirror of it.
func (s *Service) CommitDiff(ctx context.Context, envID, approvalID, sha string) (CommitDiff, error) {
	s.httpClient()
	rv, err := s.reviewOf(ctx, envID, approvalID)
	if err != nil {
		return CommitDiff{}, err
	}
	i := slices.IndexFunc(rv.Commits, func(c Commit) bool { return c.SHA == sha })
	if i < 0 {
		return CommitDiff{}, fmt.Errorf("the push has no commit %s: %w", sha, store.ErrNotFound)
	}
	r, t, unlock, err := s.openPush(ctx, envID, approvalID)
	if err != nil {
		return CommitDiff{}, err
	}
	defer unlock()
	c, err := r.CommitObject(plumbing.NewHash(sha))
	if errors.Is(err, plumbing.ErrObjectNotFound) {
		return CommitDiff{}, fmt.Errorf("the commit is no longer kept: %w", store.ErrNotFound)
	}
	if err != nil {
		return CommitDiff{}, err
	}
	to, err := c.Tree()
	if err != nil {
		return CommitDiff{}, err
	}
	from := &object.Tree{}
	if c.NumParents() > 0 {
		parent, err := c.Parent(0)
		if err != nil {
			return CommitDiff{}, err
		}
		if from, err = parent.Tree(); err != nil {
			return CommitDiff{}, err
		}
	}
	// Without its forge or the forge's credential, the diff shows what the repository has.
	var rm *remote
	if f, err := s.Store.Forge(ctx, envID, t.forge.ID); err == nil {
		t.forge = f
		if token, err := s.token(ctx, f); err == nil {
			rm, _ = s.remote(t, token)
		}
	}
	d, err := s.treeDiff(ctx, r, rm, from, to)
	return CommitDiff{Commit: rv.Commits[i], TreeDiff: d}, err
}

// reviewOf is the review of push approvalID.
func (s *Service) reviewOf(ctx context.Context, envID, approvalID string) (PushReview, error) {
	var rv PushReview
	a, err := s.Store.Approval(ctx, envID, approvalID)
	if err != nil {
		return rv, err
	}
	if a.Kind != KindPush {
		return rv, ErrNotReview
	}
	err = json.Unmarshal(a.Payload, &rv)
	return rv, err
}

// openPush opens the staging repository of push approvalID, locked until unlock.
func (s *Service) openPush(ctx context.Context, envID, approvalID string) (*git.Repository, target, func(), error) {
	p, err := s.Store.GitPushByApproval(ctx, envID, approvalID)
	if err != nil {
		return nil, target{}, nil, err
	}
	t := target{sb: store.Sandbox{ID: p.SandboxID, EnvironmentID: envID}, forge: store.Forge{ID: p.ForgeID}, owner: p.Owner, repo: p.Repo, deny: s.protected()}
	path := s.stagingPath(t)
	unlock := s.lock(path)
	r, err := git.PlainOpen(path)
	if errors.Is(err, git.ErrRepositoryNotExists) {
		unlock()
		return nil, t, nil, fmt.Errorf("the push's repository is no longer kept: %w", store.ErrNotFound)
	}
	if err != nil {
		unlock()
		return nil, t, nil, err
	}
	return r, t, unlock, nil
}
