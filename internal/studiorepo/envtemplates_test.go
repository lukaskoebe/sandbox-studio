package studiorepo

import (
	"strings"
	"testing"
)

const webSpec = "# Web app\nresources:\n  cpus: 2\n  memory: 4GiB\ntools:\n  node: \"22\"\napt:\n  - postgresql-client\n"

// checkEnv runs the environment's checks on the user's change of files (nil removes one),
// with the tree it leaves.
func checkEnv(files map[string][]byte) []Diagnostic {
	var changes []Change
	for p, b := range files {
		changes = append(changes, Change{Path: p, New: b, Deleted: b == nil, Size: int64(len(b))})
	}
	return Check(Input{Environment: true, Gated: true, Branch: Branch, Final: changes, Tip: Overlay(TreeOf(nil), changes)})
}

// A template's folder and the prices read back as Studio writes them, and the layout takes them.
func TestEnvTemplatesAndPricingRoundTrip(t *testing.T) {
	pricing := FormatEnv(EnvPricingFile, EnvPricing{Currency: "USD", Models: map[string]EnvPrice{
		"claude-haiku-4-5": {Input: 1, Output: 5}, "example/model-7b": {Input: 0.15, Output: 0.6}}})
	if !strings.HasPrefix(string(pricing), "# The prices") || !strings.Contains(string(pricing), "input-per-million: 0.15") {
		t.Fatalf("pricing.yaml:\n%s", pricing)
	}
	pr, ds := ParseEnvPricing(pricing)
	if len(ds) > 0 || pr.Models["example/model-7b"].Output != 0.6 {
		t.Fatalf("pricing.yaml: %v %+v", ds, pr)
	}
	files := map[string][]byte{
		"templates/web/template.yaml": []byte(webSpec), "templates/web/setup.sh": []byte("corepack enable\n"), EnvPricingFile: pricing,
	}
	if ds := checkEnv(files); len(ds) > 0 {
		t.Fatalf("checks: %v", ds)
	}
	for p := range files {
		if ty, ok := EnvTypeOf(p); !ok || ty.Class != Gated || !EnvLands(p) || EnvCopy(p) != "" {
			t.Errorf("%s: %+v %v, lands %v, copy %q", p, ty, ok, EnvLands(p), EnvCopy(p))
		}
	}
	if !strings.Contains(string(EnvFiles("work")["templates/README.md"]), "templates/web/setup.sh") {
		t.Error("templates/README.md")
	}
}

// What a template's folder and the prices refuse: a name that isn't one, a key a build doesn't
// take, a setup in two places, a script without a spec, a link, other files, a currency or a
// price out of range.
func TestEnvTemplatesAndPricingRefused(t *testing.T) {
	cases := []struct {
		what  string
		files map[string][]byte
		want  string
	}{
		{"an upper-case name", map[string][]byte{"templates/Web/template.yaml": []byte(webSpec)}, "lower-case"},
		{"a name with a dot", map[string][]byte{"templates/.web/template.yaml": []byte(webSpec)}, "lower-case"},
		{"another file", map[string][]byte{"templates/web/notes.md": []byte("x\n")}, "holds template.yaml"},
		{"a deeper file", map[string][]byte{"templates/web/x/template.yaml": []byte(webSpec)}, "holds template.yaml"},
		{"an unknown key", map[string][]byte{"templates/web/template.yaml": []byte(webSpec + "nested: true\n")}, "unknown top-level key"},
		{"too many CPUs", map[string][]byte{"templates/web/template.yaml": []byte("resources:\n  cpus: 4096\n")}, "cpus"},
		{"setup twice", map[string][]byte{"templates/web/template.yaml": []byte(webSpec + "setup: make\n"), "templates/web/setup.sh": []byte("make\n")}, "both"},
		{"a script alone", map[string][]byte{"templates/web/setup.sh": []byte("make\n")}, "template.yaml beside it"},
		{"an empty script", map[string][]byte{"templates/web/template.yaml": []byte(webSpec), "templates/web/setup.sh": []byte{}}, "empty"},
		{"a binary script", map[string][]byte{"templates/web/template.yaml": []byte(webSpec), "templates/web/setup.sh": []byte("a\x00b")}, "UTF-8"},
		{"a currency", map[string][]byte{EnvPricingFile: []byte("currency: EUR\nmodels: {}\n")}, "USD"},
		{"a free model", map[string][]byte{EnvPricingFile: []byte("currency: USD\nmodels:\n  m:\n    input-per-million: 0\n    output-per-million: 1\n")}, "at least 0.01"},
		{"a dear model", map[string][]byte{EnvPricingFile: []byte("currency: USD\nmodels:\n  m:\n    input-per-million: 1\n    output-per-million: 1001\n")}, "at most 1000"},
		{"a price far too low", map[string][]byte{EnvPricingFile: []byte("currency: USD\nmodels:\n  m:\n    input-per-million: 0.0001\n    output-per-million: 1\n")}, "at least 0.01"},
		{"not a number", map[string][]byte{EnvPricingFile: []byte("currency: USD\nmodels:\n  m:\n    input-per-million: .nan\n    output-per-million: 1\n")}, "at least 0.01"},
		{"a model with a space", map[string][]byte{EnvPricingFile: []byte("currency: USD\nmodels:\n  \"a b\":\n    input-per-million: 1\n    output-per-million: 1\n")}, "without spaces"},
		{"an unknown key", map[string][]byte{EnvPricingFile: []byte("currency: USD\nunit: tokens\nmodels: {}\n")}, "unit"},
	}
	for _, c := range cases {
		ds := checkEnv(c.files)
		var msgs []string
		for _, d := range ds {
			msgs = append(msgs, d.Message)
		}
		if Errors(ds) == 0 || !strings.Contains(strings.Join(msgs, "\n"), c.want) {
			t.Errorf("%s: %v", c.what, ds)
		}
	}
	// A link where a template's file goes isn't read, and is refused.
	ds := Check(Input{Environment: true, Gated: true, Branch: Branch, Final: []Change{{Path: "templates/web/setup.sh", Unread: true}}})
	if Errors(ds) == 0 {
		t.Error("a link as setup.sh was taken")
	}
	// The user's commits alone change them on main.
	ds = Check(Input{Environment: true, Branch: Branch, Final: []Change{{Path: EnvPricingFile, New: []byte("currency: USD\nmodels: {}\n")}}})
	if Errors(ds) == 0 || ds[0].Code != CodeGated {
		t.Errorf("an ungated change of pricing.yaml: %v", ds)
	}
}

// A template's plan says what its next build changes, the parts that let more into the builder
// marked, and that it needs a build; the prices' plan marks a lower, new or removed price.
func TestEnvPlanTemplatesAndPricing(t *testing.T) {
	spec := "templates/web/template.yaml"
	cases := []struct {
		p, old, new string
		want        []string
		relaxes     bool
	}{
		{spec, webSpec, strings.Replace(webSpec, "cpus: 2", "cpus: 4", 1), []string{"web: cpus: 2 → 4", "needs a build"}, true},
		{spec, webSpec, strings.Replace(webSpec, "memory: 4GiB", "memory: 2GiB", 1), []string{"memory: 4 GiB → 2 GiB", "needs a build"}, false},
		{spec, webSpec, webSpec + "  - jq\n", []string{"apt: adds jq"}, true},
		{spec, webSpec, strings.Replace(webSpec, "  - postgresql-client\n", "  - jq\n", 1), []string{"apt: adds jq", "apt: drops postgresql-client"}, true},
		{spec, webSpec, webSpec + "setup: make\n", []string{"adds a setup script (1 line)"}, true},
		{spec, webSpec + "setup: make\n", webSpec, []string{"drops its setup script"}, false},
		{spec, webSpec, strings.Replace(webSpec, `"22"`, `"24"`, 1), []string{"tool node: 22 → 24"}, true},
		{spec, "", webSpec, []string{"adds the template (node-22, 2 CPUs, 4 GiB memory, apt: postgresql-client)", "needs a build"}, true},
		{spec, webSpec, "", []string{"removes the template's source"}, false},
		{"templates/web/setup.sh", "", "make\nmake test\n", []string{"takes its setup script from setup.sh (2 lines)", "needs a build"}, true},
		{"templates/web/setup.sh", "make\n", "", []string{"its setup script leaves setup.sh"}, false},
		{EnvPricingFile, "currency: USD\nmodels:\n  m:\n    input-per-million: 1\n    output-per-million: 5\n",
			"currency: USD\nmodels:\n  m:\n    input-per-million: 0.5\n    output-per-million: 5\n", []string{"m: $1/$5 → $0.5/$5 per million tokens"}, true},
		{EnvPricingFile, "currency: USD\nmodels:\n  m:\n    input-per-million: 1\n    output-per-million: 5\n",
			"currency: USD\nmodels:\n  m:\n    input-per-million: 2\n    output-per-million: 5\n", []string{"m: $1/$5 → $2/$5"}, false},
		{EnvPricingFile, "currency: USD\nmodels: {}\n", "currency: USD\nmodels:\n  m:\n    input-per-million: 2\n    output-per-million: 5\n", []string{"m: $2 in, $5 out"}, true},
		{EnvPricingFile, "currency: USD\nmodels:\n  m:\n    input-per-million: 2\n    output-per-million: 5\n", "currency: USD\nmodels: {}\n", []string{"m: no price of its own"}, true},
	}
	for _, c := range cases {
		var old, new []byte
		if c.old != "" {
			old = []byte(c.old)
		}
		if c.new != "" {
			new = []byte(c.new)
		}
		items, ds := PlanFile(c.p, old, new)
		if Errors(ds) > 0 {
			t.Errorf("%s: %v", c.p, ds)
			continue
		}
		var lines []string
		for _, it := range items {
			lines = append(lines, it.Text)
		}
		text := strings.Join(lines, "\n")
		for _, w := range c.want {
			if !strings.Contains(text, w) {
				t.Errorf("%s %q → %q: %q, want %q", c.p, c.old, c.new, text, w)
			}
		}
		if Relaxes(items) != c.relaxes {
			t.Errorf("%s %q → %q: relaxes %v", c.p, c.old, c.new, Relaxes(items))
		}
	}
	// Comments and spacing build the same template: nothing to plan.
	if items, _ := PlanFile(spec, []byte(webSpec), []byte("# another comment\n"+webSpec)); len(items) != 0 {
		t.Errorf("a comment: %+v", items)
	}
}
