package configrepo

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/tasks"
	"github.com/lukaskoebe/sandbox-studio/internal/teammates"
)

// A teammate with a Studio repository notes into tasks/<name>/notes/<yyyy-mm-dd>.md there,
// committed as itself; the task's details, its brief, stay as they are, and the next run reads
// the latest file.
func TestTaskNotesAreFiles(t *testing.T) {
	f := newFixture(t)
	day := time.Date(2026, 12, 14, 9, 30, 0, 0, time.Local)
	f.svc.Now = func() time.Time { return day }
	f.svc.Tasks.Now = f.svc.Now
	f.svc.Tasks.NoteFiles = f.svc
	task, err := f.svc.Tasks.Create(f.ctx, f.env, f.tm.ID, store.TaskByUser, tasks.TaskInput{Title: "Nightly report", Details: "The brief."})
	if err != nil {
		t.Fatal(err)
	}
	// Before any note there is nothing to point at.
	if recent, err := f.svc.Tasks.RecentNotes(f.ctx, task); err != nil || recent.Text != "" || recent.File != "" {
		t.Fatalf("no notes yet: %+v (%v)", recent, err)
	}
	noted, err := f.svc.Tasks.AddNote(f.ctx, f.env, f.tm.ID, task.ID, "Found the cause.")
	if err != nil || noted.File != "~/studio/tasks/nightly-report/notes/2026-12-14.md" {
		t.Fatalf("first note: %+v (%v)", noted, err)
	}
	day = day.Add(time.Hour)
	if _, err := f.svc.Tasks.AddNote(f.ctx, f.env, f.tm.ID, task.ID, "Fixed it."); err != nil {
		t.Fatal(err)
	}
	got, tip := f.main("tasks/nightly-report/notes/2026-12-14.md")
	want := "# Nightly report: notes of 2026-12-14\n\n## 09:30\n\nFound the cause.\n\n## 10:30\n\nFixed it.\n"
	if got != want || tip.Author.Email != "iris@example.com" || strings.TrimSpace(tip.Message) != "Note on Nightly report" {
		t.Fatalf("file %q by %s, %q", got, tip.Author.Email, tip.Message)
	}
	after, _ := f.st.Task(f.ctx, f.env, task.ID)
	if after.Details != "The brief." || len(after.Notes) != 0 || after.RepoName != "nightly-report" {
		t.Fatalf("task: %+v", after)
	}
	recent, err := f.svc.Tasks.RecentNotes(f.ctx, after)
	if err != nil || recent.File != "~/studio/tasks/nightly-report/notes/2026-12-14.md" || !strings.Contains(recent.Text, "Fixed it.") || recent.More {
		t.Fatalf("recent: %+v (%v)", recent, err)
	}
	// A day's file has a limit; the error says what to do instead.
	big := strings.Repeat("x", teammates.MaxTaskNoteSize-10)
	var last error
	for range MaxNotesFile / len(big) {
		if _, last = f.svc.Tasks.AddNote(f.ctx, f.env, f.tm.ID, task.ID, big); last != nil {
			break
		}
	}
	if !errors.Is(last, teammates.ErrInvalid) || !strings.Contains(last.Error(), "one-time/2026-12-14/") {
		t.Fatalf("a full day's file: %v", last)
	}
}

// Without the repository, the notes stay Studio's.
func TestTaskNotesWithoutRepository(t *testing.T) {
	f := newFixture(t)
	f.svc.Tasks.NoteFiles = f.svc
	if _, err := f.st.SetTeammateStudioRepo(f.ctx, f.env, f.tm.ID, false); err != nil {
		t.Fatal(err)
	}
	task, _ := f.svc.Tasks.Create(f.ctx, f.env, f.tm.ID, store.TaskByUser, tasks.TaskInput{Title: "Watch"})
	noted, err := f.svc.Tasks.AddNote(f.ctx, f.env, f.tm.ID, task.ID, "Quiet day.")
	if err != nil || noted.File != "" {
		t.Fatalf("noted: %+v (%v)", noted, err)
	}
	if after, _ := f.st.Task(f.ctx, f.env, task.ID); len(after.Notes) != 1 || after.RepoName != "" {
		t.Fatalf("task: %+v", after)
	}
}

// Once the settings live in the repository, the task's folder is the one its task.md is in.
func TestTaskNotesBesideSettings(t *testing.T) {
	f := newFixture(t)
	f.svc.Tasks.NoteFiles = f.svc
	task, _ := f.svc.Tasks.Create(f.ctx, f.env, f.tm.ID, store.TaskByUser, tasks.TaskInput{Title: "Triage"})
	if _, err := f.svc.Move(f.ctx, f.tm); err != nil {
		t.Fatal(err)
	}
	noted, err := f.svc.Tasks.AddNote(f.ctx, f.env, f.tm.ID, task.ID, "Three new issues.")
	if err != nil || !strings.HasPrefix(noted.File, "~/studio/tasks/triage/notes/") {
		t.Fatalf("noted: %+v (%v)", noted, err)
	}
	if md, _ := f.main("tasks/triage/task.md"); md == "" {
		t.Fatal("no task.md beside the notes")
	}
}

// A new task never takes a folder main already has, such as one of notes whose task is gone:
// those notes stay where they are, not the new task's.
func TestTaskNotesNeverJoinAnOldFolder(t *testing.T) {
	for _, inRepo := range []bool{false, true} {
		f := newFixture(t)
		f.svc.Tasks.NoteFiles = f.svc
		if inRepo {
			f.move()
		}
		f.edit(map[string]string{"tasks/triage/notes/2026-12-01.md": "# Triage: notes of 2026-12-01\n\nAn old task's note.\n"})
		task, err := f.svc.Tasks.Create(f.ctx, f.env, f.tm.ID, store.TaskByUser, tasks.TaskInput{Title: "Triage"})
		if err != nil {
			t.Fatal(err)
		}
		noted, err := f.svc.Tasks.AddNote(f.ctx, f.env, f.tm.ID, task.ID, "New.")
		if err != nil || !strings.HasPrefix(noted.File, "~/studio/tasks/triage-2/notes/") {
			t.Fatalf("in the repository %v: noted %+v (%v)", inRepo, noted, err)
		}
		task, _ = f.st.Task(f.ctx, f.env, task.ID)
		if recent, _ := f.svc.Tasks.RecentNotes(f.ctx, task); strings.Contains(recent.Text, "old task") {
			t.Fatalf("in the repository %v: the new task reads the old notes: %+v", inRepo, recent)
		}
	}
}
