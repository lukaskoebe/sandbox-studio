package api

import (
	"context"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/chat"
	"github.com/lukaskoebe/sandbox-studio/internal/reminders"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// ReminderMessenger writes the agents' reminders into their chats, as an MCP watch's news goes:
// after the turn that runs, starting the computer if it is off. The reminders service counts
// the turn first, and claims the reminder once the computer is ready: one cancelled while it
// started writes nothing.
func (s *Server) ReminderMessenger() reminders.Messenger { return reminderMessenger{leadMessenger{s}} }

type reminderMessenger struct{ lead leadMessenger }

func (m reminderMessenger) SendReminder(ctx context.Context, env, chatID string, claim func(context.Context) (string, chat.FromReminder, error)) error {
	chats, err := m.lead.s.chats()
	if err != nil {
		return err
	}
	c, err := m.lead.s.Store.Chat(ctx, env, chatID)
	if err != nil {
		return err
	}
	if c.State == store.ChatTerminal {
		return reminders.ErrTerminal
	}
	if err := m.lead.ready(ctx, env, c.SandboxID); err != nil {
		return err
	}
	launch, err := m.lead.s.chatLaunchFor(ctx, env, chatID)
	if err != nil {
		return err
	}
	// The computer may have taken minutes to start, and a reminder been cancelled meanwhile
	// (or dropped, its chat handed to the terminal): claim leaves out the ones that aren't
	// pending, and refuses when none is.
	text, from, err := claim(ctx)
	if err != nil {
		return err
	}
	_, _, err = chats.Enqueue(ctx, env, chatID, launch, chat.Prompt{Text: text, Reminder: &from}, nil)
	return err
}

// dropReminders drops the reminders of a chat that went to the terminal, where Studio can't
// write.
func (s *Server) dropReminders(ctx context.Context, env, chatID string) {
	if s.Reminders == nil {
		return
	}
	if c, err := s.Store.Chat(ctx, env, chatID); err == nil && c.State == store.ChatTerminal {
		s.Reminders.DropChat(context.WithoutCancel(ctx), c)
	}
}

// registerReminders adds the agents' reminders (docs/design/scheduled-tasks.md#reminders):
// the list in a chat, on a computer's page and in Activity, and their Cancel button.
func (s *Server) registerReminders(api huma.API) {
	tags := []string{"chats"}
	type listIn struct {
		Env       string `path:"env" doc:"Environment ID"`
		SandboxID string `query:"sandboxId" doc:"Only this computer's"`
		ChatID    string `query:"chatId" doc:"Only this chat's"`
		Live      bool   `query:"live" doc:"Only the ones still to come"`
		Limit     int    `query:"limit" minimum:"1" maximum:"500" default:"100"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "listReminders", Method: http.MethodGet, Path: "/api/environments/{env}/reminders", Tags: tags,
		Description: "The reminders agents set with `studio remind`, pending ones first, soonest first, then the ones that ended in " +
			"the last week, newest first.",
	}, func(ctx context.Context, in *listIn) (*struct{ Body []store.Reminder }, error) {
		list, err := s.Store.Reminders(ctx, in.Env, store.ReminderFilter{SandboxID: in.SandboxID, ChatID: in.ChatID, Live: in.Live,
			EndedSince: time.Now().Add(-7 * 24 * time.Hour)}, in.Limit)
		return &struct{ Body []store.Reminder }{list}, apiError(err)
	})

	type cancelIn struct {
		Env string `path:"env" doc:"Environment ID"`
		ID  string `path:"id" doc:"Reminder ID"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "cancelReminder", Method: http.MethodPost, Path: "/api/environments/{env}/reminders/{id}/cancel", Tags: tags,
		Description: "Cancels a pending reminder; one that ended stays as it is. Its agent isn't told; `studio remind` shows none set.",
	}, func(ctx context.Context, in *cancelIn) (*struct{ Body store.Reminder }, error) {
		if s.Reminders == nil {
			return nil, huma.Error503ServiceUnavailable("reminders are not available")
		}
		r, err := s.Reminders.Cancel(ctx, in.Env, in.ID)
		return &struct{ Body store.Reminder }{r}, apiError(err)
	})
}
