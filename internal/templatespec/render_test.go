package templatespec

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/resources"
)

func TestYAMLRoundTripsToTheSameCanonicalSpec(t *testing.T) {
	res := resources.Resources{CPUs: 3, MemoryMiB: 1536, MaxMemoryMiB: 4096, WorkspaceMiB: 2048, DockerMiB: 1024}
	for name, spec := range map[string]Spec{
		"minimal":          {Resources: resources.Defaults(), Tools: []ToolPin{}, Apt: []string{}},
		"full":             {Resources: res, Tools: []ToolPin{{Name: "go", Version: "1.22"}, {Name: "node", Version: "22"}}, Apt: []string{"git", "123", "true", "null"}, Setup: "set -e\necho hi\n"},
		"awkward setup":    {Resources: res, Tools: []ToolPin{}, Apt: []string{}, Setup: "  leading\ntrailing  \n\n\tTab: # not a comment\r\n"},
		"no final newline": {Resources: res, Tools: []ToolPin{}, Apt: []string{}, Setup: "echo 'x' \"y\""},
		"yaml lookalike":   {Resources: res, Tools: []ToolPin{}, Apt: []string{}, Setup: "- a\n- b: c\n"},
	} {
		t.Run(name, func(t *testing.T) {
			want, err := CanonicalJSON(spec)
			if err != nil {
				t.Fatal(err)
			}
			out, err := YAML(spec)
			if err != nil {
				t.Fatal(err)
			}
			parsed, err := ParseYAML(out)
			if err != nil {
				t.Fatalf("ParseYAML(%q): %v", out, err)
			}
			got, err := CanonicalJSON(parsed)
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("canonical = %s, want %s (%v)\n%s", got, want, err, out)
			}
		})
	}
}

func TestYAMLRejectsInvalidAndOversizeSpecs(t *testing.T) {
	if _, err := YAML(Spec{Resources: resources.Resources{CPUs: 0}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid resources: err = %v", err)
	}
	big := Spec{Resources: resources.Defaults(), Tools: []ToolPin{}, Apt: []string{}, Setup: strings.Repeat("\x01", 60<<10)}
	if _, err := YAML(big); !errors.Is(err, ErrInvalid) {
		t.Fatalf("oversize: err = %v", err)
	}
}

// A spec kept as a file with its setup script beside it makes one build source: the spec as it
// is without a script, else the spec with the script as its setup; never a setup in both.
func TestSource(t *testing.T) {
	spec := []byte("# comment\ntools:\n  node: \"22\"\n")
	got, err := Source(spec, nil)
	if err != nil || !bytes.Equal(got, spec) {
		t.Fatalf("without a script: %q, %v", got, err)
	}
	got, err = Source(spec, []byte("corepack enable\nnpm ci\n"))
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ParseYAML(got)
	if err != nil || parsed.Setup != "corepack enable\nnpm ci\n" || Stack(parsed) != "node-22" {
		t.Fatalf("with a script: %q → %+v, %v", got, parsed, err)
	}
	if _, err := Source(append(spec, "setup: make\n"...), []byte("make\n")); err == nil || !strings.Contains(err.Error(), "both") {
		t.Errorf("a setup in both: %v", err)
	}
	if _, err := Source(spec, []byte("a\x00b")); err == nil {
		t.Error("a NUL in the script")
	}
	if _, err := Source([]byte("nested: true\n"), []byte("make\n")); err == nil {
		t.Error("a spec that doesn't parse")
	}
}
