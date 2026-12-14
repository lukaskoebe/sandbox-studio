package configrepo

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/lukaskoebe/sandbox-studio/internal/gitreview"
	"github.com/lukaskoebe/sandbox-studio/internal/memrepo"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
	"github.com/lukaskoebe/sandbox-studio/internal/tasks"
	"github.com/lukaskoebe/sandbox-studio/internal/teammates"
)

// A task's notes, for a teammate with a Studio repository, are its files
// tasks/<name>/notes/<yyyy-mm-dd>.md (internal/tasks): task_add_note appends to the day's, and
// Studio commits it as the teammate, under the repository's lock, as it commits the
// teammate's other tool writes. A push of the same file in between is refused, as any push
// that changes a file main changed since: the agent pulls and pushes again.

// MaxNotesFile bounds a day's notes file that task_add_note appends to: a day of notes, not a
// log of everything.
const MaxNotesFile = 64 << 10

// AddTaskNote appends note, written at at, to the task's notes file of that day, giving the task
// its folder first: tasks.NoteFiles.
func (s *Service) AddTaskNote(ctx context.Context, tm store.Teammate, t store.Task, note string, at time.Time) (string, error) {
	if s.Repos == nil || !tm.StudioRepo {
		return "", tasks.ErrNoNoteFiles
	}
	var file string
	err := s.Repos.WriteStudioRepo(tm, func(repo *git.Repository, commit studiorepo.CommitFunc) error {
		name, err := s.taskFolder(ctx, repo, tm, t)
		if err != nil {
			return err
		}
		at = at.In(time.Local)
		file = path.Join("tasks", name, "notes", at.Format(time.DateOnly)+".md")
		tree, err := mainTree(repo)
		if err != nil {
			return err
		}
		old := ""
		if f, err := tree.File(file); err == nil {
			if old, err = f.Contents(); err != nil {
				return err
			}
		}
		entry := "## " + at.Format("15:04") + "\n\n" + note + "\n"
		next := "# " + oneLine(t.Title) + ": notes of " + at.Format(time.DateOnly) + "\n\n" + entry
		if old != "" {
			next = strings.TrimRight(old, "\n") + "\n\n" + entry
		}
		if len(next) > MaxNotesFile {
			return fmt.Errorf("%w: today's notes file, ~/studio/%s, would pass its %d KiB: put a longer result in a file of its own in ~/studio, "+
				"such as one-time/%s/<name>.md, pushed, and note its path in a line", teammates.ErrInvalid, file, MaxNotesFile>>10, at.Format(time.DateOnly))
		}
		sig := s.Sign(ctx, tm, memrepo.ByTeammate)
		sig.When = s.now()
		_, err = commit(studiorepo.CommitRequest{Files: map[string][]byte{file: []byte(next)}, Author: sig,
			Message: "Note on " + oneLine(t.Title)})
		var refused *studiorepo.Refused
		if errors.As(err, &refused) {
			return fmt.Errorf("%w: Studio's checks refused the note in %s: %s. Change the note, such as a relative link that doesn't resolve, and note it again",
				teammates.ErrInvalid, file, refusedText(refused))
		}
		return err
	})
	if errors.Is(err, gitreview.ErrNoStudioRepo) {
		return "", tasks.ErrNoNoteFiles
	}
	return file, err
}

// taskFolder is t's folder in tm's repository, tasks/<name>/: the one it has, or a new one named
// after its title, as Export names a task's folder, which no folder on main has yet. The caller
// holds the repository's lock.
func (s *Service) taskFolder(ctx context.Context, repo *git.Repository, tm store.Teammate, t store.Task) (string, error) {
	cur, err := s.Store.Task(ctx, t.EnvironmentID, t.ID)
	if err != nil {
		return "", err
	}
	if cur.RepoName != "" {
		return cur.RepoName, nil
	}
	list, err := s.Store.TeammateTasks(ctx, tm.EnvironmentID, tm.ID)
	if err != nil {
		return "", err
	}
	taken, err := takenNames(repo, list)
	if err != nil {
		return "", err
	}
	name := freeName(slug(cur.Title), taken)
	if err := s.Store.SetTaskRepoName(ctx, cur.EnvironmentID, cur.ID, name); err != nil {
		return "", err
	}
	return name, nil
}

// LatestTaskNotes is the task's latest notes file on main, what it says, and how many the task
// has: tasks.NoteFiles. A repository turned off still has them.
func (s *Service) LatestTaskNotes(ctx context.Context, tm store.Teammate, t store.Task) (string, []byte, int, error) {
	if s.Repos == nil || t.RepoName == "" {
		return "", nil, 0, nil
	}
	var file string
	var content []byte
	n := 0
	err := s.Repos.ReadStudioRepo(tm, func(repo *git.Repository) error {
		tree, err := mainTree(repo)
		if err != nil {
			return err
		}
		dir, err := tree.Tree(path.Join("tasks", t.RepoName, "notes"))
		if errors.Is(err, object.ErrDirectoryNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		latest := ""
		for _, e := range dir.Entries {
			if !e.Mode.IsFile() || !studiorepo.Match("<date>.md", e.Name) {
				continue
			}
			n++
			if e.Name > latest {
				latest = e.Name
			}
		}
		if latest == "" {
			return nil
		}
		f, err := dir.File(latest)
		if err != nil {
			return err
		}
		text, err := f.Contents()
		if err != nil {
			return err
		}
		file, content = path.Join("tasks", t.RepoName, "notes", latest), []byte(text)
		return nil
	})
	if errors.Is(err, gitreview.ErrNoStudioRepo) {
		return "", nil, 0, nil
	}
	return file, content, n, err
}

// oneLine is s on one line, for a heading or a commit's subject.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

var _ tasks.NoteFiles = (*Service)(nil)
