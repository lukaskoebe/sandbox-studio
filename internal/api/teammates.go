package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/policy"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/teammates"
)

// ProviderKind is one row of the fixed provider table (docs/teammates.md).
type ProviderKind struct {
	Kind      string   `json:"kind" enum:"anthropic_api,openai_api,openai_compatible,claude_subscription,chatgpt_subscription,claude_terminal"`
	Harnesses []string `json:"harnesses" enum:"opencode,claude,codex" doc:"Harnesses that can use a provider of this kind"`
	APIKey    bool     `json:"apiKey" doc:"Whether the provider is an API key; otherwise it is a subscription login"`
	Host      string   `json:"host,omitempty" doc:"The host the key is bound to; for openai_compatible, the base URL's host"`
	EnvVar    string   `json:"envVar,omitempty" doc:"The variable the harness reads the credential from"`
	Terminal  bool     `json:"terminal,omitempty" doc:"Signs in inside the computer's terminal; Studio holds nothing, and the teammates are terminal only"`
}

// ProviderView is a provider with what its kind implies. It never carries the key.
type ProviderView struct {
	store.Provider
	State     string   `json:"state" enum:"ready,login_required,key_required,expired" doc:"login_required until a subscription login is stored; expired when a ChatGPT login lapsed and could not be refreshed; key_required until an API key is added"`
	EnvVar    string   `json:"envVar,omitempty" doc:"The variable guests get the placeholder in"`
	Harnesses []string `json:"harnesses" enum:"opencode,claude,codex" doc:"Harnesses teammates using this provider can run"`
	// TerminalOnly: the teammates sign in inside their computers and get no chats, check-ins or
	// schedules (teammates.TerminalOnly).
	TerminalOnly bool `json:"terminalOnly,omitempty" doc:"The provider signs in inside each computer's terminal; its teammates are terminal only"`
}

func providerView(p store.Provider) ProviderView {
	k, _ := teammates.LookupKind(p.Kind)
	v := ProviderView{Provider: p, EnvVar: k.EnvVar, Harnesses: k.Harnesses, State: teammates.StateReady, TerminalOnly: k.Terminal}
	switch {
	case k.Login && p.SecretID == "":
		// A subscription has a login once its sign-in stored what it yields (docs/teammates.md).
		v.State = teammates.StateLoginRequired
	case k.APIKey && !k.KeyOptional && p.SecretID == "":
		v.State = teammates.StateKeyRequired
	}
	return v
}

// providerViewOf is providerView with the sign-in's expiry: a ChatGPT login whose access token
// lapsed and could not be refreshed is expired.
func (s *Server) providerViewOf(ctx context.Context, p store.Provider) ProviderView {
	v := providerView(p)
	if v.State != teammates.StateReady || s.Login == nil {
		return v
	}
	if k, _ := teammates.LookupKind(p.Kind); !k.Login {
		return v
	}
	expired, err := s.Login.Expired(ctx, p)
	if err != nil {
		s.Log.Warn("checking a sign-in", "provider", p.ID, "err", err)
		return v
	}
	if expired {
		v.State = teammates.StateExpired
	}
	return v
}

type providerPath struct {
	Env string `path:"env" doc:"Environment ID"`
	ID  string `path:"id" doc:"Provider ID"`
}

type teammatePath struct {
	Env string `path:"env" doc:"Environment ID"`
	ID  string `path:"id" doc:"Teammate ID"`
}

// TeammateInput is the editable part of a teammate.
type TeammateInput struct {
	Name          string   `json:"name" minLength:"1" maxLength:"64"`
	Role          string   `json:"role,omitempty" maxLength:"200" doc:"A short description of what the teammate does"`
	Avatar        string   `json:"avatar,omitempty" maxLength:"64" doc:"One emoji, sprite:<name> for a drawn sprite, shape:<name> for a generated shape, or initials; omitted shows a sprite picked from the name"`
	ApprovalScope string   `json:"approvalScope,omitempty" enum:"sandbox,teammate,environment" default:"environment" doc:"The scope the approval cards for this teammate's sandboxes preselect for new rules"`
	Soul          string   `json:"soul,omitempty" maxLength:"16384" doc:"Personality and working rules, as markdown"`
	Harness       string   `json:"harness" enum:"opencode,claude,codex"`
	ProviderID    string   `json:"providerId" minLength:"1"`
	Model         string   `json:"model,omitempty" maxLength:"128" doc:"The default model. Required for API-key providers; defaults to the model of an OpenAI-compatible provider"`
	Models        []string `json:"models,omitempty" maxItems:"20" doc:"Models also offered in chats besides the default; each chat picks one"`
	// Harnesses are what the teammate also runs on; nil keeps a teammate's.
	Harnesses []TeammateHarnessInput `json:"harnesses,omitempty" maxItems:"8" doc:"What the teammate also runs on, which a chat picks; omitted, an update keeps them. A provider that signs in inside the computer's terminal can't be one, and its teammates have none"`
	GitName   string                 `json:"gitName,omitempty" maxLength:"100" doc:"Defaults to the name"`
	GitEmail  string                 `json:"gitEmail,omitempty" maxLength:"254" doc:"Defaults to <slug>@agents.invalid"`
	// UseHostGitIdentity commits with the host user's git identity; GitName and GitEmail stay
	// the fallback.
	UseHostGitIdentity bool `json:"useHostGitIdentity,omitempty" doc:"Commit with the git identity of the user Studio runs as, when the host has one"`
}

// TeammateHarnessInput is something a teammate also runs on.
type TeammateHarnessInput struct {
	ID         string   `json:"id,omitempty" maxLength:"64" doc:"The one to change, whose chats stay on it; omitted, the one of that harness and provider, or a new one"`
	Harness    string   `json:"harness" enum:"opencode,claude,codex"`
	ProviderID string   `json:"providerId" minLength:"1"`
	Model      string   `json:"model,omitempty" maxLength:"128" doc:"The model its chats start on, as the teammate's"`
	Models     []string `json:"models,omitempty" maxItems:"20" doc:"Models also offered in chats on it"`
}

func (s *Server) registerTeammates(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "listProviderKinds", Method: http.MethodGet, Path: "/api/provider-kinds", Tags: []string{"providers"},
		Description: "The fixed table of provider kinds and the harnesses each supports.",
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body []ProviderKind }, error) {
		out := []ProviderKind{}
		for _, kind := range []string{teammates.KindAnthropicAPI, teammates.KindOpenAIAPI, teammates.KindOpenAICompatible, teammates.KindClaudeSubscription, teammates.KindChatGPTSubscription, teammates.KindClaudeTerminal} {
			k, _ := teammates.LookupKind(kind)
			out = append(out, ProviderKind{Kind: k.Kind, Harnesses: k.Harnesses, APIKey: k.APIKey, Host: k.Host, EnvVar: k.EnvVar, Terminal: k.Terminal})
		}
		return &struct{ Body []ProviderKind }{out}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "listProviders", Method: http.MethodGet, Path: "/api/environments/{env}/providers", Tags: []string{"providers"},
	}, func(ctx context.Context, in *envPath) (*struct{ Body []ProviderView }, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		list, err := s.Store.Providers(ctx, in.Env)
		if err != nil {
			return nil, apiError(err)
		}
		out := make([]ProviderView, len(list))
		for i, p := range list {
			out[i] = s.providerViewOf(ctx, p)
		}
		return &struct{ Body []ProviderView }{out}, nil
	})

	type createProviderIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		Body struct {
			Name    string `json:"name" minLength:"1" maxLength:"64"`
			Kind    string `json:"kind" enum:"anthropic_api,openai_api,openai_compatible,claude_subscription,chatgpt_subscription,claude_terminal"`
			APIKey  string `json:"apiKey,omitempty" writeOnly:"true" doc:"API-key kinds: the key. It is sealed in the vault on arrival and never returned."`
			BaseURL string `json:"baseUrl,omitempty" maxLength:"2048" doc:"openai_compatible only: the base URL, https:// on a public host, or http:// on this computer or the local network (which Studio opens to sandboxes in Ports and LAN)"`
			Model   string `json:"model,omitempty" maxLength:"128" doc:"openai_compatible only: the endpoint's single model"`
			Images  bool   `json:"images,omitempty" doc:"openai_compatible only: the model takes images. Without it, prompts with images are refused and browser notes go as text."`
			Context int    `json:"contextWindow,omitempty" minimum:"0" maximum:"100000000" doc:"openai_compatible only: the models' context window in tokens. Without it the agent can't compact a conversation or say how full it is."`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "createProvider", Method: http.MethodPost, Path: "/api/environments/{env}/providers", Tags: []string{"providers"},
		DefaultStatus: http.StatusCreated,
		Description:   "API-key providers store their key as a vault secret bound to the vendor's API host, so guests only ever see a placeholder. It adds no teammate: createDefaultTeammate adds the guided setup's.",
	}, func(ctx context.Context, in *createProviderIn) (*struct{ Body ProviderView }, error) {
		b := in.Body
		v, err := s.addProvider(ctx, in.Env, newProvider{Name: b.Name, Kind: b.Kind, APIKey: b.APIKey, BaseURL: b.BaseURL, Model: b.Model, Images: b.Images, Context: b.Context})
		if err != nil {
			return nil, err
		}
		return &struct{ Body ProviderView }{v}, nil
	})

	type updateProviderIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"Provider ID"`
		Body struct {
			APIKey    *string `json:"apiKey,omitempty" writeOnly:"true" doc:"A new key. Omit it to keep the stored one."`
			RemoveKey bool    `json:"removeKey,omitempty" doc:"openai_compatible only: removes the stored key; the provider works without one"`
			BaseURL   *string `json:"baseUrl,omitempty" maxLength:"2048" doc:"openai_compatible only"`
			Model     *string `json:"model,omitempty" maxLength:"128" doc:"openai_compatible only"`
			Images    *bool   `json:"images,omitempty" doc:"openai_compatible only"`
			Context   *int    `json:"contextWindow,omitempty" minimum:"0" maximum:"100000000" doc:"openai_compatible only: 0 for unknown"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "updateProvider", Method: http.MethodPut, Path: "/api/environments/{env}/providers/{id}", Tags: []string{"providers"},
		Description: "The name and kind are fixed at creation. Omitted fields keep their values.",
	}, func(ctx context.Context, in *updateProviderIn) (*struct{ Body ProviderView }, error) {
		p, err := s.Store.Provider(ctx, in.Env, in.ID)
		if err != nil {
			return nil, apiError(err)
		}
		b := in.Body
		var u store.ProviderUpdate
		var opened *teammates.Endpoint
		k, _ := teammates.LookupKind(p.Kind)
		if b.RemoveKey && (!k.KeyOptional || b.APIKey != nil) {
			return nil, huma.Error422UnprocessableEntity("only an OpenAI-compatible provider's key can be removed, and not while a new one is given")
		}
		if p.Kind == teammates.KindOpenAICompatible {
			e, err := teammates.ParseBaseURL(p.BaseURL)
			if b.BaseURL != nil {
				e, err = teammates.ParseBaseURL(*b.BaseURL)
			}
			if err != nil {
				return nil, apiError(err)
			}
			keyed := b.APIKey != nil || p.SecretID != "" && !b.RemoveKey
			if !e.TakesKey() && keyed {
				return nil, huma.Error422UnprocessableEntity(lanKeyRefused)
			}
			if b.BaseURL != nil {
				u.BaseURL, u.Hosts = &e.URL, []string{e.Host}
				opened = &e
			}
			if b.Model != nil {
				if err := teammates.CheckModel(*b.Model); err != nil {
					return nil, apiError(err)
				}
				u.Model = b.Model
			}
			u.Images, u.Context = b.Images, b.Context
		} else if b.BaseURL != nil || b.Model != nil {
			return nil, huma.Error422UnprocessableEntity("only OpenAI-compatible providers have a base URL and model")
		} else if b.Images != nil {
			return nil, huma.Error422UnprocessableEntity(noImagesSetting)
		} else if b.Context != nil {
			return nil, huma.Error422UnprocessableEntity(noContextSetting)
		}
		// A provider whose key was never added (an import) gets its first key here; the rest of
		// the update is applied before it, so the key is bound to the host the update names.
		addKey := false
		if b.APIKey != nil {
			switch {
			case !k.APIKey:
				return nil, huma.Error422UnprocessableEntity("subscription providers log in instead of taking an API key")
			case p.SecretID == "":
				addKey = true
			default:
				if u.Sealed, err = s.Vault.SealValue(p.SecretID, *b.APIKey); err != nil {
					return nil, apiError(err)
				}
			}
		}
		updated, err := s.Store.UpdateProvider(ctx, in.Env, in.ID, u)
		if err != nil {
			return nil, apiError(err)
		}
		removed := b.RemoveKey && p.SecretID != ""
		if removed {
			if updated, err = s.Store.DetachProviderSecret(ctx, in.Env, in.ID); err != nil {
				return nil, apiError(err)
			}
		}
		if opened != nil {
			s.openEndpoint(ctx, in.Env, *opened)
		}
		if addKey {
			host, err := providerHost(updated)
			if err != nil {
				return nil, apiError(err)
			}
			sec, err := s.Vault.Prepare(in.Env, teammates.SecretName(updated.Name, updated.ID), *b.APIKey, []string{host}, "Key of provider "+updated.Name)
			if err != nil {
				return nil, apiError(err)
			}
			if updated, err = s.Store.AttachProviderSecret(ctx, in.Env, in.ID, sec); err != nil {
				return nil, apiError(err)
			}
		}
		if u.Sealed != nil || u.Hosts != nil || addKey || removed {
			s.Vault.Changed(in.Env)
			s.publishSecrets(in.Env)
		}
		s.publishTeammates(in.Env)
		return &struct{ Body ProviderView }{s.providerViewOf(ctx, updated)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "deleteProvider", Method: http.MethodDelete, Path: "/api/environments/{env}/providers/{id}", Tags: []string{"providers"},
		DefaultStatus: http.StatusNoContent,
		Description:   "Deletes the provider and its key. Refused while a teammate uses the provider.",
	}, func(ctx context.Context, in *providerPath) (*struct{}, error) {
		p, err := s.Store.Provider(ctx, in.Env, in.ID)
		if err != nil {
			return nil, apiError(err)
		}
		if err := s.Store.DeleteProvider(ctx, in.Env, in.ID); err != nil {
			return nil, apiError(err)
		}
		if s.Login != nil {
			s.Login.Forget(ctx, p)
		}
		if p.SecretID != "" {
			s.Vault.Changed(in.Env)
			s.publishSecrets(in.Env)
		}
		s.publishTeammates(in.Env)
		return nil, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "switchProviderToTerminal", Method: http.MethodPost, Path: "/api/environments/{env}/providers/{id}/switch-to-terminal", Tags: []string{"providers"},
		Summary: "Move a Claude subscription's sign-in onto the computers",
		Description: "Turns a Claude subscription whose sign-in Studio holds into one that signs in inside each computer: Studio deletes the sign-in it holds and its utility VM, " +
			"and the provider's teammates become terminal only. Each computer then signs in once, in Claude Code itself.",
	}, func(ctx context.Context, in *providerPath) (*struct{ Body ProviderView }, error) {
		p, err := s.Store.Provider(ctx, in.Env, in.ID)
		if err != nil {
			return nil, apiError(err)
		}
		if p.Kind != teammates.KindClaudeSubscription {
			return nil, huma.Error422UnprocessableEntity("only a Claude subscription whose sign-in Studio holds can switch")
		}
		if err := s.Store.SwitchToTerminal(ctx, in.Env, in.ID); err != nil {
			return nil, apiError(err)
		}
		if s.Login != nil {
			s.Login.Forget(ctx, p)
		}
		if p.SecretID != "" {
			s.Vault.Changed(in.Env)
			s.publishSecrets(in.Env)
		}
		s.publishTeammates(in.Env)
		updated, err := s.Store.Provider(ctx, in.Env, in.ID)
		if err != nil {
			return nil, apiError(err)
		}
		return &struct{ Body ProviderView }{s.providerViewOf(ctx, updated)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "listTeammates", Method: http.MethodGet, Path: "/api/environments/{env}/teammates", Tags: []string{"teammates"},
	}, func(ctx context.Context, in *envPath) (*struct{ Body []store.Teammate }, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		list, err := s.Store.Teammates(ctx, in.Env)
		return &struct{ Body []store.Teammate }{list}, apiError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "getTeammate", Method: http.MethodGet, Path: "/api/environments/{env}/teammates/{id}", Tags: []string{"teammates"},
	}, func(ctx context.Context, in *teammatePath) (*struct{ Body store.Teammate }, error) {
		p, err := s.Store.Teammate(ctx, in.Env, in.ID)
		return &struct{ Body store.Teammate }{p}, apiError(err)
	})

	type createTeammateIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		Body NewTeammateInput
	}
	huma.Register(api, huma.Operation{
		OperationID: "createTeammate", Method: http.MethodPost, Path: "/api/environments/{env}/teammates", Tags: []string{"teammates"},
		DefaultStatus: http.StatusCreated,
	}, func(ctx context.Context, in *createTeammateIn) (*struct{ Body store.Teammate }, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		p, err := s.teammateFrom(ctx, in.Env, store.NewID(), in.Body.TeammateInput)
		if err != nil {
			return nil, err
		}
		if err := s.checkAllowClaude(ctx, in.Env, p.ProviderID, in.Body.AllowClaude); err != nil {
			return nil, err
		}
		if p, err = s.Store.CreateTeammate(ctx, p); err != nil {
			return nil, apiError(err)
		}
		s.publishTeammates(in.Env)
		if in.Body.AllowClaude {
			if err := s.allowClaudeHosts(ctx, in.Env, p.ID); err != nil {
				return nil, err
			}
		}
		return &struct{ Body store.Teammate }{p}, nil
	})

	type createDefaultTeammateIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		Body DefaultTeammateInput
	}
	huma.Register(api, huma.Operation{
		OperationID: "createDefaultTeammate", Method: http.MethodPost, Path: "/api/environments/{env}/teammates/default", Tags: []string{"teammates"},
		DefaultStatus: http.StatusCreated,
		Description:   "Adds the default teammate, Iris, as the guided setup offers it. Adding a provider creates no teammate.",
	}, func(ctx context.Context, in *createDefaultTeammateIn) (*struct{ Body store.Teammate }, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		t, err := s.createDefaultTeammate(ctx, in.Env, in.Body)
		if err != nil {
			return nil, err
		}
		s.publishTeammates(in.Env)
		if in.Body.AllowClaude {
			if err := s.allowClaudeHosts(ctx, in.Env, t.ID); err != nil {
				return nil, err
			}
		}
		return &struct{ Body store.Teammate }{t}, nil
	})

	type teammateEffortIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"Teammate ID"`
		Body struct {
			Effort string `json:"effort" enum:",low,medium,high,xhigh,max" doc:"The thinking level; empty for the model's own default"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "setTeammateEffort", Method: http.MethodPut, Path: "/api/environments/{env}/teammates/{id}/effort", Tags: []string{"teammates"},
		Description: "Sets how long the teammate's agents think before they answer: chats without a level of their own from their next " +
			"message, check-ins and scheduled runs too, and the terminals of Claude Code and Codex when they start.",
	}, func(ctx context.Context, in *teammateEffortIn) (*struct{ Body store.Teammate }, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		var t store.Teammate
		if err := s.settingsEdit(ctx, in.Env, []string{in.ID}, func(ctx context.Context) error {
			var err error
			t, err = s.Store.SetTeammateEffort(ctx, in.Env, in.ID, in.Body.Effort)
			return err
		}); err != nil {
			return nil, apiError(err)
		}
		s.publishTeammates(in.Env)
		return &struct{ Body store.Teammate }{t}, nil
	})

	type updateTeammateIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"Teammate ID"`
		Body TeammateInput
	}
	huma.Register(api, huma.Operation{
		OperationID: "updateTeammate", Method: http.MethodPut, Path: "/api/environments/{env}/teammates/{id}", Tags: []string{"teammates"},
	}, func(ctx context.Context, in *updateTeammateIn) (*struct{ Body store.Teammate }, error) {
		if _, err := s.Store.Teammate(ctx, in.Env, in.ID); err != nil {
			return nil, apiError(err)
		}
		p, err := s.teammateFrom(ctx, in.Env, in.ID, in.Body)
		if err != nil {
			return nil, err
		}
		if err := s.settingsEdit(ctx, in.Env, []string{in.ID}, func(ctx context.Context) error {
			var err error
			p, err = s.Store.UpdateTeammate(ctx, p)
			return err
		}); err != nil {
			return nil, apiError(err)
		}
		s.publishTeammates(in.Env)
		return &struct{ Body store.Teammate }{p}, nil
	})

	type setMemoryIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"Teammate ID"`
		Body struct {
			Learn *bool `json:"learn,omitempty" doc:"Learn facts from its chats and sessions"`
			Dream *bool `json:"dream,omitempty" doc:"Dream every night and after 25 new facts"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "setTeammateMemory", Method: http.MethodPut, Path: "/api/environments/{env}/teammates/{id}/memory", Tags: []string{"teammates"},
		Description: "Sets what the teammate's memory does on its own (docs/memory.md): learning from its chats and sessions, and dreaming. A switch left out stays.",
	}, func(ctx context.Context, in *setMemoryIn) (*struct{ Body store.Teammate }, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		var t store.Teammate
		if err := s.settingsEdit(ctx, in.Env, []string{in.ID}, func(ctx context.Context) error {
			var err error
			t, err = s.Store.SetTeammateMemory(ctx, in.Env, in.ID, in.Body.Learn, in.Body.Dream)
			return err
		}); err != nil {
			return nil, apiError(err)
		}
		s.publishTeammates(in.Env)
		return &struct{ Body store.Teammate }{t}, nil
	})

	type setRepositoryIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"Teammate ID"`
		Body struct {
			On bool `json:"on" doc:"Keep a Studio repository for the teammate"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "setTeammateRepository", Method: http.MethodPut, Path: "/api/environments/{env}/teammates/{id}/repository", Tags: []string{"teammates"},
		Description: "Turns the teammate's Studio repository on or off (docs/design/studio-repository.md), an experiment: a git repository " +
			"on the host that its computers clone at ~/studio, and whose pushes Studio checks. On creates it and clones it into the teammate's " +
			"running computers; off keeps it, and the computers keep their clones.",
	}, func(ctx context.Context, in *setRepositoryIn) (*struct{ Body store.Teammate }, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		var t store.Teammate
		was, err := s.Store.Teammate(ctx, in.Env, in.ID)
		if err == nil && was.StudioRepo && !in.Body.On && s.Git != nil {
			// The activity log's rows waiting for the day's commit go in first, under the
			// repository's lock with the switch, and live/approvals says it is off.
			t, err = s.Git.TurnStudioRepoOff(ctx, was)
		} else {
			t, err = s.Store.SetTeammateStudioRepo(ctx, in.Env, in.ID, in.Body.On)
		}
		if err != nil {
			return nil, apiError(err)
		}
		if t.StudioRepo && s.Git != nil {
			if err := s.Git.StudioTurnedOn(ctx, t); err != nil {
				return nil, apiError(err)
			}
		}
		s.publishTeammates(in.Env)
		return &struct{ Body store.Teammate }{t}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "deleteTeammate", Method: http.MethodDelete, Path: "/api/environments/{env}/teammates/{id}", Tags: []string{"teammates"},
		DefaultStatus: http.StatusNoContent,
		Description:   "Deletes the teammate, the network rules scoped to it and its Studio repository. Refused while it owns sandboxes.",
	}, func(ctx context.Context, in *teammatePath) (*struct{}, error) {
		if err := s.forgetBrowser(ctx, in.Env, in.ID); err != nil {
			return nil, err
		}
		if err := s.Store.DeleteTeammate(ctx, in.Env, in.ID); err != nil {
			return nil, apiError(err)
		}
		if s.Git != nil {
			if err := s.Git.RemoveStudioRepo(in.Env, in.ID); err != nil {
				s.Log.Warn("a deleted teammate's Studio repository stays", "teammate", in.ID, "err", err)
			}
		}
		s.publishTeammates(in.Env)
		// Its rules are gone; held connections and cached rules must see that.
		return nil, apiError(s.Policy.Settle(ctx, in.Env))
	})

	type copyTeammateIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"Teammate ID"`
		Body struct {
			TargetEnvironmentID string `json:"targetEnvironmentId" minLength:"1" doc:"The environment to copy the teammate to; not the one it is in"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "copyTeammate", Method: http.MethodPost, Path: "/api/environments/{env}/teammates/{id}/copy", Tags: []string{"teammates"},
		DefaultStatus: http.StatusCreated,
		Description: "Creates a copy of the teammate in another environment, with its name (a number is added if taken), role, avatar, soul, " +
			"harness, model, git identity and approval scope. How far it goes without the user comes along up to suggests: a teammate that acts on its own " +
			"only suggests in the copy, until the user turns acts on there. The copy uses the target environment's provider of the same kind, preferring one with the same name; " +
			"without one it has no provider until one is chosen, and what it also runs on is left out. Sandboxes, chats, memory, secrets and provider keys are not copied.",
	}, func(ctx context.Context, in *copyTeammateIn) (*struct{ Body store.Teammate }, error) {
		src, err := s.Store.Teammate(ctx, in.Env, in.ID)
		if err != nil {
			return nil, apiError(err)
		}
		target := in.Body.TargetEnvironmentID
		if target == in.Env {
			return nil, huma.Error422UnprocessableEntity("the teammate is already in this environment")
		}
		if _, err := s.Store.Environment(ctx, target); errors.Is(err, store.ErrNotFound) {
			return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("environment %s does not exist", target))
		} else if err != nil {
			return nil, apiError(err)
		}
		p := store.Teammate{
			ID: store.NewID(), EnvironmentID: target, Role: src.Role, Avatar: src.Avatar, ApprovalScope: src.ApprovalScope,
			Soul: src.Soul, Harness: src.Harness, Model: src.Model, Models: src.Models, Effort: src.Effort, GitName: src.GitName, GitEmail: src.GitEmail,
			UseHostGitIdentity: src.UseHostGitIdentity, OnItsOwn: atMostSuggests(src.OnItsOwn), OwnTurns: src.OwnTurns,
		}
		if p.ProviderID, err = s.matchingProvider(ctx, in.Env, target, src.ProviderID); err != nil {
			return nil, err
		}
		for _, h := range src.Harnesses {
			if h.ProviderID, err = s.matchingProvider(ctx, in.Env, target, h.ProviderID); err != nil {
				return nil, err
			}
			// Two providers there may have one match here.
			if h.ProviderID != "" && !runsAlready(p, h.Harness, h.ProviderID) {
				p.Harnesses = append(p.Harnesses, h)
			}
		}
		existing, err := s.Store.Teammates(ctx, target)
		if err != nil {
			return nil, apiError(err)
		}
		p.Name = uniqueName(src.Name, func(n string) bool {
			return slices.ContainsFunc(existing, func(t store.Teammate) bool { return t.Name == n })
		})
		created, err := s.Store.CreateTeammate(ctx, p)
		if err != nil {
			return nil, apiError(err)
		}
		s.publishTeammates(target)
		return &struct{ Body store.Teammate }{created}, nil
	})
}

// matchingProvider returns the provider of environment to that a teammate copied from
// environment from, with provider fromID, is given: one of the same kind, preferring one with
// the same name. It returns "" if there is none, and the teammate then has no provider.
func (s *Server) matchingProvider(ctx context.Context, from, to, fromID string) (string, error) {
	var kind, name string
	if fromID != "" {
		src, err := s.Store.Provider(ctx, from, fromID)
		if err != nil {
			return "", apiError(err)
		}
		kind, name = src.Kind, src.Name
	}
	if kind == "" {
		return "", nil
	}
	list, err := s.Store.Providers(ctx, to)
	if err != nil {
		return "", apiError(err)
	}
	match := ""
	for _, p := range list {
		if p.Kind != kind {
			continue
		}
		if p.Name == name {
			return p.ID, nil
		}
		if match == "" {
			match = p.ID
		}
	}
	return match, nil
}

// teammateFrom validates in and returns the teammate it describes, with defaults filled in.
func (s *Server) teammateFrom(ctx context.Context, env, id string, in TeammateInput) (store.Teammate, error) {
	p := store.Teammate{
		ID: id, EnvironmentID: env, Name: in.Name, Role: strings.TrimSpace(in.Role), Avatar: in.Avatar, Soul: in.Soul,
		Harness: in.Harness, ProviderID: in.ProviderID, Model: strings.TrimSpace(in.Model),
		GitName: strings.TrimSpace(in.GitName), GitEmail: strings.TrimSpace(in.GitEmail), ApprovalScope: in.ApprovalScope,
		UseHostGitIdentity: in.UseHostGitIdentity,
	}
	if p.ApprovalScope == "" {
		p.ApprovalScope = teammates.ScopeEnvironment
	}
	if p.GitName == "" {
		p.GitName = p.Name
	}
	if p.GitEmail == "" {
		p.GitEmail = teammates.DefaultGitEmail(p.Name, id)
	}
	for _, err := range []error{
		teammates.CheckName("teammate", p.Name), teammates.CheckRole(p.Role), teammates.CheckAvatar(p.Avatar),
		teammates.CheckSoul(p.Soul), teammates.CheckGitName(p.GitName), teammates.CheckGitEmail(p.GitEmail),
	} {
		if err != nil {
			return p, apiError(err)
		}
	}
	provider, err := s.Store.Provider(ctx, env, in.ProviderID)
	if errors.Is(err, store.ErrNotFound) {
		return p, huma.Error422UnprocessableEntity(fmt.Sprintf("provider %s is not in this environment", in.ProviderID))
	}
	if err != nil {
		return p, apiError(err)
	}
	if p.Model, p.Models, err = modelsOn(provider, p.Harness, p.Model, in.Models); err != nil {
		return p, err
	}
	if in.Harnesses != nil {
		p.Harnesses = []store.TeammateHarness{}
	}
	for _, h := range in.Harnesses {
		on, err := s.Store.Provider(ctx, env, h.ProviderID)
		if errors.Is(err, store.ErrNotFound) {
			return p, huma.Error422UnprocessableEntity(fmt.Sprintf("provider %s is not in this environment", h.ProviderID))
		}
		if err != nil {
			return p, apiError(err)
		}
		if p, err = alsoRunsOn(p, provider, on, store.TeammateHarness{ID: h.ID, Harness: h.Harness, Model: strings.TrimSpace(h.Model), Models: h.Models}); err != nil {
			return p, err
		}
	}
	return p, nil
}

// modelsOn checks a harness of provider with its default model and the ones it also offers, and
// returns them with the default filled in.
func modelsOn(provider store.Provider, harness, model string, models []string) (string, []string, error) {
	k, _ := teammates.LookupKind(provider.Kind)
	if !teammates.Supports(provider.Kind, harness) {
		return "", nil, huma.Error422UnprocessableEntity(fmt.Sprintf("provider %s can't run %s; it supports %s", provider.Name, harness, strings.Join(k.Harnesses, " and ")))
	}
	if model == "" && provider.Kind == teammates.KindOpenAICompatible {
		model = provider.Model
	}
	if model == "" && k.APIKey {
		return "", nil, huma.Error422UnprocessableEntity("API-key providers need a model")
	}
	if model != "" {
		if err := teammates.CheckModel(model); err != nil {
			return "", nil, apiError(err)
		}
	}
	models, err := offeredModels(model, models)
	return model, models, err
}

// maxHarnesses bounds what a teammate runs on besides its default.
const maxHarnesses = 8

// alsoRunsOn adds h on provider to what p, whose default provider is own, also runs on.
func alsoRunsOn(p store.Teammate, own, provider store.Provider, h store.TeammateHarness) (store.Teammate, error) {
	refuse := func(format string, args ...any) (store.Teammate, error) {
		return p, huma.Error422UnprocessableEntity(fmt.Sprintf(format, args...))
	}
	switch {
	case teammates.TerminalOnly(own.Kind):
		return refuse("%s is terminal only, so there are no chats to run on something else", p.Name)
	case teammates.TerminalOnly(provider.Kind):
		return refuse("provider %s signs in inside the computer's terminal, so no chat can run on it", provider.Name)
	case runsAlready(p, h.Harness, provider.ID):
		return refuse("%s already runs %s on provider %s; offer more models there instead", p.Name, h.Harness, provider.Name)
	case len(p.Harnesses) >= maxHarnesses:
		return refuse("a teammate runs on at most %d things besides its default", maxHarnesses)
	}
	var err error
	if h.Model, h.Models, err = modelsOn(provider, h.Harness, h.Model, h.Models); err != nil {
		return p, err
	}
	h.ProviderID = provider.ID
	p.Harnesses = append(p.Harnesses, h)
	return p, nil
}

// runsAlready says whether p runs harness on a provider, by default or besides.
func runsAlready(p store.Teammate, harness, providerID string) bool {
	return p.Harness == harness && p.ProviderID == providerID ||
		slices.ContainsFunc(p.Harnesses, func(h store.TeammateHarness) bool { return h.Harness == harness && h.ProviderID == providerID })
}

// maxOfferedModels bounds the models a teammate offers besides its default.
const maxOfferedModels = 20

// offeredModels checks the models a teammate offers besides def, and drops def and repeats.
func offeredModels(def string, in []string) ([]string, error) {
	out := []string{}
	for _, m := range in {
		m = strings.TrimSpace(m)
		if m == "" || m == def || slices.Contains(out, m) {
			continue
		}
		if err := teammates.CheckModel(m); err != nil {
			return nil, apiError(err)
		}
		out = append(out, m)
	}
	if len(out) > maxOfferedModels {
		return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("a teammate offers at most %d models besides its default", maxOfferedModels))
	}
	return out, nil
}

// DefaultTeammateInput is what the default teammate runs on. Each field left out follows the
// provider: the environment's first, its kind's usual harness and that harness's model.
type DefaultTeammateInput struct {
	ProviderID  string `json:"providerId,omitempty" doc:"Defaults to the environment's first provider"`
	Harness     string `json:"harness,omitempty" enum:"opencode,claude,codex" doc:"Defaults to the provider kind's usual harness"`
	Model       string `json:"model,omitempty" maxLength:"128" doc:"Defaults to the usual model of the provider kind and harness"`
	AllowClaude bool   `json:"allowClaude,omitempty" doc:"Claude subscription (terminal) teammates only: also adds the network rules that let the teammate's computers reach api.anthropic.com and claude.ai, where Claude Code talks to Anthropic directly through a tunnel Studio can't look inside"`
}

// NewTeammateInput is a teammate to create.
type NewTeammateInput struct {
	TeammateInput
	AllowClaude bool `json:"allowClaude,omitempty" doc:"Claude subscription (terminal) teammates only: also adds the network rules that let the teammate's computers reach api.anthropic.com and claude.ai, where Claude Code talks to Anthropic directly through a tunnel Studio can't look inside"`
}

// claudeRuleNote is the note on the rules allowClaude adds.
const claudeRuleNote = "Claude Code talks to Anthropic directly; Studio can't look inside these connections."

// checkAllowClaude answers 422 when allow is asked for a teammate whose provider isn't terminal only.
func (s *Server) checkAllowClaude(ctx context.Context, env, providerID string, allow bool) error {
	if !allow {
		return nil
	}
	p, err := s.Store.Provider(ctx, env, providerID)
	if err != nil {
		return apiError(err)
	}
	if !teammates.TerminalOnly(p.Kind) {
		return huma.Error422UnprocessableEntity("allowClaude is for teammates on a Claude subscription (terminal) provider")
	}
	return nil
}

// allowClaudeHosts adds the rules a terminal-only teammate's Claude Code works with, for the
// teammate's computers, as the form that adds it asked with the user's consent: Anthropic's
// API and claude.ai, which the gateway then tunnels (policy.ClaudeTeammateHosts). They are
// ordinary rules, listed and removable on the Rules page.
func (s *Server) allowClaudeHosts(ctx context.Context, env, teammateID string) error {
	for _, host := range policy.ClaudeTeammateHosts {
		in := RuleInput{Host: host, Ports: []int{443}, Action: store.ActionAllow, TeammateID: teammateID, Note: claudeRuleNote}
		if _, err := s.changeRule(ctx, env, ruleChange{Input: in}, nil); err != nil {
			return httpError(err)
		}
	}
	return nil
}

// createDefaultTeammate creates the default teammate (docs/teammates.md#default-teammate), which
// the guided setup offers. Its fields go through the same checks as any teammate's.
func (s *Server) createDefaultTeammate(ctx context.Context, envID string, in DefaultTeammateInput) (store.Teammate, error) {
	var p store.Provider
	if in.ProviderID != "" {
		found, err := s.Store.Provider(ctx, envID, in.ProviderID)
		if errors.Is(err, store.ErrNotFound) {
			return store.Teammate{}, huma.Error422UnprocessableEntity(fmt.Sprintf("provider %s is not in this environment", in.ProviderID))
		}
		if err != nil {
			return store.Teammate{}, apiError(err)
		}
		p = found
	} else {
		list, err := s.Store.Providers(ctx, envID)
		if err != nil {
			return store.Teammate{}, apiError(err)
		}
		if len(list) == 0 {
			return store.Teammate{}, huma.Error422UnprocessableEntity("add a provider first: the default teammate runs on one")
		}
		p = list[0]
	}
	if err := s.checkAllowClaude(ctx, envID, p.ID, in.AllowClaude); err != nil {
		return store.Teammate{}, err
	}
	harness, model := teammates.DefaultTeammateHarness(p.Kind)
	if in.Harness != "" && in.Harness != harness {
		harness, model = in.Harness, ""
	}
	if in.Model != "" {
		model = in.Model
	}
	t, err := s.teammateFrom(ctx, envID, store.NewID(), TeammateInput{
		Name: teammates.DefaultTeammateName, Role: teammates.DefaultTeammateRole, Soul: teammates.DefaultTeammateSoul,
		Harness: harness, ProviderID: p.ID, Model: model,
		GitName: teammates.DefaultTeammateGitName, GitEmail: teammates.DefaultTeammateGitEmail,
	})
	if err != nil {
		return store.Teammate{}, err
	}
	t, err = s.Store.CreateTeammate(ctx, t)
	return t, apiError(err)
}

// checkTeammate answers 422 unless teammateID is empty or a teammate of the environment.
func (s *Server) checkTeammate(ctx context.Context, env, teammateID string) error {
	if teammateID == "" {
		return nil
	}
	_, err := s.Store.Teammate(ctx, env, teammateID)
	if errors.Is(err, store.ErrNotFound) {
		return huma.Error422UnprocessableEntity(fmt.Sprintf("teammate %s is not in this environment", teammateID))
	}
	return apiError(err)
}

// publishTeammates tells open tabs that the environment's teammates or providers changed.
func (s *Server) publishTeammates(envID string) {
	s.GitDefault.Kick() // a new one goes into git
	s.Bus.Publish(events.Event{Topic: events.TopicTeammates, EnvironmentID: envID})
}

// legacyClaudeRefused refuses a new Claude subscription whose sign-in Studio would hold. Those
// added before keep working until they are switched (switchProviderToTerminal).
const legacyClaudeRefused = "Studio no longer holds new Claude subscription sign-ins: add a Claude subscription " +
	"of kind claude_terminal instead, which signs in inside each computer, in Claude Code itself"

// newProvider is a provider to create: by the API, or from a key imported from the host.
type newProvider struct {
	Name, Kind, APIKey, BaseURL, Model string
	Images                             bool
	Context                            int
}

// noImagesSetting refuses the images setting of a provider kind whose models all take images.
const noImagesSetting = "only OpenAI-compatible providers say whether their model takes images: the models of the other kinds all do"

// noContextSetting refuses a context window for a provider kind whose agents know their models'.
const noContextSetting = "only OpenAI-compatible providers take a context window: the agents know the other kinds' models"

// addProvider creates a provider of env. An API key is sealed in the vault, bound to the
// vendor's host; the first provider of an environment without teammates brings the default
// teammate.
func (s *Server) addProvider(ctx context.Context, env string, b newProvider) (ProviderView, error) {
	if err := s.checkEnvironment(ctx, env); err != nil {
		return ProviderView{}, err
	}
	k, ok := teammates.LookupKind(b.Kind)
	if !ok {
		return ProviderView{}, huma.Error422UnprocessableEntity("unknown provider kind")
	}
	if b.Kind == teammates.KindClaudeSubscription {
		return ProviderView{}, huma.Error422UnprocessableEntity(legacyClaudeRefused)
	}
	if err := teammates.CheckName("provider", b.Name); err != nil {
		return ProviderView{}, apiError(err)
	}
	p := store.Provider{ID: store.NewID(), EnvironmentID: env, Name: b.Name, Kind: b.Kind}
	host := k.Host
	var endpoint *teammates.Endpoint
	if b.Kind == teammates.KindOpenAICompatible {
		e, err := teammates.ParseBaseURL(b.BaseURL)
		if err != nil {
			return ProviderView{}, apiError(err)
		}
		p.BaseURL, host, endpoint = e.URL, e.Host, &e
		if b.Model == "" {
			return ProviderView{}, huma.Error422UnprocessableEntity("OpenAI-compatible providers need a model")
		}
		if err := teammates.CheckModel(b.Model); err != nil {
			return ProviderView{}, apiError(err)
		}
		p.Model, p.Images, p.ContextWindow = b.Model, b.Images, b.Context
	} else if b.BaseURL != "" || b.Model != "" {
		return ProviderView{}, huma.Error422UnprocessableEntity("only OpenAI-compatible providers have a base URL and model")
	} else if b.Images {
		return ProviderView{}, huma.Error422UnprocessableEntity(noImagesSetting)
	} else if b.Context != 0 {
		return ProviderView{}, huma.Error422UnprocessableEntity(noContextSetting)
	}
	var sec *store.Secret
	switch {
	case k.APIKey && b.APIKey == "" && !k.KeyOptional:
		return ProviderView{}, huma.Error422UnprocessableEntity("this provider needs an API key")
	case k.APIKey && b.APIKey == "":
	case endpoint != nil && !endpoint.TakesKey():
		return ProviderView{}, huma.Error422UnprocessableEntity(lanKeyRefused)
	case k.APIKey:
		prepared, err := s.Vault.Prepare(env, teammates.SecretName(b.Name, p.ID), b.APIKey, []string{host}, "Key of provider "+b.Name)
		if err != nil {
			return ProviderView{}, apiError(err)
		}
		sec = &prepared
	case b.APIKey != "":
		return ProviderView{}, huma.Error422UnprocessableEntity("subscription providers log in instead of taking an API key")
	}
	created, err := s.Store.CreateProvider(ctx, p, sec)
	if err != nil {
		return ProviderView{}, apiError(err)
	}
	if endpoint != nil {
		s.openEndpoint(ctx, env, *endpoint)
	}
	if sec != nil {
		s.Vault.Changed(env)
		s.publishSecrets(env)
	}
	s.publishTeammates(env)
	return s.providerViewOf(ctx, created), nil
}
