package policy

import (
	"errors"
	"slices"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Rules for a range of addresses and for ranges of ports.
func TestRangesMatch(t *testing.T) {
	rules := []store.Rule{
		{ID: "net", Host: "198.18.0.0/24", Action: store.ActionAllow, Ports: []int{8080}},
		{ID: "wide", Host: "198.18.0.0/16", Action: store.ActionAllow},
		{ID: "one", Host: "198.18.0.7", Action: store.ActionDeny, Ports: []int{8080}},
		{ID: "ports", Host: "10.0.4.12", Action: store.ActionAllow, Ports: []int{22}, PortRanges: []store.PortRange{{From: 8000, To: 8100}}},
		{ID: "v6", Host: "2001:db8:0:7::/64", Action: store.ActionAllow, Ports: []int{443}},
		{ID: "names", Host: "*.example.com", Action: store.ActionAllow},
	}
	cases := []struct {
		host string
		port int
		want string
	}{
		{"198.18.0.30", 8080, "net"},
		{"198.18.0.30", 8081, "wide"}, // the /24 names its port
		{"198.18.0.7", 8080, "one"},   // an address beats its network
		{"198.18.5.1", 8080, "wide"},  // a longer prefix beats a shorter one only where both cover
		{"198.19.0.1", 8080, ""},
		{"10.0.4.12", 8000, "ports"},
		{"10.0.4.12", 8100, "ports"},
		{"10.0.4.12", 22, "ports"},
		{"10.0.4.12", 8101, ""},
		{"2001:db8:0:7::abcd", 443, "v6"},
		{"2001:db8:0:8::1", 443, ""},
		{"api.example.com", 443, "names"},
	}
	for _, c := range cases {
		r, ok := Match(rules, "sb", "", c.host, c.port)
		if got := map[bool]string{true: r.ID}[ok]; got != c.want {
			t.Errorf("%s:%d: got %q, want %q", c.host, c.port, got, c.want)
		}
	}
	// A name is never in a range, even one whose labels read like its addresses.
	if hostSpecificity("198.18.0.0/24", "198.18.0.1.example.com") >= 0 {
		t.Error("a name matched a range")
	}
}

func TestRangePatterns(t *testing.T) {
	for in, want := range map[string]string{
		"198.18.0.0/24":         "198.18.0.0/24",
		"10.0.0.0/8":            "10.0.0.0/8",
		"198.18.0.7/32":         "198.18.0.7",
		"2001:DB8::/64":         "2001:db8::/64",
		"::ffff:198.18.0.0/120": "198.18.0.0/24",
	} {
		if got, err := ValidPattern(in); err != nil || got != want {
			t.Errorf("%s: got %q %v, want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"198.18.0.7/24", "0.0.0.0/0", "10.0.0.0/7", "2001::/16", "198.18.0.0/33", "fe80::%eth0/64", "example.com/24"} {
		if _, err := ValidPattern(bad); !errors.Is(err, ErrInvalidPattern) {
			t.Errorf("%s accepted: %v", bad, err)
		}
	}

	got, err := ValidPortRanges([]store.PortRange{{From: 9000, To: 9010}, {From: 8000, To: 8100}, {From: 8000, To: 8100}})
	if err != nil || !slices.Equal(got, []store.PortRange{{From: 8000, To: 8100}, {From: 9000, To: 9010}}) {
		t.Errorf("ranges: %v %v", got, err)
	}
	for _, bad := range [][]store.PortRange{{{From: 0, To: 10}}, {{From: 10, To: 9}}, {{From: 1, To: 65536}}} {
		if _, err := ValidPortRanges(bad); !errors.Is(err, ErrInvalidPortRange) {
			t.Errorf("%v accepted", bad)
		}
	}
}
