// Package apps keeps the small tools teammates build and maintain for the user
// (docs/design/apps.md): a page of the teammate's Studio repository, or a program in its
// computer that serves one. A teammate proposes an app and the user approves it; what the app
// shows and runs is the teammate's to improve. This file has the apps and their proposals,
// run.go the programs.
package apps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	git "github.com/go-git/go-git/v5"

	"github.com/lukaskoebe/sandbox-studio/internal/agentcall"
	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/gateway"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
)

// KindPublish is a teammate's proposal of an app, or of a change to one, while its settings
// live in the database; with them in its repository it is a studio.proposal.
const KindPublish = "app.publish"

const (
	// MaxReason bounds the agent's reason, in characters.
	MaxReason = 500
	// MaxPerHour bounds the proposals of one app in an hour, each replacing the one before, and
	// MaxWaiting a teammate's that wait at once.
	MaxPerHour = 5
	MaxWaiting = 5
	// keepClosed is how many of an app's replaced or dismissed proposals stay, for Activity.
	keepClosed = 10
)

// What became of a proposal, in its payload's state.
const (
	Added     = "added"
	Declined  = "declined"
	Dismissed = "dismissed"
	Replaced  = store.ApprovalReplaced
)

// PublishPayload is what an app.publish card shows, and once decided, what became of it.
type PublishPayload struct {
	// Key is the teammate and the app: a newer proposal of the app replaces the card.
	Key          string `json:"key"`
	TeammateID   string `json:"teammateId"`
	TeammateName string `json:"teammateName"`
	SandboxName  string `json:"sandboxName"`
	ChatID       string `json:"chatId,omitempty"`
	Reason       string `json:"reason" doc:"Why, in the teammate's words"`
	// App is the app as proposed, Before as it was then.
	App    store.App  `json:"app"`
	Before *store.App `json:"before,omitempty" doc:"The app as it was when proposed; absent for a new one"`
	State  string     `json:"state,omitempty" enum:"added,declined,dismissed,replaced"`
	Note   string     `json:"note,omitempty" doc:"The user's note on declining it"`
}

// ReadProposal decodes an app.publish approval.
func ReadProposal(a store.Approval) (*PublishPayload, error) {
	var p PublishPayload
	if err := json.Unmarshal(a.Payload, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

// Repos reads teammates' Studio repositories (gitreview.Service).
type Repos interface {
	ReadStudioRepo(tm store.Teammate, read func(*git.Repository) error) error
}

// Service keeps the apps and runs the served ones.
type Service struct {
	Store *store.Store
	Bus   *events.Bus
	Log   *slog.Logger
	Repos Repos
	// Proposer proposes an app as a change to the teammate's repository, where its settings
	// live there.
	Proposer studiorepo.Proposer

	// Programs runs the served apps (run.go). Nil runs none.
	Programs Programs
	// Devices opens served apps to paired devices (devices.go). Nil opens none.
	Devices Devices

	mu       sync.Mutex
	ctx      context.Context // what Run got, nil before
	vms      Computers
	wg       sync.WaitGroup
	starting map[string]*start // the apps a start is under way for, by ID
	failed   map[string]string // why an app's last start failed, by ID
	used     map[string]*use   // the uses of the ports of computers, by portKey
}

var _ integrations.Integration = (*Service)(nil)

func (s *Service) log() *slog.Logger {
	if s.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return s.Log
}

func (s *Service) ID() string                    { return "apps" }
func (s *Service) Routes() []gateway.VirtualHost { return nil }
func (s *Service) Jobs() []integrations.Job {
	return []integrations.Job{{Name: "apps-idle", Every: idleEvery, Run: s.stopIdle}}
}

func (s *Service) Tools() []integrations.Tool {
	return []integrations.Tool{
		{Def: agentcall.AppProposeCall, Handle: s.toolPropose},
		{Def: agentcall.AppListCall, Handle: s.toolList},
		{Def: agentcall.AppStartCall, Handle: s.toolStart},
		{Def: agentcall.AppStopCall, Handle: s.toolStop},
		{Def: agentcall.AppRemoveCall, Handle: s.toolRemove},
	}
}

// ApprovalKinds: the agent goes on with its work while its proposal waits.
func (s *Service) ApprovalKinds() []integrations.ApprovalKind {
	return []integrations.ApprovalKind{{Kind: KindPublish, Decide: s.decide, Outcome: s.outcome, NoWait: true, Proposed: s.proposed}}
}

func (s *Service) publish(envID string) {
	if s.Bus != nil {
		s.Bus.Publish(events.Event{Topic: events.TopicApps, EnvironmentID: envID})
	}
}

// Set makes the teammate's app a.Name what a says, and starts a program that should run or
// that runs another way now. It is configrepo's too, for an app's files that landed.
func (s *Service) Set(ctx context.Context, a store.App) (store.App, error) {
	list, err := s.Store.TeammateApps(ctx, a.EnvironmentID, a.TeammateID)
	if err != nil {
		return a, err
	}
	var old *store.App
	for i := range list {
		if list[i].Name == a.Name {
			old = &list[i]
		}
	}
	if old == nil && len(list) >= studiorepo.MaxApps {
		return a, fmt.Errorf("%w: a teammate keeps at most %d apps", integrations.ErrAction, studiorepo.MaxApps)
	}
	set, err := s.Store.SetApp(ctx, a)
	if err != nil {
		return a, err
	}
	s.publish(a.EnvironmentID)
	s.changed(ctx, old, set)
	if s.Devices != nil && old != nil && old.Devices {
		if !set.Devices {
			s.Devices.CloseApp(set.ID)
		}
		s.Devices.AppsChanged()
	}
	return set, nil
}

// Drop removes an app and stops its program.
func (s *Service) Drop(ctx context.Context, a store.App) error {
	if err := s.Store.DeleteApp(ctx, a.EnvironmentID, a.ID); err != nil {
		return err
	}
	s.publish(a.EnvironmentID)
	if s.Devices != nil && a.DevicePort > 0 {
		s.Devices.CloseApp(a.ID)
		s.Devices.AppsChanged()
	}
	s.forget(ctx, a)
	return nil
}

// --- proposals ------------------------------------------------------------------------------

// params are app_propose's arguments.
type params struct {
	Name     string `json:"name"`
	Title    string `json:"title"`
	Icon     string `json:"icon"`
	Page     string `json:"page"`
	Command  string `json:"command"`
	Dir      string `json:"dir"`
	Port     int    `json:"port"`
	Start    string `json:"start"`
	IdleStop string `json:"idle_stop"`
	Restart  string `json:"restart"`
	Retries  *int   `json:"retries"`
	Reason   string `json:"reason"`
}

// app is the app p asks for, in computer sb; what p leaves out stays as old has it.
func (p params) app(sb store.Sandbox, old *store.App) (store.App, error) {
	a := store.App{EnvironmentID: sb.EnvironmentID, TeammateID: sb.TeammateID, Name: strings.TrimSpace(p.Name)}
	if old != nil {
		a.Title, a.Icon, a.Page = old.Title, old.Icon, old.Page
		if old.Serve != nil {
			s := *old.Serve
			a.Serve = &s
		}
	}
	if p.Title != "" {
		a.Title = p.Title
	}
	if p.Icon != "" {
		a.Icon = p.Icon
	}
	served := p.Command != "" || p.Port != 0 || p.Dir != "" || p.Start != "" || p.IdleStop != "" || p.Restart != "" || p.Retries != nil
	switch {
	case p.Page != "" && served:
		return a, errors.New("an app shows a page or serves a port, not both: give --page, or --command and --port")
	case p.Page != "":
		a.Page, a.Serve = strings.TrimPrefix(p.Page, "~/studio/"), nil
	case served:
		if a.Serve == nil {
			a.Serve = &store.AppServe{Job: a.Name, MaxRetries: 5}
		}
		s := a.Serve
		a.Page, a.SandboxID, s.Computer = "", sb.ID, sb.Name
		set := func(to *string, v string) {
			if v != "" {
				*to = v
			}
		}
		set(&s.Command, p.Command)
		set(&s.Dir, p.Dir)
		set(&s.Restart, p.Restart)
		if p.Port != 0 {
			s.Port = p.Port
		}
		if p.Retries != nil {
			s.MaxRetries = *p.Retries
		}
		if p.Start != "" && p.Start != s.Start {
			s.Start, s.IdleStop = p.Start, 0
		}
		if p.IdleStop != "" {
			d, err := time.ParseDuration(p.IdleStop)
			if err != nil || d < time.Minute {
				return a, fmt.Errorf("idle-stop: %q is no time of a minute or more, such as 30m", p.IdleStop)
			}
			if s.Start == store.AppKeep {
				return a, errors.New("idle-stop: an app that keeps running doesn't stop when idle; leave it out")
			}
			s.IdleStop = int(d / time.Minute)
		}
	}
	if err := studiorepo.CheckApp(&a); err != nil {
		return a, err
	}
	if a.Serve != nil {
		for _, d := range studiorepo.CheckSecretText("", []byte(a.Serve.Command)) {
			return a, errors.New("command: " + d.Message)
		}
	}
	return a, nil
}

// runsOnly reports whether a and b differ only in the program that serves them, which the
// teammate changes without asking, as it does the app's code.
func runsOnly(a, b store.App) bool {
	if a.Serve == nil || b.Serve == nil {
		return false
	}
	s := *b.Serve
	s.Command, s.Dir, s.Port, s.Restart, s.MaxRetries = a.Serve.Command, a.Serve.Dir, a.Serve.Port, a.Serve.Restart, a.Serve.MaxRetries
	b.Serve = &s
	return a.Same(b)
}

// own is the teammate of sb and, for a name, its app of that name.
func (s *Service) own(ctx context.Context, sb store.Sandbox, name string) (store.Teammate, *store.App, error) {
	if sb.TeammateID == "" {
		return store.Teammate{}, nil, integrations.ToolError("this computer has no teammate, and apps are a teammate's")
	}
	tm, err := s.Store.Teammate(ctx, sb.EnvironmentID, sb.TeammateID)
	if err != nil {
		return tm, nil, err
	}
	list, err := s.Store.TeammateApps(ctx, sb.EnvironmentID, sb.TeammateID)
	if err != nil {
		return tm, nil, err
	}
	for i := range list {
		if list[i].Name == strings.TrimSpace(name) {
			return tm, &list[i], nil
		}
	}
	return tm, nil, nil
}

func (s *Service) mine(ctx context.Context, sb store.Sandbox, raw json.RawMessage) (store.Teammate, store.App, error) {
	var in struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return store.Teammate{}, store.App{}, integrations.ToolError("invalid arguments: %v", err)
	}
	tm, a, err := s.own(ctx, sb, in.Name)
	if err != nil {
		return tm, store.App{}, err
	}
	if a == nil {
		return tm, store.App{}, integrations.ToolError("you have no app %q: `studio app list` lists them", in.Name)
	}
	return tm, *a, nil
}

// hasPage reports whether main of tm's repository has the file p.
func (s *Service) hasPage(tm store.Teammate, p string) (bool, error) {
	has := map[string]bool{}
	err := s.pages(tm, []string{p}, has)
	return has[p], err
}

// pages sets has for those of paths main of tm's repository has.
func (s *Service) pages(tm store.Teammate, paths []string, has map[string]bool) error {
	if s.Repos == nil || !tm.StudioRepo {
		return nil
	}
	return s.Repos.ReadStudioRepo(tm, func(repo *git.Repository) error {
		c, err := studiorepo.Resolve(repo, "")
		if err != nil {
			return err
		}
		tree, err := c.Tree()
		if err != nil {
			return err
		}
		for _, p := range paths {
			if file, _ := studiorepo.TreeOf(tree).Stat(p); file {
				has[p] = true
			}
		}
		return nil
	})
}

func (s *Service) toolPropose(ctx context.Context, sb store.Sandbox, raw json.RawMessage) (any, error) {
	var in params
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return nil, integrations.ToolError("invalid arguments: %v", err)
	}
	tm, old, err := s.own(ctx, sb, in.Name)
	if err != nil {
		return nil, err
	}
	a, err := in.app(sb, old)
	if err != nil {
		return nil, integrations.ToolError("%v", err)
	}
	if a.Page != "" {
		if !tm.StudioRepo {
			return nil, integrations.ToolError("an app that shows a page needs your Studio repository, which the user turns on in your settings; an app with a server (--command, --port) doesn't")
		}
		if has, err := s.hasPage(tm, a.Page); err != nil {
			return nil, err
		} else if !has {
			return nil, integrations.ToolError("main of your Studio repository has no %s: commit and push it first", a.Page)
		}
	}
	if old != nil && old.Same(a) {
		return nil, integrations.ToolError("that is the app as it is: propose only a change")
	}
	if old == nil {
		list, err := s.Store.TeammateApps(ctx, sb.EnvironmentID, tm.ID)
		if err != nil {
			return nil, err
		}
		if len(list) >= studiorepo.MaxApps {
			return nil, integrations.ToolError("you keep %d apps, the most there may be: remove one first", studiorepo.MaxApps)
		}
	}
	inRepo := studiorepo.SettingsInRepository(tm)
	if old != nil && runsOnly(*old, a) {
		if inRepo {
			return nil, integrations.ToolError("only the app's program changes, which needs no approval: change %s in ~/studio and push it to main", studiorepo.JobFile(a.Serve.Job))
		}
		set, err := s.Set(ctx, a)
		if err != nil {
			return nil, err
		}
		return map[string]any{"app": set.Name, "status": "changed", "message": "Only the app's program changed, which needs no approval. It runs the new way from its next start."}, nil
	}
	reason := strings.Join(strings.Fields(in.Reason), " ")
	switch {
	case reason == "":
		return nil, integrations.ToolError("say in a sentence or two what the app is for, with --reason: the user reads it on the card")
	case utf8.RuneCountInString(reason) > MaxReason:
		return nil, integrations.ToolError("the reason is longer than %d characters: say it in a sentence or two", MaxReason)
	}
	title := "Add the app " + a.Title
	if old != nil {
		title = "Change the app " + a.Title
	}
	if inRepo {
		return s.proposeFiles(ctx, sb, a.Name, title, reason, func(func(string) ([]byte, bool)) (map[string][]byte, error) { return studiorepo.FormatApp(a), nil })
	}
	if n, err := s.waiting(ctx, sb, a.Name); err != nil {
		return nil, err
	} else if n >= MaxWaiting {
		return nil, integrations.ToolError("%d of your app proposals wait for the user already, the most there may be: let them answer first", n)
	}
	p := PublishPayload{Key: tm.ID + ":" + a.Name, TeammateID: tm.ID, TeammateName: tm.Name, SandboxName: sb.Name, Reason: reason, App: a, Before: old}
	if id := agentproto.CallerChat(ctx); id != "" {
		if c, err := s.Store.Chat(ctx, sb.EnvironmentID, id); err == nil && c.SandboxID == sb.ID {
			p.ChatID, p.App.ChatID = c.ID, c.ID
		}
	}
	body, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	ap, _, err := s.Store.RequestApprovalInstead(ctx, store.Approval{EnvironmentID: sb.EnvironmentID, SandboxID: sb.ID, Kind: KindPublish,
		Subject: tm.Name + " wants to " + strings.ToLower(title[:1]) + title[1:], Payload: body},
		store.Instead{Field: "key", Value: p.Key, Max: MaxPerHour, Within: time.Hour, Keep: keepClosed})
	if errors.Is(err, store.ErrTooManyRequests) {
		return nil, integrations.ToolError("you proposed this app %d times in the last hour, the most there may be: let the user answer the one waiting", MaxPerHour)
	}
	if err != nil {
		return nil, err
	}
	s.publishApproval(sb.EnvironmentID, ap.ID)
	return map[string]any{"approval": ap.ID, "status": "awaiting approval",
		"message": "The user sees the app on a card and adds or declines it. Go on with your work; `studio wait " + ap.ID + "` says what became of it."}, nil
}

func (s *Service) publishApproval(envID, id string) {
	if s.Bus != nil {
		s.Bus.Publish(events.Event{Topic: events.TopicApprovals, EnvironmentID: envID, ID: id})
	}
}

// proposeFiles proposes a change of an app's files as a branch of the teammate's repository.
func (s *Service) proposeFiles(ctx context.Context, sb store.Sandbox, name, title, reason string, edit func(func(string) ([]byte, bool)) (map[string][]byte, error)) (any, error) {
	if s.Proposer == nil {
		return nil, integrations.ToolError("Studio can't take proposals now")
	}
	res, err := s.Proposer.Propose(ctx, sb, studiorepo.ProposalRequest{Name: "app-" + branchWord(name), Title: title, Reason: reason,
		Chat: agentproto.CallerChat(ctx), Edit: edit})
	if err != nil {
		return nil, integrations.ToolError("%v", err)
	}
	return map[string]any{"approval": res.Approval, "status": "awaiting approval", "branch": res.Branch, "files": res.Files,
		"message": "Your settings live in your Studio repository: this is proposed as " + res.Branch + ", and the user approves it by merging. " +
			"Go on with your work; `studio wait " + res.Approval + "` says what became of it."}, nil
}

// branchWord is an app's name as a branch name has it: lower case, without dots.
func branchWord(name string) string {
	return strings.Trim(strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			return r
		}
		return '-'
	}, strings.ToLower(name)), "-")
}

// waiting counts the teammate's waiting proposals of other apps than name.
func (s *Service) waiting(ctx context.Context, sb store.Sandbox, name string) (int, error) {
	list, err := s.Store.ApprovalsByKind(ctx, KindPublish, store.StatusPending, 500)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, a := range list {
		if p, err := ReadProposal(a); err == nil && p.TeammateID == sb.TeammateID && p.App.Name != name {
			n++
		}
	}
	return n, nil
}

// stale says why a waiting proposal can't be added as it is, or "".
func (s *Service) stale(ctx context.Context, a store.Approval, p *PublishPayload) (string, error) {
	if _, err := s.Store.Teammate(ctx, a.EnvironmentID, p.TeammateID); errors.Is(err, store.ErrNotFound) {
		return p.TeammateName + " is no longer a teammate here.", nil
	} else if err != nil {
		return "", err
	}
	list, err := s.Store.TeammateApps(ctx, a.EnvironmentID, p.TeammateID)
	if err != nil {
		return "", err
	}
	var now *store.App
	for i := range list {
		if list[i].Name == p.App.Name {
			now = &list[i]
		}
	}
	// What the teammate changes by itself, the program, doesn't make its proposal stale.
	same := now == nil && p.Before == nil || now != nil && p.Before != nil && (now.Same(*p.Before) || runsOnly(*now, *p.Before))
	if !same {
		return "The app changed after " + p.TeammateName + " proposed this.", nil
	}
	return "", nil
}

func (s *Service) proposed(ctx context.Context, a store.Approval) (*approvals.ProposedChange, error) {
	p, err := ReadProposal(a)
	if err != nil {
		return nil, err
	}
	after := studiorepo.AppViewOf(p.App)
	f := approvals.ProposedFile{Path: studiorepo.AppFile(p.App.Name), What: "App", Verb: approvals.Adds, Renderer: approvals.RenderApp,
		App: &approvals.AppChange{Name: p.App.Name, After: &after}}
	if p.Before != nil {
		before := studiorepo.AppViewOf(*p.Before)
		f.Verb, f.App.Before = approvals.Changes, &before
	}
	out := &approvals.ProposedChange{What: "App", Verb: f.Verb, By: p.TeammateName, On: p.SandboxName, Files: []approvals.ProposedFile{f}}
	if a.Status == store.StatusPending {
		if out.Stale, err = s.stale(ctx, a, p); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Moved refuses to add an app that changed after it was proposed.
type Moved struct{ Why string }

func (e Moved) Error() string { return e.Why + " Decline it, and the teammate can propose it again." }
func (e Moved) Unwrap() error { return store.ErrConflict }

func (s *Service) decide(ctx context.Context, a store.Approval, d integrations.Decision) error {
	p, err := ReadProposal(a)
	if err != nil {
		return err
	}
	status := store.StatusApproved
	var app store.App
	switch d.Action {
	case integrations.Allow:
		why, err := s.stale(ctx, a, p)
		if err != nil {
			return err
		}
		if why != "" {
			return Moved{why}
		}
		app = p.App
		app.EnvironmentID, app.TeammateID = a.EnvironmentID, p.TeammateID
		if err := studiorepo.CheckApp(&app); err != nil {
			return fmt.Errorf("%w: %v", integrations.ErrAction, err)
		}
		p.State = Added
	case integrations.Deny:
		status, p.State, p.Note = store.StatusDenied, Declined, strings.TrimSpace(d.Note)
	case integrations.Dismiss:
		status, p.State = store.StatusDismissed, Dismissed
	default:
		return fmt.Errorf("%w %q", integrations.ErrAction, d.Action)
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if err := s.Store.DecideApprovalPayload(ctx, a.EnvironmentID, a.ID, status, raw); err != nil {
		if now, rerr := s.Store.Approval(ctx, a.EnvironmentID, a.ID); rerr == nil && errors.Is(err, store.ErrNotFound) {
			if store.Replaced(now) {
				return store.ErrApprovalReplaced
			}
			return store.ErrApprovalDecided
		}
		return err
	}
	// The answer is taken first, so that one of two at once counts; a card whose app couldn't
	// be added waits again.
	if status == store.StatusApproved {
		if _, err := s.Set(ctx, app); err != nil {
			if rerr := s.Store.ReopenApproval(ctx, a); rerr != nil {
				s.log().Warn("apps: reopening a card whose app wasn't added", "approval", a.ID, "err", rerr)
			}
			return err
		}
	}
	s.publishApproval(a.EnvironmentID, a.ID)
	return nil
}

func (s *Service) outcome(_ context.Context, a store.Approval) (map[string]any, bool, error) {
	p, err := ReadProposal(a)
	if err != nil || p.State == "" {
		return nil, false, err
	}
	v := map[string]any{"status": p.State, "app": p.App.Name}
	if p.Note != "" {
		v["note"] = p.Note
	}
	return v, true, nil
}

// toolRemove is `studio app remove`: the teammate's app goes, at once or, where its file is
// gated, as a proposal.
func (s *Service) toolRemove(ctx context.Context, sb store.Sandbox, raw json.RawMessage) (any, error) {
	tm, a, err := s.mine(ctx, sb, raw)
	if err != nil {
		return nil, err
	}
	if studiorepo.SettingsInRepository(tm) {
		return s.proposeFiles(ctx, sb, a.Name, "Remove the app "+a.Title, "", func(read func(string) ([]byte, bool)) (map[string][]byte, error) {
			files := map[string][]byte{}
			for p := range studiorepo.FormatApp(a) {
				if _, ok := read(p); ok {
					files[p] = nil
				}
			}
			return files, nil
		})
	}
	if err := s.Drop(ctx, a); err != nil {
		return nil, err
	}
	return map[string]any{"app": a.Name, "status": "removed", "message": "The app is gone from Studio; its code and data stay where they are."}, nil
}
