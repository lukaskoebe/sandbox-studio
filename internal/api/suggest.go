package api

import (
	"context"
	"errors"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/chat"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/suggest"
)

// Suggested changes (docs/design/agent-work-and-review.md#7-suggested-changes): an agent
// suggests a change to a setting with `studio suggest`, internal/suggest raises its card, and
// Apply makes it here, with the same function as the setting's page, so the two can't drift.

// ruleChange is one change on the Rules page: Add (no ID), Save (an ID and the rule) or Delete.
type ruleChange struct {
	ID      string
	Input   RuleInput
	Expires *time.Time
	Delete  bool
}

// changeRule makes a change on the Rules page, which applying a suggested rule makes too: the
// rule checked as the page checks it, its write made by commit (nil: on its own), and then the
// held connections it decides settled. Errors are the page's, or commit's as they are.
func (s *Server) changeRule(ctx context.Context, env string, ch ruleChange, commit func(store.Rule, store.Write) error) (store.Rule, error) {
	var r store.Rule
	var write store.Write
	if ch.Delete {
		r = store.Rule{EnvironmentID: env, ID: ch.ID}
		write = func(ctx context.Context, tx store.Tx) error { return store.DeleteRuleTx(ctx, tx, env, ch.ID) }
	} else {
		expires, err := expiryFrom(ch.Expires)
		if err != nil {
			return r, err
		}
		if r, err = s.ruleFrom(ctx, env, ch.Input); err != nil {
			return r, err
		}
		if ch.ID == "" {
			r.ExpiresAt = expires
			r = store.NewRule(r)
			write = func(ctx context.Context, tx store.Tx) error { return store.InsertRuleTx(ctx, tx, r) }
		} else {
			r.ID = ch.ID
			write = func(ctx context.Context, tx store.Tx) error { return store.UpdateRuleTx(ctx, tx, r) }
		}
	}
	if commit == nil {
		commit = func(_ store.Rule, w store.Write) error { return s.Store.Commit(ctx, w) }
	}
	// The teammates whose rules it changes: their rules file follows, where it is theirs.
	whose := []string{r.TeammateID}
	if ch.ID != "" {
		if old, err := s.Store.Rule(ctx, env, ch.ID); err == nil {
			whose = append(whose, old.TeammateID)
		}
	}
	// The write, the network settling and the rules files' commits under the repositories'
	// locks, so no push or other edit comes between.
	if err := s.settingsEdit(ctx, env, whose, func(ctx context.Context) error {
		if err := commit(r, write); err != nil {
			return err
		}
		return s.Policy.Settle(ctx, env)
	}); err != nil {
		return r, err
	}
	if ch.ID != "" && !ch.Delete {
		return s.Store.Rule(ctx, env, r.ID)
	}
	return r, nil
}

// setToolPolicy is the MCP server page's policy switch for one tool, which applying a suggested
// policy makes too: its write made by commit (nil: on its own), and the server's computers told.
// Setting a changed tool's policy takes note of the change.
func (s *Server) setToolPolicy(ctx context.Context, env, mcpID, name, policy string, commit func(store.Write) error) error {
	svc, m, err := s.mcpServer(ctx, env, mcpID)
	if err != nil {
		return err
	}
	switch policy {
	case store.MCPAllow, store.MCPReview, store.MCPOff:
	default:
		return huma.Error422UnprocessableEntity("the policy is allow, review or off")
	}
	write := func(ctx context.Context, tx store.Tx) error {
		return store.SetMCPToolPolicyTx(ctx, tx, m.ID, name, policy)
	}
	if commit == nil {
		commit = func(w store.Write) error { return s.Store.Commit(ctx, w) }
	}
	if err := commit(write); err != nil {
		return err
	}
	svc.Changed(env, m.ID)
	return nil
}

// httpError is err as the API answers it: an HTTP error as it is, any other as apiError maps it.
func httpError(err error) error {
	var se huma.StatusError
	if err == nil || errors.As(err, &se) {
		return err
	}
	return apiError(err)
}

// SuggestionSettings are the settings pages' steps that suggested changes take
// (internal/suggest).
func (s *Server) SuggestionSettings() suggest.Settings { return suggestSettings{s} }

type suggestSettings struct{ s *Server }

// ruleInputOf is a rule as the Rules page sends it.
func ruleInputOf(r store.Rule) RuleInput {
	return RuleInput{Host: r.Host, Ports: r.Ports, PortRanges: r.PortRanges, Action: r.Action, Method: r.Method, PathPrefix: r.PathPrefix, SandboxID: r.SandboxID,
		TeammateID: r.TeammateID, BrowserOnly: r.BrowserOnly, Note: r.Note}
}

// invalid is err as a suggestion reads it: what the page refuses, with its words, as
// suggest.Invalid; anything else as it is.
func invalid(err error) error {
	var se huma.StatusError
	if errors.As(err, &se) && se.GetStatus() < 500 {
		return suggest.Invalid{Msg: err.Error()}
	}
	return err
}

func (x suggestSettings) CheckRule(ctx context.Context, env string, r store.Rule) (store.Rule, error) {
	out, err := x.s.ruleFrom(ctx, env, ruleInputOf(r))
	return out, invalid(err)
}

func (x suggestSettings) ChangeRule(ctx context.Context, env string, r store.Rule, del bool, commit func(store.Rule, store.Write) error) error {
	_, err := x.s.changeRule(ctx, env, ruleChange{ID: r.ID, Input: ruleInputOf(r), Delete: del}, commit)
	return invalid(err)
}

func (x suggestSettings) SetToolNote(ctx context.Context, env, mcpID, tool, note string, commit func(store.Write) error) (string, error) {
	out, err := x.s.setToolNote(ctx, env, mcpID, tool, note, store.MCPNoteSuggestion, commit)
	return out, invalid(err)
}

func (x suggestSettings) SetToolPolicy(ctx context.Context, env, mcpID, tool, policy string, commit func(store.Write) error) error {
	return invalid(x.s.setToolPolicy(ctx, env, mcpID, tool, policy, commit))
}

// SendNote writes the user's note declining a suggestion into its chat, as a reminder goes:
// after the turn that runs, starting the computer if it is off. It is the user's word, so it
// spends none of the teammate's turns of the day.
func (x suggestSettings) SendNote(ctx context.Context, env, chatID, text string, from chat.FromSuggestion) error {
	m := leadMessenger(x)
	chats, err := x.s.chats()
	if err != nil {
		return err
	}
	c, err := x.s.Store.Chat(ctx, env, chatID)
	if err != nil {
		return err
	}
	if c.State == store.ChatTerminal {
		return errors.New("the thread runs in a terminal, so Studio can't write in it")
	}
	if err := m.ready(ctx, env, c.SandboxID); err != nil {
		return err
	}
	launch, err := x.s.chatLaunchFor(ctx, env, chatID)
	if err != nil {
		return err
	}
	_, _, err = chats.Enqueue(ctx, env, chatID, launch, chat.Prompt{Text: text, Suggestion: &from}, nil)
	return err
}
