package suggest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/policy"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Scopes a suggested rule can have: the asking computer, or its teammate's computers. An
// environment's rules are the user's alone.
const (
	ScopeComputer    = "computer"
	ScopeTeammate    = "teammate"
	ScopeEnvironment = "environment"
)

// maxPorts bounds the ports a suggested rule names.
const maxPorts = 16

// ruleArgs are a suggested rule's arguments, as `studio suggest rule-*` gives them.
type ruleArgs struct {
	Host   string  `json:"host"`
	ID     string  `json:"id"`
	Ports  *string `json:"ports"`
	Action string  `json:"action"`
	Method *string `json:"method"`
	Path   *string `json:"path"`
	For    string  `json:"for"`
	Note   *string `json:"note"`
	Reason string  `json:"reason"`
}

// scopeIDs are the sandbox and teammate a rule for scope has, for sb.
func scopeIDs(sb store.Sandbox, scope string) (sandboxID, teammateID string, err error) {
	switch scope {
	case "", ScopeComputer:
		return sb.ID, "", nil
	case ScopeTeammate:
		if sb.TeammateID == "" {
			return "", "", integrations.ToolError("this computer has no teammate: suggest a rule for the computer")
		}
		return "", sb.TeammateID, nil
	}
	return "", "", integrations.ToolError("--for is computer or teammate")
}

// scopeOf is which of a computer's scopes r covers, given the computer and its teammate, or ""
// when it covers another computer or teammate.
func scopeOf(r store.Rule, sandboxID, teammateID string) string {
	switch {
	case r.SandboxID != "":
		if r.SandboxID == sandboxID {
			return ScopeComputer
		}
	case r.TeammateID != "":
		if teammateID != "" && r.TeammateID == teammateID {
			return ScopeTeammate
		}
	default:
		return ScopeEnvironment
	}
	return ""
}

// parsePorts reads ports as given: 443, 80,443, 8000-8100, or any (empty: any port).
func parsePorts(v string) ([]int, []store.PortRange, error) {
	v = strings.TrimSpace(v)
	if v == "" || strings.EqualFold(v, "any") {
		return []int{}, nil, nil
	}
	bad := integrations.ToolError("--ports are numbers from 1 to 65535 or ranges of them, such as 443, 80,443 or 8000-8100, or any")
	out := []int{}
	var ranges []store.PortRange
	for f := range strings.FieldsFuncSeq(v, func(r rune) bool { return r == ',' || r == ' ' }) {
		if from, to, ok := strings.Cut(f, "-"); ok {
			a, err1 := strconv.Atoi(from)
			b, err2 := strconv.Atoi(to)
			if err1 != nil || err2 != nil {
				return nil, nil, bad
			}
			ranges = append(ranges, store.PortRange{From: a, To: b})
			continue
		}
		n, err := strconv.Atoi(f)
		if err != nil || n < 1 || n > 65535 {
			return nil, nil, bad
		}
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	if len(out) > maxPorts {
		return nil, nil, integrations.ToolError("name at most %d ports, or any", maxPorts)
	}
	ranges, err := policy.ValidPortRanges(ranges)
	if err != nil {
		return nil, nil, bad
	}
	slices.Sort(out)
	return out, ranges, nil
}

// anyOr is v as given, with "any" for none.
func anyOr(v string) string {
	v = strings.TrimSpace(v)
	if strings.EqualFold(v, "any") {
		return ""
	}
	return v
}

// hostOf checks a suggested rule's host as the Rules page writes it. A rule for every host is
// the security level's business, which is the user's alone.
func hostOf(host string) (string, error) {
	h, err := policy.ValidPattern(host)
	if err != nil {
		return "", integrations.ToolError("%v", err)
	}
	if h == "*" {
		return "", integrations.ToolError("a rule for every host is the security level's business, which is the user's alone: suggest a host")
	}
	return h, nil
}

// view is r as a suggestion shows it, for a computer and its teammate.
func view(r store.Rule, sandboxID, teammateID string) SuggestedRule {
	ports := r.Ports
	if ports == nil {
		ports = []int{}
	}
	return SuggestedRule{ID: r.ID, Host: r.Host, Ports: ports, PortRanges: r.PortRanges, Action: r.Action, Method: r.Method, PathPrefix: r.PathPrefix,
		Scope: scopeOf(r, sandboxID, teammateID), Note: r.Note, BrowserOnly: r.BrowserOnly, ExpiresAt: r.ExpiresAt}
}

// storeRule is the rule a suggestion's Rule makes, in its environment.
func storeRule(env string, p Payload, r SuggestedRule) store.Rule {
	out := store.Rule{EnvironmentID: env, Host: r.Host, Ports: slices.Clone(r.Ports), PortRanges: slices.Clone(r.PortRanges), Action: r.Action, Method: r.Method,
		PathPrefix: r.PathPrefix, Note: r.Note, BrowserOnly: r.BrowserOnly}
	switch r.Scope {
	case ScopeTeammate:
		out.TeammateID = p.TeammateID
	default:
		out.SandboxID = p.SandboxID
	}
	return out
}

// covering finds the rule that already does what a suggested rule r would add: a lasting rule
// that decides every connection r names the way r would, for everyone r is for. A rule for a
// time doesn't cover, since r would outlast it, and neither does one for the browser alone. A
// rule for a pattern (*.example.com) is covered only by a rule that is written the same or
// for every host, which the exists check and the fence of the user's own rules settle.
func covering(all []store.Rule, r SuggestedRule, sandboxID, teammateID string) (store.Rule, bool) {
	// A range of ports is many ports; a suggestion naming one isn't checked port by port.
	if strings.Contains(r.Host, "*") || r.BrowserOnly || len(r.PortRanges) > 0 {
		return store.Rule{}, false
	}
	var live []store.Rule
	for _, have := range all {
		if have.ExpiresAt == nil && !have.BrowserOnly {
			live = append(live, have)
		}
	}
	// A rule for the teammate must hold on any of its computers, so the computer's own rules
	// don't count for it.
	if r.Scope == ScopeTeammate {
		sandboxID = ""
	}
	// Port 0 stands for any port: only a rule that names none decides it.
	ports := r.Ports
	if len(ports) == 0 {
		ports = []int{0}
	}
	var by store.Rule
	for _, port := range ports {
		m, ok := policy.Match(live, sandboxID, teammateID, r.Host, port)
		if !ok || m.Action != r.Action {
			return store.Rule{}, false
		}
		by = m
	}
	return by, true
}

// coveredBy says which rule covers a suggestion, for the agent and the card.
func coveredBy(by store.Rule, sandboxID, teammateID string) string {
	whose := map[string]string{ScopeComputer: "this computer", ScopeTeammate: "the teammate", ScopeEnvironment: "the environment"}[scopeOf(by, sandboxID, teammateID)]
	ports := "any port"
	if by.HasPorts() {
		ports = "port " + by.PortsText()
		if len(by.Ports)+len(by.PortRanges) > 1 || len(by.PortRanges) > 0 {
			ports = "ports " + by.PortsText()
		}
	}
	verb := map[string]string{store.ActionAllow: "allows", store.ActionDeny: "denies"}[by.Action]
	if verb == "" {
		verb = "handles"
	}
	return fmt.Sprintf("the rule for %s (%s, for %s) already %s it", by.Host, ports, whose, verb)
}

// ruleHost is the host a rule suggestion is about.
func ruleHost(p Payload) string {
	if p.Rule != nil {
		return p.Rule.Host
	}
	if p.Before != nil {
		return p.Before.Host
	}
	return ""
}

// ruleBase is what a rule suggestion is made against: the rules for its host that apply to
// the computer, as they are written.
func ruleBase(rules []store.Rule, sandboxID, teammateID string) string {
	h := sha256.New()
	list := slices.Clone(rules)
	slices.SortFunc(list, func(a, b store.Rule) int { return strings.Compare(a.ID, b.ID) })
	for _, r := range list {
		if scopeOf(r, sandboxID, teammateID) == "" {
			continue
		}
		config, _ := json.Marshal(r.Config)
		var expires int64
		if r.ExpiresAt != nil {
			expires = r.ExpiresAt.Unix()
		}
		fmt.Fprintf(h, "%s\x00%s\x00%s\x00%s\x00%v%v\x00%s\x00%s\x00%s\x00%t\x00%s\x00%s\x00%d\n", r.ID, r.SandboxID, r.TeammateID, r.Host, r.Ports, r.PortRanges,
			r.Action, r.Method, r.PathPrefix, r.BrowserOnly, r.Note, config, expires)
	}
	return hex.EncodeToString(h.Sum(nil)[:12])
}

// toolBase is what a tool policy suggestion is made against: the tool's policy, definition and
// state.
func toolBase(t store.MCPTool) string {
	sum := sha256.Sum256([]byte(t.Policy + "\x00" + t.Hash + "\x00" + t.State))
	return hex.EncodeToString(sum[:12])
}

// ruleTitle is a rule in a line, for whom it is: Allow api.example.com:443 for web-app.
func ruleTitle(r SuggestedRule, sandboxName, teammateName string) string {
	var b strings.Builder
	action := r.Action
	if action != "" {
		action = strings.ToUpper(action[:1]) + action[1:]
	}
	b.WriteString(action + " " + r.Host)
	if ports := (store.Rule{Ports: r.Ports, PortRanges: r.PortRanges}).PortsText(); ports != "" {
		b.WriteString(":" + strings.ReplaceAll(ports, ", ", ","))
	}
	if r.Method != "" || r.PathPrefix != "" {
		b.WriteString(" (" + strings.TrimSpace(r.Method+" "+r.PathPrefix) + ")")
	}
	switch r.Scope {
	case ScopeTeammate:
		b.WriteString(" for " + teammateName + "'s computers")
	case ScopeComputer:
		b.WriteString(" for " + sandboxName)
	}
	return b.String()
}

// teammateName is sb's teammate's name, if it has one.
func (s *Service) teammateName(ctx context.Context, sb store.Sandbox) string {
	if sb.TeammateID == "" {
		return ""
	}
	tm, err := s.Store.Teammate(ctx, sb.EnvironmentID, sb.TeammateID)
	if err != nil {
		return ""
	}
	return tm.Name
}

// checked is r checked as the Rules page checks it, with the page's own words when it refuses.
func checked(ctx context.Context, x Settings, env string, r store.Rule) (store.Rule, error) {
	out, err := x.CheckRule(ctx, env, r)
	var inv Invalid
	if errors.As(err, &inv) {
		return out, integrations.ToolError("%s", inv.Msg)
	}
	return out, err
}

// ruleAdd is `studio suggest rule-add`: a new rule for the computer or its teammate.
func (s *Service) ruleAdd(ctx context.Context, sb store.Sandbox, params json.RawMessage) (any, error) {
	var in ruleArgs
	if err := decode(params, &in); err != nil {
		return nil, err
	}
	if in.ID != "" {
		return nil, integrations.ToolError("a new rule has no ID: give its host")
	}
	reason, err := reasonOf(in.Reason)
	if err != nil {
		return nil, err
	}
	x, err := s.pages()
	if err != nil {
		return nil, err
	}
	host, err := hostOf(in.Host)
	if err != nil {
		return nil, err
	}
	sandboxID, teammateID, err := scopeIDs(sb, in.For)
	if err != nil {
		return nil, err
	}
	r := store.Rule{EnvironmentID: sb.EnvironmentID, SandboxID: sandboxID, TeammateID: teammateID, Host: host, Ports: []int{}, Action: store.ActionAllow}
	switch in.Action {
	case "", store.ActionAllow:
	case store.ActionDeny:
		r.Action = store.ActionDeny
	default:
		return nil, integrations.ToolError("--action is allow or deny: proxy rules are the user's alone")
	}
	if in.Ports != nil {
		if r.Ports, r.PortRanges, err = parsePorts(*in.Ports); err != nil {
			return nil, err
		}
	}
	if in.Method != nil {
		r.Method = strings.ToUpper(anyOr(*in.Method))
	}
	if in.Path != nil {
		r.PathPrefix = anyOr(*in.Path)
	}
	if in.Note != nil {
		r.Note = strings.TrimSpace(*in.Note)
	}
	if r, err = checked(ctx, x, sb.EnvironmentID, r); err != nil {
		return nil, err
	}
	rules, err := s.Store.RulesOfHost(ctx, sb.EnvironmentID, r.Host)
	if err != nil {
		return nil, err
	}
	after := view(r, sb.ID, sb.TeammateID)
	for _, have := range rules {
		v := view(have, sb.ID, sb.TeammateID)
		if v.Scope == after.Scope && v.Action == after.Action && slices.Equal(v.Ports, after.Ports) && slices.Equal(v.PortRanges, after.PortRanges) && v.Method == after.Method &&
			v.PathPrefix == after.PathPrefix && !v.BrowserOnly {
			return nil, integrations.ToolError("that rule exists already")
		}
	}
	all, err := s.Store.Rules(ctx, sb.EnvironmentID)
	if err != nil {
		return nil, err
	}
	if by, ok := covering(all, after, sb.ID, sb.TeammateID); ok {
		return nil, integrations.ToolError("nothing to suggest: %s. If a connection to %s still fails, the rules aren't the cause: "+
			"studio info shows what applies here, and the error of the failing command says whether the name resolved and the connection was refused",
			coveredBy(by, sb.ID, sb.TeammateID), r.Host)
	}
	key := "rule:" + after.Scope + ":" + sandboxID + teammateID + ":" + r.Host
	tm := s.teammateName(ctx, sb)
	if out, ok, err := s.proposeRule(ctx, sb, nil, &r, ruleTitle(after, sb.Name, tm), reason); ok {
		return out, err
	}
	return s.suggest(ctx, sb, KindRuleAdd, Payload{Key: key, Title: ruleTitle(after, sb.Name, tm), Reason: reason, Rule: &after,
		Base: ruleBase(rules, sb.ID, sb.TeammateID)})
}

// target finds the rule a change or delete is about: the one for host in the scope, or the one
// with id.
func (s *Service) target(ctx context.Context, sb store.Sandbox, in ruleArgs) (store.Rule, []store.Rule, error) {
	host, err := hostOf(in.Host)
	if err != nil {
		return store.Rule{}, nil, err
	}
	sandboxID, teammateID, err := scopeIDs(sb, in.For)
	if err != nil {
		return store.Rule{}, nil, err
	}
	rules, err := s.Store.RulesOfHost(ctx, sb.EnvironmentID, host)
	if err != nil {
		return store.Rule{}, nil, err
	}
	var found []store.Rule
	for _, r := range rules {
		if r.SandboxID == sandboxID && r.TeammateID == teammateID && (in.ID == "" || r.ID == in.ID) {
			found = append(found, r)
		}
	}
	where := "this computer"
	if teammateID != "" {
		where = "your teammate"
	}
	switch len(found) {
	case 0:
		if in.ID != "" {
			return store.Rule{}, nil, integrations.ToolError("no rule %s for %s on %s", in.ID, host, where)
		}
		return store.Rule{}, nil, integrations.ToolError("no rule for %s on %s: studio info lists the rules that apply here, "+
			"with their scope; --for teammate names your teammate's", host, where)
	case 1:
	default:
		var ids []string
		for _, r := range found {
			ids = append(ids, fmt.Sprintf("%s (%s)", r.ID, ruleTitle(view(r, sb.ID, sb.TeammateID), sb.Name, "")))
		}
		return store.Rule{}, nil, integrations.ToolError("%d rules for %s on %s: give --id, one of %s", len(found), host, where, strings.Join(ids, ", "))
	}
	r := found[0]
	if r.Action != store.ActionAllow && r.Action != store.ActionDeny {
		return store.Rule{}, nil, integrations.ToolError("the rule for %s is a %s rule, which is the user's alone", host, r.Action)
	}
	return r, rules, nil
}

// ruleChange is `studio suggest rule-change`: new ports, action, method, path or note for a rule
// of the computer or its teammate.
func (s *Service) ruleChange(ctx context.Context, sb store.Sandbox, params json.RawMessage) (any, error) {
	var in ruleArgs
	if err := decode(params, &in); err != nil {
		return nil, err
	}
	reason, err := reasonOf(in.Reason)
	if err != nil {
		return nil, err
	}
	x, err := s.pages()
	if err != nil {
		return nil, err
	}
	old, rules, err := s.target(ctx, sb, in)
	if err != nil {
		return nil, err
	}
	r := old
	r.Ports, r.PortRanges = slices.Clone(old.Ports), slices.Clone(old.PortRanges)
	switch in.Action {
	case "":
	case store.ActionAllow, store.ActionDeny:
		r.Action = in.Action
	default:
		return nil, integrations.ToolError("--action is allow or deny: proxy rules are the user's alone")
	}
	if in.Ports != nil {
		if r.Ports, r.PortRanges, err = parsePorts(*in.Ports); err != nil {
			return nil, err
		}
	}
	if in.Method != nil {
		r.Method = strings.ToUpper(anyOr(*in.Method))
	}
	if in.Path != nil {
		r.PathPrefix = anyOr(*in.Path)
	}
	if in.Note != nil {
		r.Note = strings.TrimSpace(*in.Note)
	}
	if r, err = checked(ctx, x, sb.EnvironmentID, r); err != nil {
		return nil, err
	}
	r.ID = old.ID
	before, after := view(old, sb.ID, sb.TeammateID), view(r, sb.ID, sb.TeammateID)
	after.ExpiresAt = before.ExpiresAt
	if before.Action == after.Action && slices.Equal(before.Ports, after.Ports) && slices.Equal(before.PortRanges, after.PortRanges) && before.Method == after.Method &&
		before.PathPrefix == after.PathPrefix && before.Note == after.Note {
		return nil, integrations.ToolError("that is the rule as it is: suggest only a change")
	}
	tm := s.teammateName(ctx, sb)
	if out, ok, err := s.proposeRule(ctx, sb, &old, &r, "Change the rule: "+ruleTitle(after, sb.Name, tm), reason); ok {
		return out, err
	}
	return s.suggest(ctx, sb, KindRuleChange, Payload{Key: "rule:" + old.ID, Title: "Change the rule: " + ruleTitle(after, sb.Name, tm),
		Reason: reason, Rule: &after, Before: &before, Base: ruleBase(rules, sb.ID, sb.TeammateID)})
}

// ruleDelete is `studio suggest rule-delete`: deleting a rule of the computer or its teammate.
func (s *Service) ruleDelete(ctx context.Context, sb store.Sandbox, params json.RawMessage) (any, error) {
	var in ruleArgs
	if err := decode(params, &in); err != nil {
		return nil, err
	}
	if in.Ports != nil || in.Action != "" || in.Method != nil || in.Path != nil || in.Note != nil {
		return nil, integrations.ToolError("deleting a rule takes its host, --for and --id only")
	}
	reason, err := reasonOf(in.Reason)
	if err != nil {
		return nil, err
	}
	if _, err := s.pages(); err != nil {
		return nil, err
	}
	old, rules, err := s.target(ctx, sb, in)
	if err != nil {
		return nil, err
	}
	before := view(old, sb.ID, sb.TeammateID)
	tm := s.teammateName(ctx, sb)
	if out, ok, err := s.proposeRule(ctx, sb, &old, nil, "Delete the rule: "+ruleTitle(before, sb.Name, tm), reason); ok {
		return out, err
	}
	return s.suggest(ctx, sb, KindRuleDelete, Payload{Key: "rule:" + old.ID, Title: "Delete the rule: " + ruleTitle(before, sb.Name, tm),
		Reason: reason, Before: &before, Base: ruleBase(rules, sb.ID, sb.TeammateID)})
}
