package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/budget"
	"github.com/lukaskoebe/sandbox-studio/internal/chat"
	"github.com/lukaskoebe/sandbox-studio/internal/mcp"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// WatchMessenger writes the news of agents' MCP watches into the chats that started them, as
// Lead's plans write: after the turn that runs, starting the computer if it is off.
func (s *Server) WatchMessenger() mcp.Messenger { return watchMessenger{leadMessenger{s}} }

type watchMessenger struct{ lead leadMessenger }

// SendDeniedNote writes the user's note on a denied call as a declined suggestion's goes: it
// is their word, so it spends none of the teammate's turns of the day.
func (m watchMessenger) SendDeniedNote(ctx context.Context, env, chatID, note, approval, title string) error {
	return suggestSettings(m.lead).SendNote(ctx, env, chatID, note, chat.FromSuggestion{ID: approval, Title: title, Call: true})
}

// SendDeclinedNote writes the user's note on a declined proposal as a declined suggestion's.
func (m watchMessenger) SendDeclinedNote(ctx context.Context, env, chatID, note, approval, title string) error {
	return suggestSettings(m.lead).SendNote(ctx, env, chatID, note, chat.FromSuggestion{ID: approval, Title: title})
}

func (m watchMessenger) SendWatchNews(ctx context.Context, env, chatID, text string, from mcp.WatchFrom) error {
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
	// The news starts a turn without the user: it counts toward the teammate's turns of the
	// day, and past them goes to Home instead.
	if err := m.lead.s.spend(ctx, env, c.SandboxID, c.ID, budget.Watch); err != nil {
		return err
	}
	if err := m.lead.ready(ctx, env, c.SandboxID); err != nil {
		return err
	}
	launch, err := m.lead.s.chatLaunchFor(ctx, env, chatID)
	if err != nil {
		return err
	}
	p := chat.Prompt{Text: text, Watch: &chat.FromWatch{ID: from.ID, Server: from.Server, Tool: from.Tool, Event: from.Event}}
	_, _, err = chats.Enqueue(ctx, env, chatID, launch, p, nil)
	return err
}

// registerMCPWatches adds the agents' MCP watches (docs/design/mcp-scripting.md#watches): the
// list on a computer's and a server's page, and their Stop button.
func (s *Server) registerMCPWatches(api huma.API, tags []string) {
	type listIn struct {
		Env       string `path:"env" doc:"Environment ID"`
		SandboxID string `query:"sandboxId" doc:"Only this computer's"`
		MCPID     string `query:"mcpId" doc:"Only this MCP server's"`
		Live      bool   `query:"live" doc:"Only the ones that still run or wait for their card"`
		Limit     int    `query:"limit" minimum:"1" maximum:"500" default:"100"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "listMCPWatches", Method: http.MethodGet, Path: "/api/environments/{env}/mcp/watches", Tags: tags,
		Description: "The watches agents started with `studio mcp watch`, live ones first, then the ones that ended in the last week.",
	}, func(ctx context.Context, in *listIn) (*struct{ Body []mcp.ScriptWatch }, error) {
		svc, err := s.mcpService()
		if err != nil {
			return nil, err
		}
		list, err := svc.Watches(ctx, in.Env, store.WatchFilter{SandboxID: in.SandboxID, MCPID: in.MCPID, Live: in.Live}, in.Limit)
		return &struct{ Body []mcp.ScriptWatch }{list}, apiError(err)
	})

	type stopIn struct {
		Env string `path:"env" doc:"Environment ID"`
		ID  string `path:"id" doc:"Watch ID"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "stopMCPWatch", Method: http.MethodPost, Path: "/api/environments/{env}/mcp/watches/{id}/stop", Tags: tags,
		Description: "Stops a watch. Its agent isn't told; `studio mcp watches` shows it stopped.",
	}, func(ctx context.Context, in *stopIn) (*struct{ Body store.MCPWatch }, error) {
		svc, err := s.mcpService()
		if err != nil {
			return nil, err
		}
		w, err := svc.StopWatch(ctx, in.Env, in.ID)
		return &struct{ Body store.MCPWatch }{w}, apiError(err)
	})
}
