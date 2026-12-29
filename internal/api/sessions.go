package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/agentchan"
	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/harness"
	"github.com/lukaskoebe/sandbox-studio/internal/login"
	"github.com/lukaskoebe/sandbox-studio/internal/sandboxes"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/teammates"
)

// SessionGuest is the part of the guest-agent channel agent sessions use. It is the
// sandbox manager's Hub unless a test replaces it.
type SessionGuest interface {
	Sessions(ctx context.Context, id string) ([]agentproto.Session, error)
	KillSession(ctx context.Context, id, name string) error
	WriteHomeFiles(ctx context.Context, id string, files []agentproto.HomeFile) error
	StartSession(ctx context.Context, id string, req agentproto.StartSession) error
}

func (s *Server) guest() SessionGuest {
	if s.Guest != nil {
		return s.Guest
	}
	return s.Sandboxes.Hub
}

type sessionPath struct {
	Env  string `path:"env" doc:"Environment ID"`
	ID   string `path:"id" doc:"Sandbox ID"`
	Name string `path:"name" pattern:"^[A-Za-z0-9_-]{1,64}$"`
}

// registerSessions adds agent sessions: the owner teammate's harness TUI in a tmux session
// of one of its sandboxes. They are terminals too, so the web terminal attaches to them.
func (s *Server) registerSessions(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "startSession", Method: http.MethodPost, Path: "/api/environments/{env}/sandboxes/{id}/sessions", Tags: []string{"sessions"},
		DefaultStatus: http.StatusCreated,
		Description: "Starts the owner teammate's harness in a new tmux session, after writing its config, " +
			"instructions and git identity into the agent user's home. Attach like any terminal.",
	}, func(ctx context.Context, in *sandboxPath) (*struct{ Body agentproto.Session }, error) {
		sess, err := s.startSession(ctx, in.Env, in.ID)
		return &struct{ Body agentproto.Session }{sess}, err
	})

	huma.Register(api, huma.Operation{
		OperationID: "listSessions", Method: http.MethodGet, Path: "/api/environments/{env}/sandboxes/{id}/sessions", Tags: []string{"sessions"},
		Description: "The agent sessions running in a sandbox: its terminals that run a harness.",
	}, func(ctx context.Context, in *sandboxPath) (*struct{ Body []agentproto.Session }, error) {
		list, err := s.agentSessions(ctx, in.Env, in.ID)
		return &struct{ Body []agentproto.Session }{list}, err
	})

	huma.Register(api, huma.Operation{
		OperationID: "stopSession", Method: http.MethodDelete, Path: "/api/environments/{env}/sandboxes/{id}/sessions/{name}", Tags: []string{"sessions"},
		DefaultStatus: http.StatusNoContent,
		Description:   "Ends an agent session. The harness keeps its history in the agent user's home.",
	}, func(ctx context.Context, in *sessionPath) (*struct{}, error) {
		list, err := s.agentSessions(ctx, in.Env, in.ID)
		if err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(list, func(x agentproto.Session) bool { return x.Name == in.Name }) {
			return nil, huma.Error404NotFound("no agent session named " + in.Name)
		}
		return nil, apiError(s.guest().KillSession(ctx, in.ID, in.Name))
	})
}

// sessionSandbox returns a sandbox agent sessions can use; build VMs are never exposed.
func (s *Server) sessionSandbox(ctx context.Context, envID, id string) (store.Sandbox, error) {
	sb, err := s.Store.Sandbox(ctx, envID, id)
	if err == nil && !sandboxes.Public(sb) {
		err = store.ErrNotFound
	}
	return sb, apiError(err)
}

func (s *Server) agentSessions(ctx context.Context, envID, id string) ([]agentproto.Session, error) {
	if _, err := s.sessionSandbox(ctx, envID, id); err != nil {
		return nil, err
	}
	all, err := s.guest().Sessions(ctx, id)
	if err != nil {
		return nil, apiError(err)
	}
	out := []agentproto.Session{}
	for _, x := range all {
		if x.Harness != "" {
			out = append(out, x)
		}
	}
	return out, nil
}

// sessionPlan is everything a session start sends to the guest.
type sessionPlan struct {
	harness  harness.Harness
	provider harness.Provider
	files    []agentproto.HomeFile
	env      map[string]string
	teammate store.Teammate
}

// providerToFix names, in a 409's details, the provider that needs a sign-in or key before a
// session starts, so the page can link to it; without a message, it adds nothing to the text.
func providerToFix(id string) error {
	return &huma.ErrorDetail{Location: "provider", Value: id}
}

// planSession checks that sb's owner teammate can run its harness and renders the files.
func (s *Server) planSession(ctx context.Context, sb store.Sandbox) (sessionPlan, error) {
	p, err := s.sessionTeammate(ctx, sb)
	if err != nil {
		return sessionPlan{}, err
	}
	return s.planSessionOf(ctx, sb, p)
}

// sessionTeammate is sb's owner, whose agents run in it.
func (s *Server) sessionTeammate(ctx context.Context, sb store.Sandbox) (store.Teammate, error) {
	if sb.TeammateID == "" {
		return store.Teammate{}, huma.Error409Conflict("the sandbox has no owner teammate; agent sessions run in a teammate's sandbox")
	}
	p, err := s.Store.Teammate(ctx, sb.EnvironmentID, sb.TeammateID)
	return p, apiError(err)
}

// planSessionOf is planSession for p as sb's owner, whose provider and model may be its fallback's, or
// which may be on another of its harnesses (store.Teammate.On).
func (s *Server) planSessionOf(ctx context.Context, sb store.Sandbox, p store.Teammate) (sessionPlan, error) {
	if p.ProviderID == "" {
		return sessionPlan{}, huma.Error409Conflict(fmt.Sprintf("teammate %s has no provider; choose one in its settings first", p.Name))
	}
	prov, err := s.Store.Provider(ctx, sb.EnvironmentID, p.ProviderID)
	if err != nil {
		return sessionPlan{}, apiError(err)
	}
	view := s.providerViewOf(ctx, prov)
	switch view.State {
	case teammates.StateLoginRequired:
		return sessionPlan{}, huma.Error409Conflict(fmt.Sprintf("provider %s needs a sign-in first", prov.Name), providerToFix(prov.ID))
	case teammates.StateExpired:
		return sessionPlan{}, huma.Error409Conflict(fmt.Sprintf("the sign-in of provider %s has expired; sign in again", prov.Name), providerToFix(prov.ID))
	case teammates.StateKeyRequired:
		return sessionPlan{}, huma.Error409Conflict(fmt.Sprintf("provider %s needs its API key first", prov.Name), providerToFix(prov.ID))
	}
	h, ok := harness.Lookup(p.Harness)
	if !ok || !teammates.Supports(prov.Kind, p.Harness) {
		return sessionPlan{}, huma.Error409Conflict(fmt.Sprintf("provider %s can't run %s", prov.Name, p.Harness))
	}
	// The key must reach the provider's host through the gateway, which swaps the
	// placeholder only on hosts the secret is bound to. A keyless provider's harness gets
	// harness.NoKey instead, as the harnesses want a key to send.
	host, err := providerHost(prov)
	if err != nil {
		return sessionPlan{}, apiError(err)
	}
	placeholder := prov.Placeholder
	if k, _ := teammates.LookupKind(prov.Kind); k.Terminal {
		// Signed in inside the computer: no variable, no placeholder (docs/harnesses.md).
		placeholder = ""
	} else if k.KeyOptional && prov.SecretID == "" {
		placeholder = harness.NoKey
	} else if prov.SecretID == "" || prov.Placeholder == "" || !slices.Contains(prov.Hosts, host) {
		return sessionPlan{}, huma.Error409Conflict(fmt.Sprintf("the key of provider %s is not bound to %s", prov.Name, host))
	}
	// Sandboxes reach this computer and the local network by names of their own.
	baseURL := prov.BaseURL
	if prov.Kind == teammates.KindOpenAICompatible {
		e, err := teammates.ParseBaseURL(prov.BaseURL)
		if err != nil {
			return sessionPlan{}, apiError(err)
		}
		baseURL = e.Guest
	}

	rewrites, err := s.gitRewrites(ctx, sb.EnvironmentID)
	if err != nil {
		return sessionPlan{}, apiError(err)
	}
	hp := harness.Provider{Kind: prov.Kind, BaseURL: baseURL, Model: prov.Model, Images: teammates.TakesImages(prov.Kind, prov.Images),
		Context: prov.ContextWindow, EnvVar: view.EnvVar, Placeholder: placeholder}
	writing, err := sandboxes.ReadWritingSetting(ctx, s.Store)
	if err != nil {
		return sessionPlan{}, apiError(err)
	}
	files, err := harness.Files(h,
		s.harnessTeammate(ctx, p),
		harness.Sandbox{Name: sb.Name, GitRewrites: rewrites, Others: s.otherSandboxes(ctx, sb), PlainDashes: writing.PlainDashes}, hp)
	if err != nil {
		return sessionPlan{}, huma.Error409Conflict(err.Error())
	}
	if prov.Kind == teammates.KindChatGPTSubscription {
		// The ChatGPT login's auth file: placeholders only, the login package keeps the rest.
		if s.Login == nil {
			return sessionPlan{}, huma.Error503ServiceUnavailable("subscription logins are not available")
		}
		auth, err := s.Login.GuestFiles(ctx, prov)
		if errors.Is(err, login.ErrNoLogin) {
			return sessionPlan{}, huma.Error409Conflict(fmt.Sprintf("provider %s needs a sign-in first", prov.Name), providerToFix(prov.ID))
		}
		if err != nil {
			return sessionPlan{}, apiError(err)
		}
		files = append(files, auth...)
	}
	if s.AgentMem != nil {
		s.AgentMem.BrowseSoon() // the copy of memory in ~/memory
	}
	return sessionPlan{harness: h, provider: hp, files: files, env: harness.Env(hp), teammate: p}, nil
}

// HarnessConfig is the owner teammate's harness setup for sb as a session gets it: its config
// files and its environment, placeholders only. The sandbox manager writes it whenever the
// guest connects, so the harness is set up in a plain terminal too (sandboxes.HarnessConfig).
// A sandbox without a teammate, or whose teammate can't run yet, gets git's setup alone, as a
// block of the file, so git still goes through the virtual remote: it commits as the user
// of this computer, or as the teammate. What the teammate also runs on adds its files.
func (s *Server) HarnessConfig(ctx context.Context, sb store.Sandbox) ([]agentproto.HomeFile, map[string]string, error) {
	plan, err := s.planSession(ctx, sb)
	if err == nil {
		return s.alsoConfigured(ctx, sb, plan.files), plan.env, nil
	}
	rewrites, rerr := s.gitRewrites(ctx, sb.EnvironmentID)
	if rerr != nil {
		return nil, nil, errors.Join(err, rerr)
	}
	var who harness.Teammate
	if sb.TeammateID == "" {
		// The user's own computer commits as the user, when git config can hold the identity.
		id := s.hostGitIdentity(ctx)
		if teammates.CheckGitName(id.Name) == nil && teammates.CheckGitEmail(id.Email) == nil {
			who = harness.Teammate{GitName: id.Name, GitEmail: id.Email, SigningKey: s.signingKey(ctx, sb.EnvironmentID)}
		}
	} else if p, terr := s.Store.Teammate(ctx, sb.EnvironmentID, sb.TeammateID); terr == nil {
		who = s.harnessTeammate(ctx, p)
	}
	files := append([]agentproto.HomeFile{harness.GitBlock(who, rewrites)}, harness.SigningFiles(who)...)
	return s.alsoConfigured(ctx, sb, files), nil, nil
}

// alsoConfigured is files with those of the harnesses sb's teammate also runs on, so a chat's agent
// that reads its config as it runs has the latest there too. A file two of them write is the
// first one's: the default's, then in their order. One that can't run yet adds nothing, and their
// environment comes only with their chats. Every other harness gets the instructions alone, for when
// the user starts it by hand.
func (s *Server) alsoConfigured(ctx context.Context, sb store.Sandbox, files []agentproto.HomeFile) []agentproto.HomeFile {
	p, err := s.sessionTeammate(ctx, sb)
	if err != nil {
		return files
	}
	add := func(more []agentproto.HomeFile) {
		have := map[string]bool{}
		for _, f := range files {
			have[f.Path] = true
		}
		for _, f := range more {
			if !have[f.Path] {
				files = append(files, f)
			}
		}
	}
	for _, h := range p.Harnesses {
		on, _ := p.On(h.ID)
		plan, err := s.planSessionOf(ctx, sb, on)
		if err != nil {
			continue
		}
		add(plan.files)
	}
	add(harness.HandStarted(s.harnessTeammate(ctx, p), harness.Sandbox{Name: sb.Name, Others: s.otherSandboxes(ctx, sb)}))
	return files
}

// providerHost is the host a provider's key must be bound to.
func providerHost(prov store.Provider) (string, error) {
	if prov.Kind == teammates.KindOpenAICompatible {
		_, host, err := teammates.BaseURL(prov.BaseURL)
		return host, err
	}
	k, _ := teammates.LookupKind(prov.Kind)
	return k.Host, nil
}

func (s *Server) startSession(ctx context.Context, envID, id string) (agentproto.Session, error) {
	sb, err := s.sessionSandbox(ctx, envID, id)
	if err != nil {
		return agentproto.Session{}, err
	}
	plan, err := s.planSession(ctx, sb)
	if err != nil {
		return agentproto.Session{}, err
	}
	if err := s.claudeCode(ctx, sb, plan.harness.Name()); err != nil {
		return agentproto.Session{}, err
	}
	running, err := s.guest().Sessions(ctx, id)
	if err != nil {
		return agentproto.Session{}, apiError(err)
	}
	name := plan.harness.Name()
	for n := 2; slices.ContainsFunc(running, func(x agentproto.Session) bool { return x.Name == name }); n++ {
		name = plan.harness.Name() + "-" + strconv.Itoa(n)
	}
	if err := s.guest().WriteHomeFiles(ctx, id, plan.files); err != nil {
		return agentproto.Session{}, apiError(fmt.Errorf("writing the harness config: %w", err))
	}
	req := agentproto.StartSession{
		Name:    name,
		Harness: plan.harness.Name(),
		Command: plan.harness.TUICommand(harness.SessionOpts{Workdir: "/workspace", Effort: plan.teammate.Effort}),
		Env:     plan.env,
	}
	if err := s.guest().StartSession(ctx, id, req); err != nil {
		var he agentchan.HarnessError
		if errors.As(err, &he) {
			return agentproto.Session{}, huma.Error409Conflict(he.Error())
		}
		return agentproto.Session{}, apiError(fmt.Errorf("starting %s: %w", name, err))
	}
	if s.MCP != nil {
		// The harness read the computer's MCP servers as it started (getSandboxMCP).
		s.MCP.Started(ctx, sb, "session:"+name)
	}
	return agentproto.Session{Name: name, Harness: req.Harness, Windows: 1}, nil
}

// claudeCode waits for Claude Code in a computer when harness is it: the computer of a teammate that
// runs it installs it on its first start (sandboxes.EnsureClaudeCode).
func (s *Server) claudeCode(ctx context.Context, sb store.Sandbox, harness string) error {
	if harness != teammates.HarnessClaude || s.Sandboxes == nil || s.Sandboxes.Hub == nil {
		return nil
	}
	err := s.Sandboxes.EnsureClaudeCode(ctx, sb)
	switch {
	case errors.Is(err, sandboxes.ErrClaudeInstalling):
		return huma.Error409Conflict(err.Error() + "; try again in a minute")
	case err != nil:
		return huma.Error409Conflict(fmt.Sprintf("%v. The computer downloads it from downloads.claude.ai: check that its network rules allow that host", err))
	}
	return nil
}

// otherSandboxes are the names of the owner's other sandboxes, for the agent's instructions.
// A failed lookup leaves them out: the agent still learns that sandboxes are separate.
func (s *Server) otherSandboxes(ctx context.Context, sb store.Sandbox) []string {
	all, err := s.Store.Sandboxes(ctx, sb.EnvironmentID)
	if err != nil {
		return nil
	}
	var names []string
	for _, o := range all {
		if o.ID != sb.ID && o.Kind == "" && o.TeammateID != "" && o.TeammateID == sb.TeammateID {
			names = append(names, o.Name)
		}
	}
	slices.Sort(names)
	return names
}
