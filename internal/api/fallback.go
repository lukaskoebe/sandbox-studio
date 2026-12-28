package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/chat"
	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/fallback"
	"github.com/lukaskoebe/sandbox-studio/internal/harness"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/teammates"
)

// FallbackView is a teammate's fallback as the API gives it.
type FallbackView struct {
	ProviderID string     `json:"providerId" doc:"The AI provider; empty when the teammate has no fallback"`
	Model      string     `json:"model" doc:"The model; empty for an OpenAI-compatible provider's own"`
	Until      *time.Time `json:"until,omitempty" doc:"Set while the teammate's chats run on it: until when, after which the next message tries its own model again"`
	Reason     string     `json:"reason,omitempty" doc:"With until: why, such as that the provider reached its limit"`
}

func fallbackView(f store.Fallback) FallbackView {
	v := FallbackView{ProviderID: f.ProviderID, Model: f.Model}
	if f.Active(time.Now()) {
		v.Until, v.Reason = &f.Until, f.Reason
	}
	return v
}

// registerFallback adds a teammate's fallback: the model its chats go on with while its own
// provider is at a limit or down (docs/teammates.md#fallback).
func (s *Server) registerFallback(api huma.API) {
	const path = "/api/environments/{env}/teammates/{id}/fallback"
	view := func(ctx context.Context, env, id string) (*struct{ Body FallbackView }, error) {
		if _, err := s.Store.Teammate(ctx, env, id); err != nil {
			return nil, apiError(err)
		}
		f, err := s.Store.TeammateFallback(ctx, env, id)
		return &struct{ Body FallbackView }{fallbackView(f)}, apiError(err)
	}
	huma.Register(api, huma.Operation{
		OperationID: "getTeammateFallback", Method: http.MethodGet, Path: path, Tags: []string{"teammates"},
		Description: "The model the teammate's chats go on with while its own AI provider is at a limit or down, and whether they do now.",
	}, func(ctx context.Context, in *teammatePath) (*struct{ Body FallbackView }, error) {
		return view(ctx, in.Env, in.ID)
	})

	type setIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"Teammate ID"`
		Body struct {
			ProviderID string `json:"providerId" maxLength:"64" doc:"A provider that runs the teammate's harness, its own included; empty for no fallback"`
			Model      string `json:"model" maxLength:"128" doc:"The model; empty for an OpenAI-compatible provider's own"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "setTeammateFallback", Method: http.MethodPut, Path: path, Tags: []string{"teammates"},
		Description: "Sets the model the teammate's chats go on with while its own AI provider is at a limit or down. " +
			"422 for a provider that can't run the teammate's harness or can't run chats.",
	}, func(ctx context.Context, in *setIn) (*struct{ Body FallbackView }, error) {
		tm, err := s.Store.Teammate(ctx, in.Env, in.ID)
		if err != nil {
			return nil, apiError(err)
		}
		f := store.Fallback{ProviderID: in.Body.ProviderID, Model: strings.TrimSpace(in.Body.Model)}
		if err := s.checkFallback(ctx, tm, f); err != nil {
			return nil, err
		}
		if err := s.Store.SetTeammateFallback(ctx, tm.ID, f); err != nil {
			return nil, apiError(err)
		}
		s.teammateChanged(tm)
		return view(ctx, in.Env, in.ID)
	})

	huma.Register(api, huma.Operation{
		OperationID: "endTeammateFallback", Method: http.MethodDelete, Path: path + "/use", Tags: []string{"teammates"},
		Description: "Ends the use of the teammate's fallback now: its chats' next messages try its own model again.",
	}, func(ctx context.Context, in *teammatePath) (*struct{ Body FallbackView }, error) {
		tm, err := s.Store.Teammate(ctx, in.Env, in.ID)
		if err != nil {
			return nil, apiError(err)
		}
		if err := s.Store.UseTeammateFallback(ctx, tm.ID, time.Time{}, ""); err != nil {
			return nil, apiError(err)
		}
		s.teammateChanged(tm)
		return view(ctx, in.Env, in.ID)
	})
}

func (s *Server) teammateChanged(tm store.Teammate) {
	s.Bus.Publish(events.Event{Topic: events.TopicTeammates, EnvironmentID: tm.EnvironmentID, ID: tm.ID})
}

// checkFallback refuses a fallback a chat of tm couldn't go on with: a session belongs to its
// harness, so another harness's provider is none.
func (s *Server) checkFallback(ctx context.Context, tm store.Teammate, f store.Fallback) error {
	if f.ProviderID == "" {
		return nil
	}
	refuse := func(format string, args ...any) error {
		return huma.Error422UnprocessableEntity(fmt.Sprintf(format, args...))
	}
	p, err := s.Store.Provider(ctx, tm.EnvironmentID, f.ProviderID)
	if err != nil {
		return refuse("there is no such AI provider")
	}
	if !teammates.Supports(p.Kind, tm.Harness) {
		return refuse("provider %s can't run %s, the harness of %s", p.Name, tm.Harness, tm.Name)
	}
	if teammates.TerminalOnly(p.Kind) || p.Kind == teammates.KindClaudeSubscription {
		return refuse("provider %s is a Claude subscription, which can't be a fallback", p.Name)
	}
	if f.Model == "" && p.Kind != teammates.KindOpenAICompatible {
		return refuse("choose the model of provider %s to go on with", p.Name)
	}
	if f.Model != "" {
		if err := teammates.CheckModel(f.Model); err != nil {
			return refuse("%s", err)
		}
	}
	if own, err := s.Store.Provider(ctx, tm.EnvironmentID, tm.ProviderID); err == nil {
		if h, ok := harness.Lookup(tm.Harness); ok && harness.ChatModel(h, harness.Provider{Kind: own.Kind}, harness.DefaultModel(harness.Teammate{Model: tm.Model}, harness.Provider{Model: own.Model})) == "" {
			// A session keeps the model it ran on last, and only a named one brings it back.
			return refuse("choose the model of %s first, so that its chats can go back to it", tm.Name)
		}
	}
	if f.ProviderID == tm.ProviderID && harness.DefaultModel(harness.Teammate{Model: tm.Model}, harness.Provider{Model: p.Model}) ==
		harness.DefaultModel(harness.Teammate{Model: f.Model}, harness.Provider{Model: p.Model}) {
		return refuse("that is the model %s runs on already", tm.Name)
	}
	return nil
}

// onFallback is tm as a session on its fallback sees it.
func onFallback(tm store.Teammate, f store.Fallback) store.Teammate {
	tm.ProviderID, tm.Model, tm.Models = f.ProviderID, f.Model, []string{}
	return tm
}

// FallBack is chat.Service.Fallback: what a turn the agent ended with the error failure goes on
// with; stalled says that Studio stopped it, as its provider doesn't answer. The teammate's other chats start on the fallback too, until the provider may serve again.
func (s *Server) FallBack(ctx context.Context, c store.Chat, failure string, stalled bool) (chat.Switch, bool) {
	none := chat.Switch{}
	if s.Answers == nil || c.TeammateID == "" || c.HarnessID != "" { // it stands in for the default alone
		return none, false
	}
	tm, err := s.Store.Teammate(ctx, c.EnvironmentID, c.TeammateID)
	if err != nil {
		return none, false
	}
	f, err := s.Store.TeammateFallback(ctx, c.EnvironmentID, tm.ID)
	if err != nil || f.ProviderID == "" {
		return none, false
	}
	own, err := s.Store.Provider(ctx, c.EnvironmentID, tm.ProviderID)
	if err != nil {
		return none, false
	}
	why, ok := s.Answers.Why(c.SandboxID, answersHost(own), failure)
	if stalled && !ok { // another chat heard from the same host since, such as from the fallback
		why, ok = fallback.Failure{For: fallback.OutageFor}, true
	}
	if !ok {
		return none, false
	}
	sb, err := s.Store.Sandbox(ctx, c.EnvironmentID, c.SandboxID)
	if err != nil || s.checkFallback(ctx, tm, f) != nil { // the teammate changed since it was set
		return none, false
	}
	launch, err := s.fallbackLaunch(ctx, sb, tm, f)
	if err != nil {
		s.Log.Warn("a teammate's fallback can't run", "teammate", tm.ID, "err", err)
		return none, false
	}
	reason := own.Name + " " + why.What()
	now := time.Now()
	if !f.Active(now) {
		f.Until = now.Add(why.For)
		if err := s.Store.UseTeammateFallback(ctx, tm.ID, f.Until, reason); err != nil {
			s.Log.Warn("a teammate's fallback", "teammate", tm.ID, "err", err)
			return none, false
		}
		s.teammateChanged(tm)
	}
	other, err := s.Store.Provider(ctx, c.EnvironmentID, f.ProviderID)
	if err != nil {
		return none, false
	}
	on := launch.ModelName
	if other.ID != own.ID {
		on += " of " + other.Name
	}
	return chat.Switch{Launch: launch, Text: fmt.Sprintf("%s. Going on with %s, until %s.", reason, on, clockOf(f.Until, now))}, true
}

// clockOf is t in Studio's time, with the day when it isn't today.
func clockOf(t, now time.Time) string {
	t, now = t.In(time.Local), now.In(time.Local)
	if t.Format(time.DateOnly) != now.Format(time.DateOnly) {
		return t.Format("Mon 2 Jan 15:04")
	}
	return t.Format("15:04")
}

// Stalled is told that a provider has only failed a sandbox's requests for a while
// (fallback.Watch.Stalled). An agent that goes on trying is stopped, if its teammate has a
// fallback for it.
func (s *Server) Stalled(envID, sandboxID, host string, why fallback.Failure) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	sb, err := s.Store.Sandbox(ctx, envID, sandboxID)
	if err != nil || sb.TeammateID == "" || s.Chats == nil {
		return
	}
	tm, err := s.Store.Teammate(ctx, envID, sb.TeammateID)
	if err != nil {
		return
	}
	f, err := s.Store.TeammateFallback(ctx, envID, tm.ID)
	if err != nil || f.ProviderID == "" || s.checkFallback(ctx, tm, f) != nil {
		return
	}
	own, err := s.Store.Provider(ctx, envID, tm.ProviderID)
	if err != nil || answersHost(own) != host {
		return
	}
	if _, err := s.fallbackLaunch(ctx, sb, tm, f); err != nil {
		return
	}
	s.Chats.Stalled(sandboxID, fallback.StalledAfter, own.Name+" "+why.What())
}

// answersHost is the host the gateway sees a provider's answers from.
func answersHost(p store.Provider) string {
	if p.Kind == teammates.KindOpenAICompatible {
		if e, err := teammates.ParseBaseURL(p.BaseURL); err == nil {
			if u, err := url.Parse(e.Guest); err == nil {
				return u.Hostname()
			}
		}
	}
	return teammates.HostOf(p.Kind)
}

// fallbackLaunch plans a chat's agent on tm's fallback.
func (s *Server) fallbackLaunch(ctx context.Context, sb store.Sandbox, tm store.Teammate, f store.Fallback) (chat.Launch, error) {
	plan, err := s.planSessionOf(ctx, sb, onFallback(tm, f))
	if err != nil {
		return chat.Launch{}, err
	}
	if err := s.claudeCode(ctx, sb, plan.harness.Name()); err != nil {
		return chat.Launch{}, err
	}
	launch := launchOf(plan)
	launch.Provider, launch.Fallback, launch.Alone = f.ProviderID, true, true
	// Said outright: a session that another provider's model began keeps that model's name.
	launch.Model = launch.DefaultModel
	return launch, nil
}
