package api

import (
	"context"
	"errors"

	"github.com/lukaskoebe/sandbox-studio/internal/budget"
	"github.com/lukaskoebe/sandbox-studio/internal/chat"
	"github.com/lukaskoebe/sandbox-studio/internal/fallback"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// WhyFailed is retry.Service.Why: whether a chat's turn that ended with the error failure failed
// for its AI provider's limit or outage.
func (s *Server) WhyFailed(ctx context.Context, c store.Chat, failure string) (fallback.Failure, bool) {
	if s.Answers == nil {
		return fallback.Failure{}, false
	}
	host := ""
	if tm, err := s.Store.Teammate(ctx, c.EnvironmentID, c.TeammateID); err == nil {
		if p, err := s.Store.Provider(ctx, c.EnvironmentID, tm.ProviderID); err == nil {
			host = answersHost(p)
		}
	}
	return s.Answers.Why(c.SandboxID, host, failure)
}

// SendRetry is retry.Service.Send: it writes a prompt into a chat again, starting its computer if it
// is off, as a reminder goes.
func (s *Server) SendRetry(ctx context.Context, env, chatID string, p chat.Prompt, claim func(context.Context) error) error {
	chats, err := s.chats()
	if err != nil {
		return err
	}
	c, err := s.Store.Chat(ctx, env, chatID)
	if err != nil {
		return err
	}
	if err := (leadMessenger{s}).ready(ctx, env, c.SandboxID); err != nil {
		return err
	}
	launch, err := s.chatLaunchFor(ctx, env, chatID)
	if err != nil {
		return err
	}
	if p.Next != nil && !p.Next.Applied { // the user may have taken its own steps from it since
		tm, err := s.Store.Teammate(ctx, env, c.TeammateID)
		if err != nil {
			return err
		}
		if tm.OnItsOwn != store.OwnActs {
			return errors.New("the teammate no longer takes steps on its own")
		}
	}
	if err := claim(ctx); err != nil {
		return err
	}
	if err := s.spend(ctx, env, c.SandboxID, budget.Retry); err != nil {
		return err
	}
	_, _, err = chats.Enqueue(ctx, env, chatID, launch, p, nil)
	return err
}
