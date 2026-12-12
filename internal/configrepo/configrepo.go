// Package configrepo keeps a teammate's settings in its Studio repository
// (docs/design/studio-repository.md#settings-as-files): soul.md, teammate.yaml,
// tasks/<name>/task.md and schedule, tasks/check-ins/schedule and network/rules.yaml. For a
// teammate whose settings live there, the files on main are the truth and the database rows
// what Studio applies when they land (Land): the scheduler, the network engine and the UI read
// the rows as before. An edit in Studio writes the rows and then commits them into the files as
// whoever made it (Touched), as memory's write-through does; a commit the checks refuse puts the
// rows back as the files say. The module interface's on-land for the soul, settings, tasks and
// network modules is here: it needs the database, which internal/studiorepo doesn't know.
package configrepo

import (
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
}

// Service keeps teammates' settings in their repositories.
type Service struct {
	Store *store.Store
	Repos Repos
	// Tasks applies a task's file as the task dialog would, with its checks and next runs.
	Tasks *tasks.Service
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
func (s *Service) Export(ctx context.Context, tm store.Teammate) (map[string][]byte, error) {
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
	list, err := s.Store.TeammateTasks(ctx, tm.EnvironmentID, tm.ID)
	if err != nil {
		return nil, err
	}
	// Oldest first, so that the older of two tasks with one title keeps the plain name.
	sort.SliceStable(list, func(i, j int) bool { return list[i].CreatedAt.Before(list[j].CreatedAt) })
	taken := map[string]bool{studiorepo.CheckInsName: true}
	for _, t := range list {
		if t.RepoName != "" {
			taken[t.RepoName] = true
		}
	}
	for _, t := range list {
		if t.RepoName == "" {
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
	return files, nil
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

func freeName(base string, taken map[string]bool) string {
	name := base
	for i := 2; taken[name]; i++ {
		name = fmt.Sprintf("%s-%d", base, i)
	}
	return name
}

// --- write-through ----------------------------------------------------------------------------

// Touched commits a teammate's settings into its repository after Studio wrote their rows: an
// edit in Studio (as the user), a task tool's call (as the teammate). Only the files that
// changed are committed, through the push's checks; a refusal puts the rows back as main's
// files say and returns the checker's findings. A teammate whose settings live in the database
// is left alone, and so is a write Studio makes while applying a landed change.
func (s *Service) Touched(ctx context.Context, envID, teammateID string) error {
	if _, landing := studiorepo.LandingOf(ctx); landing {
		return nil
	}
	tm, err := s.Store.Teammate(ctx, envID, teammateID)
	if err != nil || !InRepository(tm) {
		return nil
	}
	by := memrepo.CommitterOf(ctx, memrepo.ByStudio)
	if by == memrepo.ByMemory {
		by = memrepo.ByStudio
	}
	return s.Repos.WriteStudioRepo(tm, func(repo *git.Repository, commit studiorepo.CommitFunc) error {
		files, err := s.Export(ctx, tm)
		if err != nil {
			return err
		}
		changed, err := changedPaths(repo, files)
		if err != nil || len(changed) == 0 {
			return err
		}
		if by == memrepo.ByTeammate {
			// The teammate's own commit holds only what it may change on main. A gated file
			// whose rows differ from it is not its to change: those rows go back to what main
			// says, which nothing it asked for depends on.
			var free []string
			gated := false
			for _, p := range changed {
				if t, ok := studiorepo.TypeOf(p); ok && t.Class == studiorepo.Gated {
					delete(files, p)
					gated = true
					continue
				}
				free = append(free, p)
			}
			if gated {
				s.log().Warn("settings: a teammate's write changed a gated file's rows; putting them back", "teammate", tm.ID)
				if err := s.land(ctx, tm, repo, studiorepo.Landing{By: studiorepo.ByStudio}); err != nil {
					return err
				}
			}
			if len(free) == 0 {
				return nil
			}
			changed = free
		}
		sig := s.Sign(ctx, tm, by)
		sig.When = s.now()
		_, err = commit(studiorepo.CommitRequest{Files: files, Author: sig, Message: touchMessage(by, changed),
			Settings: true, Gated: by == memrepo.ByUser || by == memrepo.ByStudio})
		var refused *studiorepo.Refused
		if errors.As(err, &refused) {
			// The files are the truth: the rows go back to what they say.
			if lerr := s.land(ctx, tm, repo, studiorepo.Landing{By: studiorepo.ByStudio}); lerr != nil {
				s.log().Warn("settings: putting the rows back after a refused commit", "teammate", tm.ID, "err", lerr)
			}
			return fmt.Errorf("%w: %s", ErrRefused, refusedText(refused))
		}
		return err
	})
}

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
		files, err := s.Export(ctx, tm)
		if err != nil {
			return err
		}
		sig := studiorepo.Studio
		sig.When = s.now()
		msg := "Move " + tm.Name + "'s settings into the repository\n\n" +
			"Studio runs what these files say from now on: soul.md, teammate.yaml, tasks/ and network/rules.yaml."
		if _, err := commit(studiorepo.CommitRequest{Files: files, Author: sig, Message: msg, Settings: true, Gated: true}); err != nil {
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

// land applies main's files to tm's rows.
func (s *Service) land(ctx context.Context, tm store.Teammate, repo *git.Repository, l studiorepo.Landing) error {
	ctx = studiorepo.WithLanding(ctx, l)
	tree, err := mainTree(repo)
	if err != nil {
		return err
	}
	read := func(p string) ([]byte, bool) {
		f, err := tree.File(p)
		if err != nil {
			return nil, false
		}
		c, err := f.Contents()
		return []byte(c), err == nil
	}
	// changed reports whether a file changed since l.From; every file did without it.
	changed := func(string) bool { return true }
	if !l.From.IsZero() {
		paths, err := changedSince(repo, l.From, tree)
		if err != nil {
			return err
		}
		changed = func(p string) bool { return paths[p] }
	}
	var errs []error
	if changed(studiorepo.SoulFile) || changed(studiorepo.SettingsFile) || changed(studiorepo.CheckInsFile) {
		if err := s.landTeammate(ctx, tm, read); err != nil {
			errs = append(errs, fmt.Errorf("teammate: %w", err))
		}
	}
	if changed(studiorepo.RulesFile) {
		if err := s.landRules(ctx, tm, read); err != nil {
			errs = append(errs, fmt.Errorf("rules: %w", err))
		}
	}
	if err := s.landTasks(ctx, tm, tree, read, changed, l); err != nil {
		errs = append(errs, fmt.Errorf("tasks: %w", err))
	}
	if s.Changed != nil {
		s.Changed(tm.EnvironmentID)
	}
	return errors.Join(errs...)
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
// keep their ID and counts, a changed note is updated, the rest are added or removed.
func (s *Service) landRules(ctx context.Context, tm store.Teammate, read func(string) ([]byte, bool)) error {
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
func (s *Service) landTasks(ctx context.Context, tm store.Teammate, tree *object.Tree, read func(string) ([]byte, bool), changed func(string) bool, l studiorepo.Landing) error {
	list, err := s.Store.TeammateTasks(ctx, tm.EnvironmentID, tm.ID)
	if err != nil {
		return err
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
	for _, name := range names {
		if _, known := byName[name]; known && !changed(path.Join("tasks", name, "task.md")) && !changed(path.Join("tasks", name, "schedule")) {
			continue
		}
		b, ok := read(path.Join("tasks", name, "task.md"))
		if !ok {
			continue // notes of a task whose file never was
		}
		doc, ds := studiorepo.ParseTask("task.md", b)
		if studiorepo.Errors(ds) > 0 {
			errs = append(errs, fmt.Errorf("tasks/%s/task.md: %s", name, ds[0]))
			continue
		}
		var sched *store.TaskSchedule
		if sb, ok := read(path.Join("tasks", name, "schedule")); ok {
			parsed, ds := studiorepo.ParseSchedule("schedule", sb, false)
			if studiorepo.Errors(ds) > 0 {
				errs = append(errs, fmt.Errorf("tasks/%s/schedule: %s", name, ds[0]))
				continue
			}
			ts := parsed.TaskSchedule(doc.Model)
			sched = &ts
		}
		if err := s.landTask(ctx, tm, name, byName[name], doc, sched, by, l); err != nil {
			errs = append(errs, fmt.Errorf("tasks/%s: %w", name, err))
		}
	}
	return errors.Join(errs...)
}

func (s *Service) landTask(ctx context.Context, tm store.Teammate, name string, t store.Task, doc studiorepo.Task, sched *store.TaskSchedule, by string, l studiorepo.Landing) error {
	status := doc.Status
	if status == "" {
		status = store.TaskOpen
	}
	in := tasks.TaskInput{Title: doc.Title, Details: strings.TrimRight(doc.Brief, "\n"), Due: doc.Due, Status: status, Schedule: sched}
	proposal := l.Approval != ""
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
