package suggest

import (
	"context"
	"errors"
	"slices"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// SuggestedChange is a suggestion as its card shows it: what it changes, and while it waits, the
// setting now, which the card shows as before.
type SuggestedChange struct {
	Payload
	Now *SuggestionNow `json:"now,omitempty" doc:"The setting now, while the suggestion waits"`
}

// SuggestionNow is the setting a suggestion is about as it is now.
type SuggestionNow struct {
	Rules  []SuggestedRule `json:"rules,omitempty" doc:"For a rule: the rules for its host that apply to the computer now, and for a rule to add that one already covers, the rule that covers it"`
	Level  string          `json:"level,omitempty" enum:"locked,guarded,assisted,open" doc:"For a rule: the security level that decides the computer's connections no rule covers"`
	Policy string          `json:"policy,omitempty" enum:"allow,review,off" doc:"For a tool: its policy now"`
	Note   string          `json:"note,omitempty" doc:"For a tool's note: the tool's note now; absent when it has none"`
	Stale  string          `json:"stale,omitempty" doc:"Why Apply would refuse the suggestion: what it was suggested against changed since"`
	// Covered is set for a rule to add that a rule made since already covers.
	Covered string `json:"covered,omitempty" doc:"For a rule to add: the rule that already does what it would, so applying it changes nothing for the computer. Absent while none does"`
}

// View reads a suggestion for its card and, while it waits, adds the setting now.
func View(ctx context.Context, st *store.Store, a store.Approval) (*SuggestedChange, error) {
	p, err := Read(a)
	if err != nil {
		return nil, err
	}
	v := &SuggestedChange{Payload: p}
	if a.Status != store.StatusPending {
		return v, nil
	}
	now := &SuggestionNow{}
	switch {
	case p.ToolNote != nil:
		t, err := st.MCPTool(ctx, p.ToolNote.MCPID, p.ToolNote.Tool)
		switch {
		case errors.Is(err, store.ErrNotFound):
			now.Stale = "The server no longer has " + p.ToolNote.Tool + "."
		case err != nil:
			return nil, err
		default:
			now.Note = t.Note
			if noteBase(t) != p.Base {
				now.Stale = t.Name + "'s note changed since this was suggested."
			}
		}
	case p.Tool != nil:
		t, err := st.MCPTool(ctx, p.Tool.MCPID, p.Tool.Tool)
		switch {
		case errors.Is(err, store.ErrNotFound):
			now.Stale = "The server no longer has " + p.Tool.Tool + "."
		case err != nil:
			return nil, err
		default:
			now.Policy = t.Policy
			if toolBase(t) != p.Base {
				now.Stale = t.Name + "'s policy or definition changed since this was suggested."
			}
		}
	case ruleHost(p) != "":
		rules, err := st.RulesOfHost(ctx, a.EnvironmentID, ruleHost(p))
		if err != nil {
			return nil, err
		}
		now.Rules = []SuggestedRule{}
		for _, r := range rules {
			if scopeOf(r, p.SandboxID, p.TeammateID) != "" {
				now.Rules = append(now.Rules, view(r, p.SandboxID, p.TeammateID))
			}
		}
		if ruleBase(rules, p.SandboxID, p.TeammateID) != p.Base {
			now.Stale = "The rules for " + ruleHost(p) + " changed since this was suggested."
		}
		if a.Kind == KindRuleAdd && p.Rule != nil {
			all, err := st.Rules(ctx, a.EnvironmentID)
			if err != nil {
				return nil, err
			}
			if by, ok := covering(all, *p.Rule, p.SandboxID, p.TeammateID); ok {
				now.Covered = "Already covered: " + coveredBy(by, p.SandboxID, p.TeammateID) + "."
				// The card's before is what decides the host now: a wildcard rule is no rule of
				// its host's, and without it before would say each connection asks.
				if !slices.ContainsFunc(now.Rules, func(r SuggestedRule) bool { return r.ID == by.ID }) {
					now.Rules = append(now.Rules, view(by, p.SandboxID, p.TeammateID))
				}
			}
		}
		if env, err := st.Environment(ctx, a.EnvironmentID); err == nil {
			now.Level = env.SecurityLevel
		}
		if p.TeammateID != "" {
			if tm, err := st.Teammate(ctx, a.EnvironmentID, p.TeammateID); err == nil && tm.SecurityLevel != "" {
				now.Level = tm.SecurityLevel
			}
		}
	}
	v.Now = now
	return v, nil
}
