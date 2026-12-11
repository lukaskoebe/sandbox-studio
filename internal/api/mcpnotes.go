package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/mcp"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// registerMCPNotes adds a tool's note (docs/mcp.md#notes-on-tools), which Studio adds to the
// tool's description for every agent, and Restart of a server whose calls fail
// (docs/mcp.md#a-failing-server).
func (s *Server) registerMCPNotes(api huma.API, tags []string) {
	type noteIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"MCP server ID"`
		Name string `path:"name" doc:"Tool name"`
		Body struct {
			// Note is the user's only: agents reach no route of this API, and suggest one.
			Note string `json:"note" maxLength:"1000" doc:"The note, plain text: Studio keeps it on one line, without characters a person can't see, at most 300 characters. Empty clears it"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "setMCPToolNote", Method: http.MethodPut, Path: "/api/environments/{env}/mcp/{id}/tools/{name}/note", Tags: tags,
		Description: "Sets the user's note on a tool, such as always create tickets in English, or clears it with an empty one. Studio adds the note to the " +
			"tool's description wherever an agent lists the server's tools: tools/list through Studio and studio mcp. Answers the tool as listMCPTools has it; " +
			"422 for a note longer than 300 characters.",
	}, func(ctx context.Context, in *noteIn) (*struct{ Body store.MCPTool }, error) {
		_, m, err := s.mcpServer(ctx, in.Env, in.ID)
		if err != nil {
			return nil, err
		}
		if _, err := s.setToolNote(ctx, in.Env, m.ID, in.Name, in.Body.Note, store.MCPNoteManual, nil); err != nil {
			return nil, httpError(err)
		}
		t, err := s.Store.MCPTool(ctx, m.ID, in.Name)
		return &struct{ Body store.MCPTool }{t}, apiError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "restartMCPServer", Method: http.MethodPost, Path: "/api/environments/{env}/mcp/{id}/restart", Tags: tags,
		Description: "Restarts a server: a package server's processes in its broker VM end, and the next call starts them again; a remote server's " +
			"sessions close, and the next call connects again. Either way its failing state (failing) clears and the count of failed calls starts over. " +
			"409 while an install runs, 422 for a server that is off.",
	}, func(ctx context.Context, in *mcpPath) (*struct{ Body MCPServerView }, error) {
		svc, m, err := s.mcpServer(ctx, in.Env, in.ID)
		if err != nil {
			return nil, err
		}
		if err := svc.Restart(ctx, m); err != nil {
			return nil, mcpError(err)
		}
		v, err := s.mcpView(ctx, m)
		return &struct{ Body MCPServerView }{v}, apiError(err)
	})
}

// setToolNote is the MCP server page's note of one tool, which applying a suggested note makes
// too: the note cleaned (mcp.CleanNote), its write made by commit (nil: on its own), and open
// pages told. It returns the note as written.
func (s *Server) setToolNote(ctx context.Context, env, mcpID, name, note, source string, commit func(store.Write) error) (string, error) {
	svc, m, err := s.mcpServer(ctx, env, mcpID)
	if err != nil {
		return "", err
	}
	clean, err := mcp.CleanNote(note)
	if err != nil {
		return "", mcpError(err)
	}
	write := func(ctx context.Context, tx store.Tx) error {
		return store.SetMCPToolNoteTx(ctx, tx, m.ID, name, clean, source)
	}
	if commit == nil {
		commit = func(w store.Write) error { return s.Store.Commit(ctx, w) }
	}
	if err := commit(write); err != nil {
		return "", err
	}
	svc.NoteChanged(env, m.ID)
	return clean, nil
}
