package mcp

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

func TestPySpec(t *testing.T) {
	cases := []struct {
		spec    string
		allowed []string
		refused []string
	}{
		{"", []string{"3.8.20", "3.15.2"}, nil},
		{">=3.10", []string{"3.10.0", "3.13.5", "3.15.2"}, []string{"3.9.25"}},
		{"<3.15,>=3.14", []string{"3.14.0", "3.14.10"}, []string{"3.13.18", "3.15.2"}},
		{">=3.10, <3.14", []string{"3.10.22", "3.13.18"}, []string{"3.14.0", "3.9.25"}},
		{"~=3.11", []string{"3.11.0", "3.15.2"}, []string{"3.10.22"}},
		{"~=3.11.2", []string{"3.11.2", "3.11.18"}, []string{"3.11.1", "3.12.0"}},
		{"==3.12.*", []string{"3.12.0", "3.12.16"}, []string{"3.13.0", "3.11.18"}},
		{"!=3.12.*,>=3.11", []string{"3.11.0", "3.13.5"}, []string{"3.12.16", "3.10.0"}},
		{"==3.13.5", []string{"3.13.5", "3.13.5.0"}, []string{"3.13.4"}},
		{">3.12", []string{"3.12.1", "3.13.0"}, []string{"3.12.0"}},
		{"<=3.12", []string{"3.12.0", "3.11.18"}, []string{"3.12.1"}},
		{">=3.14.0rc1", []string{"3.14.0", "3.14.10"}, []string{"3.13.18"}},
		{"===3.13.5", []string{"3.13.5"}, []string{"3.13.6"}},
		{">=3.8,!=3.9.0,!=3.9.1", []string{"3.9.2", "3.8.0"}, []string{"3.9.0", "3.9.1"}},
		// Legacy forms older releases have.
		{">=3.6.*", []string{"3.6.0", "3.13.5"}, []string{"3.5.10"}},
		{">=3.*", []string{"3.0.0", "3.15.2"}, []string{"2.7.18"}},
		{"<3.13.*,>=3.10", []string{"3.12.16", "3.10.0"}, []string{"3.13.0", "3.9.25"}},
		{"==3.*", []string{"3.8.20", "3.15.2"}, []string{"2.7.18"}},
	}
	for _, c := range cases {
		spec, err := parsePySpec(c.spec)
		if err != nil {
			t.Fatalf("%q: %v", c.spec, err)
		}
		for _, v := range c.allowed {
			pv, ok := parsePyVersion(v)
			if !ok || !spec.allows(pv, v) {
				t.Errorf("%q refuses %s", c.spec, v)
			}
		}
		for _, v := range c.refused {
			pv, _ := parsePyVersion(v)
			if spec.allows(pv, v) {
				t.Errorf("%q allows %s", c.spec, v)
			}
		}
	}
	for _, bad := range []string{"3.10", ">=three", ">3.6.*", "~=3.6.*", "~=3", "=>3.10", ">=0!3.9", "==3.13.5+local"} {
		if _, err := parsePySpec(bad); err == nil {
			t.Errorf("%q parsed", bad)
		}
	}
}

func TestPyVersionOrder(t *testing.T) {
	order := []string{"3.14.0.dev1", "3.14.0a1", "3.14.0a2", "3.14.0b1", "3.14.0rc1", "3.14.0", "3.14.0.post1", "3.14.1"}
	for i := 1; i < len(order); i++ {
		a, _ := parsePyVersion(order[i-1])
		b, ok := parsePyVersion(order[i])
		if !ok || a.compare(b) >= 0 || b.compare(a) <= 0 {
			t.Errorf("%s isn't before %s", order[i-1], order[i])
		}
	}
	if a, _ := parsePyVersion("3.14"); a.compare(pyVersion{release: []int{3, 14, 0}, preKind: -1, pre: -1, post: -1, dev: -1}) != 0 {
		t.Error("3.14 isn't 3.14.0")
	}
}

// The image's Python serves what it can; else the newest uv installs that fits; else the
// release fails, naming what it needs.
func TestPythonFor(t *testing.T) {
	for spec, want := range map[string]string{
		"":             "",
		">=3.10":       "",
		"<3.15,>=3.14": "3.14.10",
		">=3.14":       "3.15.2",
		"<3.12":        "3.11.18",
		"==3.12.*":     "3.12.16",
	} {
		got, err := PythonFor("pkg", "1.0", spec)
		if err != nil || got != want {
			t.Errorf("%q: %q, %v; want %q", spec, got, err, want)
		}
		if got != "" && !slices.Contains(agentproto.UVPythons, got) {
			t.Errorf("%q: %s isn't one uv installs", spec, got)
		}
	}
	_, err := PythonFor("home-hub", "9.4.0", ">=3.99,<4")
	if err == nil || !strings.HasPrefix(err.Error(), "home-hub 9.4.0 needs Python >=3.99,<4,") {
		t.Errorf("unmet: %v", err)
	}
	for _, unreadable := range []string{"python3", ">=0!3.9", ">3.6.*"} {
		if _, err := PythonFor("pkg", "1.0", unreadable); !errors.Is(err, errPySpec) || !strings.Contains(err.Error(), "can't read") {
			t.Errorf("unreadable %q: %v", unreadable, err)
		}
	}
	if got, err := PythonFor("pkg", "1.0", ">=3.6.*"); err != nil || got != "" {
		t.Errorf("legacy >=3.6.*: %q, %v", got, err)
	}
	spec, _ := parsePySpec("<3.15,>=3.14")
	if spec.String() != ">=3.14,<3.15" {
		t.Errorf("String %q", spec.String())
	}
}
