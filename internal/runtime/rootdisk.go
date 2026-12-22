package runtime

import (
	"context"
	"errors"
	"fmt"

	msb "github.com/superradcompany/microsandbox/sdk/go"
)

// DefaultRootMiB is the size msb gives a VM's root disk when Studio names none.
const DefaultRootMiB = 4096

// ErrRootDiskNeedsResume means a suspended VM can't take a larger root disk: msb changes the
// disk of a running VM, or of a stopped one at its next start.
var ErrRootDiskNeedsResume = errors.New("a suspended sandbox can't take a larger root disk; resume it first")

// GrowRootDisk enlarges a VM's root disk to sizeMiB, in place: a running VM has the room at
// once, a stopped one at its next start, and neither loses anything. A disk that has the size
// already stays as it is, and msb refuses to shrink one.
func (r *Runtime) GrowRootDisk(ctx context.Context, name string, sizeMiB uint32) error {
	h, err := lookup(ctx, name)
	if err != nil {
		return err
	}
	defer func() { _ = release(ctx, h) }()
	plan, err := h.Modify(ctx, msb.ModifyOptions{RootDiskSizeMiB: sizeMiB, DryRun: true})
	if err != nil {
		return fmt.Errorf("plan the root disk's size: %w", err)
	}
	policy, err := rootDiskPolicy(plan)
	if err != nil || policy == "" {
		return err
	}
	if _, err := h.Modify(ctx, msb.ModifyOptions{RootDiskSizeMiB: sizeMiB, Policy: policy}); err != nil {
		return fmt.Errorf("enlarge the root disk: %w", err)
	}
	return nil
}

// rootDiskPolicy reads the dry run of a larger root disk: how to apply it without a restart,
// or "" when there is nothing to change.
func rootDiskPolicy(plan *msb.SandboxModificationPlan) (msb.ModificationPolicy, error) {
	if len(plan.Conflicts) > 0 {
		return "", fmt.Errorf("enlarge the root disk: %s", plan.Conflicts[0].Message)
	}
	var policy msb.ModificationPolicy
	for _, change := range plan.Changes {
		switch change.Disposition {
		case msb.ModificationDispositionUnsupported:
			return "", ErrRootDiskNeedsResume
		case msb.ModificationDispositionLive:
			policy = msb.ModificationPolicyNoRestart
		default:
			return msb.ModificationPolicyNextStart, nil
		}
	}
	return policy, nil
}
