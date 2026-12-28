package api

import (
	"context"
	"errors"

	"github.com/lukaskoebe/sandbox-studio/internal/budget"
	"github.com/lukaskoebe/sandbox-studio/internal/chat"
	"github.com/lukaskoebe/sandbox-studio/internal/peers"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// PeerMessenger writes teammates' questions and answers into chats (internal/peers), as a job's
// news goes: after the turn that runs, starting the computer if it is off, and counted toward the
// turns of the teammate that reads it.
func (s *Server) PeerMessenger() peers.Messenger { return peerMessenger{leadMessenger{s}} }

type peerMessenger struct{ lead leadMessenger }

func (m peerMessenger) Ask(ctx context.Context, env, sandboxID, chatID, title, text string, from chat.FromPeer) (string, error) {
	if chatID != "" {
		return chatID, m.Tell(ctx, env, chatID, text, from, nil)
	}
	if err := m.lead.s.spend(ctx, env, sandboxID, chatID, budget.Ask); err != nil {
		return "", err
	}
	return m.lead.start(ctx, env, sandboxID, title, chat.Prompt{Text: text, Peer: &from})
}

func (m peerMessenger) Tell(ctx context.Context, env, chatID, text string, from chat.FromPeer, sent func()) error {
	chats, err := m.lead.s.chats()
	if err != nil {
		return err
	}
	c, err := m.lead.s.Store.Chat(ctx, env, chatID)
	if err != nil {
		return err
	}
	if c.State == store.ChatTerminal {
		return errors.New("the thread runs in a terminal, so Studio can't write in it")
	}
	if err := m.lead.s.spend(ctx, env, c.SandboxID, c.ID, budget.Ask); err != nil {
		return err
	}
	if err := m.lead.ready(ctx, env, c.SandboxID); err != nil {
		return err
	}
	launch, err := m.lead.s.chatLaunchFor(ctx, env, chatID)
	if err != nil {
		return err
	}
	_, _, err = chats.Enqueue(ctx, env, chatID, launch, chat.Prompt{Text: text, Peer: &from}, sent)
	return err
}
