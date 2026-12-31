// Package configrepo keeps a teammate's settings in its Studio repository
// (docs/design/studio-repository.md#settings-as-files): soul.md, teammate.yaml,
// tasks/<name>/task.md and schedule, tasks/check-ins/schedule and network/rules.yaml. For a
// teammate whose settings live there, the files on main are the truth and the database rows
// what Studio applies when they land (Landed), recording what it applied and what didn't take:
// the scheduler, the network engine and the UI read the rows as before. An edit in Studio writes
// the rows and commits the files it changed as whoever made it, both under the repository's lock
// (Edit); a commit the checks refuse puts the rows back as the files say. The module interface's on-land for the soul, settings, tasks and
// network modules is here: it needs the database, which internal/studiorepo doesn't know.
package configrepo

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"slices"
	"sort"
	"strings"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/lukaskoebe/sandbox-studio/internal/memrepo"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
	"github.com/lukaskoebe/sandbox-studio/internal/tasks"
)

// Repos is the teammates' repositories (gitreview.Service).
type Repos interface {
	// WriteStudioRepo runs write on the teammate's repository under its lock.
	WriteStudioRepo(tm store.Teammate, write func(*git.Repository, studiorepo.CommitFunc) error) error
	// ReadStudioRepo runs read on the teammate's repository under its lock.
	ReadStudioRepo(tm store.Teammate, read func(*git.Repository) error) error
}

// Service keeps teammates' settings in their repositories.
type Service struct {
	Store *store.Store
	Repos Repos
	// Tasks applies a task's file as the task dialog would, with its checks and next runs.
	Tasks *tasks.Service
	// Apps applies an app's files; nil: apps are left alone.
	Apps Apps
	// Sign is who commits as a committer (memrepo.Service.Signature).
	Sign func(ctx context.Context, tm store.Teammate, by string) object.Signature
	// Settle wakes the network engine after rules changed (policy.Engine.Settle).
	Settle func(ctx context.Context, env string) error
	// Changed tells the UI the environment's teammates, tasks and rules changed.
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

// InRepository reports whether tm's settings live in its repository.
func InRepository(tm store.Teammate) bool { return studiorepo.SettingsInRepository(tm) }

// --- export ---------------------------------------------------------------------------------

// Export writes tm's settings as the files that keep them, by path; nil for a file that
// shouldn't be there (the check-ins' schedule while they are off, a task's schedule it hasn't).
// Tasks without a folder get one.
//
// repo, when the caller holds it, is the teammate's repository: a task new to it never takes the
// name of a folder main still has, such as a deleted task's, with its notes.
func (s *Service) Export(ctx context.Context, tm store.Teammate, repo *git.Repository) (map[string][]byte, error) {
	files := map[string][]byte{
		studiorepo.SoulFile:     []byte(tm.Soul),
		studiorepo.SettingsFile: studiorepo.FormatSettings(studiorepo.SettingsOf(tm)),
		studiorepo.CheckInsFile: nil,
	}
	if tm.Heartbeat != nil {
		files[studiorepo.CheckInsFile] = studiorepo.FormatSchedule(studiorepo.ScheduleOfCheckIns(*tm.Heartbeat), true)
	}
	rules, err := s.Store.Rules(ctx, tm.EnvironmentID)
	if err != nil {
		return nil, err
	}
	var kept []studiorepo.Rule
	for _, r := range rules {
		if studiorepo.Kept(r, tm.ID) {
			kept = append(kept, studiorepo.RuleOf(r))
		}
	}
	files[studiorepo.RulesFile] = studiorepo.FormatRules(kept)
	patterns, err := s.keptPatterns(ctx, tm)
	if err != nil {
		return nil, err
	}
	files[studiorepo.BrowserRulesFile] = studiorepo.FormatBrowserRules(browserRules(patterns))
	list, err := s.Store.TeammateTasks(ctx, tm.EnvironmentID, tm.ID)
	if err != nil {
		return nil, err
	}
	// Oldest first, so that the older of two tasks with one title keeps the plain name.
	sort.SliceStable(list, func(i, j int) bool { return list[i].CreatedAt.Before(list[j].CreatedAt) })
	var taken map[string]bool
	for _, t := range list {
		if t.RepoName == "" {
			if taken == nil {
				if taken, err = takenNames(repo, list); err != nil {
					return nil, err
				}
			}
			name := freeName(slug(t.Title), taken)
			if err := s.Store.SetTaskRepoName(ctx, t.EnvironmentID, t.ID, name); err != nil {
				return nil, err
			}
			t.RepoName, taken[name] = name, true
		}
		dir := "tasks/" + t.RepoName + "/"
		files[dir+"task.md"] = studiorepo.FormatTask(studiorepo.TaskOf(t))
		files[dir+"schedule"] = nil
		if t.Schedule != nil {
			sched, err := studiorepo.ScheduleOfTask(*t.Schedule)
			if err != nil {
				return nil, fmt.Errorf("task %s: %w", t.ID, err)
			}
			files[dir+"schedule"] = studiorepo.FormatSchedule(sched, false)
		}
	}
	return files, s.exportApps(ctx, tm, repo, files)
}

// slug is a task's folder name from its title: lower-case ASCII letters and digits, words
// joined by dashes, whole words up to about 40 characters, at most 48.
func slug(title string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(title) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			if dash && b.Len() > 0 {
				if b.Len() >= 40 {
					break
				}
				b.WriteByte('-')
			}
			dash = false
			if b.Len() >= 48 {
				break
			}
			b.WriteRune(r)
			continue
		}
		dash = true
	}
	if b.Len() == 0 {
		return "task"
	}
	return strings.TrimRight(b.String(), "-")
}

// takenNames are the task folder names a new task can't have: the other tasks', the check-ins',
// and every folder under tasks/ on repo's main (when repo isn't nil), which may be a deleted
// task's, its notes still in it.
func takenNames(repo *git.Repository, list []store.Task) (map[string]bool, error) {
	taken := map[string]bool{studiorepo.CheckInsName: true}
	for _, t := range list {
		if t.RepoName != "" {
			taken[t.RepoName] = true
		}
	}
	if repo == nil {
		return taken, nil
	}
	tree, err := mainTree(repo)
	if errors.Is(err, plumbing.ErrReferenceNotFound) {
		return taken, nil // an empty repository
	}
	if err != nil {
		return nil, err
	}
	dir, err := tree.Tree("tasks")
	if errors.Is(err, object.ErrDirectoryNotFound) {
		return taken, nil
	}
	if err != nil {
		return nil, err
	}
	for _, e := range dir.Entries {
		if !e.Mode.IsFile() {
			taken[e.Name] = true
		}
	}
	return taken, nil
}

func freeName(base string, taken map[string]bool) string {
	name := base
	for i := 2; taken[name]; i++ {
		name = fmt.Sprintf("%s-%d", base, i)
	}
	return name
}

// --- write-through ----------------------------------------------------------------------------

// Edit runs write, which changes settings rows of the teammate, and commits what it changed
// into the teammate's files, as whoever made it (the user from the API, the teammate from its
// task tools). For a teammate whose settings live in the database it only runs write.
//
// It holds the repository's lock throughout, so no push lands and no other edit commits
// between the rows changing and their commit: first it applies what main has that the rows
// don't yet (catchUp), then it renders the files before and after write, and commits only the
// files write changed. Rows that differ from main for another reason (a task's run Studio
// started, a file that didn't apply) are never committed over main by someone else's edit.
//
// The user's commit may change gated files. The teammate's holds only free files: should its
// write have changed a gated file's rows, those rows go back to what main says. A commit the
// checks refuse puts the rows write changed back as main's files say, and returns ErrRefused
// with the findings. A write Studio makes while applying a landed change, or one inside
// another Edit of the same teammate, only runs write.
func (s *Service) Edit(ctx context.Context, envID, teammateID string, write func(context.Context) error) error {
	return s.EditMany(ctx, envID, []string{teammateID}, write)
}

// EditMany is Edit for a write that changes the settings of several teammates, such as a
// rule moved from one teammate to another.
func (s *Service) EditMany(ctx context.Context, envID string, teammateIDs []string, write func(context.Context) error) error {
	if _, landing := studiorepo.LandingOf(ctx); landing {
		return write(ctx)
	}
	ids := slices.Clone(teammateIDs)
	slices.Sort(ids) // one order of locks for every edit
	ids = slices.Compact(ids)
	var tms []store.Teammate
	for _, id := range ids {
		if id == "" || editing(ctx, id) {
			continue
		}
		tm, err := s.Store.Teammate(ctx, envID, id)
		if err == nil && InRepository(tm) {
			tms = append(tms, tm)
		}
	}
	if len(tms) == 0 {
		return write(ctx)
	}
	for _, tm := range tms {
		ctx = withEditing(ctx, tm.ID)
	}
	by := memrepo.CommitterOf(ctx, memrepo.ByStudio)
	if by == memrepo.ByMemory {
		by = memrepo.ByStudio
	}
	return s.lockAll(tms, nil, func(held []heldRepo) error {
		before := make([]map[string][]byte, len(held))
		for i, h := range held {
			if err := s.adoptKept(ctx, h.tm, h.repo, h.commit); err != nil {
				s.log().Warn("settings: moving lasting answers into network/rules.yaml", "teammate", h.tm.ID, "err", err)
			}
			if err := s.adoptBrowser(ctx, h.tm, h.repo, h.commit); err != nil {
				s.log().Warn("settings: moving browser rules into browser/rules.yaml", "teammate", h.tm.ID, "err", err)
			}
			if err := s.catchUp(ctx, h.tm.ID, envID, h.repo); err != nil {
				s.log().Warn("settings: applying main before an edit", "teammate", h.tm.ID, "err", err)
			}
			tm, err := s.Store.Teammate(ctx, envID, h.tm.ID)
			if err != nil {
				return err
			}
			if before[i], err = s.Export(ctx, tm, h.repo); err != nil {
				return err
			}
			rules, err := s.Store.Rules(ctx, envID)
			if err != nil {
				return err
			}
			held[i].rules = map[string]bool{}
			for _, r := range rules {
				held[i].rules[r.ID] = true
			}
			patterns, err := s.keptPatterns(ctx, tm)
			if err != nil {
				return err
			}
			for _, p := range patterns {
				held[i].rules[p.ID] = true
			}
		}
		if err := write(ctx); err != nil {
			return err
		}
		var errs []error
		for i, h := range held {
			errs = append(errs, s.commitEdit(ctx, envID, h, before[i], by))
		}
		return errors.Join(errs...)
	})
}

// commitEdit commits the files of h's teammate that an edit changed, from before.
func (s *Service) commitEdit(ctx context.Context, envID string, h heldRepo, before map[string][]byte, by string) error {
	tm, err := s.Store.Teammate(ctx, envID, h.tm.ID)
	if err != nil {
		return err
	}
	after, err := s.Export(ctx, tm, h.repo)
	if err != nil {
		return err
	}
	differ, err := changedPaths(h.repo, after)
	if err != nil {
		return err
	}
	files := map[string][]byte{}
	var changed, gated []string
	for _, p := range differ {
		if b, ok := before[p]; ok && bytes.Equal(b, after[p]) && (b == nil) == (after[p] == nil) {
			continue // not this edit's change
		}
		if t, ok := studiorepo.TypeOf(p); by == memrepo.ByTeammate && ok && t.Class == studiorepo.Gated {
			gated = append(gated, p)
			continue
		}
		files[p] = after[p]
		changed = append(changed, p)
	}
	if len(gated) > 0 {
		// Not the teammate's to change on main: those rows go back to what main says.
		s.log().Warn("settings: a teammate's write changed a gated file's rows; putting them back", "teammate", tm.ID, "files", gated)
		if err := s.restore(ctx, tm, h.repo, gated, h.rules); err != nil {
			return err
		}
	}
	if len(changed) == 0 {
		return nil
	}
	sig := s.Sign(ctx, tm, by)
	sig.When = s.now()
	req := studiorepo.CommitRequest{Files: files, Author: sig, Message: touchMessage(by, changed),
		Settings: true, Gated: by == memrepo.ByUser || by == memrepo.ByStudio}
	ans := studiorepo.AnswerOf(ctx)
	if by != memrepo.ByUser {
		ans = nil // only the user answers cards
	}
	if ans != nil {
		// The user's answer to a card: the commit says what it did, and names the card.
		if ans.Title != "" {
			req.Message = ans.Title + "\n\n" + strings.Join(changed, ", ")
		}
		if ans.Approval != "" {
			req.Trailers = [][2]string{{"Approval", ans.Approval}}
		}
	}
	hash, err := h.commit(req)
	var refused *studiorepo.Refused
	if errors.As(err, &refused) {
		// The files are the truth: the rows this edit changed go back to what they say.
		if lerr := s.restore(ctx, tm, h.repo, changed, h.rules); lerr != nil {
			s.log().Warn("settings: putting the rows back after a refused commit", "teammate", tm.ID, "err", lerr)
		}
		return fmt.Errorf("%w: %s", ErrRefused, refusedText(refused))
	}
	if err != nil {
		return err
	}
	if ans != nil && !hash.IsZero() {
		ans.Commit = ownCommit(h.repo, hash).String()
	}
	// The rows are what the new commit says: it is applied.
	return s.markApplied(ctx, tm, h.repo, hash)
}

// ownCommit is the commit an edit made: hash, or its parent when hash is Studio's commit
// marking links stale on top of it (CommitChecked).
func ownCommit(repo *git.Repository, hash plumbing.Hash) plumbing.Hash {
	c, err := repo.CommitObject(hash)
	if err == nil && studioMarks(c) {
		return c.ParentHashes[0]
	}
	return hash
}

// studioMarks reports whether c is Studio's commit marking links stale, or taking the marks
// off, on top of a commit of CommitChecked.
func studioMarks(c *object.Commit) bool {
	return c.Author.Email == studiorepo.Studio.Email && c.NumParents() == 1 &&
		(strings.HasPrefix(c.Message, "Mark the links") || strings.HasPrefix(c.Message, "Take the stale marks"))
}

// heldRepo is a teammate's repository an edit holds locked.
type heldRepo struct {
	tm     store.Teammate
	repo   *git.Repository
	commit studiorepo.CommitFunc
	// rules are the IDs of the network and browser rules before the edit.
	rules map[string]bool
}

// lockAll locks the repositories of tms in order, then runs fn with them.
func (s *Service) lockAll(tms []store.Teammate, held []heldRepo, fn func([]heldRepo) error) error {
	if len(tms) == 0 {
		return fn(held)
	}
	return s.Repos.WriteStudioRepo(tms[0], func(repo *git.Repository, commit studiorepo.CommitFunc) error {
		return s.lockAll(tms[1:], append(held, heldRepo{tm: tms[0], repo: repo, commit: commit}), fn)
	})
}

type editingKey struct{}

// withEditing marks ctx as inside an Edit of the teammate: an Edit nested in it only writes.
func withEditing(ctx context.Context, teammateID string) context.Context {
	m := map[string]bool{teammateID: true}
	for id := range editingOf(ctx) {
		m[id] = true
	}
	return context.WithValue(ctx, editingKey{}, m)
}

func editingOf(ctx context.Context) map[string]bool {
	m, _ := ctx.Value(editingKey{}).(map[string]bool)
	return m
}

func editing(ctx context.Context, teammateID string) bool { return editingOf(ctx)[teammateID] }

// ErrRefused is an edit the repository's checks refused.
var ErrRefused = errors.New("the teammate's Studio repository refuses the change")

func refusedText(r *studiorepo.Refused) string {
	var out []string
	for _, d := range r.Diagnostics {
		if d.Severity == studiorepo.Error {
			out = append(out, d.String())
		}
	}
	return strings.Join(out, "; ")
}

// changedPaths are the paths of files whose contents differ from main's tip.
func changedPaths(repo *git.Repository, files map[string][]byte) ([]string, error) {
	tree, err := mainTree(repo)
	if err != nil {
		return nil, err
	}
	var out []string
	for p, content := range files {
		e, err := tree.FindEntry(p)
		switch {
		case err != nil && content == nil:
		case err != nil:
			out = append(out, p)
		case content == nil || e.Hash != plumbing.ComputeHash(plumbing.BlobObject, content):
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out, nil
}

func touchMessage(by string, paths []string) string {
	verb := "Edit"
	if by == memrepo.ByTeammate {
		verb = "Update"
	}
	if len(paths) <= 3 {
		return verb + " " + strings.Join(paths, ", ")
	}
	return fmt.Sprintf("%s %s and %d more", verb, strings.Join(paths[:2], ", "), len(paths)-2)
}

func mainTree(repo *git.Repository) (*object.Tree, error) {
	ref, err := repo.Reference(plumbing.NewBranchReferenceName(studiorepo.Branch), true)
	if err != nil {
		return nil, err
	}
	c, err := repo.CommitObject(ref.Hash())
	if err != nil {
		return nil, err
	}
	return c.Tree()
}

// --- the move ---------------------------------------------------------------------------------

// ErrNoRepository refuses a move for a teammate without a Studio repository.
var ErrNoRepository = errors.New("the teammate has no Studio repository: turn it on first")

// Move moves tm's settings into its repository: Studio commits them as files, then the switch
// flips, both under the repository's lock, so no push lands between. Moving where they are
// already changes nothing.
func (s *Service) Move(ctx context.Context, tm store.Teammate) (store.Teammate, error) {
	if !tm.StudioRepo {
		return tm, ErrNoRepository
	}
	if tm.SettingsStorage == store.SettingsInRepository {
		return tm, nil
	}
	var out store.Teammate
	err := s.Repos.WriteStudioRepo(tm, func(repo *git.Repository, commit studiorepo.CommitFunc) error {
		files, err := s.Export(ctx, tm, repo)
		if err != nil {
			return err
		}
		sig := studiorepo.Studio
		sig.When = s.now()
		msg := "Move " + tm.Name + "'s settings into the repository\n\n" +
			"Studio runs what these files say from now on: soul.md, teammate.yaml, tasks/, network/rules.yaml, browser/rules.yaml and apps/."
		hash, err := commit(studiorepo.CommitRequest{Files: files, Author: sig, Message: msg, Settings: true, Gated: true})
		if err != nil {
			return err
		}
		if hash.IsZero() {
			// Nothing to commit: the files say what the rows do already.
			ref, err := repo.Reference(plumbing.NewBranchReferenceName(studiorepo.Branch), true)
			if err != nil {
				return err
			}
			hash = ref.Hash()
		}
		// The rows are what the files say: Studio applies what changes after this commit.
		if err := s.Store.SetSettingsApplied(ctx, tm.EnvironmentID, tm.ID, store.SettingsApplied{Commit: hash.String()}); err != nil {
			return err
		}
		out, err = s.Store.SetTeammateSettingsStorage(ctx, tm.EnvironmentID, tm.ID, store.SettingsInRepository)
		return err
	})
	if err == nil && s.Changed != nil {
		s.Changed(tm.EnvironmentID)
	}
	return out, err
}

// MoveBack makes the database the truth again: the rows are what the files said when they last
// landed, so nothing is copied. The files stay, as notes.
func (s *Service) MoveBack(ctx context.Context, tm store.Teammate) (store.Teammate, error) {
	if tm.SettingsStorage != store.SettingsInRepository {
		return tm, nil
	}
	var out store.Teammate
	write := func() error {
		var err error
		out, err = s.Store.SetTeammateSettingsStorage(ctx, tm.EnvironmentID, tm.ID, store.SettingsInDatabase)
		return err
	}
	var err error
	if tm.StudioRepo {
		err = s.Repos.WriteStudioRepo(tm, func(*git.Repository, studiorepo.CommitFunc) error { return write() })
	} else {
		err = write()
	}
	if err == nil && s.Changed != nil {
		s.Changed(tm.EnvironmentID)
	}
	return out, err
}

// --- land -------------------------------------------------------------------------------------

// Landed is gitreview's: main of tm's repository moved, which the caller holds locked. For a
// teammate whose settings live there, the rows become what main's files say. ctx's Landing
// says who made the change; without one it was the teammate's push.
func (s *Service) Landed(ctx context.Context, tm store.Teammate, repo *git.Repository) {
	if !InRepository(tm) {
		return
	}
	l, ok := studiorepo.LandingOf(ctx)
	if !ok {
		l = studiorepo.Landing{By: studiorepo.ByTeammate}
	}
	if err := s.land(ctx, tm, repo, l); err != nil {
		s.log().Warn("settings: applying the files on main", "teammate", tm.ID, "err", err)
	}
}

// catchUp applies what main has that Studio hasn't applied yet, under the repository's lock.
func (s *Service) catchUp(ctx context.Context, teammateID, envID string, repo *git.Repository) error {
	tm, err := s.Store.Teammate(ctx, envID, teammateID)
	if err != nil {
		return err
	}
	return s.land(ctx, tm, repo, studiorepo.Landing{By: studiorepo.ByStudio})
}

// Adopt applies all of main of tm's repository, which came from elsewhere with its history
// (gitreview.CopyFetch).
func (s *Service) Adopt(ctx context.Context, tm store.Teammate) error {
	return s.Repos.WriteStudioRepo(tm, func(repo *git.Repository, _ studiorepo.CommitFunc) error {
		return s.catchUp(ctx, tm.ID, tm.EnvironmentID, repo)
	})
}

// CatchUp applies, for every teammate whose settings live in its repository, what main has
// that Studio hasn't applied yet: after a crash between a push and its landing, or files that
// couldn't apply before. Studio runs it at start.
func (s *Service) CatchUp(ctx context.Context) {
	envs, err := s.Store.Environments(ctx)
	if err != nil {
		s.log().Warn("settings: catching up", "err", err)
		return
	}
	for _, env := range envs {
		tms, err := s.Store.Teammates(ctx, env.ID)
		if err != nil {
			s.log().Warn("settings: catching up", "environment", env.ID, "err", err)
			continue
		}
		for _, tm := range tms {
			if !InRepository(tm) {
				continue
			}
			err := s.Repos.WriteStudioRepo(tm, func(repo *git.Repository, commit studiorepo.CommitFunc) error {
				// Answers kept as rows only go into the file before anything lands.
				if err := s.adoptKept(ctx, tm, repo, commit); err != nil {
					s.log().Warn("settings: moving lasting answers into network/rules.yaml", "teammate", tm.ID, "err", err)
				}
				if err := s.adoptBrowser(ctx, tm, repo, commit); err != nil {
					s.log().Warn("settings: moving browser rules into browser/rules.yaml", "teammate", tm.ID, "err", err)
				}
				return s.catchUp(ctx, tm.ID, tm.EnvironmentID, repo)
			})
			if err != nil {
				s.log().Warn("settings: catching up", "teammate", tm.ID, "err", err)
			}
		}
	}
}

// Applied is what Studio last applied of tm's settings files, and what it couldn't.
func (s *Service) Applied(ctx context.Context, tm store.Teammate) (store.SettingsApplied, error) {
	return s.Store.SettingsAppliedOf(ctx, tm.EnvironmentID, tm.ID)
}

// markApplied records that the rows are what main's commit hash says, an edit's commit made
// from them, keeping what didn't apply before. Only when Studio had applied the commit it was
// made on: otherwise the next land applies what lies between.
func (s *Service) markApplied(ctx context.Context, tm store.Teammate, repo *git.Repository, hash plumbing.Hash) error {
	a, err := s.Store.SettingsAppliedOf(ctx, tm.EnvironmentID, tm.ID)
	if err != nil {
		return err
	}
	c, err := repo.CommitObject(hash)
	if err != nil {
		return err
	}
	if studioMarks(c) {
		// Studio's commit marking stale links on top of the edit's (CommitChecked).
		if c, err = c.Parent(0); err != nil {
			return err
		}
	}
	if c.NumParents() != 1 || c.ParentHashes[0].String() != a.Commit {
		return nil
	}
	a.Commit = hash.String()
	return s.Store.SetSettingsApplied(ctx, tm.EnvironmentID, tm.ID, a)
}

// land applies main's files to tm's rows: what changed since the commit Studio last applied
// (or since l.From before the first), and what didn't apply before. Files that don't apply
// are recorded with why, and tried again with the next land.
func (s *Service) land(ctx context.Context, tm store.Teammate, repo *git.Repository, l studiorepo.Landing) error {
	ref, err := repo.Reference(plumbing.NewBranchReferenceName(studiorepo.Branch), true)
	if err != nil {
		return err
	}
	tip := ref.Hash()
	tree, err := mainTree(repo)
	if err != nil {
		return err
	}
	prev, err := s.Store.SettingsAppliedOf(ctx, tm.EnvironmentID, tm.ID)
	if err != nil {
		return err
	}
	from := l.From
	if prev.Commit != "" {
		from = plumbing.NewHash(prev.Commit)
	}
	if from == tip && len(prev.Pending) == 0 {
		return nil
	}
	// changed reports whether a file is to apply; every file is without a commit to start from.
	changed := func(string) bool { return true }
	if !from.IsZero() {
		paths, err := changedSince(repo, from, tree)
		if err != nil {
			s.log().Warn("settings: the commit last applied is gone; applying all of main", "teammate", tm.ID, "err", err)
		} else {
			for _, p := range prev.Pending {
				paths[p] = true
			}
			changed = func(p string) bool { return paths[p] }
		}
	}
	// A kept rule the file never had is a row the file doesn't know yet, not one it removed.
	var hist *rulesHistory
	owned := func(r store.Rule) bool {
		if hist == nil {
			var err error
			if hist, err = readRulesHistory(repo, tip, tm.EnvironmentID, tm.ID); err != nil {
				s.log().Warn("settings: reading network/rules.yaml's history; keeping the rules it doesn't list", "teammate", tm.ID, "err", err)
				hist = &rulesHistory{}
			}
		}
		return hist.owned(r)
	}
	failed, err := s.apply(ctx, tm, tree, changed, l, owned, patternWasListed(repo, prev, tm))
	a := store.SettingsApplied{Commit: tip.String(), Pending: failed}
	if err != nil {
		a.Problem = err.Error()
	}
	if serr := s.Store.SetSettingsApplied(ctx, tm.EnvironmentID, tm.ID, a); serr != nil {
		return errors.Join(err, serr)
	}
	return err
}

// restore puts the rows of paths back as main's files say them, after an edit whose commit
// didn't happen. A kept rule goes when the edit made it (not in had, the rule IDs before the
// edit) or when the file has had it: never a row the file doesn't know yet.
func (s *Service) restore(ctx context.Context, tm store.Teammate, repo *git.Repository, paths []string, had map[string]bool) error {
	tree, err := mainTree(repo)
	if err != nil {
		return err
	}
	var hist *rulesHistory
	owned := func(r store.Rule) bool {
		if had != nil && !had[r.ID] {
			return true
		}
		if hist == nil {
			ref, err := repo.Reference(plumbing.NewBranchReferenceName(studiorepo.Branch), true)
			if err == nil {
				hist, err = readRulesHistory(repo, ref.Hash(), tm.EnvironmentID, tm.ID)
			}
			if err != nil {
				s.log().Warn("settings: reading network/rules.yaml's history; keeping the rules it doesn't list", "teammate", tm.ID, "err", err)
				hist = &rulesHistory{}
			}
		}
		return hist.owned(r)
	}
	_, err = s.apply(ctx, tm, tree, func(p string) bool { return slices.Contains(paths, p) }, studiorepo.Landing{By: studiorepo.ByStudio}, owned,
		func(p store.BrowserPattern) bool { return !had[p.ID] })
	return err
}

// apply applies tree's files that changed says to tm's rows, and returns the files that
// didn't apply, with why.
//
// owned says whether a kept rule the file doesn't list is one the file has had, so it goes; one
// it never had stays (rulesHistory.owned). ownedPattern says the same of a browser rule.
func (s *Service) apply(ctx context.Context, tm store.Teammate, tree *object.Tree, changed func(string) bool, l studiorepo.Landing, owned func(store.Rule) bool, ownedPattern func(store.BrowserPattern) bool) ([]string, error) {
	ctx = studiorepo.WithLanding(ctx, l)
	read := func(p string) ([]byte, bool) {
		f, err := tree.File(p)
		if err != nil {
			return nil, false
		}
		c, err := f.Contents()
		return []byte(c), err == nil
	}
	var errs []error
	var failed []string
	teammateFiles := []string{studiorepo.SoulFile, studiorepo.SettingsFile, studiorepo.CheckInsFile}
	if slices.ContainsFunc(teammateFiles, changed) {
		if err := s.landTeammate(ctx, tm, read); err != nil {
			errs = append(errs, fmt.Errorf("teammate: %w", err))
			failed = append(failed, teammateFiles...)
		}
	}
	if changed(studiorepo.RulesFile) {
		if err := s.landRules(ctx, tm, read, owned); err != nil {
			errs = append(errs, fmt.Errorf("rules: %w", err))
			failed = append(failed, studiorepo.RulesFile)
		}
	}
	if changed(studiorepo.BrowserRulesFile) {
		if err := s.landBrowser(ctx, tm, read, ownedPattern); err != nil {
			errs = append(errs, fmt.Errorf("browser rules: %w", err))
			failed = append(failed, studiorepo.BrowserRulesFile)
		}
	}
	failedTasks, err := s.landTasks(ctx, tm, tree, read, changed, l)
	if err != nil {
		errs = append(errs, fmt.Errorf("tasks: %w", err))
		failed = append(failed, failedTasks...)
	}
	failedApps, err := s.landApps(ctx, tm, tree, read, changed, l)
	if err != nil {
		errs = append(errs, fmt.Errorf("apps: %w", err))
		failed = append(failed, failedApps...)
	}
	if s.Changed != nil {
		s.Changed(tm.EnvironmentID)
	}
	slices.Sort(failed)
	return slices.Compact(failed), errors.Join(errs...)
}

// changedSince are the paths whose files differ between from's tree and tree.
func changedSince(repo *git.Repository, from plumbing.Hash, tree *object.Tree) (map[string]bool, error) {
	c, err := repo.CommitObject(from)
	if err != nil {
		return nil, err
	}
	old, err := c.Tree()
	if err != nil {
		return nil, err
	}
	changes, err := object.DiffTree(old, tree)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, ch := range changes {
		out[ch.From.Name], out[ch.To.Name] = true, true
	}
	return out, nil
}

// landTeammate applies soul.md, teammate.yaml and the check-ins' schedule.
func (s *Service) landTeammate(ctx context.Context, tm store.Teammate, read func(string) ([]byte, bool)) error {
	want := tm
	if b, ok := read(studiorepo.SoulFile); ok {
		want.Soul = string(b)
	}
	if b, ok := read(studiorepo.SettingsFile); ok {
		set, ds := studiorepo.ParseSettings(b)
		if studiorepo.Errors(ds) > 0 {
			return fmt.Errorf("teammate.yaml: %s", ds[0])
		}
		set.Apply(&want)
	}
	if !sameSettings(tm, want) {
		if _, err := s.Store.SetTeammateRepoSettings(ctx, want); err != nil {
			return err
		}
	}
	var beat *store.Heartbeat
	if b, ok := read(studiorepo.CheckInsFile); ok {
		sched, ds := studiorepo.ParseSchedule(studiorepo.CheckInsFile, b, true)
		h, ok := sched.Heartbeat()
		if studiorepo.Errors(ds) > 0 || !ok {
			return fmt.Errorf("tasks/check-ins/schedule doesn't read as check-ins")
		}
		beat = &h
	}
	if !sameBeat(tm.Heartbeat, beat) {
		if _, err := s.Store.SetHeartbeat(ctx, tm.EnvironmentID, tm.ID, beat); err != nil {
			return err
		}
	}
	return nil
}

func sameSettings(a, b store.Teammate) bool {
	return a.Soul == b.Soul && studiorepo.SettingsOf(a).Equal(studiorepo.SettingsOf(b))
}

func sameBeat(a, b *store.Heartbeat) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// landRules makes the teammate's kept rules what network/rules.yaml lists: rules that stay
// keep their ID and counts, a changed note is updated, the rest are added, and removed when
// owned says the file has had them (a row the file never had stays, for adoptKept).
func (s *Service) landRules(ctx context.Context, tm store.Teammate, read func(string) ([]byte, bool), owned func(store.Rule) bool) error {
	b, ok := read(studiorepo.RulesFile)
	if !ok {
		b = studiorepo.FormatRules(nil)
	}
	listed, ds := studiorepo.ParseRules(b)
	if studiorepo.Errors(ds) > 0 {
		return fmt.Errorf("network/rules.yaml: %s", ds[0])
	}
	all, err := s.Store.Rules(ctx, tm.EnvironmentID)
	if err != nil {
		return err
	}
	var have []store.Rule
	for _, r := range all {
		if studiorepo.Kept(r, tm.ID) {
			have = append(have, r)
		}
	}
	var writes []store.Write
	used := make([]bool, len(have))
	for _, x := range listed {
		want, err := x.StoreRule(tm.EnvironmentID, tm.ID)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(have, func(r store.Rule) bool { return studiorepo.SameRule(r, want) })
		for i >= 0 && used[i] {
			next := slices.IndexFunc(have[i+1:], func(r store.Rule) bool { return studiorepo.SameRule(r, want) })
			if next < 0 {
				i = -1
				break
			}
			i += next + 1
		}
		if i >= 0 {
			used[i] = true
			if have[i].Note != want.Note {
				r := have[i]
				r.Note = want.Note
				writes = append(writes, func(ctx context.Context, tx store.Tx) error { return store.UpdateRuleTx(ctx, tx, r) })
			}
			continue
		}
		r := store.NewRule(want)
		writes = append(writes, func(ctx context.Context, tx store.Tx) error { return store.InsertRuleTx(ctx, tx, r) })
	}
	for i, r := range have {
		if !used[i] {
			if !owned(r) {
				s.log().Warn("settings: a kept rule network/rules.yaml never had stays", "teammate", tm.ID, "rule", r.ID, "host", r.Host)
				continue
			}
			id := r.ID
			writes = append(writes, func(ctx context.Context, tx store.Tx) error { return store.DeleteRuleTx(ctx, tx, tm.EnvironmentID, id) })
		}
	}
	if len(writes) == 0 {
		return nil
	}
	if err := s.Store.Commit(ctx, func(ctx context.Context, tx store.Tx) error {
		for _, w := range writes {
			if err := w(ctx, tx); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if s.Settle != nil {
		return s.Settle(ctx, tm.EnvironmentID)
	}
	return nil
}

// landTasks applies tasks/<name>/task.md and schedule: a new folder is a new task, a changed
// file changes its task, as the task dialog would.
func (s *Service) landTasks(ctx context.Context, tm store.Teammate, tree *object.Tree, read func(string) ([]byte, bool), changed func(string) bool, l studiorepo.Landing) ([]string, error) {
	list, err := s.Store.TeammateTasks(ctx, tm.EnvironmentID, tm.ID)
	if err != nil {
		return nil, err
	}
	byName := map[string]store.Task{}
	for _, t := range list {
		if t.RepoName != "" {
			byName[t.RepoName] = t
		}
	}
	var names []string
	if dir, err := tree.Tree("tasks"); err == nil {
		for _, e := range dir.Entries {
			if !e.Mode.IsFile() && e.Name != studiorepo.CheckInsName {
				names = append(names, e.Name)
			}
		}
	}
	by := store.TaskByTeammate
	if l.By == studiorepo.ByUser || l.By == studiorepo.ByStudio {
		by = store.TaskByUser
	}
	var errs []error
	var failed []string
	fail := func(name string, err error) {
		errs = append(errs, err)
		failed = append(failed, path.Join("tasks", name, "task.md"), path.Join("tasks", name, "schedule"))
	}
	for _, name := range names {
		mdPath, schedPath := path.Join("tasks", name, "task.md"), path.Join("tasks", name, "schedule")
		if _, known := byName[name]; known && !changed(mdPath) && !changed(schedPath) {
			continue
		}
		b, ok := read(mdPath)
		if !ok {
			continue // notes of a task whose file never was
		}
		doc, ds := studiorepo.ParseTask("task.md", b)
		if studiorepo.Errors(ds) > 0 {
			fail(name, fmt.Errorf("%s: %s", mdPath, ds[0]))
			continue
		}
		var sched *store.TaskSchedule
		if sb, ok := read(schedPath); ok {
			parsed, ds := studiorepo.ParseSchedule("schedule", sb, false)
			if studiorepo.Errors(ds) > 0 {
				fail(name, fmt.Errorf("%s: %s", schedPath, ds[0]))
				continue
			}
			ts := parsed.TaskSchedule(doc.Model)
			sched = &ts
		}
		// A merged proposal pins the task to its computer only when it proposed the schedule.
		pin := l.Approval != "" && slices.Contains(l.Proposed, schedPath)
		if err := s.landTask(ctx, tm, name, byName[name], doc, sched, by, l, pin); err != nil {
			fail(name, fmt.Errorf("tasks/%s: %w", name, err))
		}
	}
	return failed, errors.Join(errs...)
}

func (s *Service) landTask(ctx context.Context, tm store.Teammate, name string, t store.Task, doc studiorepo.Task, sched *store.TaskSchedule, by string, l studiorepo.Landing, proposal bool) error {
	status := doc.Status
	if status == "" {
		status = store.TaskOpen
	}
	in := tasks.TaskInput{Title: doc.Title, Details: strings.TrimRight(doc.Brief, "\n"), Due: doc.Due, Status: status, Schedule: sched}
	if proposal {
		in.SandboxID = l.SandboxID // a proposal's runs go to the computer it came from
	}
	if t.ID == "" {
		created, err := s.Tasks.Create(ctx, tm.EnvironmentID, tm.ID, by, tasks.TaskInput{Title: in.Title, Details: in.Details, Due: in.Due})
		if err != nil {
			return err
		}
		if err := s.Store.SetTaskRepoName(ctx, tm.EnvironmentID, created.ID, name); err != nil {
			return err
		}
		t = created
	} else if !proposal {
		in.SandboxID = t.SandboxID
	}
	if status == store.TaskDone && t.Status != store.TaskDone && t.Schedule.Repeats() && sched != nil {
		// Done on a task that repeats ends its current run, as task_update_status does: the
		// task waits for its next run.
		if _, err := s.Store.FinishTaskRun(ctx, tm.EnvironmentID, t.ID); err != nil {
			return err
		}
		in.Status = t.Status
	}
	if t.Title == in.Title && strings.TrimRight(t.Details, "\n") == in.Details && t.Due == in.Due && t.Status == in.Status && sameSchedule(t.Schedule, sched) &&
		(!proposal || t.SandboxID == in.SandboxID) {
		return nil
	}
	if sched == nil && t.Schedule != nil {
		in.RemoveSchedule = true
	}
	updated, err := s.Tasks.Update(ctx, tm.EnvironmentID, tm.ID, t.ID, in)
	if err != nil {
		return err
	}
	if proposal && sched != nil && updated.ScheduleBy != store.TaskByTeammate {
		// The user approved the teammate's schedule: it stays the teammate's, pinned to its
		// computer, as an allowed task.schedule card leaves it.
		updated.ScheduleBy = store.TaskByTeammate
		_, err = s.Store.UpdateTask(ctx, updated)
	}
	return err
}

// sameSchedule reports whether two schedules are the same as a file says them.
func sameSchedule(a, b *store.TaskSchedule) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	x, errA := studiorepo.ScheduleOfTask(*a)
	y, errB := studiorepo.ScheduleOfTask(*b)
	return errA == nil && errB == nil && string(studiorepo.FormatSchedule(x, false)) == string(studiorepo.FormatSchedule(y, false)) && a.Model == b.Model
}
