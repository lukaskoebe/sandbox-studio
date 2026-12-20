package tasks

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/lukaskoebe/sandbox-studio/internal/agentcall"
	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/cron"
	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/gateway"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/manifest"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
	"github.com/lukaskoebe/sandbox-studio/internal/teammates"
)

// Schedules agents propose (docs/design/scheduled-tasks.md#schedules-agents-propose): task_create
// and task_schedule take a schedule, which waits in a task.schedule card until the user allows
// it. The card shows the whole task, the schedule in Studio's time with its end, which a
// proposal must have, and the computer the runs go to: the one that proposed it, which the
// schedule is pinned to and ends with. An agent changes no schedule itself, the user's or its
// own: each change is a new proposal that shows the schedule before and after. Only taking away
// a schedule the teammate set needs no card. A card is made against the task's schedule as it
// was: once that changed, Allow refuses it and closes it.

// KindSchedule is a teammate's proposal of a schedule for one of its tasks.
const KindSchedule = "task.schedule"

// MaxProposalsPerHour bounds a task's proposals in an hour; each replaces the card the user may
// be reading.
const MaxProposalsPerHour = 5

// MaxWaiting bounds a teammate's proposals that wait at once, over all its tasks.
const MaxWaiting = 5

// MaxReason bounds the agent's reason, in characters.
const MaxReason = 500

// keepClosed is how many of a task's replaced or dismissed proposals stay, for Activity.
const keepClosed = 10

// What became of a proposal, in its payload's state.
const (
	ProposalAllowed   = "allowed"
	ProposalDeclined  = "declined"
	ProposalDismissed = "dismissed"
	ProposalReplaced  = store.ApprovalReplaced
	// ProposalOutdated closed a card Allow found made against a schedule the task no longer has.
	ProposalOutdated = "outdated"
)

// errOutdated refuses Allow on a proposal whose task's schedule, who set it or the computer its
// runs go to changed since it was made: the card shows a "before" that isn't so any more.
var errOutdated error = outdatedError{}

type outdatedError struct{}

func (outdatedError) Error() string {
	return "the task's schedule changed since this was proposed, so nothing changed: the card is closed, and the teammate can propose again"
}
func (outdatedError) Unwrap() error { return store.ErrConflict }

// Proposal is what a task.schedule card shows, and once decided, what became of it.
type ScheduleProposal struct {
	TeammateID   string `json:"teammateId"`
	TeammateName string `json:"teammateName"`
	SandboxID    string `json:"sandboxId"`
	SandboxName  string `json:"sandboxName" doc:"The computer that proposed it, which the runs go to"`
	TaskID       string `json:"taskId"`
	Title        string `json:"title"`
	Details      string `json:"details,omitempty" doc:"The task's text when the teammate proposed the schedule"`
	New          bool   `json:"new,omitempty" doc:"The teammate made the task with the proposal"`
	// Before is the task's schedule when the teammate proposed this one.
	Before        *store.TaskSchedule `json:"before,omitempty" doc:"The task's schedule when proposed; absent for none"`
	BeforeBy      string              `json:"beforeBy,omitempty" enum:"user,teammate" doc:"Who set the schedule before"`
	BeforeSandbox string              `json:"beforeSandbox,omitempty" doc:"The computer the runs went to before; empty for the teammate's latest"`
	// Schedule is the schedule proposed; nil takes the task's schedule away.
	Schedule *store.TaskSchedule `json:"schedule,omitempty" doc:"The schedule proposed, in Studio's local time; absent to take the schedule away"`
	Zone     string              `json:"zone" doc:"Studio's time zone when proposed, which the times are in, such as CET (UTC+01:00)"`
	FirstRun *time.Time          `json:"firstRun,omitempty" doc:"The first run, had the user allowed it when proposed"`
	Reason   string              `json:"reason,omitempty" doc:"Why, in the teammate's words"`
	// Base is what the proposal was made against: the task's schedule, who set it and the
	// computer its runs go to. Allow refuses it once that changed.
	Base  string `json:"base,omitempty" doc:"What it was proposed against: the task's schedule, who set it and its computer"`
	State string `json:"state,omitempty" enum:"allowed,declined,dismissed,replaced,outdated" doc:"Empty while it waits; outdated: Allow found the task's schedule changed since, and closed it"`
	Note  string `json:"note,omitempty" doc:"The user's note on declining it"`
}

// scheduleBase is what a proposal for t is made against: its schedule, who set it and the
// computer its runs go to.
func scheduleBase(t store.Task) string {
	sched, _ := json.Marshal(t.Schedule)
	by, sandbox := "", ""
	if t.Schedule != nil {
		by, sandbox = store.TaskByUser, t.SandboxID
		if t.ScheduleBy == store.TaskByTeammate {
			by = store.TaskByTeammate
		}
	}
	sum := sha256.Sum256([]byte(string(sched) + "\x00" + by + "\x00" + sandbox))
	return hex.EncodeToString(sum[:12])
}

// ReadProposal decodes a task.schedule approval.
func ReadProposal(a store.Approval) (*ScheduleProposal, error) {
	var p ScheduleProposal
	if err := json.Unmarshal(a.Payload, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

var _ integrations.Integration = (*Service)(nil)

func (s *Service) ID() string                    { return "tasks" }
func (s *Service) Routes() []gateway.VirtualHost { return nil }
func (s *Service) Jobs() []integrations.Job      { return nil }
func (s *Service) Tools() []integrations.Tool {
	return []integrations.Tool{{Def: agentcall.TaskScheduleTool, Handle: s.scheduleTool}}
}

// ApprovalKinds: the agent goes on with its work while a proposal waits, so the card holds up
// no scheduled run or check-in.
func (s *Service) ApprovalKinds() []integrations.ApprovalKind {
	return []integrations.ApprovalKind{{Kind: KindSchedule, Decide: s.decideProposal, Outcome: s.proposalOutcome, NoWait: true, Proposed: s.proposed}}
}

// proposed is a schedule proposal as the proposals' frame shows it: a schedule added to,
// changed in or removed from the schedules of the teammate's tasks, as lines of the
// environment file while it waits, and why Allow would refuse it once the task's schedule
// changed after it was proposed.
func (s *Service) proposed(ctx context.Context, a store.Approval) (*approvals.ProposedChange, error) {
	p, err := ReadProposal(a)
	if err != nil {
		return nil, err
	}
	out := &approvals.ProposedChange{What: "Schedule", Verb: approvals.Changes, Path: manifest.Schedules(p.TeammateName),
		By: p.TeammateName, On: p.SandboxName}
	switch {
	case p.Schedule == nil:
		out.Verb = approvals.Removes
	case p.Before == nil:
		out.Verb = approvals.Adds
	}
	if a.Status != store.StatusPending {
		return out, nil
	}
	out.Again = true
	t, err := s.task(ctx, a.EnvironmentID, p.TeammateID, p.TaskID)
	if errors.Is(err, store.ErrNotFound) {
		out.Stale = "The task “" + clipRunes(p.Title, 120) + "” is gone."
		return out, nil
	} else if err != nil {
		return nil, err
	}
	var before, after []manifest.Schedule
	if t.Schedule != nil {
		computer := ""
		if t.SandboxID != "" {
			if sb, err := s.Store.Sandbox(ctx, a.EnvironmentID, t.SandboxID); err == nil {
				computer = sb.Name
			}
		}
		before = append(before, manifest.ScheduleOf(t.Title, *t.Schedule, computer))
	}
	if p.Schedule != nil {
		after = append(after, manifest.ScheduleOf(t.Title, *p.Schedule, p.SandboxName))
	}
	out.Patch = approvals.Patch(out.Path, manifest.YAML(before), manifest.YAML(after))
	switch {
	case t.Status == store.TaskDone:
		out.Stale = "The task is done; reopen it first."
	case scheduleBase(t) != p.Base:
		out.Stale = "The task's schedule changed after " + p.TeammateName + " proposed this."
		out.ChangedAt = &t.UpdatedAt
	}
	return out, nil
}

// scheduleParams is a schedule as task_create and task_schedule take it: flat, so the `studio`
// command's flags name its fields.
type scheduleParams struct {
	Repeat     string          `json:"repeat"`
	Date       string          `json:"date"`
	Time       string          `json:"time"`
	Days       json.RawMessage `json:"days"`
	EveryHours int             `json:"every_hours"`
	FromHour   int             `json:"from_hour"`
	ToHour     int             `json:"to_hour"`
	Until      string          `json:"until"`
	Runs       int             `json:"runs"`
	Quiet      bool            `json:"quiet"`
	Model      string          `json:"model"`
}

// any reports whether the call names a schedule at all.
func (p scheduleParams) any() bool {
	return p.Repeat != "" || p.Date != "" || p.Time != "" || len(p.Days) > 0 || p.EveryHours != 0 || p.FromHour != 0 ||
		p.ToHour != 0 || p.Until != "" || p.Runs != 0 || p.Quiet || p.Model != ""
}

// schedule is the schedule p proposes, checked as the user's are, and with an end.
func (p scheduleParams) schedule() (store.TaskSchedule, error) {
	s := store.TaskSchedule{Repeat: strings.TrimSpace(p.Repeat), Date: strings.TrimSpace(p.Date), Time: strings.TrimSpace(p.Time),
		EveryHours: p.EveryHours, FromHour: p.FromHour, ToHour: p.ToHour, Until: p.Until, Runs: p.Runs, Quiet: p.Quiet, Model: p.Model}
	if s.Repeat == "" {
		return s, userErrorf("give repeat: once (with date and time), days (with days and time) or hours (with every_hours)")
	}
	days, err := readDays(p.Days)
	if err != nil {
		return s, err
	}
	s.Days = days
	if s.Repeat == store.RepeatHours && s.ToHour == 0 {
		s.ToHour = 24
	}
	s = normalizeSchedule(s)
	if err := CheckSchedule(s); err != nil {
		return s, userErrorf("%s", strings.TrimPrefix(err.Error(), "invalid: "))
	}
	if !Ends(s) {
		return s, userErrorf("a schedule you propose ends: give until (its last day, YYYY-MM-DD) or runs (how many), or repeat once")
	}
	return s, nil
}

// readDays reads days as a list, or as words: "mon,wed,fri", "weekdays", "daily".
func readDays(raw json.RawMessage) ([]string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var list []string
	if err := json.Unmarshal(raw, &list); err == nil {
		return list, nil
	}
	var words string
	if err := json.Unmarshal(raw, &words); err != nil {
		return nil, userErrorf("days is a list of weekdays: mon,tue,wed,thu,fri,sat,sun, weekdays or daily")
	}
	switch strings.ToLower(strings.TrimSpace(words)) {
	case "weekdays":
		return weekdays[:5], nil
	case "daily", "every day", "everyday":
		return weekdays, nil
	case "weekends", "weekend":
		return weekdays[5:], nil
	}
	return strings.FieldsFunc(strings.ToLower(words), func(r rune) bool { return r == ',' || r == ' ' }), nil
}

// createScheduled is task_create with a schedule: the task is made at once, and its schedule
// proposed. What the proposal would refuse is refused first, so a refused call makes no task.
func (s *Service) createScheduled(ctx context.Context, sb store.Sandbox, in TaskInput, p scheduleParams, reason string) (any, error) {
	sched, err := p.schedule()
	if err != nil {
		return nil, err
	}
	if _, _, err := checkProposal(&sched, "", reason, s.now().In(time.Local)); err != nil {
		return nil, err
	}
	if err := s.checkModel(ctx, sb, &sched); err != nil {
		return nil, err
	}
	if err := s.hasRuns(ctx, sb); err != nil {
		return nil, err
	}
	if err := s.mayPropose(ctx, sb, ""); err != nil {
		return nil, err
	}
	t, err := s.Create(ctx, sb.EnvironmentID, sb.TeammateID, store.TaskByTeammate, in)
	if err != nil {
		return nil, err
	}
	out, err := s.propose(ctx, sb, t, &sched, reason, true)
	if err != nil {
		return nil, err
	}
	out["task"] = t
	return out, nil
}

// scheduleTool is task_schedule: a new schedule for one of the teammate's tasks, or with remove
// none, which waits for the user's approval. Taking away a schedule the teammate set doesn't.
func (s *Service) scheduleTool(ctx context.Context, sb store.Sandbox, params json.RawMessage) (any, error) {
	var in struct {
		TaskID string `json:"task_id" also:"id,taskId,taskID"`
		Remove bool   `json:"remove"`
		Reason string `json:"reason"`
		scheduleParams
	}
	if err := decode(params, &in); err != nil {
		return nil, integrations.ToolError("%v", err)
	}
	if sb.TeammateID == "" {
		return nil, integrations.ToolError("this computer has no teammate, so it has no tasks")
	}
	out, err := s.scheduleTask(ctx, sb, in.TaskID, in.Remove, in.Reason, in.scheduleParams)
	var ue userError
	switch {
	case errors.As(err, &ue):
		return nil, integrations.ToolError("%s", ue.msg)
	case errors.Is(err, store.ErrNotFound):
		return nil, integrations.ToolError("no task with that ID in your list")
	}
	return out, err
}

func (s *Service) scheduleTask(ctx context.Context, sb store.Sandbox, taskID string, remove bool, reason string, p scheduleParams) (any, error) {
	t, err := s.task(ctx, sb.EnvironmentID, sb.TeammateID, strings.TrimSpace(taskID))
	if err != nil {
		return nil, err
	}
	if t.Status == store.TaskDone {
		return nil, userErrorf("the task is done: a done task runs on no schedule")
	}
	if remove {
		if p.any() {
			return nil, userErrorf("give either remove or a schedule, not both")
		}
		if t.Schedule == nil {
			return nil, userErrorf("the task has no schedule to take away")
		}
		if t.ScheduleBy == store.TaskByTeammate && !s.inRepository(ctx, sb) {
			// The teammate's own schedule: fewer runs need no one's approval. Where the
			// schedule is a file of its repository, main changes only by a proposal.
			t.Schedule, t.SandboxID, t.NextRunAt, t.ScheduleRuns, t.ScheduleBy = nil, "", nil, 0, ""
			if _, err := s.Store.UpdateTask(ctx, t); err != nil {
				return nil, err
			}
			s.changed(sb.EnvironmentID)
			return map[string]any{"status": "removed", "message": "The task's schedule, which you set, is gone: it runs no more."}, nil
		}
		if err := s.mayPropose(ctx, sb, t.ID); err != nil {
			return nil, err
		}
		return s.propose(ctx, sb, t, nil, reason, false)
	}
	sched, err := p.schedule()
	if err != nil {
		return nil, err
	}
	if t.Schedule != nil {
		sched.Thread = t.Schedule.Thread // the user's choice: a proposal doesn't say
	}
	if t.Schedule != nil && sameTimes(t.Schedule, &sched) && t.SandboxID == sb.ID {
		return nil, userErrorf("that is the task's schedule as it is: propose only a change")
	}
	if err := s.hasRuns(ctx, sb); err != nil {
		return nil, err
	}
	if err := s.mayPropose(ctx, sb, t.ID); err != nil {
		return nil, err
	}
	return s.propose(ctx, sb, t, &sched, reason, false)
}

// hasRuns refuses a schedule for a teammate Studio starts no runs for, which would wait for the
// user and then never run (teammates.TerminalOnly).
func (s *Service) hasRuns(ctx context.Context, sb store.Sandbox) error {
	tm, err := s.Store.Teammate(ctx, sb.EnvironmentID, sb.TeammateID)
	if err != nil || tm.ProviderID == "" {
		return err
	}
	p, err := s.Store.Provider(ctx, sb.EnvironmentID, tm.ProviderID)
	if err != nil {
		return err
	}
	if teammates.TerminalOnly(p.Kind) {
		return userErrorf("you work in this terminal only: Studio starts no runs for you, so a schedule would never run. Tell the user, who can do it with a teammate on an API key")
	}
	return nil
}

// mayPropose refuses a proposal past the teammate's waiting ones, unless it replaces task's.
func (s *Service) mayPropose(ctx context.Context, sb store.Sandbox, taskID string) error {
	list, err := s.Store.ApprovalsByKind(ctx, KindSchedule, store.StatusPending, 500)
	if err != nil {
		return err
	}
	n := 0
	for _, a := range list {
		p, err := ReadProposal(a)
		if err != nil || a.EnvironmentID != sb.EnvironmentID || p.TeammateID != sb.TeammateID {
			continue
		}
		if taskID != "" && p.TaskID == taskID {
			return nil // it takes that one's place
		}
		n++
	}
	if n >= MaxWaiting {
		return userErrorf("%d of your schedule proposals wait for the user already, the most there may be: let them answer first", n)
	}
	return nil
}

// checkProposal checks what a proposal says besides its task: the reason, which it returns on
// one line, and that sched (nil: none), the schedule of task id, has a run left at now, its
// first run.
func checkProposal(sched *store.TaskSchedule, id, reason string, now time.Time) (string, *time.Time, error) {
	reason = strings.Join(strings.Fields(reason), " ")
	if utf8.RuneCountInString(reason) > MaxReason {
		return "", nil, userErrorf("the reason is longer than %d characters: say it in a sentence or two", MaxReason)
	}
	if sched == nil {
		return reason, nil, nil
	}
	first := NextRun(sched, id, 0, now)
	if first == nil {
		return "", nil, userErrorf("that schedule has no run left: its times have passed. The time now is %s", now.Format("Mon 2 Jan 2006 15:04"))
	}
	return reason, first, nil
}

// checkModel refuses the model of sched (nil: none), a schedule sb's teammate proposes, when
// the teammate doesn't offer it.
func (s *Service) checkModel(ctx context.Context, sb store.Sandbox, sched *store.TaskSchedule) error {
	if sched == nil || sched.Model == "" {
		return nil
	}
	tm, err := s.Store.Teammate(ctx, sb.EnvironmentID, sb.TeammateID)
	if err != nil {
		return err
	}
	if err := teammates.CheckRunModel(tm, sched.Model); err != nil {
		return userErrorf("%s", strings.TrimPrefix(err.Error(), "invalid: "))
	}
	return nil
}

// propose raises the card for sched, a new schedule for t (nil: none), which runs on sb.
func (s *Service) propose(ctx context.Context, sb store.Sandbox, t store.Task, sched *store.TaskSchedule, reason string, isNew bool) (map[string]any, error) {
	now := s.now().In(time.Local)
	reason, first, err := checkProposal(sched, t.ID, reason, now)
	if err != nil {
		return nil, err
	}
	if err := s.checkModel(ctx, sb, sched); err != nil {
		return nil, err
	}
	tm, err := s.Store.Teammate(ctx, sb.EnvironmentID, sb.TeammateID)
	if err != nil {
		return nil, err
	}
	if s.Proposer != nil && studiorepo.SettingsInRepository(tm) {
		return s.proposeFile(ctx, sb, t, sched, reason, now)
	}
	p := ScheduleProposal{TeammateID: tm.ID, TeammateName: tm.Name, SandboxID: sb.ID, SandboxName: sb.Name, TaskID: t.ID, Title: t.Title,
		Details: t.Details, New: isNew, Before: t.Schedule, Zone: Zone(now), Schedule: sched, FirstRun: first, Reason: reason, Base: scheduleBase(t)}
	if t.Schedule != nil {
		p.BeforeBy = t.ScheduleBy
		if p.BeforeBy == "" {
			p.BeforeBy = store.TaskByUser
		}
		if t.SandboxID != "" {
			if b, err := s.Store.Sandbox(ctx, sb.EnvironmentID, t.SandboxID); err == nil {
				p.BeforeSandbox = b.Name
			}
		}
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	// The subject names the task's ID too: two tasks of the same title each have a card.
	subject := fmt.Sprintf("%s wants to run “%s” on a schedule (task %s)", tm.Name, clipRunes(t.Title, 120), shortID(t.ID))
	if sched == nil {
		subject = fmt.Sprintf("%s wants to take away the schedule of “%s” (task %s)", tm.Name, clipRunes(t.Title, 120), shortID(t.ID))
	}
	a, _, err := s.Store.RequestApprovalInstead(ctx, store.Approval{EnvironmentID: sb.EnvironmentID, SandboxID: sb.ID, Kind: KindSchedule,
		Subject: subject, Payload: raw}, store.Instead{Field: "taskId", Value: t.ID, Max: MaxProposalsPerHour, Within: time.Hour, Keep: keepClosed})
	if errors.Is(err, store.ErrTooManyRequests) {
		return nil, userErrorf("you proposed %d schedules for this task in the last hour, the most there may be: let the user answer the one waiting",
			MaxProposalsPerHour)
	}
	if err != nil {
		return nil, err
	}
	s.publishApproval(sb.EnvironmentID, a.ID)
	out := map[string]any{"approval": a.ID, "status": "awaiting approval", "hostTime": now.Format("Mon 2 Jan 2006 15:04 ") + Zone(now)}
	if sched != nil {
		out["schedule"] = Sentence(*sched)
		out["firstRun"] = p.FirstRun.Format("Mon 2 Jan 2006 15:04")
		out["message"] = "The schedule waits for the user's approval on a card that shows the task, the schedule in Studio's time (" + Zone(now) +
			"), its end and this computer, which the runs go to. Go on with your work; `studio wait " + a.ID + "` or approval_status says what became of it."
	} else {
		out["message"] = "Taking the schedule away waits for the user's approval, as the user set it. `studio wait " + a.ID + "` says what became of it."
	}
	return out, nil
}

// decideProposal settles a proposal. Allow gives the task the schedule, pinned to the computer
// that proposed it, counting runs anew, while the task's schedule is still the one the card
// shows before; once that changed, Allow closes the card and refuses. Deny declines it with the
// user's note; dismiss closes it.
func (s *Service) decideProposal(ctx context.Context, a store.Approval, d integrations.Decision) error {
	p, err := ReadProposal(a)
	if err != nil {
		return fmt.Errorf("schedule proposal: %w", err)
	}
	switch d.Action {
	case integrations.Allow:
		t, err := s.task(ctx, a.EnvironmentID, p.TeammateID, p.TaskID)
		if errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("%w: the task “%s” is gone", integrations.ErrAction, p.Title)
		} else if err != nil {
			return err
		}
		if t.Status == store.TaskDone {
			return fmt.Errorf("%w: the task is done; reopen it first", integrations.ErrAction)
		}
		t.Schedule, t.SandboxID, t.NextRunAt, t.ScheduleBy = nil, "", nil, ""
		if p.Schedule != nil {
			sb, err := s.Store.Sandbox(ctx, a.EnvironmentID, p.SandboxID)
			if errors.Is(err, store.ErrNotFound) || err == nil && sb.TeammateID != p.TeammateID {
				return fmt.Errorf("%w: %s, the computer it would run on, is gone", integrations.ErrAction, p.SandboxName)
			} else if err != nil {
				return err
			}
			if err := CheckSchedule(*p.Schedule); err != nil || !Ends(*p.Schedule) {
				return fmt.Errorf("%w: the schedule is not valid", integrations.ErrAction)
			}
			next := NextRun(p.Schedule, p.TaskID, 0, s.now().In(time.Local))
			if next == nil {
				return fmt.Errorf("%w: the schedule has no run left: its times have passed", integrations.ErrAction)
			}
			t.Schedule, t.SandboxID, t.NextRunAt, t.ScheduleBy = p.Schedule, sb.ID, next, store.TaskByTeammate
		}
		p.State = ProposalAllowed
		raw, err := json.Marshal(p)
		if err != nil {
			return err
		}
		// The task as it is when the card is decided, in one transaction with the decision: a
		// card made against another schedule changes nothing, and the cap counts the tasks then.
		err = s.Store.ApproveTaskSchedule(ctx, a.EnvironmentID, a.ID, raw, t, func(now store.Task, scheduled int) error {
			switch {
			case now.Status == store.TaskDone:
				return fmt.Errorf("%w: the task is done; reopen it first", integrations.ErrAction)
			case scheduleBase(now) != p.Base:
				return errOutdated
			case p.Schedule != nil && now.Schedule == nil && scheduled >= MaxScheduled:
				return fmt.Errorf("%w: %s has %d scheduled tasks, the most there may be", integrations.ErrAction, p.TeammateName, MaxScheduled)
			}
			return nil
		})
		if errors.Is(err, errOutdated) {
			return s.closeOutdated(ctx, a, *p)
		}
		if err != nil {
			return s.settled(ctx, a, err)
		}
		s.changed(a.EnvironmentID)
	case integrations.Deny, integrations.Dismiss:
		status := store.StatusDenied
		p.State, p.Note = ProposalDeclined, strings.TrimSpace(d.Note)
		if d.Action == integrations.Dismiss {
			status, p.State, p.Note = store.StatusDismissed, ProposalDismissed, ""
		}
		raw, err := json.Marshal(p)
		if err != nil {
			return err
		}
		if err := s.Store.DecideApprovalPayload(ctx, a.EnvironmentID, a.ID, status, raw); err != nil {
			return s.settled(ctx, a, err)
		}
	default:
		return fmt.Errorf("%w %q", integrations.ErrAction, d.Action)
	}
	s.publishApproval(a.EnvironmentID, a.ID)
	return nil
}

// closeOutdated closes a card Allow found made against a schedule the task no longer has, so
// it doesn't wait on: the teammate reads why, and can propose again. It returns errOutdated.
func (s *Service) closeOutdated(ctx context.Context, a store.Approval, p ScheduleProposal) error {
	p.State = ProposalOutdated
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if err := s.Store.DecideApprovalPayload(ctx, a.EnvironmentID, a.ID, store.StatusDismissed, raw); err != nil {
		return s.settled(ctx, a, err)
	}
	s.publishApproval(a.EnvironmentID, a.ID)
	return errOutdated
}

// settled says why a decision found nothing to decide: a newer proposal took the card's place,
// the task's schedule changed since, or it was decided already; else err as it is.
func (s *Service) settled(ctx context.Context, a store.Approval, err error) error {
	if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	switch now, rerr := s.Store.Approval(ctx, a.EnvironmentID, a.ID); {
	case rerr != nil:
		return err
	case store.Replaced(now):
		return store.ErrApprovalReplaced
	case now.Status == store.StatusDismissed && readState(now) == ProposalOutdated:
		return errOutdated
	case now.Status != store.StatusPending:
		return store.ErrApprovalDecided
	}
	return fmt.Errorf("%w: the task “%s” is gone", integrations.ErrAction, ReadTitle(a))
}

// readState is what became of a proposal, empty while it waits.
func readState(a store.Approval) string {
	if p, err := ReadProposal(a); err == nil {
		return p.State
	}
	return ""
}

// ReadTitle is a proposal's task title, for words about it.
func ReadTitle(a store.Approval) string {
	if p, err := ReadProposal(a); err == nil {
		return p.Title
	}
	return "?"
}

// proposalOutcome is what became of a proposal, for approval_status.
func (s *Service) proposalOutcome(_ context.Context, a store.Approval) (map[string]any, bool, error) {
	p, err := ReadProposal(a)
	if err != nil {
		return nil, false, err
	}
	if p.State == "" {
		return nil, false, nil
	}
	v := map[string]any{"status": p.State}
	switch p.State {
	case ProposalAllowed:
		if p.Schedule == nil {
			v["message"] = "The user took the task's schedule away."
		} else {
			v["message"] = "The user allowed the schedule: the task runs " + strings.ToLower(Sentence(*p.Schedule)[:1]) + Sentence(*p.Schedule)[1:] +
				", in a chat of its own on this computer. Note what each run should know with task_add_note."
		}
	case ProposalDeclined:
		v["message"] = "The user declined the schedule; the task's schedule stays as it was."
		if p.Note != "" {
			v["note"] = p.Note
		}
	case ProposalDismissed:
		v["message"] = "The user closed the proposal without an answer; the task's schedule stays as it was."
	case ProposalReplaced:
		v["message"] = "A newer proposal of yours for the task took its place."
	case ProposalOutdated:
		v["message"] = "The task's schedule changed after you proposed this, so the card closed and nothing changed: " +
			"read the task's schedule as it is now, and propose again if it still needs a change."
	}
	return v, true, nil
}

// Zone names Studio's time zone at t, which schedules are in: "CET (UTC+01:00)".
func Zone(t time.Time) string {
	return t.In(time.Local).Format("MST (UTC-07:00)")
}

// Sentence is a schedule in words, as the Tasks tab says it: "Every weekday at 09:00, until
// Thu 31 Dec, quiet, on claude-haiku-5".
func Sentence(s store.TaskSchedule) string {
	var b strings.Builder
	switch s.Repeat {
	case store.RepeatOnce:
		b.WriteString("Once, " + dayWords(s.Date) + " at " + s.Time)
	case store.RepeatDays:
		b.WriteString("Every " + daysWords(s.Days) + " at " + s.Time)
	case store.RepeatHours:
		every := fmt.Sprintf("%d hours", s.EveryHours)
		if s.EveryHours == 1 {
			every = "hour"
		}
		fmt.Fprintf(&b, "Every %s, %02d:00–%02d:00", every, s.FromHour, s.ToHour)
	case store.RepeatCron:
		text := "at the times of " + s.Cron
		if e, err := cron.Parse(s.Cron); err == nil {
			text = e.Describe()
		}
		b.WriteString(strings.ToUpper(text[:1]) + text[1:])
	}
	if s.Until != "" {
		b.WriteString(", until " + dayWords(s.Until))
	}
	if s.Runs > 0 {
		fmt.Fprintf(&b, ", %d %s", s.Runs, map[bool]string{true: "run", false: "runs"}[s.Runs == 1])
	}
	if s.NewThreads() {
		b.WriteString(", a thread per run")
	}
	if s.Quiet {
		b.WriteString(", quiet")
	}
	if s.Model != "" {
		b.WriteString(", on " + s.Model)
	}
	if s.Paused {
		b.WriteString(", paused")
	}
	return b.String()
}

func dayWords(day string) string {
	if t, err := time.ParseInLocation(time.DateOnly, day, time.Local); err == nil {
		return t.Format("Mon 2 Jan 2006")
	}
	return day
}

func daysWords(days []string) string {
	set := map[string]bool{}
	for _, d := range days {
		set[d] = true
	}
	has := func(list []string) bool {
		if len(list) != len(set) {
			return false
		}
		for _, d := range list {
			if !set[d] {
				return false
			}
		}
		return true
	}
	switch {
	case len(set) == 7:
		return "day"
	case has(weekdays[:5]):
		return "weekday"
	case has(weekdays[5:]):
		return "weekend day"
	}
	var names []string
	for _, d := range weekdays {
		if set[d] {
			names = append(names, strings.ToUpper(d[:1])+d[1:])
		}
	}
	if len(names) == 1 {
		return names[0]
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func clipRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-1]) + "…"
}

func (s *Service) publishApproval(envID, id string) {
	if s.Bus != nil {
		s.Bus.Publish(events.Event{Topic: events.TopicApprovals, EnvironmentID: envID, ID: id})
	}
}
