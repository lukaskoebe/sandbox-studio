package suggest

import (
	"context"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/manifest"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// proposed is a suggestion as the proposals' frame shows it: a rule added to, changed in or
// removed from network.rules, a tool's policy under its MCP server, or a tool's note, with the change as
// lines of the environment file while it waits.
func (s *Service) proposed(ctx context.Context, a store.Approval) (*approvals.ProposedChange, error) {
	v, err := View(ctx, s.Store, a)
	if err != nil {
		return nil, err
	}
	p := v.Payload
	out := &approvals.ProposedChange{By: p.TeammateName, On: p.SandboxName}
	if n := p.ToolNote; n != nil {
		out.What, out.Verb, out.Path = "Tool note", approvals.Adds, manifest.ToolNote(n.Server, n.Tool)
		before := n.Before
		if v.Now != nil {
			before = v.Now.Note
		}
		if before != "" {
			out.Verb = approvals.Changes
		}
		if v.Now != nil {
			// The lines name the note under its tool, as the file has it.
			noteLine := func(note string) string {
				if note == "" {
					return ""
				}
				return manifest.YAML(map[string]string{"note": note})
			}
			tool := strings.TrimSuffix(out.Path, ".note")
			out.Patch = approvals.Patch(tool, noteLine(before), noteLine(n.Note))
			// The note can be edited before it is applied, as a rule can, while it isn't stale.
			out.Editable = v.Now.Stale == ""
		}
	} else if t := p.Tool; t != nil {
		out.What, out.Verb, out.Path = "Tool policy", approvals.Changes, manifest.Tools(t.Server)
		if v.Now != nil {
			before := t.Before
			if v.Now.Policy != "" {
				before = v.Now.Policy
			}
			out.Patch = approvals.Patch(out.Path, manifest.YAML(map[string]string{t.Tool: before}), manifest.YAML(map[string]string{t.Tool: t.Policy}))
		}
	} else {
		out.What, out.Path = "Network rule", manifest.Rules
		out.Verb = map[string]string{KindRuleAdd: approvals.Adds, KindRuleChange: approvals.Changes, KindRuleDelete: approvals.Removes}[a.Kind]
		if v.Now != nil {
			var before, after []manifest.Rule
			for _, r := range v.Now.Rules {
				before = append(before, fileRule(r, p))
				switch {
				case p.Before == nil || r.ID != p.Before.ID:
					after = append(after, fileRule(r, p))
				case p.Rule != nil: // the rule a change is about, as the change leaves it
					after = append(after, fileRule(*p.Rule, p))
				}
			}
			if a.Kind == KindRuleAdd && p.Rule != nil {
				after = append(after, fileRule(*p.Rule, p))
			}
			out.Patch = approvals.Patch(out.Path, manifest.YAML(before), manifest.YAML(after))
			// An edit of a rule is refused like the rule itself once the host's rules changed.
			out.Editable = p.Rule != nil && v.Now.Stale == ""
		}
	}
	if v.Now != nil {
		out.Stale = v.Now.Stale
		// A note the user declines it with goes to the chat it came from, so the agent can be
		// asked there to propose it again.
		out.Again = p.ChatID != ""
	}
	return out, nil
}

// fileRule is a rule of a suggestion as the environment file writes it: for the asking
// computer or its teammate by name.
func fileRule(r SuggestedRule, p Payload) manifest.Rule {
	out := manifest.Rule{Host: r.Host, Ports: r.Ports, Method: r.Method, Path: r.PathPrefix, BrowserOnly: r.BrowserOnly, Note: r.Note}
	for _, p := range r.PortRanges {
		out.PortRanges = append(out.PortRanges, p.String())
	}
	if r.Action != store.ActionAllow {
		out.Action = r.Action
	}
	switch r.Scope {
	case ScopeComputer:
		out.Computer = p.SandboxName
	case ScopeTeammate:
		out.Teammate = p.TeammateName
	}
	if r.ExpiresAt != nil {
		out.Until = r.ExpiresAt.UTC().Format(time.RFC3339)
	}
	return out
}
