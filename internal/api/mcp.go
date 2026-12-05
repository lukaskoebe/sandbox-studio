package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/mcp"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// MCPServerView is an MCP server Studio owns, as Settings → MCP servers shows it.
type MCPServerView struct {
	store.MCPServer
	Endpoint   string         `json:"endpoint" doc:"Where its computers reach it: https://mcp.studio.internal/<slug>"`
	URL        string         `json:"url" doc:"The server's own URL, secret parts as asterisks"`
	Transport  string         `json:"transport" enum:"streamable-http,sse"`
	Fields     []MCPFieldView `json:"fields" doc:"The values the server's setup takes"`
	SandboxIDs []string       `json:"sandboxIds" doc:"The computers it is assigned to, when assignAll is false"`
	Tools      MCPToolCounts  `json:"tools"`
}

// MCPFieldView is one field of a server's setup and its value; a secret field's value stays in
// the vault.
type MCPFieldView struct {
	mcp.SetupField
	Value    string `json:"value,omitempty" doc:"The value of a field that isn't secret"`
	SecretID string `json:"secretId,omitempty" doc:"The studio-only secret a secret field takes its value from"`
}

// MCPToolCounts counts a server's tools by policy, those still listed.
type MCPToolCounts struct {
	Allow   int `json:"allow"`
	Review  int `json:"review"`
	Off     int `json:"off"`
	Changed int `json:"changed" doc:"New or changed tools whose mcp.tools card the user hasn't answered"`
}

// MCPParsed is custom JSON as Studio reads it, for the setup form.
type MCPParsed struct {
	Slug        string      `json:"slug" doc:"The name Studio suggests"`
	Title       string      `json:"title"`
	Description string      `json:"description,omitempty"`
	Remotes     []MCPRemote `json:"remotes"`
}

// MCPRemote is one way to reach a server, of a server.json's remotes.
type MCPRemote struct {
	Transport string           `json:"transport" enum:"streamable-http,sse"`
	URL       string           `json:"url" doc:"The URL, {field} parts filled in from fields"`
	Fields    []mcp.SetupField `json:"fields"`
	Given     []string         `json:"given" doc:"Fields whose value the JSON held, such as a Claude-style entry's literal headers: they need no value in createMCPServer"`
}

// SandboxMCP is what a computer has of the MCP servers Studio owns.
type SandboxMCP struct {
	Servers []string `json:"servers" doc:"The slugs of the servers assigned to it"`
	Hash    string   `json:"hash" doc:"Names this set of servers"`
	// RestartNeeded is set when a chat agent or harness session started with another set.
	RestartNeeded bool     `json:"restartNeeded" doc:"A chat agent or harness session of the computer started with another set of servers: Restart to apply"`
	Stale         []string `json:"stale" doc:"Those agents and sessions: chat:<chat ID> or session:<session name>"`
}

type mcpPath struct {
	Env string `path:"env" doc:"Environment ID"`
	ID  string `path:"id" doc:"MCP server ID"`
}

func (s *Server) mcpService() (*mcp.Service, error) {
	if s.MCP == nil {
		return nil, huma.Error501NotImplemented("this Studio serves no MCP servers")
	}
	return s.MCP, nil
}

func (s *Server) mcpView(ctx context.Context, m store.MCPServer) (MCPServerView, error) {
	v := MCPServerView{MCPServer: m, Endpoint: mcp.URL(m.Slug), URL: mcp.DisplayURL(m), Fields: []MCPFieldView{}, SandboxIDs: []string{}}
	if r, err := mcp.RemoteOf(m); err == nil {
		v.Transport = r.Type
		for _, f := range r.Fields() {
			fv := MCPFieldView{SetupField: f}
			if f.Secret {
				fv.SecretID = m.Secrets[f.Name]
			} else {
				fv.Value = m.FieldValues[f.Name]
			}
			v.Fields = append(v.Fields, fv)
		}
	}
	if !m.AssignAll {
		ids, err := s.Store.MCPAssignments(ctx, m.ID)
		if err != nil {
			return v, err
		}
		v.SandboxIDs = append(v.SandboxIDs, ids...)
	}
	tools, err := s.Store.MCPTools(ctx, m.ID)
	if err != nil {
		return v, err
	}
	for _, t := range tools {
		if t.State == store.MCPToolRemoved {
			continue
		}
		switch t.Policy {
		case store.MCPAllow:
			v.Tools.Allow++
		case store.MCPReview:
			v.Tools.Review++
		case store.MCPOff:
			v.Tools.Off++
		}
		if t.State == store.MCPToolChanged {
			v.Tools.Changed++
		}
	}
	return v, nil
}

func (s *Server) mcpServer(ctx context.Context, env, id string) (*mcp.Service, store.MCPServer, error) {
	svc, err := s.mcpService()
	if err != nil {
		return nil, store.MCPServer{}, err
	}
	m, err := s.Store.MCPServer(ctx, env, id)
	return svc, m, apiError(err)
}

// mcpError maps the mcp package's errors on top of apiError's.
func mcpError(err error) error {
	if errors.Is(err, mcp.ErrInvalid) {
		return huma.Error422UnprocessableEntity(err.Error())
	}
	return apiError(err)
}

// registerMCP adds the endpoints of the MCP servers Studio owns (docs/mcp.md): setup from
// custom JSON, assignments, tool policies, a test and the call log. Approvals of their calls
// and tool changes are mcp.call and mcp.tools, decided like any other.
func (s *Server) registerMCP(api huma.API) {
	tags := []string{"mcp"}
	huma.Register(api, huma.Operation{
		OperationID: "listMCPServers", Method: http.MethodGet, Path: "/api/environments/{env}/mcp", Tags: tags,
		Description: "The MCP servers Studio owns in the environment. Computers reach each at its endpoint, with no credentials of their own.",
	}, func(ctx context.Context, in *envPath) (*struct{ Body []MCPServerView }, error) {
		if _, err := s.mcpService(); err != nil {
			return nil, err
		}
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		list, err := s.Store.MCPServers(ctx, in.Env)
		if err != nil {
			return nil, apiError(err)
		}
		out := []MCPServerView{}
		for _, m := range list {
			v, err := s.mcpView(ctx, m)
			if err != nil {
				return nil, apiError(err)
			}
			out = append(out, v)
		}
		return &struct{ Body []MCPServerView }{out}, nil
	})

	type parseIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		Body struct {
			JSON string `json:"json" maxLength:"65536" doc:"Custom JSON: a server.json with remotes, or a Claude-style mcpServers entry of type http or sse with url and headers"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "parseMCPServer", Method: http.MethodPost, Path: "/api/environments/{env}/mcp/parse", Tags: tags,
		Description: "Reads custom JSON without storing anything: the name it suggests, and the fields each remote takes, for the setup form. Values the JSON held are never echoed.",
	}, func(ctx context.Context, in *parseIn) (*struct{ Body MCPParsed }, error) {
		if _, err := s.mcpService(); err != nil {
			return nil, err
		}
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		p, err := mcp.ParseCustom([]byte(in.Body.JSON))
		if err != nil {
			return nil, mcpError(err)
		}
		out := MCPParsed{Slug: p.Slug, Title: p.Title, Description: p.Server.Description, Remotes: []MCPRemote{}}
		for _, r := range p.Server.Remotes {
			mr := MCPRemote{Transport: r.Type, URL: r.URL, Fields: r.Fields(), Given: []string{}}
			if mr.Fields == nil {
				mr.Fields = []mcp.SetupField{}
			}
			for _, f := range mr.Fields {
				if _, ok := p.Values[f.Name]; ok {
					mr.Given = append(mr.Given, f.Name)
				}
			}
			out.Remotes = append(out.Remotes, mr)
		}
		return &struct{ Body MCPParsed }{out}, nil
	})

	type createIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		Body struct {
			JSON       string            `json:"json" maxLength:"65536" doc:"Custom JSON, as parseMCPServer reads it"`
			Slug       string            `json:"slug,omitempty" maxLength:"32" doc:"The server's name in the harnesses and its path; omit it for the one parseMCPServer suggests"`
			Title      string            `json:"title,omitempty" maxLength:"200"`
			Remote     int               `json:"remote,omitempty" minimum:"0" doc:"Which of the remotes to use"`
			Values     map[string]string `json:"values,omitempty" writeOnly:"true" doc:"The fields' values. A secret field's value goes into the vault as a studio-only secret and never comes back."`
			SecretIDs  map[string]string `json:"secretIds,omitempty" doc:"Existing secrets of the environment for secret fields, by field, instead of values"`
			AssignAll  *bool             `json:"assignAll,omitempty" doc:"Every agent and plain computer of the environment gets it, present and future; the default"`
			SandboxIDs []string          `json:"sandboxIds,omitempty" maxItems:"500" doc:"With assignAll false: the computers that get it"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "createMCPServer", Method: http.MethodPost, Path: "/api/environments/{env}/mcp", Tags: tags,
		DefaultStatus: http.StatusCreated,
		Description: "Sets a server up: Studio connects with the values given and lists its tools, and refuses with 422 if it can't. " +
			"Read-only tools start allowed, every other at review. Assigned computers get it with their next config, in moments for a running one; " +
			"harnesses that are running pick it up on a restart.",
	}, func(ctx context.Context, in *createIn) (*struct{ Body MCPServerView }, error) {
		svc, err := s.mcpService()
		if err != nil {
			return nil, err
		}
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		p, err := mcp.ParseCustom([]byte(in.Body.JSON))
		if err != nil {
			return nil, mcpError(err)
		}
		all := in.Body.AssignAll == nil || *in.Body.AssignAll
		if err := s.checkMCPSandboxes(ctx, in.Env, in.Body.SandboxIDs); err != nil {
			return nil, err
		}
		m, err := svc.Create(ctx, s.Vault, mcp.Setup{EnvironmentID: in.Env, Parsed: p, Slug: in.Body.Slug, Title: in.Body.Title, Remote: in.Body.Remote,
			Values: in.Body.Values, SecretIDs: in.Body.SecretIDs, AssignAll: all, SandboxIDs: in.Body.SandboxIDs})
		if err != nil {
			return nil, mcpError(err)
		}
		v, err := s.mcpView(ctx, m)
		return &struct{ Body MCPServerView }{v}, apiError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "getMCPServer", Method: http.MethodGet, Path: "/api/environments/{env}/mcp/{id}", Tags: tags,
	}, func(ctx context.Context, in *mcpPath) (*struct{ Body MCPServerView }, error) {
		_, m, err := s.mcpServer(ctx, in.Env, in.ID)
		if err != nil {
			return nil, err
		}
		v, err := s.mcpView(ctx, m)
		return &struct{ Body MCPServerView }{v}, apiError(err)
	})

	type patchIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"MCP server ID"`
		Body struct {
			Title     *string           `json:"title,omitempty" maxLength:"200"`
			Off       *bool             `json:"off,omitempty" doc:"Turns the server off, or on again: its computers lose it, and Studio calls it no more"`
			Values    map[string]string `json:"values,omitempty" writeOnly:"true" doc:"New field values; a secret field's replaces its secret's value, and an empty one clears a field that isn't required"`
			SecretIDs map[string]string `json:"secretIds,omitempty" doc:"Other secrets of the environment for secret fields, by field"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "updateMCPServer", Method: http.MethodPatch, Path: "/api/environments/{env}/mcp/{id}", Tags: tags,
		Description: "New values or secrets are tried first: Studio connects with them and lists the tools, and changes nothing if that fails (422).",
	}, func(ctx context.Context, in *patchIn) (*struct{ Body MCPServerView }, error) {
		svc, m, err := s.mcpServer(ctx, in.Env, in.ID)
		if err != nil {
			return nil, err
		}
		m, err = svc.Update(ctx, s.Vault, m, mcp.Change{Title: in.Body.Title, Off: in.Body.Off, Values: in.Body.Values, SecretIDs: in.Body.SecretIDs})
		if err != nil {
			return nil, mcpError(err)
		}
		v, err := s.mcpView(ctx, m)
		return &struct{ Body MCPServerView }{v}, apiError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "deleteMCPServer", Method: http.MethodDelete, Path: "/api/environments/{env}/mcp/{id}", Tags: tags,
		DefaultStatus: http.StatusNoContent,
		Description:   "Deletes the server, its tools and call log, and the secrets Studio made for its fields. Its computers lose it with their next config.",
	}, func(ctx context.Context, in *mcpPath) (*struct{}, error) {
		svc, m, err := s.mcpServer(ctx, in.Env, in.ID)
		if err != nil {
			return nil, err
		}
		return nil, apiError(svc.Delete(ctx, s.Vault, m))
	})

	type assignIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"MCP server ID"`
		Body struct {
			All        bool     `json:"all" doc:"Every agent and plain computer of the environment, present and future"`
			SandboxIDs []string `json:"sandboxIds,omitempty" maxItems:"500" doc:"With all false: the computers that get it"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "setMCPAssignments", Method: http.MethodPut, Path: "/api/environments/{env}/mcp/{id}/assignments", Tags: tags,
		Description: "Which computers get the server. One that loses it is refused at once; one that gets it has it once its harnesses restart.",
	}, func(ctx context.Context, in *assignIn) (*struct{ Body MCPServerView }, error) {
		svc, m, err := s.mcpServer(ctx, in.Env, in.ID)
		if err != nil {
			return nil, err
		}
		if err := s.checkMCPSandboxes(ctx, in.Env, in.Body.SandboxIDs); err != nil {
			return nil, err
		}
		if err := s.Store.SetMCPAssignments(ctx, in.Env, m.ID, in.Body.All, in.Body.SandboxIDs); err != nil {
			return nil, apiError(err)
		}
		svc.Changed(in.Env, m.ID)
		if m, err = s.Store.MCPServer(ctx, in.Env, in.ID); err != nil {
			return nil, apiError(err)
		}
		v, err := s.mcpView(ctx, m)
		return &struct{ Body MCPServerView }{v}, apiError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "listMCPTools", Method: http.MethodGet, Path: "/api/environments/{env}/mcp/{id}/tools", Tags: tags,
		Description: "The server's tools as Studio pinned them, removed ones included: their definitions in full, policies and states.",
	}, func(ctx context.Context, in *mcpPath) (*struct{ Body []store.MCPTool }, error) {
		_, m, err := s.mcpServer(ctx, in.Env, in.ID)
		if err != nil {
			return nil, err
		}
		list, err := s.Store.MCPTools(ctx, m.ID)
		if list == nil {
			list = []store.MCPTool{}
		}
		return &struct{ Body []store.MCPTool }{list}, apiError(err)
	})

	type toolIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"MCP server ID"`
		Name string `path:"name" doc:"Tool name"`
		Body struct {
			Policy string `json:"policy" enum:"allow,review,off" doc:"allow: calls go through; review: each call raises an mcp.call card; off: agents don't see it"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "setMCPToolPolicy", Method: http.MethodPatch, Path: "/api/environments/{env}/mcp/{id}/tools/{name}", Tags: tags,
		Description: "A changed tool's policy applies to its new definition: setting it is taking note of the change.",
	}, func(ctx context.Context, in *toolIn) (*struct{ Body store.MCPTool }, error) {
		svc, m, err := s.mcpServer(ctx, in.Env, in.ID)
		if err != nil {
			return nil, err
		}
		if err := s.Store.SetMCPToolPolicy(ctx, m.ID, in.Name, in.Body.Policy); err != nil {
			return nil, apiError(err)
		}
		svc.Changed(in.Env, m.ID)
		t, err := s.Store.MCPTool(ctx, m.ID, in.Name)
		return &struct{ Body store.MCPTool }{t}, apiError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "testMCPServer", Method: http.MethodPost, Path: "/api/environments/{env}/mcp/{id}/test", Tags: tags,
		Description: "Connects to the server and lists its tools. A list that differs from the pinned one raises an mcp.tools card, as a session would.",
	}, func(ctx context.Context, in *mcpPath) (*struct{ Body mcp.TestResult }, error) {
		svc, m, err := s.mcpServer(ctx, in.Env, in.ID)
		if err != nil {
			return nil, err
		}
		res, err := svc.Test(ctx, m)
		return &struct{ Body mcp.TestResult }{res}, apiError(err)
	})

	type callsIn struct {
		Env   string `path:"env" doc:"Environment ID"`
		ID    string `path:"id" doc:"MCP server ID"`
		Limit int    `query:"limit" minimum:"1" maximum:"1000" default:"100"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "listMCPCalls", Method: http.MethodGet, Path: "/api/environments/{env}/mcp/{id}/calls", Tags: tags,
		Description: "The server's call log, newest first: who decided each call and how it went. Arguments are kept as a hash only. Calls are kept 7 days, at most 5000 per server.",
	}, func(ctx context.Context, in *callsIn) (*struct{ Body []store.MCPCall }, error) {
		_, m, err := s.mcpServer(ctx, in.Env, in.ID)
		if err != nil {
			return nil, err
		}
		list, err := s.Store.MCPCalls(ctx, m.ID, in.Limit)
		if list == nil {
			list = []store.MCPCall{}
		}
		return &struct{ Body []store.MCPCall }{list}, apiError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "getSandboxMCP", Method: http.MethodGet, Path: "/api/environments/{env}/sandboxes/{id}/mcp", Tags: tags,
		Description: "The MCP servers a computer has, and whether a chat agent or harness session of it started with another set and needs a restart to get them.",
	}, func(ctx context.Context, in *sandboxPath) (*struct{ Body SandboxMCP }, error) {
		svc, err := s.mcpService()
		if err != nil {
			return nil, err
		}
		sb, err := s.Store.Sandbox(ctx, in.Env, in.ID)
		if err != nil {
			return nil, apiError(err)
		}
		hash, servers, stale, err := svc.Stale(ctx, sb)
		if err != nil {
			return nil, apiError(err)
		}
		// A session that ended no longer needs a restart.
		if running, err := s.guest().Sessions(ctx, sb.ID); err == nil {
			stale = slices.DeleteFunc(stale, func(k string) bool {
				name, ok := strings.CutPrefix(k, "session:")
				return ok && !slices.ContainsFunc(running, func(x agentproto.Session) bool { return x.Name == name })
			})
		}
		out := SandboxMCP{Servers: servers, Hash: hash, Stale: stale, RestartNeeded: len(stale) > 0}
		if out.Servers == nil {
			out.Servers = []string{}
		}
		if out.Stale == nil {
			out.Stale = []string{}
		}
		slices.Sort(out.Stale)
		return &struct{ Body SandboxMCP }{out}, nil
	})
}

// checkMCPSandboxes checks that the computers a server is assigned to are agents or plain
// computers of the environment.
func (s *Server) checkMCPSandboxes(ctx context.Context, env string, ids []string) error {
	for _, id := range ids {
		if _, err := s.sessionSandbox(ctx, env, id); err != nil {
			return huma.Error422UnprocessableEntity("sandbox " + id + " is no agent or plain computer of the environment")
		}
	}
	return nil
}
