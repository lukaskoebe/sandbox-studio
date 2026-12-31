// Package envrepo keeps an environment's settings in a repository of their own
// (docs/design/studio-repository.md#phase-5): network/, mcp/<slug>.yaml, forges.yaml,
// secrets.yaml, notify.yaml, templates/<name>/ and pricing.yaml. While the environment's switch is on, the files on main are the
// truth and the database rows what Studio applies when they land (Landed), file by file, from
// what changed since the commit it last applied: a row the files never had is left alone. An
// edit on a settings page writes the rows and commits the files it changed as the user, both
// under the repository's lock (Edit); a commit the checks refuse puts the rows back as main's
// files say. Studio's own writes while it applies a landed change are marked
// (studiorepo.WithLanding) and never committed back. The files a teammate may read are copied
// into its repository by Studio, naming the environment's commit (copies.go), and a teammate's
// approved proposal against such a copy is committed here and comes back as the copy (Proposal).
//
// What the files say and how they apply is internal/api's (Files): its settings pages' checks
// and side effects are the ones the files go through.
package envrepo

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/lukaskoebe/sandbox-studio/internal/configrepo"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
)

// Repos is the environment's and the teammates' repositories (gitreview.Service).
type Repos interface {
	// WriteEnvRepo runs write on the environment's repository under its lock.
	WriteEnvRepo(env store.Environment, write func(*git.Repository, studiorepo.CommitFunc) error) error
	// ReadEnvRepo runs read on it under its lock.
	ReadEnvRepo(envID string, read func(*git.Repository) error) error
	// WriteEnvCopies commits the copies of a teammate, as Studio, naming the commit they came from.
	WriteEnvCopies(tm store.Teammate, files map[string][]byte, from string) (plumbing.Hash, error)
	// ReadStudioFiles reads files of a teammate's main.
	ReadStudioFiles(tm store.Teammate, keep func(string) bool) (map[string][]byte, error)
}

// Files writes the environment's settings as files and applies a file's change to them
// (internal/api).
type Files interface {
	// Export is the environment's settings as the files that keep them, by path.
	Export(ctx context.Context, envID string) (map[string][]byte, error)
	// ApplyFile applies the change of file p from old to new (nil where absent) to the rows: what
	// the change adds, changes or removes, nothing else.
	ApplyFile(ctx context.Context, envID, p string, old, new []byte) error
	// Keep is what an edit commits for file p, whose rows were before and are after: after, with
	// what main lists that the rows never had, such as a secret whose value isn't in Studio yet.
	Keep(p string, before, after, main []byte) []byte
}

// Service keeps environments' settings in their repositories.
type Service struct {
	Store *store.Store
	Repos Repos
	Files Files
	// User is who the user commits as: the host's git identity, or Studio's user.
	User func(ctx context.Context) object.Signature
	// Changed tells the UI the environment's settings changed.
	Changed func(env string)
	Log     *slog.Logger
	Now     func() time.Time
}

func (s *Service) log() *slog.Logger {
	if s.Log == nil {
		return slog.Default()
	}
	return s.Log
}

func (s *Service) now() time.Time {
	if s.Now == nil {
		return time.Now()
	}
	return s.Now()
}

func (s *Service) user(ctx context.Context) object.Signature {
	sig := studiorepo.User
	if s.User != nil {
		sig = s.User(ctx)
	}
	sig.When = s.now()
	return sig
}

// InRepository reports whether env's settings live in its repository.
func InRepository(env store.Environment) bool {
	return env.SettingsStorage == store.SettingsInRepository
}

// ErrRefused is an edit the environment repository's checks refused. It is a
// configrepo.ErrRefused too, so that what answers a refused settings edit answers this one.
var ErrRefused error = refusedError{}

type refusedError struct{}

func (refusedError) Error() string        { return "the environment's repository refuses the change" }
func (refusedError) Is(target error) bool { return target == configrepo.ErrRefused }

// ErrStale is a proposal made against a file that changed since.
var ErrStale = fmt.Errorf("%w: the environment's file changed since it was proposed", store.ErrConflict)

// --- the repository a call holds ------------------------------------------------------------

type heldKey struct{}

// held is the environment repository a call holds locked, for what runs inside it.
type held struct {
	env    string
	repo   *git.Repository
	commit studiorepo.CommitFunc
}

func heldOf(ctx context.Context, env string) *held {
	h, _ := ctx.Value(heldKey{}).(*held)
	if h != nil && h.env == env {
		return h
	}
	return nil
}

// withRepo runs fn on env's repository: the one ctx holds, or under its lock.
func (s *Service) withRepo(ctx context.Context, env store.Environment, fn func(ctx context.Context, repo *git.Repository, commit studiorepo.CommitFunc) error) error {
	if h := heldOf(ctx, env.ID); h != nil {
		return fn(ctx, h.repo, h.commit)
	}
	return s.Repos.WriteEnvRepo(env, func(repo *git.Repository, commit studiorepo.CommitFunc) error {
		return fn(context.WithValue(ctx, heldKey{}, &held{env: env.ID, repo: repo, commit: commit}), repo, commit)
	})
}

// --- the move ---------------------------------------------------------------------------------

// Move moves env's settings into its repository: Studio commits them as files, then the switch
// flips, both under the repository's lock. Moving where they are already changes nothing.
func (s *Service) Move(ctx context.Context, env store.Environment) (store.Environment, error) {
	if InRepository(env) {
		return env, nil
	}
	var out store.Environment
	err := s.withRepo(ctx, env, func(ctx context.Context, repo *git.Repository, commit studiorepo.CommitFunc) error {
		files, err := s.Files.Export(ctx, env.ID)
		if err != nil {
			return err
		}
		// Files of an earlier move that the rows no longer have go: the rows are the truth now.
		tree, err := mainTree(repo)
		if err != nil {
			return err
		}
		_ = tree.Files().ForEach(func(f *object.File) error {
			if _, ok := files[f.Name]; !ok && studiorepo.EnvLands(f.Name) {
				files[f.Name] = nil
			}
			return nil
		})
		sig := studiorepo.Studio
		sig.When = s.now()
		msg := "Move " + env.Name + "'s settings into the repository\n\n" +
			"Studio runs what these files say from now on: network/, mcp/, forges.yaml, secrets.yaml, notify.yaml,\n" +
			"templates/ and pricing.yaml."
		hash, err := commit(studiorepo.CommitRequest{Files: files, Author: sig, Message: msg, Gated: true})
		if err != nil {
			return err
		}
		if hash.IsZero() {
			if hash, err = tip(repo); err != nil {
				return err
			}
		}
		if err := s.Store.SetSettingsApplied(ctx, env.ID, "", store.SettingsApplied{Commit: hash.String()}); err != nil {
			return err
		}
		if out, err = s.Store.SetEnvironmentSettingsStorage(ctx, env.ID, store.SettingsInRepository); err != nil {
			return err
		}
		s.copies(ctx, out, repo)
		return nil
	})
	if err == nil && s.Changed != nil {
		s.Changed(env.ID)
	}
	return out, err
}

// MoveBack makes the database the truth again: the rows are what the files said when they last
// landed, so nothing is copied. The files stay, and so do the teammates' copies, as notes.
func (s *Service) MoveBack(ctx context.Context, env store.Environment) (store.Environment, error) {
	if !InRepository(env) {
		return env, nil
	}
	var out store.Environment
	err := s.withRepo(ctx, env, func(ctx context.Context, _ *git.Repository, _ studiorepo.CommitFunc) error {
		var err error
		out, err = s.Store.SetEnvironmentSettingsStorage(ctx, env.ID, store.SettingsInDatabase)
		return err
	})
	if err == nil && s.Changed != nil {
		s.Changed(env.ID)
	}
	return out, err
}

// --- edits ------------------------------------------------------------------------------------

type editingKey struct{}

func editing(ctx context.Context, env string) bool {
	m, _ := ctx.Value(editingKey{}).(string)
	return m == env
}

// Edit runs write, which changes settings rows of env, and commits the environment's files it
// changed as the user, under the repository's lock: first what main has that the rows don't yet
// is applied, then the files are written before and after write, and only the files write
// changed, and that differ from main, are committed. A commit the checks refuse, or one that
// fails, puts the rows write changed back as main's files say, and returns the error (ErrRefused
// with the findings); so does a write that fails. A write while Studio applies a landed change, inside another Edit of the
// environment, or for an environment whose settings live in the database only runs write.
//
// answer, when not nil, is the user's answer to a card: the commit says what it did and names it.
func (s *Service) Edit(ctx context.Context, envID string, answer *studiorepo.Answer, write func(context.Context) error) error {
	if _, landing := studiorepo.LandingOf(ctx); landing || editing(ctx, envID) {
		return write(ctx)
	}
	env, err := s.Store.Environment(ctx, envID)
	if err != nil || !InRepository(env) {
		return write(ctx)
	}
	ctx = context.WithValue(ctx, editingKey{}, envID)
	return s.withRepo(ctx, env, func(ctx context.Context, repo *git.Repository, commit studiorepo.CommitFunc) error {
		// Moved back while the edit waited for the lock: the database is the truth again.
		now, err := s.Store.Environment(ctx, envID)
		if err != nil || !InRepository(now) {
			return write(ctx)
		}
		env = now
		if _, err := s.land(ctx, env, repo, studiorepo.Landing{By: studiorepo.ByStudio}); err != nil {
			s.log().Warn("environment settings: applying main before an edit", "environment", env.ID, "err", err)
		}
		before, err := s.Files.Export(ctx, env.ID)
		if err != nil {
			return err
		}
		tree, err := mainTree(repo)
		if err != nil {
			return err
		}
		// putBack makes the rows of the files write changed what main says again.
		putBack := func(after map[string][]byte, paths []string) {
			lctx := studiorepo.WithLanding(ctx, studiorepo.Landing{By: studiorepo.ByStudio})
			for _, p := range paths {
				if rerr := s.Files.ApplyFile(lctx, env.ID, p, after[p], read(tree, p)); rerr != nil {
					s.log().Warn("environment settings: putting the rows back after a change that didn't happen", "environment", env.ID, "file", p, "err", rerr)
				}
			}
		}
		if werr := write(ctx); werr != nil {
			// A write that fails half way, or a route that wrote and then answered an error,
			// leaves no row main doesn't have.
			if after, err := s.Files.Export(ctx, env.ID); err == nil {
				var changed []string
				for _, p := range sortedKeys(after) {
					if !same(after[p], before[p]) {
						changed = append(changed, p)
					}
				}
				for _, p := range sortedKeys(before) {
					if _, ok := after[p]; !ok {
						changed = append(changed, p)
					}
				}
				putBack(after, changed)
			}
			return werr
		}
		after, err := s.Files.Export(ctx, env.ID)
		if err != nil {
			return err
		}
		files := map[string][]byte{}
		var changed []string
		wrote := false // a row changed, though maybe to what main says already
		all := map[string]bool{}
		for p := range after {
			all[p] = true
		}
		for p := range before {
			all[p] = true // a file write removed, such as a deleted server's
		}
		for _, p := range sortedKeys(all) {
			if same(after[p], before[p]) {
				continue
			}
			wrote = true
			content := s.Files.Keep(p, before[p], after[p], read(tree, p))
			if same(content, read(tree, p)) {
				continue
			}
			files[p] = content
			changed = append(changed, p)
		}
		if len(changed) == 0 {
			if wrote {
				s.landWaiting(ctx, env, repo)
			}
			return nil
		}
		req := studiorepo.CommitRequest{Files: files, Author: s.user(ctx), Message: touchMessage(changed), Gated: true}
		if answer != nil {
			if answer.Title != "" {
				req.Message = answer.Title + "\n\n" + strings.Join(changed, ", ")
			}
			if answer.Approval != "" {
				req.Trailers = [][2]string{{"Approval", answer.Approval}}
			}
		}
		hash, err := commit(req)
		if err != nil {
			// The files are the truth: the rows this edit changed go back to what main says.
			putBack(after, changed)
			var refused *studiorepo.Refused
			if errors.As(err, &refused) {
				return fmt.Errorf("%w: %s", ErrRefused, refusedText(refused))
			}
			return err
		}
		if answer != nil && !hash.IsZero() {
			answer.Commit = ownCommit(repo, hash).String()
		}
		if err := s.markApplied(ctx, env, repo, hash); err != nil {
			s.log().Warn("environment settings: recording the edit as applied", "environment", env.ID, "err", err)
		}
		s.landWaiting(ctx, env, repo)
		s.copies(ctx, env, repo)
		if s.Changed != nil {
			s.Changed(env.ID)
		}
		return nil
	})
}

// landWaiting tries what didn't apply before, which may now: a secret's value added in Studio.
func (s *Service) landWaiting(ctx context.Context, env store.Environment, repo *git.Repository) {
	if _, err := s.land(ctx, env, repo, studiorepo.Landing{By: studiorepo.ByStudio}); err != nil {
		s.log().Info("environment settings: files still waiting", "environment", env.ID, "err", err)
	}
}

// EditFile is the user's edit of one file in Studio's Files view: content committed on main as
// the user, if main's file is still at the blob it was read at (base, empty for a new file),
// then applied; nil content deletes the file. It returns the commit (empty when nothing changed) and what Studio applied: a
// file that didn't apply is pending there, not an error, as the commit is made.
func (s *Service) EditFile(ctx context.Context, envID, p string, content []byte, base string, message string) (string, store.SettingsApplied, error) {
	env, err := s.Store.Environment(ctx, envID)
	if err != nil {
		return "", store.SettingsApplied{}, err
	}
	if !InRepository(env) {
		return "", store.SettingsApplied{}, ErrNotInRepository
	}
	var hash plumbing.Hash
	var applied store.SettingsApplied
	ctx = context.WithValue(ctx, editingKey{}, envID)
	err = s.withRepo(ctx, env, func(ctx context.Context, repo *git.Repository, commit studiorepo.CommitFunc) error {
		// Moved back while the edit waited for the lock: no file is the truth now.
		now, err := s.Store.Environment(ctx, envID)
		if err != nil {
			return err
		}
		if !InRepository(now) {
			return ErrNotInRepository
		}
		env = now
		tree, err := mainTree(repo)
		if err != nil {
			return err
		}
		cur := ""
		if e, err := tree.FindEntry(p); err == nil {
			cur = e.Hash.String()
		}
		if cur != base {
			return fmt.Errorf("%w: %s changed on main since it was read; reload it", store.ErrConflict, p)
		}
		if message == "" {
			switch {
			case content == nil:
				message = "Delete " + p
			case cur == "":
				message = "Add " + p
			default:
				message = touchMessage([]string{p})
			}
		}
		hash, err = commit(studiorepo.CommitRequest{Files: map[string][]byte{p: content}, Author: s.user(ctx), Message: message, Gated: true})
		var refused *studiorepo.Refused
		if errors.As(err, &refused) {
			return fmt.Errorf("%w: %s", ErrRefused, refusedText(refused))
		}
		if err != nil {
			return err
		}
		// What didn't apply waits in applied, with why: the commit is made.
		applied, _ = s.landed(ctx, env, repo, studiorepo.Landing{By: studiorepo.ByUser})
		return nil
	})
	if err != nil {
		return "", applied, err
	}
	if s.Changed != nil {
		s.Changed(env.ID)
	}
	if hash.IsZero() {
		return "", applied, nil
	}
	return hash.String(), applied, nil
}

// ErrNotInRepository is an environment whose settings live in the database.
var ErrNotInRepository = errors.New("the environment's settings live in the database: move them into the repository first")

// --- land -------------------------------------------------------------------------------------

// Landed is gitreview's: main of env's repository moved, which the caller holds locked. The
// rows become what main's files say, and the teammates' copies follow. It returns what didn't
// apply.
func (s *Service) Landed(ctx context.Context, env store.Environment, repo *git.Repository) (store.SettingsApplied, error) {
	// The caller read env before it took the lock; moved back since, nothing applies.
	env, err := s.Store.Environment(ctx, env.ID)
	if err != nil {
		return store.SettingsApplied{}, err
	}
	if !InRepository(env) {
		return store.SettingsApplied{Pending: []string{}}, nil
	}
	ctx = context.WithValue(ctx, heldKey{}, &held{env: env.ID, repo: repo, commit: func(studiorepo.CommitRequest) (plumbing.Hash, error) {
		return plumbing.ZeroHash, errors.New("no commits while Studio applies a push")
	}})
	l, ok := studiorepo.LandingOf(ctx)
	if !ok {
		l = studiorepo.Landing{By: studiorepo.ByUser}
	}
	a, err := s.landed(ctx, env, repo, l)
	if s.Changed != nil {
		s.Changed(env.ID)
	}
	return a, err
}

// landed applies main and refreshes the copies.
func (s *Service) landed(ctx context.Context, env store.Environment, repo *git.Repository, l studiorepo.Landing) (store.SettingsApplied, error) {
	a, err := s.land(ctx, env, repo, l)
	s.copies(ctx, env, repo)
	return a, err
}

// land applies main's files to env's rows: what changed since the commit Studio last applied,
// and what didn't apply before, each from the version it last applied. Files that don't apply
// are recorded with why, and tried again with the next land.
func (s *Service) land(ctx context.Context, env store.Environment, repo *git.Repository, l studiorepo.Landing) (store.SettingsApplied, error) {
	ctx = studiorepo.WithLanding(ctx, l)
	head, err := tip(repo)
	if err != nil {
		return store.SettingsApplied{}, err
	}
	tree, err := commitTree(repo, head)
	if err != nil {
		return store.SettingsApplied{}, err
	}
	prev, err := s.Store.SettingsAppliedOf(ctx, env.ID, "")
	if err != nil {
		return prev, err
	}
	from := l.From
	if prev.Commit != "" {
		from = plumbing.NewHash(prev.Commit)
	}
	if from == head && len(prev.Pending) == 0 {
		return prev, nil
	}
	// The files to apply, each with the commit whose version of it was last applied.
	bases := map[string]plumbing.Hash{}
	if from.IsZero() {
		_ = tree.Files().ForEach(func(f *object.File) error {
			bases[f.Name] = plumbing.ZeroHash
			return nil
		})
	} else {
		paths, err := changedSince(repo, from, tree)
		if err != nil {
			return prev, fmt.Errorf("the commit Studio last applied is gone: %w", err)
		}
		for p := range paths {
			bases[p] = from
		}
	}
	for _, p := range prev.Pending {
		bases[p] = plumbing.NewHash(prev.Bases[p])
	}
	a := store.SettingsApplied{Commit: head.String(), Pending: []string{}, Bases: map[string]string{}}
	var problems []string
	for _, p := range sortedKeys(bases) {
		if !studiorepo.EnvLands(p) {
			continue
		}
		var old []byte
		if b := bases[p]; !b.IsZero() {
			if t, err := commitTree(repo, b); err == nil {
				old = read(t, p)
			}
		}
		new := read(tree, p)
		if same(old, new) {
			continue
		}
		if err := s.Files.ApplyFile(ctx, env.ID, p, old, new); err != nil {
			a.Pending = append(a.Pending, p)
			a.Bases[p] = bases[p].String()
			problems = append(problems, p+": "+err.Error())
		}
	}
	a.Problem = strings.Join(problems, "; ")
	if err := s.Store.SetSettingsApplied(ctx, env.ID, "", a); err != nil {
		return a, err
	}
	if len(problems) > 0 {
		return a, errors.New(a.Problem)
	}
	return a, nil
}

// markApplied records that the rows are what main's commit hash says, an edit's commit made from
// them, when Studio had applied the commit it was made on.
func (s *Service) markApplied(ctx context.Context, env store.Environment, repo *git.Repository, hash plumbing.Hash) error {
	if hash.IsZero() {
		return nil
	}
	a, err := s.Store.SettingsAppliedOf(ctx, env.ID, "")
	if err != nil {
		return err
	}
	c, err := repo.CommitObject(ownCommit(repo, hash))
	if err != nil {
		return err
	}
	if c.NumParents() != 1 || c.ParentHashes[0].String() != a.Commit {
		return nil
	}
	a.Commit = hash.String()
	return s.Store.SetSettingsApplied(ctx, env.ID, "", a)
}

// CatchUp applies, for every environment whose settings live in its repository, what main has
// that Studio hasn't applied yet. Studio runs it at start.
func (s *Service) CatchUp(ctx context.Context) {
	envs, err := s.Store.Environments(ctx)
	if err != nil {
		s.log().Warn("environment settings: catching up", "err", err)
		return
	}
	for _, env := range envs {
		if !InRepository(env) {
			continue
		}
		err := s.withRepo(ctx, env, func(ctx context.Context, repo *git.Repository, commit studiorepo.CommitFunc) error {
			a, err := s.landed(ctx, env, repo, studiorepo.Landing{By: studiorepo.ByStudio})
			if err != nil || len(a.Pending) > 0 {
				return err
			}
			return s.fill(ctx, env, repo, commit)
		})
		if err != nil {
			s.log().Warn("environment settings: catching up", "environment", env.ID, "err", err)
		}
	}
}

// fill writes into the MCP servers' files on main what the rows have and a file older than those
// keys doesn't say: extra settings and companion programs. Everything main says has applied.
func (s *Service) fill(ctx context.Context, env store.Environment, repo *git.Repository, commit studiorepo.CommitFunc) error {
	rows, err := s.Files.Export(ctx, env.ID)
	if err != nil {
		return err
	}
	tree, err := mainTree(repo)
	if err != nil {
		return err
	}
	files := map[string][]byte{}
	for p, b := range rows {
		if studiorepo.MCPSlugOf(p) == "" || b == nil {
			continue
		}
		if main := read(tree, p); main != nil {
			if full := studiorepo.FillEnvMCP(p, main, b); full != nil {
				files[p] = full
			}
		}
	}
	if len(files) == 0 {
		return nil
	}
	sig := studiorepo.Studio
	sig.When = s.now()
	hash, err := commit(studiorepo.CommitRequest{Files: files, Author: sig, Gated: true,
		Message: "Extra settings and companion programs moved into the files\n\n" + strings.Join(sortedKeys(files), ", ")})
	if err != nil {
		return err
	}
	return s.markApplied(ctx, env, repo, hash)
}

// Adopt applies all of main of env's repository, which came from elsewhere with its history
// (gitreview.CopyFetch), and returns what waits.
func (s *Service) Adopt(ctx context.Context, env store.Environment) (store.SettingsApplied, error) {
	var a store.SettingsApplied
	err := s.withRepo(ctx, env, func(ctx context.Context, repo *git.Repository, _ studiorepo.CommitFunc) error {
		a, _ = s.landed(ctx, env, repo, studiorepo.Landing{By: studiorepo.ByUser}) // why something waits is in a
		return nil
	})
	return a, err
}

// Applied is what Studio last applied of env's files, and what it couldn't.
func (s *Service) Applied(ctx context.Context, envID string) (store.SettingsApplied, error) {
	return s.Store.SettingsAppliedOf(ctx, envID, "")
}

// --- helpers ------------------------------------------------------------------------------------

func tip(repo *git.Repository) (plumbing.Hash, error) {
	ref, err := repo.Reference(plumbing.NewBranchReferenceName(studiorepo.Branch), true)
	if err != nil {
		return plumbing.ZeroHash, err
	}
	return ref.Hash(), nil
}

func mainTree(repo *git.Repository) (*object.Tree, error) {
	h, err := tip(repo)
	if err != nil {
		return nil, err
	}
	return commitTree(repo, h)
}

func commitTree(repo *git.Repository, h plumbing.Hash) (*object.Tree, error) {
	c, err := repo.CommitObject(h)
	if err != nil {
		return nil, err
	}
	return c.Tree()
}

// read is p's contents in t, nil where it has none.
func read(t *object.Tree, p string) []byte {
	f, err := t.File(p)
	if err != nil {
		return nil
	}
	c, err := f.Contents()
	if err != nil {
		return nil
	}
	return []byte(c)
}

// same reports whether a and b are the same file, or both absent.
func same(a, b []byte) bool { return (a == nil) == (b == nil) && bytes.Equal(a, b) }

func changedSince(repo *git.Repository, from plumbing.Hash, tree *object.Tree) (map[string]bool, error) {
	old, err := commitTree(repo, from)
	if err != nil {
		return nil, err
	}
	changes, err := object.DiffTree(old, tree)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, ch := range changes {
		for _, n := range []string{ch.From.Name, ch.To.Name} {
			if n != "" {
				out[n] = true
			}
		}
	}
	return out, nil
}

// ownCommit is the commit an edit made: hash, or its parent when hash is Studio's commit marking
// links stale on top of it.
func ownCommit(repo *git.Repository, hash plumbing.Hash) plumbing.Hash {
	c, err := repo.CommitObject(hash)
	if err == nil && c.Author.Email == studiorepo.Studio.Email && c.NumParents() == 1 &&
		(strings.HasPrefix(c.Message, "Mark the links") || strings.HasPrefix(c.Message, "Take the stale marks")) {
		return c.ParentHashes[0]
	}
	return hash
}

func refusedText(r *studiorepo.Refused) string {
	var out []string
	for _, d := range r.Diagnostics {
		if d.Severity == studiorepo.Error {
			out = append(out, d.String())
		}
	}
	return strings.Join(out, "; ")
}

func touchMessage(paths []string) string {
	if len(paths) <= 3 {
		return "Edit " + strings.Join(paths, ", ")
	}
	return fmt.Sprintf("Edit %s and %d more", strings.Join(paths[:2], ", "), len(paths)-2)
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
