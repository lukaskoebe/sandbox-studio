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
	URL        string         `json:"url" doc:"The server's own URL, secret parts as asterisks; empty for a package server"`
	Transport  string         `json:"transport" enum:"streamable-http,sse,stdio" doc:"stdio for a package server, which runs in a broker VM of its own"`
	Fields     []MCPFieldView `json:"fields" doc:"The values the server's setup takes: its server.json's fields, then its extra settings' (env:<NAME>, header:<Name>)"`
	SandboxIDs []string       `json:"sandboxIds" doc:"The computers it is assigned to, when assignAll is false"`
	Tools      MCPToolCounts  `json:"tools"`
	Command    *mcp.Command   `json:"command,omitempty" doc:"What Studio installs and runs for a package server; absent for a remote one"`
	// Image is what a server that runs a container image runs.
	Image      *mcp.MCPImageInfo `json:"image,omitempty" doc:"The container image a server runs, pinned in its VM; absent for another server"`
	Installing bool              `json:"installing" doc:"The server's install runs now; reinstallMCPServer starts one"`
	Login      *mcp.LoginState   `json:"login,omitempty" doc:"Studio's OAuth sign-in to the server, for auth oauth; never a token"`
	// BrokerLogin is a package server's own sign-in, which its program keeps in its broker VM.
	BrokerLogin *mcp.BrokerLoginState `json:"brokerLogin,omitempty" doc:"A package server's own sign-in: its program keeps the tokens in its broker VM, and Studio knows when and where the user signed in"`
	// BrokerSandboxID is MCPServer.BrokerID, which the store keeps out of JSON.
	BrokerSandboxID string `json:"brokerSandboxId,omitempty" doc:"A package server's broker VM, once Studio made it. Network rules for the server's own connections name it as their sandboxId"`
	// CompanionStates say how each of companions stands, in its order.
	CompanionStates []mcp.CompanionStatus `json:"companionStates" doc:"How each companion program stands, in the order of companions"`
	// LimitDefaults are the limits of the server's scripting state, which a limit of 0 takes.
	LimitDefaults mcp.Limits `json:"limitDefaults" doc:"The default limits of the server's CLI usage switch, which a limit of 0 in limits takes"`
	// ScriptingDefaults are the defaults with CLI usage on, for the switch to show.
	ScriptingDefaults mcp.Limits `json:"scriptingDefaults" doc:"The default limits with CLI usage on"`
	// Effective are the limits each computer's calls pass now.
	EffectiveLimits mcp.Limits `json:"effectiveLimits" doc:"The limits each computer's calls to the server pass now"`
	// Broker is how a package server's broker VM stands.
	Broker *mcp.BrokerState `json:"broker,omitempty" doc:"How a package server's broker VM stands: whether it runs, its processes, and when it stops; absent for a remote server"`
	// Failing says how the server's calls fail, once Studio acted on them.
	Failing *mcp.Failure `json:"failing,omitempty" doc:"How the server's calls fail, once Studio acted on it: restarted after 3 failed calls within 5 minutes, or failing. Absent while its calls work; clears after a call that works or restartMCPServer"`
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

// MCPParsed is custom JSON as Studio reads it, for the setup form; MCPPackage and MCPRemote
// are its packages and remotes (mcp.FormView).
type (
	MCPParsed  = mcp.MCPParsed
	MCPPackage = mcp.MCPPackage
	MCPRemote  = mcp.MCPRemote
)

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
	v := MCPServerView{MCPServer: m, BrokerSandboxID: m.BrokerID, Endpoint: mcp.URL(m.Slug), URL: mcp.DisplayURL(m), Fields: []MCPFieldView{}, SandboxIDs: []string{},
		CompanionStates: []mcp.CompanionStatus{}, LimitDefaults: mcp.DefaultLimits(m.Scripting), ScriptingDefaults: mcp.DefaultLimits(true),
		EffectiveLimits: mcp.LimitsOf(m)}
	if v.Companions == nil {
		v.Companions = []store.MCPCompanion{}
	}
	var fields []mcp.SetupField
	if mcp.IsPackage(m) {
		v.Transport = "stdio"
		if p, err := mcp.PackageOf(m); err == nil {
			fields = p.Fields()
		}
		if c, ok := mcp.ServerCommand(m); ok {
			v.Command = &c
		}
		v.Image = mcp.ImageOf(m)
		if s.MCP != nil {
			v.Installing = s.MCP.Installing(m.ID)
			v.CompanionStates = s.MCP.CompanionStatuses(m)
		}
	} else if r, err := mcp.RemoteOf(m); err == nil {
		v.Transport = r.Type
		fields = r.Fields()
	}
	fields = append(fields, mcp.ExtraFields(m.Extras)...)
	for _, f := range fields {
		fv := MCPFieldView{SetupField: f}
		if f.Secret {
			fv.SecretID = m.Secrets[f.Name]
		} else {
			fv.Value = m.FieldValues[f.Name]
		}
		v.Fields = append(v.Fields, fv)
	}
	if !m.AssignAll {
		ids, err := s.Store.MCPAssignments(ctx, m.ID)
		if err != nil {
			return v, err
		}
		v.SandboxIDs = append(v.SandboxIDs, ids...)
	}
	if s.MCP != nil {
		login, err := s.MCP.Login(ctx, m)
		if err != nil {
			return v, err
		}
		v.Login = login
		if v.BrokerLogin, err = s.MCP.BrokerLoginOf(ctx, m); err != nil {
			return v, err
		}
		v.Failing = s.MCP.Failing(m)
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
	if errors.Is(err, mcp.ErrInstalling) {
		return huma.Error409Conflict(err.Error())
	}
	return apiError(err)
}

// registerMCP adds the endpoints of the MCP servers Studio owns (docs/mcp.md): setup from
// custom JSON, assignments, tool policies, a test and the call log. Approvals of their calls
// and tool changes are mcp.call and mcp.tools, decided like any other.
func (s *Server) registerMCP(api huma.API) {
	tags := []string{"mcp"}
	s.registerMCPLogin(api, tags)
	s.registerMCPWindow(api, tags)
	s.registerMCPCompanions(api, tags)
	s.registerMCPWatches(api, tags)
	s.registerMCPEdit(api, tags)
	s.registerMCPViews(api, tags)
	s.registerMCPNotes(api, tags)
	s.registerMCPRules(api, tags)
	s.registerMCPTry(api, tags)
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
			MCPSourceIn
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "parseMCPServer", Method: http.MethodPost, Path: "/api/environments/{env}/mcp/parse", Tags: tags,
		Description: "Reads custom JSON, a template or a registry entry without storing anything: the name and title it suggests (the environment's next free ones, such as tracker-2 and \"Tracker (2)\", when it has a server by that name), the fields each remote or package takes, and the exact commands a package's install and processes run, for the setup form. Secret values the JSON held are never echoed; a value written out that is no secret is the variable's or header's own, and shows in the command.",
	}, func(ctx context.Context, in *parseIn) (*struct{ Body MCPParsed }, error) {
		svc, err := s.mcpService()
		if err != nil {
			return nil, err
		}
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		p, _, err := s.mcpSource(ctx, svc, in.Body.MCPSourceIn)
		if err != nil {
			return nil, err
		}
		// A second instance of a server the environment has is suggested the next free name.
		if err := svc.Suggest(ctx, in.Env, &p); err != nil {
			return nil, apiError(err)
		}
		out := mcp.FormView(p)
		return &struct{ Body MCPParsed }{out}, nil
	})

	type createIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		Body struct {
			MCPSourceIn
			Slug      string            `json:"slug,omitempty" maxLength:"32" doc:"The server's name in the harnesses and its path; omit it for the one parseMCPServer suggests"`
			Title     string            `json:"title,omitempty" maxLength:"200"`
			Remote    int               `json:"remote,omitempty" minimum:"0" doc:"Which of the remotes to use"`
			Package   *int              `json:"package,omitempty" minimum:"0" doc:"Which of the packages to use instead of a remote; the first Studio can run is the default when the JSON has no remotes, an npm or PyPI one before a container image"`
			Values    map[string]string `json:"values,omitempty" writeOnly:"true" doc:"The fields' values. A secret field's value goes into the vault as a studio-only secret and never comes back."`
			SecretIDs map[string]string `json:"secretIds,omitempty" doc:"Existing secrets of the environment for secret fields, by field, instead of values"`
			// Placeholders is placeholder mode, per secret field of a package.
			Placeholders map[string][]string `json:"placeholders,omitempty" doc:"A package's secret fields in placeholder mode, by field, with the hosts the server sends the value to. The broker VM gets a placeholder, which the gateway swaps for the value in requests to these hosts; it fails where the server signs with the value or checks its format. Other secret fields are in value mode: the broker VM gets the value"`
			AssignAll    *bool               `json:"assignAll,omitempty" doc:"Every agent and plain computer of the environment gets it, present and future; the default"`
			SandboxIDs   []string            `json:"sandboxIds,omitempty" maxItems:"500" doc:"With assignAll false: the computers that get it"`
			// Companions are a package server's companion programs.
			Companions []store.MCPCompanion `json:"companions,omitempty" maxItems:"4" doc:"A package server's companion programs, which run next to its processes in its broker VM: the install makes them, and pins each download's SHA-256"`
			// Extras are settings the server.json doesn't declare.
			Extras       []store.MCPExtra `json:"extras,omitempty" maxItems:"32" doc:"Settings the server.json doesn't declare, such as an environment variable the server's docs name: variables of a package server's processes, or headers of a remote server. Each one's value goes in values (a secret one's may be a secret in secretIds, and in placeholder mode in placeholders) under its field: env:<NAME> or header:<Name>. A name the server.json declares, or one Studio sets itself, is refused"`
			SecretFields map[string]bool  `json:"secretFields,omitempty" doc:"Switches fields of an environment variable or a header between a secret (true), kept in Studio's vault, and a plain value (false), whatever the server.json says. A field that also goes on the command line or in the URL can't be secret"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "createMCPServer", Method: http.MethodPost, Path: "/api/environments/{env}/mcp", Tags: tags,
		DefaultStatus: http.StatusCreated,
		Description: "Sets a server up. A remote one: Studio connects with the values given and lists its tools, and refuses with 422 if it can't. " +
			"A package: Studio stores it as installing and installs it in a broker VM of its own; the server's status and statusNote follow the install, " +
			"and a failed one keeps its output in getMCPServerLog. " +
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
		p, source, err := s.mcpSource(ctx, svc, in.Body.MCPSourceIn)
		if err != nil {
			return nil, err
		}
		all := in.Body.AssignAll == nil || *in.Body.AssignAll
		if err := s.checkMCPSandboxes(ctx, in.Env, in.Body.SandboxIDs); err != nil {
			return nil, err
		}
		m, err := svc.Create(ctx, s.Vault, mcp.Setup{EnvironmentID: in.Env, Parsed: p, Slug: in.Body.Slug, Title: in.Body.Title, Remote: in.Body.Remote,
			Package: in.Body.Package, Values: in.Body.Values, SecretIDs: in.Body.SecretIDs, Placeholders: in.Body.Placeholders, AssignAll: all,
			SandboxIDs: in.Body.SandboxIDs, Source: source, Companions: in.Body.Companions, Extras: in.Body.Extras, SecretFields: in.Body.SecretFields})
		if err != nil {
			return nil, mcpError(err)
		}
		v, err := s.mcpView(ctx, m)
		return &struct{ Body MCPServerView }{v}, apiError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "getMCPServer", Method: http.MethodGet, Path: "/api/environments/{env}/mcp/{id}", Tags: tags,
		Description: "The server, and for a package server how its broker VM stands (broker), which the list leaves out.",
	}, func(ctx context.Context, in *mcpPath) (*struct{ Body MCPServerView }, error) {
		svc, m, err := s.mcpServer(ctx, in.Env, in.ID)
		if err != nil {
			return nil, err
		}
		v, err := s.mcpView(ctx, m)
		v.Broker = svc.BrokerStateOf(ctx, m)
		return &struct{ Body MCPServerView }{v}, apiError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "stopMCPBroker", Method: http.MethodPost, Path: "/api/environments/{env}/mcp/{id}/stop", Tags: tags,
		DefaultStatus: http.StatusNoContent,
		Description: "Stops a package server's broker VM now, with its processes: the next call starts it again. " +
			"409 while an install runs; 422 for a remote server, or while a companion in keep mode holds the VM up.",
	}, func(ctx context.Context, in *mcpPath) (*struct{}, error) {
		svc, m, err := s.mcpServer(ctx, in.Env, in.ID)
		if err != nil {
			return nil, err
		}
		return nil, mcpError(svc.StopBrokerNow(ctx, m))
	})

	type patchIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"MCP server ID"`
		Body struct {
			Title     *string           `json:"title,omitempty" maxLength:"200"`
			Off       *bool             `json:"off,omitempty" doc:"Turns the server off, or on again: its computers lose it, and Studio calls it no more"`
			Values    map[string]string `json:"values,omitempty" writeOnly:"true" doc:"New field values; a secret field's replaces its secret's value, and an empty one clears a field that isn't required"`
			SecretIDs map[string]string `json:"secretIds,omitempty" doc:"Other secrets of the environment for secret fields, by field"`
			// Placeholders change placeholder mode, per secret field of a package.
			Placeholders map[string][]string `json:"placeholders,omitempty" doc:"A package's secret fields to put in placeholder mode with these hosts, or back in value mode with none, by field"`
			// Companions replace a package server's companion programs.
			Companions *[]store.MCPCompanion `json:"companions,omitempty" maxItems:"4" doc:"Replaces a package server's companion programs. A new one, or one whose source changed, runs after a reinstall (its state is not-installed until then); a change of its arguments, environment, ready check or mode applies at once. 409 while an install runs"`
			// Extras replace the settings the server.json doesn't declare.
			Extras *[]store.MCPExtra `json:"extras,omitempty" maxItems:"32" doc:"Replaces the server's extra settings, which its server.json doesn't declare. A new one, or one turned from a value into a secret or back, takes its value in values, secretIds or placeholders under its field (env:<NAME> or header:<Name>); one left out loses its value, and a secret Studio kept for it goes. A package server's processes start again with them at the next call; a remote server is connected with them first"`
			// Scripting and Limits are the server's Scripting switch and its own rate limits.
			Scripting *bool            `json:"scripting,omitempty" doc:"Lets agents call the server's tools as studio mcp commands and watch them, with higher limits. Turning it on answers the computers' mcp.scripting cards; turning it off ends the server's watches"`
			Limits    *store.MCPLimits `json:"limits,omitempty" doc:"The server's own rate limits, per computer; 0 is the default of its CLI usage switch"`
			// StopIdleMinutes is how long a package server's broker VM may sit idle.
			StopIdleMinutes *int            `json:"stopIdleMinutes,omitempty" minimum:"-1" maximum:"1440" doc:"A package server's broker VM stops after this many minutes without a call: 0 is the default, 10; -1 keeps it running once it started. Its processes take the new time at once"`
			SecretFields    map[string]bool `json:"secretFields,omitempty" doc:"Switches fields of an environment variable or a header between a secret (true) and a plain value (false). A field keeps its value unless values or secretIds give another: a plain one goes into a secret Studio makes; a secret Studio made gives its value to the plain field and goes. One that takes a secret of your own needs its value in values"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "updateMCPServer", Method: http.MethodPatch, Path: "/api/environments/{env}/mcp/{id}", Tags: tags,
		Description: "New values or secrets of a remote server are tried first: Studio connects with them and lists the tools, and changes nothing if that fails (422). " +
			"A package server's processes start again with them at the next call. Turning a server off or on while its install runs is 409.",
	}, func(ctx context.Context, in *patchIn) (*struct{ Body MCPServerView }, error) {
		svc, m, err := s.mcpServer(ctx, in.Env, in.ID)
		if err != nil {
			return nil, err
		}
		m, err = svc.Update(ctx, s.Vault, m, mcp.Change{Title: in.Body.Title, Off: in.Body.Off, Values: in.Body.Values, SecretIDs: in.Body.SecretIDs,
			Placeholders: in.Body.Placeholders, Companions: in.Body.Companions, Extras: in.Body.Extras, SecretFields: in.Body.SecretFields})
		if err != nil {
			return nil, mcpError(err)
		}
		if in.Body.Scripting != nil || in.Body.Limits != nil {
			on, limits := m.Scripting, m.Limits
			if in.Body.Scripting != nil {
				on = *in.Body.Scripting
			}
			if in.Body.Limits != nil {
				limits = *in.Body.Limits
			}
			if m, err = svc.SetScripting(ctx, m, on, limits); err != nil {
				return nil, mcpError(err)
			}
		}
		if in.Body.StopIdleMinutes != nil {
			if m, err = svc.SetStopIdle(ctx, m, *in.Body.StopIdleMinutes); err != nil {
				return nil, mcpError(err)
			}
		}
		v, err := s.mcpView(ctx, m)
		return &struct{ Body MCPServerView }{v}, apiError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "deleteMCPServer", Method: http.MethodDelete, Path: "/api/environments/{env}/mcp/{id}", Tags: tags,
		DefaultStatus: http.StatusNoContent,
		Description: "Deletes the server, its tools and call log, and the secrets Studio made for its fields. Its computers lose it with their next config. " +
			"A package server's install stops, and its broker VM goes, with its disks and network rules.",
	}, func(ctx context.Context, in *mcpPath) (*struct{}, error) {
		svc, m, err := s.mcpServer(ctx, in.Env, in.ID)
		if err != nil {
			return nil, err
		}
		return nil, apiError(svc.Delete(ctx, s.Vault, m))
	})

	huma.Register(api, huma.Operation{
		OperationID: "reinstallMCPServer", Method: http.MethodPost, Path: "/api/environments/{env}/mcp/{id}/install", Tags: tags,
		DefaultStatus: http.StatusAccepted,
		Description: "Installs a package server again, in the broker VM it has: its network rules and its processes' files stay, and its processes start again. " +
			"The install must find the files the first one pinned, or the server fails. 409 while an install runs, 422 for a remote server.",
	}, func(ctx context.Context, in *mcpPath) (*struct{ Body MCPServerView }, error) {
		svc, m, err := s.mcpServer(ctx, in.Env, in.ID)
		if err != nil {
			return nil, err
		}
		if err := svc.Reinstall(ctx, m); err != nil {
			return nil, mcpError(err)
		}
		if m, err = s.Store.MCPServer(ctx, in.Env, in.ID); err != nil {
			return nil, apiError(err)
		}
		v, err := s.mcpView(ctx, m)
		return &struct{ Body MCPServerView }{v}, apiError(err)
	})

	type versionCheckIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"MCP server ID"`
		Body struct {
			Version string `json:"version,omitempty" maxLength:"128" doc:"The version or tag to look up; without it, the newest"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "checkMCPVersion", Method: http.MethodPost, Path: "/api/environments/{env}/mcp/{id}/version/check", Tags: tags,
		Description: "Looks up a version a package server can move to: the one given, or the newest release of its npm or PyPI package, or the highest tag of its container image " +
			"written like the one it has, and what that tag means now. Changes nothing. 422 for a remote server, and when there is no such version or Studio can't run it, saying why.",
	}, func(ctx context.Context, in *versionCheckIn) (*struct{ Body mcp.VersionCheck }, error) {
		svc, m, err := s.mcpServer(ctx, in.Env, in.ID)
		if err != nil {
			return nil, err
		}
		v, err := svc.CheckVersion(ctx, m, in.Body.Version)
		if err != nil {
			return nil, mcpError(err)
		}
		return &struct{ Body mcp.VersionCheck }{v}, nil
	})

	type versionIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"MCP server ID"`
		Body struct {
			Version string `json:"version" minLength:"1" maxLength:"128" doc:"The version or tag to install"`
			Digest  string `json:"digest,omitempty" maxLength:"71" doc:"For a container image, the digest checkMCPVersion found: Studio installs it only while the tag still means it"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "updateMCPVersion", Method: http.MethodPost, Path: "/api/environments/{env}/mcp/{id}/version", Tags: tags,
		DefaultStatus: http.StatusAccepted,
		Description: "Moves a package server to another version, newer or older, in the VM it has: its fields, secrets, computers, network rules, tool settings and files stay, " +
			"and a tool whose definition changed waits for the user. When the version can't be installed or doesn't list its tools, Studio goes back to the one the server had. " +
			"409 while an install runs; 422 for a server that is off, for the version it runs already, and when an image's tag moved since the check.",
	}, func(ctx context.Context, in *versionIn) (*struct{ Body MCPServerView }, error) {
		svc, m, err := s.mcpServer(ctx, in.Env, in.ID)
		if err != nil {
			return nil, err
		}
		if err := svc.UpdateVersion(ctx, m, in.Body.Version, in.Body.Digest); err != nil {
			return nil, mcpError(err)
		}
		if m, err = s.Store.MCPServer(ctx, in.Env, in.ID); err != nil {
			return nil, apiError(err)
		}
		v, err := s.mcpView(ctx, m)
		return &struct{ Body MCPServerView }{v}, apiError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "getMCPServerLog", Method: http.MethodGet, Path: "/api/environments/{env}/mcp/{id}/log", Tags: tags,
		Description: "A package server's last install output, and the stderr of its processes while its broker VM runs. 422 for a remote server.",
	}, func(ctx context.Context, in *mcpPath) (*struct{ Body mcp.InstallLog }, error) {
		svc, m, err := s.mcpServer(ctx, in.Env, in.ID)
		if err != nil {
			return nil, err
		}
		out, err := svc.Logs(ctx, m)
		if err != nil {
			return nil, mcpError(err)
		}
		return &struct{ Body mcp.InstallLog }{out}, nil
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
			Policy string `json:"policy,omitempty" enum:"allow,review,off" doc:"allow: calls go through; review: each call raises an mcp.call card; off: agents don't see it. Omit it to keep the policy"`
			// TreatAsRead is the user's only: agents reach no route of this API.
			TreatAsRead *bool `json:"treatAsRead,omitempty" doc:"Treat the tool as a read though the server doesn't mark it read-only: agents may watch it, and its calls count against the reads' limit. Omit it to keep it"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "setMCPToolPolicy", Method: http.MethodPatch, Path: "/api/environments/{env}/mcp/{id}/tools/{name}", Tags: tags,
		Description: "Sets a tool's policy, whether it's treated as a read, or both. A changed tool's policy applies to its new definition: setting it is taking note of the change.",
	}, func(ctx context.Context, in *toolIn) (*struct{ Body store.MCPTool }, error) {
		if in.Body.Policy == "" && in.Body.TreatAsRead == nil {
			return nil, huma.Error422UnprocessableEntity("give policy, treatAsRead or both")
		}
		svc, m, err := s.mcpServer(ctx, in.Env, in.ID)
		if err != nil {
			return nil, err
		}
		if in.Body.Policy != "" {
			if err := s.setToolPolicy(ctx, in.Env, m.ID, in.Name, in.Body.Policy, nil); err != nil {
				return nil, httpError(err)
			}
		}
		if in.Body.TreatAsRead != nil {
			if err := s.Store.SetMCPToolTreatAsRead(ctx, m.ID, in.Name, *in.Body.TreatAsRead); err != nil {
				return nil, apiError(err)
			}
			svc.Changed(in.Env, m.ID)
		}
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
