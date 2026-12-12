package studiorepo

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/policy"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// The network module's file, network/rules.yaml: the teammate's lasting allow and deny rules,
// those Studio's settings scope to the teammate. Rules for the whole environment or one
// computer, rules for a time (a grant an answer leaves), and proxy and Caddy rules (headers
// and secrets of the environment's) stay in Settings → Network: they are the environment's.

// Rule is one rule of network/rules.yaml.
type Rule struct {
	Host        string   `yaml:"host"`
	Ports       []int    `yaml:"ports,flow,omitempty"`
	PortRanges  []string `yaml:"port-ranges,flow,omitempty"`
	Action      string   `yaml:"action,omitempty"`
	Method      string   `yaml:"method,omitempty"`
	Path        string   `yaml:"path,omitempty"`
	BrowserOnly bool     `yaml:"browser-only,omitempty"`
	Note        string   `yaml:"note,omitempty"`
}

// RulesDoc is network/rules.yaml.
type RulesDoc struct {
	Rules []Rule `yaml:"rules"`
}

// Kept reports whether a stored rule is one network/rules.yaml keeps: a lasting allow or
// deny rule scoped to the teammate, written in Studio's settings, by an approved proposal, or
// by the user's lasting answer to a card (origin approval, which the user's commit brings into
// the file: phase 4). The AI reviewer's rules, rules for a time and rules for one computer
// stay in the database as grants.
func Kept(r store.Rule, teammateID string) bool {
	return r.TeammateID == teammateID && r.SandboxID == "" && r.ExpiresAt == nil &&
		(r.Action == store.ActionAllow || r.Action == store.ActionDeny) &&
		(r.Origin == store.OriginManual || r.Origin == store.OriginApproval || r.Origin == "")
}

// RuleOf is a stored rule as network/rules.yaml has it.
func RuleOf(r store.Rule) Rule {
	out := Rule{Host: r.Host, Ports: slices.Clone(r.Ports), Method: r.Method, Path: r.PathPrefix, BrowserOnly: r.BrowserOnly, Note: r.Note}
	if r.Action != store.ActionAllow {
		out.Action = r.Action
	}
	for _, pr := range r.PortRanges {
		out.PortRanges = append(out.PortRanges, pr.String())
	}
	return out
}

// StoreRule is r as Studio keeps it, scoped to the teammate.
func (r Rule) StoreRule(env, teammateID string) (store.Rule, error) {
	out := store.Rule{EnvironmentID: env, TeammateID: teammateID, Ports: slices.Clone(r.Ports), Action: r.Action, Note: r.Note, BrowserOnly: r.BrowserOnly}
	if out.Action == "" {
		out.Action = store.ActionAllow
	}
	if out.Action != store.ActionAllow && out.Action != store.ActionDeny {
		return out, fmt.Errorf("action is allow or deny; proxy and Caddy rules are set in Studio's network settings")
	}
	host, err := policy.ValidPattern(r.Host)
	if err != nil {
		return out, err
	}
	out.Host = host
	for _, p := range r.Ports {
		if p < 1 || p > 65535 {
			return out, fmt.Errorf("port %d: a port is 1 to 65535", p)
		}
	}
	var ranges []store.PortRange
	for _, s := range r.PortRanges {
		a, b, ok := strings.Cut(s, "-")
		from, err1 := strconv.Atoi(a)
		to, err2 := strconv.Atoi(b)
		if !ok || err1 != nil || err2 != nil {
			return out, fmt.Errorf("port range %q: write it as 8000-8100", s)
		}
		ranges = append(ranges, store.PortRange{From: from, To: to})
	}
	if out.PortRanges, err = policy.ValidPortRanges(ranges); err != nil {
		return out, err
	}
	if out.Method, err = policy.ValidMethod(r.Method); err != nil {
		return out, err
	}
	if out.PathPrefix, err = policy.ValidPathPrefix(r.Path); err != nil {
		return out, err
	}
	if len([]rune(r.Note)) > 500 {
		return out, fmt.Errorf("a note is at most 500 characters")
	}
	return out, nil
}

// SameRule reports whether a and b cover the same requests the same way: what a rule is, beside
// its note.
func SameRule(a, b store.Rule) bool {
	return a.Host == b.Host && slices.Equal(a.Ports, b.Ports) && slices.Equal(a.PortRanges, b.PortRanges) && a.Action == b.Action &&
		a.Method == b.Method && a.PathPrefix == b.PathPrefix && a.BrowserOnly == b.BrowserOnly
}

// rulesHeader opens network/rules.yaml.
const rulesHeader = "# Network rules for your computers, besides the environment's. A change reaches main through a\n" +
	"# proposal the user approves: push it to a branch propose/<name>. action is allow (left out) or deny;\n" +
	"# ports and port-ranges (8000-8100) left out cover any port; method and path (a prefix ending in *)\n" +
	"# narrow an allow or deny to some requests.\n"

// FormatRules writes network/rules.yaml.
func FormatRules(rules []Rule) []byte {
	var b bytes.Buffer
	b.WriteString(rulesHeader)
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if rules == nil {
		rules = []Rule{}
	}
	_ = enc.Encode(RulesDoc{Rules: rules})
	_ = enc.Close()
	return b.Bytes()
}

// ParseRules reads network/rules.yaml.
func ParseRules(b []byte) ([]Rule, []Diagnostic) { return parseRulesAt(RulesFile, b) }

// parseRulesAt reads a rules file at p: the teammate's, or the environment's.
func parseRulesAt(p string, b []byte) ([]Rule, []Diagnostic) {
	var doc RulesDoc
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(&doc); err != nil && !errors.Is(err, io.EOF) {
		ds := yamlProblems(p, err)
		for i := range ds {
			ds[i].Message = strings.Replace(ds[i].Message, " is not a key of studiorepo.Rule", " is not a key of a rule: host, ports, port-ranges, action, method, path, browser-only, note", 1)
		}
		return nil, ds
	}
	var out []Diagnostic
	lines := ruleLines(b)
	seen := map[string]int{}
	for i, r := range doc.Rules {
		line := 0
		if i < len(lines) {
			line = lines[i]
		}
		sr, err := r.StoreRule("", "")
		if err != nil {
			out = append(out, Diagnostic{Path: p, Line: line, Severity: Error, Code: CodeYAML, Message: fmt.Sprintf("rule %d (%s): %s", i+1, r.Host, err)})
			continue
		}
		key := fmt.Sprint(sr.Host, sr.Ports, sr.PortRanges, sr.Action, sr.Method, sr.PathPrefix, sr.BrowserOnly)
		if first, ok := seen[key]; ok {
			out = append(out, Diagnostic{Path: p, Line: line, Severity: Error, Code: CodeYAML, Message: fmt.Sprintf("rule %d is rule %d again", i+1, first)})
		}
		seen[key] = i + 1
	}
	return doc.Rules, out
}

// ruleLines are the lines each rule starts on.
func ruleLines(b []byte) []int {
	var out []int
	n := 0
	for l := range strings.Lines(string(b)) {
		n++
		if strings.HasPrefix(strings.TrimSpace(l), "- ") {
			out = append(out, n)
		}
	}
	return out
}

func checkRulesFile(_ Input, ch Change) []Diagnostic {
	_, ds := ParseRules(ch.New)
	return ds
}

// renderRules shows a change of the rules as the list of rules, the added and removed marked.
func renderRules(r RenderInput) *approvals.ProposedFile {
	before, _ := ParseRules(r.Old)
	after, ds := ParseRules(r.New)
	if Errors(ds) > 0 {
		return nil
	}
	key := func(x Rule) string { return fmt.Sprintf("%#v", x) }
	have := map[string]bool{}
	for _, x := range before {
		have[key(x)] = true
	}
	var out []approvals.RuleChange
	kept := map[string]bool{}
	for _, x := range after {
		op := approvals.PatchAdd
		if have[key(x)] {
			op, kept[key(x)] = approvals.PatchSame, true
		}
		out = append(out, ruleChange(op, x))
	}
	for _, x := range before {
		if !kept[key(x)] {
			out = append(out, ruleChange(approvals.PatchDel, x))
		}
	}
	return &approvals.ProposedFile{Renderer: approvals.RenderRules, Rules: out}
}

func ruleChange(op string, r Rule) approvals.RuleChange {
	action := r.Action
	if action == "" {
		action = store.ActionAllow
	}
	ports := "any port"
	var ps []string
	for _, p := range r.Ports {
		ps = append(ps, strconv.Itoa(p))
	}
	ps = append(ps, r.PortRanges...)
	if len(ps) > 0 {
		ports = strings.Join(ps, ", ")
	}
	return approvals.RuleChange{Op: op, Action: action, Host: r.Host, Ports: ports, Method: r.Method, Path: r.Path, BrowserOnly: r.BrowserOnly, Note: r.Note}
}
