package runtime

import (
	"context"
	"encoding/json"
	"fmt"
)

// RefusesLocalNames reports whether the VM name answers every lookup of a name under .local
// itself, with "no such host", so that the sandbox's resolver never hears of it. microsandbox
// 0.8 does that for a VM whose rebind protection is on, which is its default and what Create
// asked for until it turned it off. A VM keeps what it was created with, as do its forks and
// the checkpoints restored from it: only a new VM of Create's (a rebase or a disk resize)
// looks such names up.
func (r *Runtime) RefusesLocalNames(ctx context.Context, name string) (bool, error) {
	h, err := lookup(ctx, name)
	if err != nil {
		return false, err
	}
	defer func() { _ = release(ctx, h) }()
	spec, err := specJSON(ctx, h)
	if err != nil {
		return false, err
	}
	return refusesLocalNames(spec)
}

// refusesLocalNames reads the answer from msb's stored configuration of a VM. A configuration
// that doesn't say has msb's default, which is on.
func refusesLocalNames(spec []byte) (bool, error) {
	var config struct {
		Network struct {
			DNS *struct {
				RebindProtection *bool `json:"rebind_protection"`
			} `json:"dns"`
		} `json:"network"`
	}
	if err := json.Unmarshal(spec, &config); err != nil {
		return false, fmt.Errorf("read sandbox configuration: %w", err)
	}
	dns := config.Network.DNS
	return dns == nil || dns.RebindProtection == nil || *dns.RebindProtection, nil
}
