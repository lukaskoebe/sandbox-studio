package runtime

import (
	"errors"
	"testing"

	msb "github.com/superradcompany/microsandbox/sdk/go"
)

// What msb 0.8.7 plans for a larger root disk, as `msb modify --root-disk 8G --dry-run` said
// on 2026-12-22.
func TestRootDiskPolicy(t *testing.T) {
	plan := func(d msb.ModificationDisposition) *msb.SandboxModificationPlan {
		return &msb.SandboxModificationPlan{Changes: []msb.PlannedChange{{Field: "root_disk_size", Disposition: d}}}
	}
	for name, tc := range map[string]struct {
		plan *msb.SandboxModificationPlan
		want msb.ModificationPolicy
		err  error
	}{
		"running":         {plan(msb.ModificationDispositionLive), msb.ModificationPolicyNoRestart, nil},
		"stopped":         {plan(msb.ModificationDispositionNextStart), msb.ModificationPolicyNextStart, nil},
		"suspended":       {plan(msb.ModificationDispositionUnsupported), "", ErrRootDiskNeedsResume},
		"the size it has": {&msb.SandboxModificationPlan{}, "", nil},
	} {
		got, err := rootDiskPolicy(tc.plan)
		if got != tc.want || !errors.Is(err, tc.err) {
			t.Errorf("%s: %q, %v; want %q, %v", name, got, err, tc.want, tc.err)
		}
	}
}
