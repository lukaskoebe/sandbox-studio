package configrepo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
)

// Apps sets and removes a teammate's apps, with what runs of them (apps.Service).
type Apps interface {
	// Set makes the teammate's app a.Name what a says.
	Set(ctx context.Context, a store.App) (store.App, error)
	// Drop removes an app and stops its program.
	Drop(ctx context.Context, a store.App) error
}

// exportApps writes tm's apps into files: apps/<name>/app.yaml and the jobs of served ones, and
// nil for the file of an app main has that tm no longer does.
func (s *Service) exportApps(ctx context.Context, tm store.Teammate, repo *git.Repository, files map[string][]byte) error {
	list, err := s.Store.TeammateApps(ctx, tm.EnvironmentID, tm.ID)
	if err != nil {
		return err
	}
	if repo != nil {
		if tree, err := mainTree(repo); err == nil {
			for _, name := range studiorepo.TreeOf(tree).List("apps") {
				if _, err := tree.FindEntry(studiorepo.AppFile(name)); err == nil {
					files[studiorepo.AppFile(name)] = nil
				}
			}
		}
	}
	for _, a := range list {
		for p, b := range studiorepo.FormatApp(a) {
			files[p] = b
		}
	}
	return nil
}

// landApps makes tm's apps what main's apps/<name>/app.yaml and jobs/<job>.yaml say, those
// whose files changed, and returns the files that don't apply.
func (s *Service) landApps(ctx context.Context, tm store.Teammate, tree *object.Tree, read func(string) ([]byte, bool), changed func(string) bool, l studiorepo.Landing) ([]string, error) {
	if s.Apps == nil {
		return nil, nil
	}
	list, err := s.Store.TeammateApps(ctx, tm.EnvironmentID, tm.ID)
	if err != nil {
		return nil, err
	}
	have := map[string]store.App{}
	for _, a := range list {
		have[a.Name] = a
	}
	var failed []string
	var errs []error
	for _, name := range studiorepo.TreeOf(tree).List("apps") {
		p := studiorepo.AppFile(name)
		b, ok := read(p)
		if !ok {
			continue // not an app's folder
		}
		old, known := have[name]
		delete(have, name)
		a, ds := studiorepo.ParseApp(name, b, read)
		if known && !changed(p) && (a.Serve == nil || !changed(studiorepo.JobFile(a.Serve.Job))) {
			continue
		}
		if studiorepo.Errors(ds) > 0 {
			errs, failed = append(errs, fmt.Errorf("%s", ds[0])), append(failed, p)
			continue
		}
		a.EnvironmentID, a.TeammateID = tm.EnvironmentID, tm.ID
		if l.Approval != "" {
			// A served app runs in the computer it was proposed from, and its chat hears of it.
			a.SandboxID, a.ChatID = l.SandboxID, s.proposedIn(ctx, tm, l.Approval)
		}
		if known && old.Same(a) && a.SandboxID == "" {
			continue
		}
		if _, err := s.Apps.Set(ctx, a); err != nil {
			errs, failed = append(errs, fmt.Errorf("%s: %w", p, err)), append(failed, p)
		}
	}
	for name, a := range have {
		if p := studiorepo.AppFile(name); changed(p) {
			if err := s.Apps.Drop(ctx, a); err != nil && !errors.Is(err, store.ErrNotFound) {
				errs, failed = append(errs, fmt.Errorf("%s: %w", p, err)), append(failed, p)
			}
		}
	}
	return failed, errors.Join(errs...)
}

// proposedIn is the chat the proposal of an approval came from, or "".
func (s *Service) proposedIn(ctx context.Context, tm store.Teammate, approval string) string {
	a, err := s.Store.Approval(ctx, tm.EnvironmentID, approval)
	if err != nil {
		return ""
	}
	var p struct {
		ChatID string `json:"chatId"`
	}
	_ = json.Unmarshal(a.Payload, &p)
	if c, err := s.Store.Chat(ctx, tm.EnvironmentID, p.ChatID); err != nil || c.TeammateID != tm.ID {
		return ""
	}
	return p.ChatID
}
