package memrepo

import (
	"context"
	"errors"
	"fmt"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/lukaskoebe/sandbox-studio/internal/memfile"
	"github.com/lukaskoebe/sandbox-studio/internal/memory"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
)

// Restore brings back what a teammate removed from its memory (memory.RemovalWarning), for the
// user: a page as its file was before the commit that removed it, with its facts and timeline,
// then the facts that didn't come back with one.
func (s *Service) Restore(ctx context.Context, tm store.Teammate, removed []memory.Removal) error {
	const message = "Bring back removed memories"
	var pages []memory.Removal
	for _, r := range removed {
		if r.Kind == memory.RemovedPage {
			pages = append(pages, r)
		}
	}
	if len(pages) > 0 {
		if err := s.restorePages(ctx, tm, pages, message); err != nil {
			return err
		}
	}
	live, err := s.Mem.LiveFacts(ctx, tm.EnvironmentID, memory.TeammateScope(tm.ID))
	if err != nil {
		return err
	}
	have := map[string]bool{}
	for _, f := range live {
		have[f.Text] = true
	}
	ctx, done := s.Batch(ctx, Committer{By: ByUser, Message: message})
	for _, r := range removed {
		if r.Kind != memory.RemovedFact || have[r.Title] {
			continue
		}
		f, err := s.Mem.Fact(ctx, tm.EnvironmentID, r.Item)
		if errors.Is(err, memory.ErrNotFound) || (err == nil && (f.Status != memory.StatusRetracted || have[f.Text])) {
			continue
		}
		if err == nil {
			have[f.Text] = true
			_, err = s.Mem.SetFactStatus(ctx, tm.EnvironmentID, f.ID, memory.StatusActive)
		}
		if err != nil {
			return errors.Join(err, done(ctx))
		}
	}
	if err := done(ctx); err != nil {
		return err
	}
	ids := make([]int64, len(removed))
	for i, r := range removed {
		ids[i] = r.ID
	}
	return s.Mem.SettleRemovals(ctx, tm.EnvironmentID, tm.ID, ids)
}

// restorePages commits the files of removed pages as they were. Studio commits them, as what
// they say is memory's word and not the user's anew.
func (s *Service) restorePages(ctx context.Context, tm store.Teammate, pages []memory.Removal, message string) error {
	return s.Repos.WriteStudioRepo(tm, func(repo *git.Repository, commit studiorepo.CommitFunc) error {
		tm, err := s.current(ctx, tm)
		if err != nil {
			return err
		}
		if !InRepository(tm) {
			return fmt.Errorf("%w: the memory of %s no longer lives in its repository, which has the removed pages in its history", memory.ErrInvalid, tm.Name)
		}
		if err := s.catchUp(ctx, tm, repo); err != nil {
			return err
		}
		tip, err := mainTip(repo)
		if err != nil {
			return err
		}
		files := map[string][]byte{}
		for _, r := range pages {
			p := memfile.PagePath(r.Item)
			if _, err := tip.File(p); err == nil {
				continue // written again since
			}
			b, err := before(repo, r.Commit, p)
			if err != nil {
				return fmt.Errorf("reading %s before it was removed: %w", p, err)
			}
			files[p] = b
		}
		if len(files) == 0 {
			return nil
		}
		sig, _, _ := s.commitOf(ctx, tm, Committer{By: ByStudio})
		if _, err := commit(studiorepo.CommitRequest{Files: files, Author: sig, Message: message, Memory: true}); err != nil {
			var refused *studiorepo.Refused
			if errors.As(err, &refused) {
				return fmt.Errorf("%w: %s", memory.ErrInvalid, refusalText(refused))
			}
			return err
		}
		return s.catchUp(ctx, tm, repo)
	})
}

// before is what the file at p held before commit.
func before(repo *git.Repository, commit, p string) ([]byte, error) {
	c, err := repo.CommitObject(plumbing.NewHash(commit))
	if err != nil {
		return nil, err
	}
	var parent *object.Commit
	if parent, err = c.Parent(0); err != nil {
		return nil, err
	}
	f, err := parent.File(p)
	if err != nil {
		return nil, err
	}
	text, err := f.Contents()
	return []byte(text), err
}
