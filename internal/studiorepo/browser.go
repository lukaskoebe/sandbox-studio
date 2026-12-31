package studiorepo

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/lukaskoebe/sandbox-studio/internal/policy"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// The browser rules' file, browser/rules.yaml: what the teammate's browser may do on a site
// without asking, may never do, and which fields are sensitive. Answers for a time stay in the
// database, as grants.

// BrowserRulesFile is the teammate's lasting browser rules.
const BrowserRulesFile = "browser/rules.yaml"

// BrowserRule is one rule of browser/rules.yaml.
type BrowserRule struct {
	Site string `yaml:"site"`
	// Action is a browser action such as click; empty is every action.
	Action string `yaml:"action,omitempty"`
	Role   string `yaml:"role,omitempty"`
	Label  string `yaml:"label,omitempty"`
	// Answer is allow, deny or sensitive.
	Answer string `yaml:"answer"`
}

// BrowserRulesDoc is browser/rules.yaml.
type BrowserRulesDoc struct {
	Rules []BrowserRule `yaml:"rules"`
}

const browserRulesHeader = "# Lasting rules for your browser. answer is allow (the browser doesn't ask), deny (it never does it)\n" +
	"# or sensitive (a field whose contents Studio hides); action left out covers every action, and role and\n" +
	"# label (a name, * for any text) narrow a rule to some elements of the page. A change reaches main\n" +
	"# through a proposal the user approves: push it to a branch propose/<name>.\n"

// KeptPattern reports whether a stored browser pattern is one browser/rules.yaml keeps: any that
// holds for good.
func KeptPattern(p store.BrowserPattern) bool { return p.ExpiresAt == nil }

// BrowserRuleOf is a stored pattern as browser/rules.yaml has it.
func BrowserRuleOf(p store.BrowserPattern) BrowserRule {
	out := BrowserRule{Site: p.Origin, Action: p.Action, Role: p.Role, Label: p.Label, Answer: p.Verdict}
	if out.Action == "*" {
		out.Action = ""
	}
	return out
}

// Pattern is r as Studio keeps it.
func (r BrowserRule) Pattern(env, teammateID string) (store.BrowserPattern, error) {
	p := store.BrowserPattern{EnvironmentID: env, TeammateID: teammateID, Action: r.Action, Origin: r.Site, Role: r.Role, Label: r.Label,
		Verdict: r.Answer, Source: store.PatternManual}
	if p.Action == "" {
		p.Action = "*"
	}
	switch r.Answer {
	case store.BrowserAllow, store.BrowserDeny, store.BrowserSensitive:
	default:
		return p, fmt.Errorf("answer is allow, deny or sensitive")
	}
	if r.Answer == store.BrowserSensitive && r.Role == "" && r.Label == "" {
		return p, fmt.Errorf("a sensitive field needs its role or label")
	}
	p, err := policy.CheckBrowserPattern(p)
	if err != nil {
		return p, fmt.Errorf("site is https://host, a host, *.host or \"*\", and action one browser action such as click")
	}
	return p, nil
}

// SamePattern reports whether a and b are the same rule.
func SamePattern(a, b store.BrowserPattern) bool {
	return a.Action == b.Action && a.Origin == b.Origin && a.Role == b.Role && a.Label == b.Label && a.Verdict == b.Verdict
}

// FormatBrowserRules writes browser/rules.yaml; nil without a rule, for no file.
func FormatBrowserRules(rules []BrowserRule) []byte {
	if len(rules) == 0 {
		return nil
	}
	var b bytes.Buffer
	b.WriteString(browserRulesHeader)
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	_ = enc.Encode(BrowserRulesDoc{Rules: rules})
	_ = enc.Close()
	return b.Bytes()
}

// ParseBrowserRules reads browser/rules.yaml.
func ParseBrowserRules(b []byte) ([]BrowserRule, []Diagnostic) {
	var doc BrowserRulesDoc
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(&doc); err != nil && !errors.Is(err, io.EOF) {
		ds := yamlProblems(BrowserRulesFile, err)
		for i := range ds {
			ds[i].Message = strings.Replace(ds[i].Message, " is not a key of studiorepo.BrowserRule", " is not a key of a rule: site, action, role, label, answer", 1)
		}
		return nil, ds
	}
	var out []Diagnostic
	lines := ruleLines(b)
	seen := map[store.BrowserPattern]int{}
	for i, r := range doc.Rules {
		d := Diagnostic{Path: BrowserRulesFile, Severity: Error, Code: CodeYAML}
		if i < len(lines) {
			d.Line = lines[i]
		}
		p, err := r.Pattern("", "")
		if err != nil {
			d.Message = fmt.Sprintf("rule %d (%s): %s", i+1, r.Site, err)
			out = append(out, d)
			continue
		}
		if first, ok := seen[p]; ok {
			d.Message = fmt.Sprintf("rule %d is rule %d again", i+1, first)
			out = append(out, d)
			continue
		}
		seen[p] = i + 1
	}
	return doc.Rules, out
}

func checkBrowserRules(_ Input, ch Change) []Diagnostic {
	_, ds := ParseBrowserRules(ch.New)
	return ds
}
