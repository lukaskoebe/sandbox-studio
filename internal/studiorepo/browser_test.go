package studiorepo

import (
	"strings"
	"testing"
)

func TestBrowserRulesFile(t *testing.T) {
	rules := []BrowserRule{{Site: "https://shop.example", Action: "click", Role: "button", Label: "Buy*", Answer: "allow"}, {Site: "*", Label: "*card*", Answer: "sensitive"}}
	b := FormatBrowserRules(rules)
	got, ds := ParseBrowserRules(b)
	if len(ds) != 0 || len(got) != 2 || got[0] != rules[0] || got[1] != rules[1] {
		t.Fatalf("round trip: %+v %v\n%s", got, ds, b)
	}
	if FormatBrowserRules(nil) != nil {
		t.Error("no rules make a file")
	}
	for _, c := range []struct{ yaml, want string }{
		{"rules:\n  - site: https://shop.example/cart\n    answer: allow\n", "site is https://host"},
		{"rules:\n  - site: shop.example\n    answer: ask\n", "answer is allow, deny or sensitive"},
		{"rules:\n  - site: shop.example\n    answer: sensitive\n", "needs its role or label"},
		{"rules:\n  - site: shop.example\n    verdict: allow\n", "is not a key of a rule"},
		{"rules:\n  - site: shop.example\n    answer: allow\n  - site: SHOP.example\n    action: \"*\"\n    answer: allow\n", "rule 2 is rule 1 again"},
	} {
		if _, ds := ParseBrowserRules([]byte(c.yaml)); Errors(ds) != 1 || !strings.Contains(ds[0].Message, c.want) {
			t.Errorf("%q: %v, want %q", c.yaml, ds, c.want)
		}
	}
}
