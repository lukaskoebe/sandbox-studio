package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/chat"
	"github.com/lukaskoebe/sandbox-studio/internal/nextstep"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// How far a teammate goes without the user, and the turns it starts itself
// (docs/teammates.md#on-its-own).

// StepMessenger starts the next steps agents set with `studio next`, as reminders go: after the
// turn that runs, starting the computer if it is off.
func (s *Server) StepMessenger() nextstep.Messenger { return stepMessenger{s} }

type stepMessenger struct{ s *Server }

func (m stepMessenger) SendNext(ctx context.Context, env, chatID, text string, from chat.FromNext) error {
	chats, err := m.s.chats()
	if err != nil {
		return err
	}
	c, err := m.s.Store.Chat(ctx, env, chatID)
	if err != nil {
		return err
	}
	if c.State == store.ChatTerminal {
		return errors.New("the chat runs in a terminal")
	}
	if err := (leadMessenger{m.s}).ready(ctx, env, c.SandboxID); err != nil {
		return err
	}
	launch, err := m.s.chatLaunchFor(ctx, env, chatID)
	if err != nil {
		return err
	}
	// The computer may have taken minutes to start: the level decides as it is now.
	if !from.Applied {
		tm, err := m.s.Store.Teammate(ctx, env, c.TeammateID)
		if err != nil {
			return err
		}
		if tm.OnItsOwn != store.OwnActs {
			return nextstep.ErrLevel
		}
	}
	_, _, err = chats.Enqueue(ctx, env, chatID, launch, chat.Prompt{Text: text, Next: &from}, nil)
	return err
}

func (m stepMessenger) SendNote(ctx context.Context, env, chatID, text string, from chat.FromSuggestion) error {
	return suggestSettings(m).SendNote(ctx, env, chatID, text, from)
}

func (m stepMessenger) UnqueueNext(ctx context.Context, env, teammateID string) []chat.FromNext {
	if m.s.Chats == nil {
		return nil
	}
	return m.s.Chats.UnqueueNext(ctx, env, teammateID)
}

// registerOnItsOwn adds the setting and the way to switch it off.
func (s *Server) registerOnItsOwn(api huma.API) {
	type setIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"Teammate ID"`
		Body struct {
			Level *string `json:"level,omitempty" enum:",suggests,acts" doc:"How far it goes without you: empty for off, suggests or acts; left out to keep it"`
			Turns *int    `json:"turns,omitempty" minimum:"1" maximum:"100" doc:"At acts, how many steps of its own it starts in a day; left out to keep it"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "setTeammateOnItsOwn", Method: http.MethodPut, Path: "/api/environments/{env}/teammates/{id}/on-its-own", Tags: []string{"teammates"},
		Description: "Sets how far the teammate goes without the user. Off, the default: it starts nothing itself. suggests: its agent may propose the " +
			"next step of a chat with `studio next`, a card whose Apply starts it. acts: that step starts once the running turn ended, up to `turns` a day, " +
			"which also count toward its turns of the day and its share of the week; and in turns nobody started, what nothing allows is refused at once and " +
			"recorded, instead of waiting for an answer. Off drops the steps that wait. teammate.yaml carries the level, as on-its-own:, a gated setting the " +
			"teammate can't change itself; `turns` stays in Studio.",
	}, func(ctx context.Context, in *setIn) (*struct{ Body store.Teammate }, error) {
		t, err := s.setOnItsOwn(ctx, in.Env, in.ID, in.Body.Level, in.Body.Turns)
		if err != nil {
			return nil, apiError(err)
		}
		return &struct{ Body store.Teammate }{t}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "stopTeammateOnItsOwn", Method: http.MethodDelete, Path: "/api/environments/{env}/teammates/{id}/on-its-own", Tags: []string{"teammates"},
		Description: "Turns off that the teammate goes on without the user, and drops the steps that wait, queued or proposed. The turn that runs goes on: " +
			"cancelChat stops it. It only makes Studio stricter about what the agent starts, so a paired device needs no passkey check for it.",
	}, func(ctx context.Context, in *teammatePath) (*struct{ Body store.Teammate }, error) {
		t, err := s.setOnItsOwn(ctx, in.Env, in.ID, new(store.OwnOff), nil)
		if err != nil {
			return nil, apiError(err)
		}
		return &struct{ Body store.Teammate }{t}, nil
	})
}

// setOnItsOwn sets the teammate's level and own turns a day, as the user: the level into
// teammate.yaml where its settings live in its repository. The steps that wait follow it.
func (s *Server) setOnItsOwn(ctx context.Context, env, id string, level *string, turns *int) (store.Teammate, error) {
	if err := s.checkEnvironment(ctx, env); err != nil {
		return store.Teammate{}, err
	}
	var t store.Teammate
	if err := s.settingsEdit(ctx, env, []string{id}, func(ctx context.Context) error {
		var err error
		t, err = s.Store.SetTeammateOnItsOwn(ctx, env, id, level, turns)
		return err
	}); err != nil {
		return store.Teammate{}, err
	}
	if s.NextSteps != nil && level != nil {
		s.NextSteps.Changed(context.WithoutCancel(ctx), env, id)
	}
	s.publishTeammates(env)
	return t, nil
}

// atMostSuggests is the level a copy or an import gives a teammate that had level: what acts by
// itself is for the user to turn on where it now works.
func atMostSuggests(level string) string {
	if level == store.OwnActs {
		return store.OwnSuggests
	}
	return level
}
