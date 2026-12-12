package studiorepo

import (
	"bytes"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/templatespec"
)

// The environment repository's template sources and model prices: templates/<name>/ holds a
// template's build source, template.yaml in the format a build takes (docs/template-builds.md)
// and, when its setup script is a file of its own, setup.sh; pricing.yaml the prices of the
// models Studio calls itself. Neither is copied to a teammate: a template is built by the user,
// and prices are the user's budget.

// Paths of the template sources and the prices.
const (
	// EnvTemplatesDir holds a folder per template source, templates/<name>/.
	EnvTemplatesDir = "templates/"
	// EnvTemplateSpec and EnvTemplateSetup are the files of a template's folder.
	EnvTemplateSpec  = "template.yaml"
	EnvTemplateSetup = "setup.sh"
	EnvPricingFile   = "pricing.yaml"
)

// Limits of the template sources and prices.
const (
	maxTemplateName   = 40
	maxEnvTemplates   = store.MaxTemplateSources
	maxTemplateSource = 64 << 10
	maxPricedModels   = 200
	maxModelName      = 128
	// MinPrice and MaxPrice are the lowest and highest price a model takes, in US dollars per
	// million tokens. A price below a cent is a typo rather than a model's.
	MinPrice = 0.01
	MaxPrice = 1000.0
)

// TemplateFile is the template and the file of its folder (template.yaml or setup.sh) p is, or
// "" for a path that isn't one.
func TemplateFile(p string) (name, file string) {
	rest, ok := strings.CutPrefix(p, EnvTemplatesDir)
	if !ok {
		return "", ""
	}
	name, file, ok = strings.Cut(rest, "/")
	if !ok || name == "" || (file != EnvTemplateSpec && file != EnvTemplateSetup) {
		return "", ""
	}
	return name, file
}

// TemplatePath is the path of a template's file.
func TemplatePath(name, file string) string { return EnvTemplatesDir + name + "/" + file }

// TemplateName reports whether name names a template source: lower-case letters, digits and
// dashes, at most 40, starting with a letter or a digit. Nothing else can become a folder.
func TemplateName(name string) bool {
	if name == "" || len(name) > maxTemplateName || name[0] == '-' {
		return false
	}
	for _, r := range name {
		if ok := r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-'; !ok {
			return false
		}
	}
	return true
}

// ParseEnvTemplateSpec reads templates/<name>/template.yaml at p: a build source, as the build
// API checks it. Its setup may be in setup.sh instead (checkEnvTemplates checks the pair).
func ParseEnvTemplateSpec(p string, b []byte) (templatespec.Spec, []Diagnostic) {
	if ds := templateNameProblem(p); ds != nil {
		return templatespec.Spec{}, ds
	}
	spec, err := templatespec.ParseYAML(b)
	if err != nil {
		return spec, specProblems(p, err)
	}
	return spec, nil
}

// ParseEnvTemplateSetup reads templates/<name>/setup.sh at p: the setup script, run as the
// agent user in the builder, as setup: would be.
func ParseEnvTemplateSetup(p string, b []byte) (string, []Diagnostic) {
	if ds := templateNameProblem(p); ds != nil {
		return "", ds
	}
	bad := func(msg string) []Diagnostic {
		return []Diagnostic{{Path: p, Severity: Error, Code: CodeYAML, Message: msg}}
	}
	switch {
	case len(b) == 0:
		return "", bad("an empty setup script: remove setup.sh instead")
	case len(b) > maxTemplateSource:
		return "", bad("a setup script is at most 64 KiB")
	case !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0:
		return "", bad("a setup script is UTF-8 text without NUL bytes")
	}
	return string(b), nil
}

func templateNameProblem(p string) []Diagnostic {
	name, _ := TemplateFile(p)
	if !TemplateName(name) {
		return []Diagnostic{{Path: p, Severity: Error, Code: CodeLayout,
			Message: "a template's folder is named by the template: lower-case letters, digits and dashes, at most 40"}}
	}
	return nil
}

// specProblems are a template spec's problems as diagnostics, at their lines.
func specProblems(p string, err error) []Diagnostic {
	var out []Diagnostic
	for _, pr := range templatespec.Problems(err) {
		out = append(out, Diagnostic{Path: p, Line: pr.Line, Severity: Error, Code: CodeYAML, Message: pr.Message})
	}
	if len(out) == 0 {
		out = append(out, Diagnostic{Path: p, Severity: Error, Code: CodeYAML, Message: err.Error()})
	}
	return out
}

// checkEnvTemplates checks the template folders a push changes as the push leaves them: a
// setup.sh has a template.yaml beside it, the two make a build source of at most 64 KiB with the
// script in one place, and there are at most 64 templates.
func checkEnvTemplates(in Input) []Diagnostic {
	if in.Tip == nil {
		return nil
	}
	var out []Diagnostic
	seen := map[string]bool{}
	for _, ch := range in.Final {
		name, _ := TemplateFile(ch.Path)
		if name == "" || seen[name] || !TemplateName(name) {
			continue
		}
		seen[name] = true
		specPath, setupPath := TemplatePath(name, EnvTemplateSpec), TemplatePath(name, EnvTemplateSetup)
		spec, hasSpec := in.Tip.Read(specPath)
		setup, hasSetup := in.Tip.Read(setupPath)
		switch {
		case hasSetup && !hasSpec:
			out = append(out, Diagnostic{Path: setupPath, Severity: Error, Code: CodeLayout,
				Message: "setup.sh is the setup script of the template.yaml beside it: add one, or remove setup.sh"})
		case hasSetup:
			if _, err := templatespec.Source(spec, setup); err != nil {
				out = append(out, Diagnostic{Path: specPath, Severity: Error, Code: CodeYAML, Message: strings.TrimPrefix(err.Error(), templatespec.ErrInvalid.Error()+": ")})
			}
		}
	}
	if len(seen) > 0 {
		names := map[string]bool{}
		for _, f := range in.Tip.Files() {
			if name, file := TemplateFile(f); name != "" && file == EnvTemplateSpec {
				names[name] = true
			}
		}
		if len(names) > maxEnvTemplates {
			out = append(out, Diagnostic{Path: EnvTemplatesDir, Severity: Error, Code: CodeSize,
				Message: fmt.Sprintf("%d templates; an environment keeps at most %d", len(names), maxEnvTemplates)})
		}
	}
	return out
}

// --- prices ---------------------------------------------------------------------------------

// EnvPrice is a model's price in pricing.yaml.
type EnvPrice struct {
	Input  float64 `yaml:"input-per-million"`
	Output float64 `yaml:"output-per-million"`
}

// EnvPricing is pricing.yaml: the prices of the models Studio calls itself, by model.
type EnvPricing struct {
	Currency string              `yaml:"currency"`
	Models   map[string]EnvPrice `yaml:"models"`
}

// PricingCurrency is the currency Studio counts costs in, and the only one pricing.yaml takes.
const PricingCurrency = "USD"

// ParseEnvPricing reads pricing.yaml.
func ParseEnvPricing(b []byte) (EnvPricing, []Diagnostic) {
	var pr EnvPricing
	if ds := decodeStrict(EnvPricingFile, b, &pr); ds != nil {
		return pr, ds
	}
	var out []Diagnostic
	bad := func(key, msg string) {
		out = append(out, Diagnostic{Path: EnvPricingFile, Line: keyLine(b, key), Severity: Error, Code: CodeYAML, Message: msg})
	}
	if pr.Currency != PricingCurrency {
		bad("currency", fmt.Sprintf("currency %q: Studio counts what its model calls cost in US dollars, so currency is USD", pr.Currency))
	}
	if len(pr.Models) > maxPricedModels {
		bad("models", fmt.Sprintf("at most %d models", maxPricedModels))
	}
	for _, m := range slices.Sorted(maps.Keys(pr.Models)) {
		if !ModelName(m) {
			bad(m, fmt.Sprintf("model %q: a model's ID, at most %d characters without spaces", m, maxModelName))
		}
		p := pr.Models[m]
		for _, x := range []struct {
			key string
			v   float64
		}{{"input-per-million", p.Input}, {"output-per-million", p.Output}} {
			if !ValidPrice(x.v) {
				bad(m, fmt.Sprintf("model %s: %s is US dollars per million tokens, at least %g and at most %g", m, x.key, MinPrice, MaxPrice))
			}
		}
	}
	return pr, out
}

// ValidPrice reports whether v is a price a model takes: MinPrice to MaxPrice US dollars per
// million tokens.
func ValidPrice(v float64) bool { return v >= MinPrice && v <= MaxPrice && !math.IsInf(v, 0) }

// ModelName reports whether m is a model's ID a price is for: 1 to 128 printable characters
// without spaces.
func ModelName(m string) bool {
	if m == "" || len(m) > maxModelName || !utf8.ValidString(m) {
		return false
	}
	return !strings.ContainsFunc(m, func(r rune) bool { return unicode.IsSpace(r) || !unicode.IsPrint(r) })
}

// --- plans ----------------------------------------------------------------------------------

// planTemplate is what changing a template's file does: a template is built by the user, so the
// plan says what its next build changes, each part that lets more into the builder (more
// resources, a package, a tool, a setup step) marked.
func planTemplate(p string, old, new []byte) []PlanItem {
	name, file := TemplateFile(p)
	var items []PlanItem
	add := func(relaxes bool, format string, args ...any) {
		items = append(items, PlanItem{Path: p, Text: name + ": " + fmt.Sprintf(format, args...), Relaxes: relaxes})
	}
	rebuild := func() {
		add(false, "needs a build, which you start under Settings → Templates; computers made from it before keep what they have")
	}
	if file == EnvTemplateSetup {
		switch {
		case new == nil:
			add(false, "its setup script leaves setup.sh")
		case old == nil:
			add(true, "takes its setup script from setup.sh (%s)", lineCount(new))
		default:
			add(true, "changes its setup script in setup.sh (%s)", lineCount(new))
		}
		rebuild()
		return items
	}
	if new == nil {
		add(false, "removes the template's source; the templates built from it stay until you delete them")
		return items
	}
	n, _ := templatespec.ParseYAML(new)
	if old == nil {
		add(true, "adds the template (%s, %d CPUs, %s memory%s)", templatespec.Stack(n), n.Resources.CPUs, sizeText(n.Resources.MemoryMiB), listSuffix(", apt: ", n.Apt))
		if n.Setup != "" {
			add(true, "a setup script (%s)", lineCount([]byte(n.Setup)))
		}
		rebuild()
		return items
	}
	o, err := templatespec.ParseYAML(old)
	if err != nil {
		add(true, "replaces a spec that didn't parse")
		rebuild()
		return items
	}
	or, nr := o.Resources, n.Resources
	for _, r := range []struct {
		key      string
		was, now int64
		size     bool
	}{
		{"cpus", or.CPUs, nr.CPUs, false}, {"memory", or.MemoryMiB, nr.MemoryMiB, true}, {"max_memory", or.MaxMemoryMiB, nr.MaxMemoryMiB, true},
		{"workspace", or.WorkspaceMiB, nr.WorkspaceMiB, true}, {"docker", or.DockerMiB, nr.DockerMiB, true}, {"home", or.Home(), nr.Home(), true},
	} {
		if r.was == r.now {
			continue
		}
		was, now := strconv.FormatInt(r.was, 10), strconv.FormatInt(r.now, 10)
		if r.size {
			was, now = sizeText(r.was), sizeText(r.now)
		}
		add(r.now > r.was, "%s: %s → %s", r.key, was, now)
	}
	tools := func(s templatespec.Spec) map[string]string {
		out := map[string]string{}
		for _, t := range s.Tools {
			out[t.Name] = t.Version
		}
		return out
	}
	ot, nt := tools(o), tools(n)
	for _, t := range slices.Sorted(maps.Keys(union(ot, nt))) {
		switch was, now := ot[t], nt[t]; {
		case now == "":
			add(false, "tool %s %s: removed", t, was)
		case was == "":
			add(true, "tool %s: adds %s", t, now)
		case was != now:
			add(true, "tool %s: %s → %s", t, was, now)
		}
	}
	for _, pkg := range n.Apt {
		if !slices.Contains(o.Apt, pkg) {
			add(true, "apt: adds %s", pkg)
		}
	}
	for _, pkg := range o.Apt {
		if !slices.Contains(n.Apt, pkg) {
			add(false, "apt: drops %s", pkg)
		}
	}
	switch {
	case o.Setup == n.Setup:
	case n.Setup == "":
		add(false, "drops its setup script")
	case o.Setup == "":
		add(true, "adds a setup script (%s)", lineCount([]byte(n.Setup)))
	default:
		add(true, "changes its setup script (%s)", lineCount([]byte(n.Setup)))
	}
	if len(items) == 0 {
		// Comments, key order or spacing: the same build.
		return nil
	}
	rebuild()
	return items
}

// planPricing is what changing pricing.yaml does: a price lowered, a new one or one taken away
// (Studio's own price, or a cap on calls, applies again) can let more calls fit the daily limits.
func planPricing(old, new []byte) []PlanItem {
	var o, n EnvPricing
	if old != nil {
		o, _ = ParseEnvPricing(old)
	}
	if new != nil {
		n, _ = ParseEnvPricing(new)
	}
	var items []PlanItem
	var m string
	add := func(relaxes bool, format string, args ...any) {
		items = append(items, PlanItem{Path: EnvPricingFile, Text: fmt.Sprintf(format, args...), Relaxes: relaxes, model: m})
	}
	for _, m = range slices.Sorted(maps.Keys(union(o.Models, n.Models))) {
		was, had := o.Models[m]
		now, has := n.Models[m]
		switch {
		case !has:
			add(true, "%s: no price of its own; Studio's applies, or its calls are capped by number", m)
		case !had:
			add(true, "%s: $%s in, $%s out per million tokens", m, priceText(now.Input), priceText(now.Output))
		case was != now:
			add(now.Input < was.Input || now.Output < was.Output, "%s: $%s/$%s → $%s/$%s per million tokens", m,
				priceText(was.Input), priceText(was.Output), priceText(now.Input), priceText(now.Output))
		}
	}
	return items
}

// MarkUnusedPrices marks the items of pricing.yaml's plan about a model that none of the
// environment's providers calls (used says which do): its price changes nothing while no
// provider has the model, so it lets nothing more through either. The file keeps it.
func MarkUnusedPrices(items []PlanItem, used func(model string) bool) []PlanItem {
	for i, it := range items {
		if it.Path == EnvPricingFile && it.model != "" && !used(it.model) {
			items[i].Text += " (matches no model of a provider, so it changes nothing)"
			items[i].Relaxes = false
		}
	}
	return items
}

func priceText(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

// sizeText is a size in MiB as the spec writes it: GiB when whole.
func sizeText(mib int64) string {
	if mib >= 1024 && mib%1024 == 0 {
		return strconv.FormatInt(mib/1024, 10) + " GiB"
	}
	return strconv.FormatInt(mib, 10) + " MiB"
}

func lineCount(b []byte) string {
	n := bytes.Count(b, []byte("\n"))
	if len(b) > 0 && b[len(b)-1] != '\n' {
		n++
	}
	if n == 1 {
		return "1 line"
	}
	return fmt.Sprintf("%d lines", n)
}

func listSuffix(prefix string, xs []string) string {
	if len(xs) == 0 {
		return ""
	}
	return prefix + strings.Join(xs, ", ")
}

const envTemplatesReadme = "## Example\n\n" +
	"```yaml\n# templates/web/template.yaml\nresources:\n  cpus: 2\n  memory: 4GiB\n  workspace: 20GiB\ntools:\n  node: \"22\"\napt:\n  - postgresql-client\n```\n\n" +
	"```sh\n# templates/web/setup.sh: the setup script, run as the agent user in the builder\ncorepack enable\n```\n\n" +
	"The setup script is under `setup:` in template.yaml or in setup.sh beside it, never both. A change\n" +
	"here is applied as the template's source: you start its build under Settings → Templates, and\n" +
	"computers made from it before keep what they have.\n"
