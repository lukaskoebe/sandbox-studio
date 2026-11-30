package runtime

import (
	"encoding/json"
	"testing"
)

func TestImageReference(t *testing.T) {
	for raw, want := range map[string]string{
		`"ghcr.io/x/base:v1"`: "ghcr.io/x/base:v1",
		`{"Oci":{"reference":"ghcr.io/x/base:v1","upper_size_mib":null}}`: "ghcr.io/x/base:v1",
	} {
		got, err := imageReference(json.RawMessage(raw))
		if err != nil || got != want {
			t.Errorf("imageReference(%s) = %q, %v; want %q", raw, got, err, want)
		}
	}
	for _, raw := range []string{`{"Bind":{"path":"/x"}}`, `null`, `{"Oci":"x"}`} {
		if got, err := imageReference(json.RawMessage(raw)); err == nil {
			t.Errorf("imageReference(%s) = %q, want an error", raw, got)
		}
	}
}

func TestCheckpointGroups(t *testing.T) {
	if got := vmCheckpointGroup("abc", "ss-abc-g2", 0); got != "sbx-abc.ss-abc-g2" {
		t.Errorf("first group = %q", got)
	}
	if got := vmCheckpointGroup("abc", "ss-abc-g2", 2); got != "sbx-abc.ss-abc-g2.3" {
		t.Errorf("third group = %q", got)
	}
	for group, want := range map[string]string{
		"sbx-abc":             "abc", // msb 0.7's one group per sandbox
		"sbx-abc.ss-abc-g2":   "abc",
		"sbx-abc.ss-abc-g2.3": "abc",
	} {
		if id, ok := checkpointSandbox(group); !ok || id != want {
			t.Errorf("checkpointSandbox(%q) = %q, %v", group, id, ok)
		}
	}
	for _, group := range []string{"sbx-", "msb-0a1b2c3d", "other"} {
		if id, ok := checkpointSandbox(group); ok {
			t.Errorf("checkpointSandbox(%q) = %q, want none", group, id)
		}
	}
}
