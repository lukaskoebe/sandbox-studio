package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Rules by argument (docs/mcp.md#rules-by-argument): the user's answers to a tool's calls by
// what they ask for, beside the tool's policy. An allow is read strictly and an ask or a deny
// broadly, so a call the rule's author didn't think of asks.

const (
	maxRulesPerTool   = 50
	maxRuleConditions = 64
	maxRuleValue      = 4096 // bytes of one value
)

// ToolRule is a rule with what the tool's definition makes of it.
type ToolRule struct {
	store.MCPRule
	Stale bool   `json:"stale" doc:"The tool's definition changed since the user made the rule or confirmed it. An allow rests until they save it again; an ask or a deny still holds"`
	Words string `json:"words" doc:"Its conditions, in words"`
}

// Rules lists a server's rules.
func (s *Service) Rules(ctx context.Context, m store.MCPServer) ([]ToolRule, error) {
	rules, err := s.Store.MCPRules(ctx, m.ID, "")
	if err != nil {
		return nil, err
	}
	tools, err := s.Store.MCPTools(ctx, m.ID)
	if err != nil {
		return nil, err
	}
	hashes := map[string]string{}
	for _, t := range tools {
		hashes[t.Name] = t.Hash
	}
	out := []ToolRule{}
	for _, r := range rules {
		out = append(out, ruleOf(r, hashes[r.Tool]))
	}
	return out, nil
}

func ruleOf(r store.MCPRule, hash string) ToolRule {
	return ToolRule{MCPRule: r, Stale: r.ToolHash != hash, Words: conditionWords(r.Conditions)}
}

// AddRule saves a rule for a tool as it is now.
func (s *Service) AddRule(ctx context.Context, m store.MCPServer, tool, effect string, conditions []store.MCPCondition) (ToolRule, error) {
	s.syncMu.Lock() // the definition the rule is for stays the tool's until it is saved
	defer s.syncMu.Unlock()
	t, err := s.Store.MCPTool(ctx, m.ID, tool)
	if err != nil {
		return ToolRule{}, err
	}
	r, err := s.addRule(ctx, t, effect, conditions, store.MCPPolicyManual)
	if err != nil {
		return ToolRule{}, err
	}
	s.rulesChanged(m.EnvironmentID, m.ID)
	return ruleOf(r, t.Hash), nil
}

func (s *Service) addRule(ctx context.Context, t store.MCPTool, effect string, conditions []store.MCPCondition, origin string) (store.MCPRule, error) {
	conditions, err := checkRule(t, effect, conditions)
	if err != nil {
		return store.MCPRule{}, err
	}
	have, err := s.Store.MCPRules(ctx, t.MCPID, t.Name)
	if err != nil {
		return store.MCPRule{}, err
	}
	if len(have) >= maxRulesPerTool {
		return store.MCPRule{}, invalid("a tool takes at most %d rules", maxRulesPerTool)
	}
	return s.Store.AddMCPRule(ctx, store.MCPRule{MCPID: t.MCPID, Tool: t.Name, ToolHash: t.Hash, Effect: effect, Conditions: conditions, Origin: origin})
}

// ruleForCall saves the rule that allows calls like the one on a card, for the definition the
// card showed.
func (s *Service) ruleForCall(ctx context.Context, p CallPayload, conditions []store.MCPCondition) (store.MCPRule, error) {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	t, err := s.Store.MCPTool(ctx, p.MCPID, p.Tool)
	if errors.Is(err, store.ErrNotFound) || err == nil && t.Hash != p.ToolHash {
		return store.MCPRule{}, invalid("%s changed since the call was made: have the agent make it again", p.Tool)
	}
	if err != nil {
		return store.MCPRule{}, err
	}
	given, err := decodeArgs(p.Arguments)
	if err != nil {
		return store.MCPRule{}, err
	}
	if !covers(store.MCPRuleAllow, conditions, given) {
		return store.MCPRule{}, invalid("the rule doesn't cover the call on the card: every argument the call gives needs a condition it fits")
	}
	return s.addRule(ctx, t, store.MCPRuleAllow, conditions, store.MCPPolicyApproval)
}

// SetRule changes a rule, which also confirms it for the tool as it is now.
func (s *Service) SetRule(ctx context.Context, m store.MCPServer, id, effect string, conditions []store.MCPCondition) (ToolRule, error) {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	r, err := s.Store.MCPRule(ctx, m.ID, id)
	if err != nil {
		return ToolRule{}, err
	}
	t, err := s.Store.MCPTool(ctx, m.ID, r.Tool)
	if err != nil {
		return ToolRule{}, err
	}
	if conditions, err = checkRule(t, effect, conditions); err != nil {
		return ToolRule{}, err
	}
	r.Effect, r.Conditions, r.ToolHash = effect, conditions, t.Hash
	if err := s.Store.SetMCPRule(ctx, r); err != nil {
		return ToolRule{}, err
	}
	s.rulesChanged(m.EnvironmentID, m.ID)
	return ruleOf(r, t.Hash), nil
}

// DeleteRule removes a rule: the calls it covered are the other rules' and the policy's again.
func (s *Service) DeleteRule(ctx context.Context, m store.MCPServer, id string) error {
	if err := s.Store.DeleteMCPRule(ctx, m.ID, id); err != nil {
		return err
	}
	s.rulesChanged(m.EnvironmentID, m.ID)
	return nil
}

// rulesChanged tells open tabs, and ends the watches a rule refuses now. The server's sessions
// stay, as nothing about the server changed and a call may be running on one.
func (s *Service) rulesChanged(envID, mcpID string) {
	s.publish(envID, mcpID)
	s.watches.wg.Go(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		s.sweepWatches(ctx, envID, mcpID)
	})
}

// checkRule accepts a rule's conditions for a tool, and returns them as they are kept.
func checkRule(t store.MCPTool, effect string, conditions []store.MCPCondition) ([]store.MCPCondition, error) {
	if !slices.Contains([]string{store.MCPRuleAllow, store.MCPRuleAsk, store.MCPRuleDeny}, effect) {
		return nil, invalid("a rule is allow, ask or deny, not %q", effect)
	}
	if len(conditions) > maxRuleConditions {
		return nil, invalid("a rule takes at most %d conditions", maxRuleConditions)
	}
	allow := effect == store.MCPRuleAllow
	declared, _ := inputSchemaOf(t.Def)["properties"].(map[string]any)
	out := make([]store.MCPCondition, 0, len(conditions))
	narrows := false
	for _, c := range conditions {
		if slices.ContainsFunc(out, func(o store.MCPCondition) bool { return o.Arg == c.Arg }) {
			return nil, invalid("the rule names %s twice", c.Arg)
		}
		// A name the tool doesn't take would make a deny that never holds.
		if _, ok := declared[c.Arg]; !ok && len(declared) > 0 {
			return nil, invalid("%s takes no argument %q", t.Name, c.Arg)
		}
		narrows = narrows || c.Op != "any"
		k := store.MCPCondition{Arg: c.Arg, Op: c.Op}
		switch c.Op {
		case "any":
			if !allow {
				return nil, invalid("%s: anything is no condition of a rule that asks or denies: leave the argument out", c.Arg)
			}
		case "empty", "set":
		case "is", "matches", "atMost", "moreThan":
			k.Optional = allow && c.Optional
			if len(c.Values) == 0 {
				return nil, invalid("%s: give a value to compare with", c.Arg)
			}
			number := c.Op == "atMost" || c.Op == "moreThan"
			if number && len(c.Values) > 1 {
				return nil, invalid("%s: give one number", c.Arg)
			}
			for _, raw := range c.Values {
				if len(raw) > maxRuleValue {
					return nil, invalid("%s: a value is longer than %d bytes", c.Arg, maxRuleValue)
				}
				v, err := decodeValue(raw)
				if err != nil {
					return nil, invalid("%s: a value isn't JSON", c.Arg)
				}
				switch s, isText := v.(string); {
				case v == nil:
					return nil, invalid("%s: null is no value: use empty", c.Arg)
				case c.Op == "matches" && (!isText || s == ""):
					return nil, invalid("%s: a pattern is a text", c.Arg)
				case number:
					n, ok := v.(json.Number)
					if !ok {
						return nil, invalid("%s: give a number", c.Arg)
					}
					if _, err := n.Float64(); err != nil {
						return nil, invalid("%s: %s is out of range", c.Arg, n)
					}
				}
				kept, err := canonical(raw)
				if err != nil {
					return nil, invalid("%s: a value isn't JSON", c.Arg)
				}
				k.Values = append(k.Values, kept)
			}
		default:
			return nil, invalid("%s: unknown condition %q", c.Arg, c.Op)
		}
		out = append(out, k)
	}
	if !narrows {
		return nil, invalid("a rule needs a condition that not every call fits: to decide them all, set the tool's policy")
	}
	return out, nil
}

// decision is what Studio does with one call of a tool: the tool's policy, or what a rule says
// in its place.
type decision struct {
	policy string         // store.MCPAllow, store.MCPReview or store.MCPOff
	rule   *store.MCPRule // the rule that decided; nil for the policy
	denied bool           // a rule refuses the call
}

// by is who decided, for the call log.
func (d decision) by() string {
	if d.rule != nil {
		return "rule"
	}
	return "policy"
}

// decide is what becomes of a call of t with args: a deny that covers it wins, then an ask,
// then an allow, then the tool's policy. An off tool stays off whatever its rules. An allow
// made for another definition of the tool rests.
func (s *Service) decide(ctx context.Context, t store.MCPTool, args json.RawMessage) (decision, error) {
	d := decision{policy: t.Policy}
	if t.Policy == store.MCPOff {
		return d, nil
	}
	rules, err := s.Store.MCPRules(ctx, t.MCPID, t.Name)
	if err != nil || len(rules) == 0 {
		return d, err
	}
	given, err := decodeArgs(args)
	if err != nil {
		return d, invalidParams("a tool's arguments are a JSON object")
	}
	for _, effect := range []string{store.MCPRuleDeny, store.MCPRuleAsk, store.MCPRuleAllow} {
		if effect == store.MCPRuleAllow && t.Policy == store.MCPAllow {
			break // it goes through anyway
		}
		for i, r := range rules {
			if r.Effect != effect || effect == store.MCPRuleAllow && r.ToolHash != t.Hash || !covers(effect, r.Conditions, given) {
				continue
			}
			d.rule, d.denied = &rules[i], effect == store.MCPRuleDeny
			d.policy = store.MCPReview
			if effect == store.MCPRuleAllow {
				d.policy = store.MCPAllow
			}
			return d, nil
		}
	}
	return d, nil
}

// hit counts a call a rule decided.
func (s *Service) hit(d decision) {
	if d.rule == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.Store.HitMCPRule(ctx, d.rule.ID); err != nil {
		s.log().Debug("counting an MCP rule's call", "rule", d.rule.ID, "err", err)
	}
}

// deniedByRule is what the agent reads of a call a rule refuses.
func deniedByRule(tool string, r store.MCPRule) string {
	return fmt.Sprintf("A rule of the user's in Studio refuses this call of %s: %s. It didn't run. Don't look for a way around it: "+
		"tell the user if you need it.", tool, conditionWords(r.Conditions))
}

func decodeValue(raw []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	err := dec.Decode(&v)
	return v, err
}

func decodeArgs(args json.RawMessage) (map[string]any, error) {
	if len(args) == 0 {
		return nil, nil
	}
	v, err := decodeValue(args)
	if err != nil {
		return nil, err
	}
	given, ok := v.(map[string]any)
	if !ok && v != nil {
		return nil, errors.New("not an object")
	}
	return given, nil
}

// covers tells whether a call's arguments fit all of a rule's conditions. An allow also covers
// only calls that give no argument it doesn't name: one the user didn't say anything about,
// such as another recipient, is for them to see.
func covers(effect string, conditions []store.MCPCondition, given map[string]any) bool {
	allow := effect == store.MCPRuleAllow
	if len(conditions) == 0 {
		return false
	}
	if allow {
		for name := range given {
			if !slices.ContainsFunc(conditions, func(c store.MCPCondition) bool { return c.Arg == name }) {
				return false
			}
		}
	}
	for _, c := range conditions {
		if !holds(c, given[c.Arg], allow) {
			return false
		}
	}
	return true
}

func emptyValue(v any) bool {
	switch v := v.(type) {
	case nil:
		return true
	case string:
		return v == ""
	case []any:
		return len(v) == 0
	case map[string]any:
		return len(v) == 0
	}
	return false
}

// holds tells whether an argument's value, nil for none, fits a condition: strictly for an
// allow, broadly for an ask or a deny.
func holds(c store.MCPCondition, v any, strict bool) bool {
	switch c.Op {
	case "any":
		return true
	case "empty":
		return emptyValue(v)
	case "set":
		return !emptyValue(v)
	}
	if v == nil {
		return strict && c.Optional
	}
	switch c.Op {
	case "is", "matches":
		want := make([]any, 0, len(c.Values))
		for _, raw := range c.Values {
			w, err := decodeValue(raw)
			if err != nil {
				return !strict
			}
			want = append(want, w)
		}
		one := func(v any) bool {
			return slices.ContainsFunc(want, func(w any) bool {
				if c.Op == "is" {
					return sameValue(v, w, strict)
				}
				pattern, _ := w.(string)
				return matchesText(v, pattern, strict)
			})
		}
		if !strict {
			return anywhere(v, one)
		}
		if list, ok := v.([]any); ok && !one(v) {
			if len(list) == 0 {
				return c.Optional
			}
			return !slices.ContainsFunc(list, func(item any) bool { return !one(item) })
		}
		return one(v)
	case "atMost", "moreThan":
		if len(c.Values) != 1 {
			return !strict
		}
		limit, _ := decodeValue(c.Values[0])
		n, ok := compare(v, limit, strict)
		if !ok {
			// Not a number: an allow doesn't cover it, and an ask or a deny does.
			return !strict
		}
		return n <= 0 == (c.Op == "atMost")
	}
	return !strict
}

// anywhere tells whether v, or a value at any depth in it, fits.
func anywhere(v any, one func(any) bool) bool {
	if one(v) {
		return true
	}
	switch v := v.(type) {
	case []any:
		return slices.ContainsFunc(v, func(item any) bool { return anywhere(item, one) })
	case map[string]any:
		for _, item := range v {
			if anywhere(item, one) {
				return true
			}
		}
	}
	return false
}

// sameValue compares two JSON values: exactly when strict, else texts without their case and
// the space around them, and a number or true and false also with its text.
func sameValue(a, b any, strict bool) bool {
	if !strict {
		at, aok := scalarText(a)
		bt, bok := scalarText(b)
		if aok && bok && strings.EqualFold(strings.TrimSpace(at), strings.TrimSpace(bt)) {
			return true
		}
	}
	_, an := a.(json.Number)
	_, bn := b.(json.Number)
	if an && bn {
		n, ok := compare(a, b, strict)
		return ok && n == 0
	}
	x, err := json.Marshal(a)
	if err != nil {
		return false
	}
	y, err := json.Marshal(b)
	return err == nil && bytes.Equal(x, y)
}

func scalarText(v any) (string, bool) {
	switch v := v.(type) {
	case string:
		return v, true
	case json.Number:
		return v.String(), true
	case bool:
		return strconv.FormatBool(v), true
	}
	return "", false
}

// compare orders two numbers; ok is false when one isn't. Broadly, a text that holds a number
// counts as one, as many servers take it.
func compare(a, b any, strict bool) (order int, ok bool) {
	text := func(v any) (string, bool) {
		if n, ok := v.(json.Number); ok {
			return n.String(), true
		}
		s, ok := v.(string)
		return strings.TrimSpace(s), ok && !strict
	}
	x, xok := text(a)
	y, yok := text(b)
	if !xok || !yok {
		return 0, false
	}
	// Whole numbers exactly: a float rounds a long ID.
	if i, err := strconv.ParseInt(x, 10, 64); err == nil {
		if j, err := strconv.ParseInt(y, 10, 64); err == nil {
			switch {
			case i < j:
				return -1, true
			case i > j:
				return 1, true
			}
			return 0, true
		}
	}
	f, err := strconv.ParseFloat(x, 64)
	if err != nil {
		return 0, false
	}
	g, err := strconv.ParseFloat(y, 64)
	if err != nil || f != f || g != g {
		return 0, false
	}
	switch {
	case f < g:
		return -1, true
	case f > g:
		return 1, true
	}
	// Two different long whole numbers can round to one float.
	return 0, x == y || !strict || f < 1<<53 && f > -(1<<53)
}

// matchesText matches a text with a pattern. In an allow, * stands for letters, digits and
// . _ + - only, so that *@example.com is one address and https://*.example.com one host;
// ** stands for anything. Neither lets a .. through that the pattern doesn't have, which would
// lead out of a folder. In an ask or a deny, * stands for anything, whatever the case.
func matchesText(v any, pattern string, strict bool) bool {
	text, ok := scalarText(v)
	if !ok || pattern == "" {
		return false
	}
	var b strings.Builder
	if strict {
		if _, isText := v.(string); !isText || strings.Contains(text, "..") && !strings.Contains(pattern, "..") {
			return false
		}
		b.WriteString(`\A(?s)`)
	} else {
		text = strings.TrimSpace(text)
		b.WriteString(`\A(?is)`)
	}
	for i := 0; i < len(pattern); {
		if pattern[i] != '*' {
			j := i
			for j < len(pattern) && pattern[j] != '*' {
				j++
			}
			b.WriteString(regexp.QuoteMeta(pattern[i:j]))
			i = j
			continue
		}
		j := i
		for j < len(pattern) && pattern[j] == '*' {
			j++
		}
		if strict && j-i == 1 {
			b.WriteString(`[\p{L}\p{N}._+-]*`)
		} else {
			b.WriteString(`.*`)
		}
		i = j
	}
	b.WriteString(`\z`)
	re, err := regexp.Compile(b.String())
	if err != nil {
		return !strict
	}
	return re.MatchString(text)
}

// conditionWords says what a rule covers, as "recipients is a@example.com; cc is empty".
func conditionWords(conditions []store.MCPCondition) string {
	var out []string
	for _, c := range conditions {
		var values []string
		for _, raw := range c.Values {
			s := string(raw)
			if v, err := decodeValue(raw); err == nil {
				if t, ok := v.(string); ok {
					s = t
				}
			}
			if r := []rune(s); len(r) > 80 {
				s = string(r[:80]) + "…"
			}
			values = append(values, s)
		}
		if len(values) > 5 {
			values = append(values[:5], fmt.Sprintf("%d more", len(values)-5))
		}
		list := strings.Join(values, " or ")
		words := map[string]string{"is": "is " + list, "matches": "matches " + list, "empty": "is empty", "set": "is set", "any": "is anything",
			"atMost": "is at most " + list, "moreThan": "is more than " + list}[c.Op]
		if c.Optional {
			words += " or left out"
		}
		out = append(out, c.Arg+" "+words)
	}
	return strings.Join(out, "; ")
}

// ruleGrants are the rules that answer calls without the user: each allow that holds, and each
// deny.
type ruleGrants struct{ s *Service }

func (ruleGrants) GrantSource() string { return "mcp-rule" }

func (g ruleGrants) Grants(ctx context.Context, envID string) ([]approvals.Grant, error) {
	servers, err := g.s.Store.MCPServers(ctx, envID)
	if err != nil {
		return nil, err
	}
	var out []approvals.Grant
	for _, m := range servers {
		rules, err := g.s.Rules(ctx, m)
		if err != nil {
			return nil, err
		}
		for _, r := range rules {
			if r.Effect == store.MCPRuleAsk || r.Effect == store.MCPRuleAllow && r.Stale {
				continue
			}
			effect, hits, at := store.ActionAllow, r.Hits, r.CreatedAt
			if r.Effect == store.MCPRuleDeny {
				effect = store.ActionDeny
			}
			out = append(out, approvals.Grant{ID: r.ID, Kind: KindCall, Effect: effect, What: m.Title + ": " + r.Tool + " when " + r.Words,
				Scope: "environment", Lifetime: approvals.Always, Origin: r.Origin, Hits: &hits, LastHitAt: r.LastHitAt, CreatedAt: &at,
				Refs: map[string]string{"mcp": m.ID, "tool": r.Tool}})
		}
	}
	return out, nil
}

// RevokeGrant removes the rule.
func (g ruleGrants) RevokeGrant(ctx context.Context, envID, id string) error {
	servers, err := g.s.Store.MCPServers(ctx, envID)
	if err != nil {
		return err
	}
	for _, m := range servers {
		if err := g.s.DeleteRule(ctx, m, id); !errors.Is(err, store.ErrNotFound) {
			return err
		}
	}
	return store.ErrNotFound
}
