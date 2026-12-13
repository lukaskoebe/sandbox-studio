//go:build !linux && !darwin && !windows

package doctor

import "errors"

func hostVirtualization(*Probes) {}

func hostMemory() (uint64, error) {
	return 0, errors.New("unknown on this platform")
}
