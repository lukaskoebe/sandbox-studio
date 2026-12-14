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
		case errors.Is(err, teammates.ErrInvalid) || ctx.Err() != nil:
			return Noted{}, err // the note's to change: the error says how
		}
		// The repository's own trouble isn't the agent's to solve: Studio keeps the note.
		s.log().Warn("task notes: the Studio repository can't take the note; Studio keeps it", "teammate", tm.ID, "task", t.ID, "err", err)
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
	// File is the latest notes file, in the teammate's clone; empty for none, or when the
	// teammate's repository is off, so that no clone has it.
	File string
	// Text is the latest notes, newest last, at most recentNotes of them in recentNotesBytes;
	// empty for none.
	Text string
	// More says there are notes Text leaves out.
	More bool
	// Kept says Studio keeps notes on the task (tasks_list shows them), beside any files.
	Kept bool
}

// note is one note on a task, from a notes file or the notes Studio keeps.
type note struct {
	at   time.Time
	text string
}

// RecentNotes reads the latest notes on t, newest first: of its latest notes file, which a
// repository turned off still has, and of the notes Studio keeps, which a teammate without a
// repository writes, and one with it when its repository couldn't take a note.
func (s *Service) RecentNotes(ctx context.Context, t store.Task) (RecentNotes, error) {
	var out RecentNotes
	var all []note
	files := 0
	if s.NoteFiles != nil && t.RepoName != "" {
		tm, err := s.Store.Teammate(ctx, t.EnvironmentID, t.TeammateID)
		if err != nil {
			return RecentNotes{}, err
		}
		p, content, n, err := s.NoteFiles.LatestTaskNotes(ctx, tm, t)
		switch {
		case err != nil && !errors.Is(err, ErrNoNoteFiles):
			s.log().Warn("task notes: reading the latest notes file", "task", t.ID, "err", err)
		case p != "":
			all, files = fileNotes(p, string(content)), n
			if tm.StudioRepo {
				out.File = "~/" + agentproto.StudioDir + "/" + p
			}
		}
	}
	for _, n := range t.Notes {
		all = append(all, note{at: n.At, text: n.Text})
	}
	out.Kept = len(t.Notes) > 0
	slices.SortStableFunc(all, func(a, b note) int { return a.at.Compare(b.at) })
	// The newest whole notes that fit, at most recentNotes; the newest alone, clipped, when
	// none does.
	var parts []string
	size := 0
	clipped := false
	for i := len(all) - 1; i >= 0 && len(parts) < recentNotes; i-- {
		line := "- " + all[i].at.Local().Format("2006-01-02 15:04") + ": " + all[i].text
		if size+len(line) > recentNotesBytes {
			if len(parts) == 0 {
				parts, clipped = append(parts, agentproto.ClipText(line, recentNotesBytes, "")), true
			}
			break
		}
		parts = append(parts, line)
		size += len(line) + 1
	}
	slices.Reverse(parts)
	out.Text = strings.Join(parts, "\n")
	out.More = len(parts) < len(all) || clipped || files > 1
	return out, nil
}

// fileNotes are the notes in a notes file at path, tasks/<name>/notes/<yyyy-mm-dd>.md: each
// "## HH:MM" heading starts one (AddTaskNote's), and text before the first, past the file's
// title, is one of the day's start; a file without headings, as a teammate may write, is one
// note.
func fileNotes(path, content string) []note {
	day, err := time.ParseInLocation(time.DateOnly, strings.TrimSuffix(path[strings.LastIndexByte(path, '/')+1:], ".md"), time.Local)
	if err != nil {
		day = time.Time{}
	}
	var out []note
	at, cur := day, []string{}
	flush := func() {
		if text := strings.TrimSpace(strings.Join(cur, "\n")); text != "" {
			out = append(out, note{at: at, text: text})
		}
		cur = cur[:0]
	}
	for i, line := range strings.Split(content, "\n") {
		if i == 0 && strings.HasPrefix(line, "# ") {
			continue // the file's title
		}
		if hm, ok := strings.CutPrefix(line, "## "); ok {
			if t, err := time.Parse("15:04", strings.TrimSpace(hm)); err == nil {
				flush()
				at = day.Add(time.Duration(t.Hour())*time.Hour + time.Duration(t.Minute())*time.Minute)
				continue
			}
		}
		cur = append(cur, line)
	}
	flush()
	return out
}

// Section is the notes as a run's prompt carries them, under the task: what they say, and
// where the rest are. Empty without notes.
func (r RecentNotes) Section(taskID string) string {
	if r.Text == "" {
		return ""
	}
	var where []string
	if r.File != "" {
		where = append(where, "the files in "+r.File[:strings.LastIndexByte(r.File, '/')+1])
	}
	if r.Kept {
		where = append(where, "tasks_list with task_id "+taskID)
	}
	head := "Your notes on it:"
	switch {
	case r.More && len(where) == 2:
		head = "Your latest notes on it (" + where[0] + " and " + where[1] + " have the rest):"
	case r.More && len(where) == 1:
		head = "Your latest notes on it (" + where[0] + " has the rest):"
	case r.More:
		head = "Your latest notes on it:"
	case r.File != "" && !r.Kept:
		head = "Your notes on it, from " + r.File + ":"
	}
	return head + "\n" + r.Text + "\n"
}
