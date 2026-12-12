package suggest

import (
	"context"
	"fmt"
	"strings"

	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
)

// For a teammate whose settings live in its Studio repository, its lasting allow and deny rules
// are network/rules.yaml there (docs/design/studio-repository.md#settings-as-files): a suggested
// rule of that kind, for the teammate, is proposed as a branch propose/<name> that changes the
// file, which the user approves by merging. A rule for one computer, the environment, or one
// that ends stays a suggestion card as before: the file doesn't keep those.

// proposeRule proposes old (nil: none) becoming new (nil: none) in the teammate's rules file;
// handled is false when the file doesn't keep them.
func (s *Service) proposeRule(ctx context.Context, sb store.Sandbox, old, new *store.Rule, title, reason string) (out any, handled bool, err error) {
	if s.Proposer == nil || sb.TeammateID == "" {
		return nil, false, nil
	}
	tm, err := s.Store.Teammate(ctx, sb.EnvironmentID, sb.TeammateID)
	if err != nil || !studiorepo.SettingsInRepository(tm) {
		return nil, false, nil
	}
	if (old != nil && !studiorepo.Kept(*old, tm.ID)) || (new != nil && !keptShape(*new, tm.ID)) {
		return nil, false, nil
	}
	host := ""
	if new != nil {
		host = new.Host
	} else {
		host = old.Host
	}
	res, err := s.Proposer.Propose(ctx, sb, studiorepo.ProposalRequest{Name: "rule-" + branchWord(host), Title: title, Reason: reason,
		Edit: func(read func(string) ([]byte, bool)) (map[string][]byte, error) {
			b, ok := read(studiorepo.RulesFile)
			if !ok {
				b = studiorepo.FormatRules(nil)
			}
			rules, ds := studiorepo.ParseRules(b)
			if studiorepo.Errors(ds) > 0 {
				return nil, fmt.Errorf("%s doesn't read: %s; it needs the user's fix first", studiorepo.RulesFile, ds[0])
			}
			if old != nil {
				i := -1
				for j, x := range rules {
					if r, err := x.StoreRule(tm.EnvironmentID, tm.ID); err == nil && studiorepo.SameRule(r, *old) {
						i = j
						break
					}
				}
				if i < 0 {
					return nil, fmt.Errorf("the rule is not in %s on main", studiorepo.RulesFile)
				}
				rules = append(rules[:i], rules[i+1:]...)
			}
			if new != nil {
				rules = append(rules, studiorepo.RuleOf(*new))
			}
			return map[string][]byte{studiorepo.RulesFile: studiorepo.FormatRules(rules)}, nil
		}})
	if err != nil {
		return nil, true, integrations.ToolError("%v", err)
	}
	s.publish(sb.EnvironmentID, res.Approval)
	return map[string]any{"approval": res.Approval, "status": "suggested", "suggestion": title, "branch": res.Branch,
		"message": "Your rules live in your Studio repository: the change is proposed as " + res.Branch + " (" + studiorepo.RulesFile +
			"), and the user approves it by merging. Don't wait for it: go on with your work; `studio wait " + res.Approval + "` says what became of it."}, true, nil
}

// keptShape reports whether r, a rule not yet stored, is one the rules file keeps.
func keptShape(r store.Rule, teammateID string) bool {
	r.Origin = store.OriginManual
	return studiorepo.Kept(r, teammateID)
}

// branchWord is host as a branch name's part: lower case letters, digits, dots and dashes.
func branchWord(host string) string {
	out := []rune{}
	for _, r := range strings.ToLower(host) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '.', r == '-':
			out = append(out, r)
		default:
			out = append(out, '-')
		}
	}
	w := strings.Trim(strings.ReplaceAll(string(out), "..", "."), ".-")
	if w == "" {
		return "host"
	}
	return w
}
