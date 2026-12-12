package tasks

import (
	"context"
	"fmt"
	"path"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
)

// For a teammate whose settings live in its Studio repository, a task's schedule is the file
// tasks/<name>/schedule there (docs/design/studio-repository.md#settings-as-files): task_create
// and task_schedule then propose it as a branch propose/<name>, which the user approves by
// merging, in place of a task.schedule card. What they check before stays the same.

// inRepository reports whether the teammate of sb keeps its settings in its repository, with a
// proposer to make its proposals.
func (s *Service) inRepository(ctx context.Context, sb store.Sandbox) bool {
	if s.Proposer == nil {
		return false
	}
	tm, err := s.Store.Teammate(ctx, sb.EnvironmentID, sb.TeammateID)
	return err == nil && studiorepo.SettingsInRepository(tm)
}

// proposeFile proposes sched, none to take it away, as the task's schedule file.
func (s *Service) proposeFile(ctx context.Context, sb store.Sandbox, t store.Task, sched *store.TaskSchedule, reason string, now time.Time) (map[string]any, error) {
	if t.RepoName == "" {
		// A task the files don't have yet: Studio writes them first.
		// An edit that changes nothing: rendering the files gives the task its folder.
		if err := s.edit(ctx, sb.EnvironmentID, sb.TeammateID, func(context.Context) error { return nil }); err != nil {
			return nil, err
		}
		var err error
		if t, err = s.Store.Task(ctx, sb.EnvironmentID, t.ID); err != nil {
			return nil, err
		}
		if t.RepoName == "" {
			return nil, fmt.Errorf("task %s has no folder in the Studio repository", t.ID)
		}
	}
	dir := path.Join("tasks", t.RepoName)
	var file []byte
	model := ""
	if sched != nil {
		sf, err := studiorepo.ScheduleOfTask(*sched)
		if err != nil {
			return nil, userErrorf("%v", err)
		}
		file, model = studiorepo.FormatSchedule(sf, false), sched.Model
	}
	title := fmt.Sprintf("Run %s on a schedule", t.Title)
	if sched == nil {
		title = fmt.Sprintf("Take away the schedule of %s", t.Title)
	}
	res, err := s.Proposer.Propose(ctx, sb, studiorepo.ProposalRequest{
		Name: t.RepoName, Title: clipRunes(title, 120), Reason: reason,
		Edit: func(read func(string) ([]byte, bool)) (map[string][]byte, error) {
			files := map[string][]byte{dir + "/schedule": file}
			b, ok := read(dir + "/task.md")
			if !ok {
				// A task the files don't have yet: the proposal brings its task.md too.
				doc := studiorepo.TaskOf(t)
				doc.Model = model
				files[dir+"/task.md"] = studiorepo.FormatTask(doc)
				return files, nil
			}
			doc, ds := studiorepo.ParseTask(dir+"/task.md", b)
			if studiorepo.Errors(ds) > 0 {
				return nil, userErrorf("%s/task.md doesn't read: %s; fix it on main first", dir, ds[0])
			}
			if doc.Model != model {
				doc.Model = model
				files[dir+"/task.md"] = studiorepo.FormatTask(doc)
			}
			return files, nil
		},
	})
	if err != nil {
		return nil, userErrorf("%v", err)
	}
	out := map[string]any{"approval": res.Approval, "status": "awaiting approval", "branch": res.Branch,
		"hostTime": now.Format("Mon 2 Jan 2006 15:04 ") + Zone(now)}
	if sched != nil {
		out["schedule"] = Sentence(*sched)
	}
	out["message"] = "The schedule is proposed as " + res.Branch + " of your Studio repository (" + dir + "/schedule); the user approves it by merging. " +
		"Go on with your work; `studio wait " + res.Approval + "` says what became of it."
	return out, nil
}
