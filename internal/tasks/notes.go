package tasks

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/teammates"
)

// A task's notes are what its teammate did or found, for the next run (task_add_note); its
// details are the brief, the user's or the teammate's own, and notes no longer go there. A
// teammate with a Studio repository keeps them as files in it, one per day,
// tasks/<name>/notes/<yyyy-mm-dd>.md (studiorepo.Layout), which Studio commits as the teammate;
// the others' Studio keeps in the task, the newest 8 KiB of them (store.AddTaskNote): a run
// needs the latest, and a note that can't be written because old ones filled the space would
// stop the runs from noting anything at all. A run's prompt carries the brief and the latest
// notes (RecentNotes), and says where the rest are.

// ErrNoNoteFiles is NoteFiles' answer for a teammate whose repository can't take notes now:
// Studio keeps the note itself.
var ErrNoNoteFiles = errors.New("the teammate's Studio repository can't take notes")

// NoteFiles keeps task notes as files in teammates' Studio repositories.
type NoteFiles interface {
	// AddTaskNote appends note, written at at, to the task's notes file of that day, giving the
	// task its folder first, and commits it as the teammate. It returns the file's path in the
	// repository. ErrNoNoteFiles: the repository can't take it.
	AddTaskNote(ctx context.Context, tm store.Teammate, t store.Task, note string, at time.Time) (string, error)
	// LatestTaskNotes is the task's latest notes file, its path in the repository and what it
	// says, and how many notes files the task has; "" when it has none.
	LatestTaskNotes(ctx context.Context, tm store.Teammate, t store.Task) (path string, content []byte, files int, err error)
}

// recentNotesBytes bounds the latest notes a run's prompt carries, and recentNotes how many of
// Studio's.
const (
	recentNotesBytes = 2 << 10
	recentNotes      = 3
)

// Noted is task_add_note's answer.
type Noted struct {
	TaskID string `json:"taskId"`
	// File is the notes file the note went into, in the teammate's clone; empty when Studio
	// keeps it.
	File    string `json:"file,omitempty"`
	Message string `json:"message"`
}

// AddNote adds a note to a task of a teammate: to its notes file in the teammate's Studio
// repository, or to the notes Studio keeps of it. The task's details stay as they are.
func (s *Service) AddNote(ctx context.Context, envID, teammateID, id, note string) (Noted, error) {
	note = strings.TrimSpace(note)
	if note == "" {
		return Noted{}, fmt.Errorf("%w: the note is empty", teammates.ErrInvalid)
	}
	t, err := s.task(ctx, envID, teammateID, id)
	if err != nil {
		return Noted{}, err
	}
	tm, err := s.Store.Teammate(ctx, envID, teammateID)
	if err != nil {
		return Noted{}, err
	}
	files := tm.StudioRepo && s.NoteFiles != nil
	if err := checkNote(note, files, s.now()); err != nil {
		return Noted{}, err
	}
	if files {
		p, err := s.NoteFiles.AddTaskNote(ctx, tm, t, note, s.now())
		switch {
		case err == nil:
			s.changed(envID)
			return Noted{TaskID: t.ID, File: "~/" + agentproto.StudioDir + "/" + p,
				Message: "Noted in ~/" + agentproto.StudioDir + "/" + p + ", on main of your Studio repository: `git pull` in ~/studio brings it."}, nil
		case !errors.Is(err, ErrNoNoteFiles):
			return Noted{}, err
		}
		s.log().Warn("task notes: the Studio repository can't take the note; Studio keeps it", "teammate", tm.ID, "task", t.ID)
	}
	_, dropped, err := s.Store.AddTaskNote(ctx, envID, teammateID, t.ID, store.TaskNote{At: s.now(), Text: note}, teammates.MaxTaskNotesSize)
	if err != nil {
		return Noted{}, err
	}
	s.changed(envID)
	msg := fmt.Sprintf("Noted. Studio keeps the newest %d KiB of your notes on this task; the next run gets the latest.", teammates.MaxTaskNotesSize>>10)
	if dropped > 0 {
		msg += fmt.Sprintf(" The %s went to make room.", plural(dropped, "oldest note", "%d oldest notes"))
	}
	return Noted{TaskID: t.ID, Message: msg}, nil
}

// checkNote validates a note, and says what to do with one too large.
func checkNote(note string, files bool, now time.Time) error {
	if len(note) > teammates.MaxTaskNoteSize {
		where := "a file in /workspace or wherever the work is"
		if files {
			where = "a file of its own in ~/studio, such as one-time/" + now.Format(time.DateOnly) + "/<name>.md, pushed"
		}
		return fmt.Errorf("%w: the note is %d KiB, and a note holds at most %d KiB: note a summary, and put the full text in %s, whose path you note",
			teammates.ErrInvalid, (len(note)+1023)>>10, teammates.MaxTaskNoteSize>>10, where)
	}
	if !utf8.ValidString(note) || strings.IndexByte(note, 0) >= 0 {
		return fmt.Errorf("%w: the note is not valid UTF-8 text", teammates.ErrInvalid)
	}
	return nil
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return fmt.Sprintf(many, n)
}

// RecentNotes are the latest notes on a task, for a run's prompt.
type RecentNotes struct {
	// File is the latest notes file, in the teammate's clone; empty for notes Studio keeps.
	File string
	// Text is the latest notes, at most recentNotesBytes of them; empty for none.
	Text string
	// More says there are notes Text leaves out.
	More bool
}

// RecentNotes reads the latest notes on t: from its notes files when its teammate has them,
// else from the notes Studio keeps.
func (s *Service) RecentNotes(ctx context.Context, t store.Task) (RecentNotes, error) {
	if s.NoteFiles != nil && t.RepoName != "" {
		tm, err := s.Store.Teammate(ctx, t.EnvironmentID, t.TeammateID)
		if err != nil {
			return RecentNotes{}, err
		}
		if tm.StudioRepo {
			p, content, n, err := s.NoteFiles.LatestTaskNotes(ctx, tm, t)
			if err != nil && !errors.Is(err, ErrNoNoteFiles) {
				return RecentNotes{}, err
			}
			if p != "" {
				text, cut := tail(string(content), recentNotesBytes)
				return RecentNotes{File: "~/" + agentproto.StudioDir + "/" + p, Text: text, More: cut || n > 1}, nil
			}
		}
	}
	// The newest whole notes that fit, at most recentNotes; the newest alone, clipped, when
	// none does.
	var parts []string
	size := 0
	for i := len(t.Notes) - 1; i >= 0 && len(parts) < recentNotes; i-- {
		n := t.Notes[i]
		line := "- " + n.At.Local().Format("2006-01-02 15:04") + ": " + n.Text
		if size+len(line) > recentNotesBytes {
			if len(parts) == 0 {
				parts = append(parts, agentproto.ClipText(line, recentNotesBytes, ""))
			}
			break
		}
		parts = append(parts, line)
		size += len(line) + 1
	}
	slices.Reverse(parts)
	return RecentNotes{Text: strings.Join(parts, "\n"), More: len(parts) < len(t.Notes) || size == 0 && len(parts) > 0}, nil
}

// tail is the end of text, at most n bytes of it, from the start of a line where there is one,
// and whether it left something out.
func tail(text string, n int) (string, bool) {
	text = strings.TrimSpace(text)
	if len(text) <= n {
		return text, false
	}
	cut := len(text) - n
	if i := strings.IndexByte(text[cut:], '\n'); i >= 0 && i < n/2 {
		cut += i + 1
	} else {
		for cut < len(text) && text[cut]&0xc0 == 0x80 {
			cut++
		}
	}
	return "…\n" + text[cut:], true
}

// Section is the notes as a run's prompt carries them, under the task: what they say, and
// where the rest are. Empty without notes.
func (r RecentNotes) Section(taskID string) string {
	if r.Text == "" {
		return ""
	}
	var head string
	switch {
	case r.File != "" && r.More:
		head = "Your latest notes on it, the end of " + r.File + " (that folder has them all):"
	case r.File != "":
		head = "Your notes on it, " + r.File + ":"
	case r.More:
		head = "Your latest notes on it (tasks_list with task_id " + taskID + " has them all):"
	default:
		head = "Your notes on it:"
	}
	return head + "\n" + r.Text + "\n"
}
