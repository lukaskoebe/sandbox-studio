//go:build e2e

package remote

import (
	"context"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Age moves a device's pairing, last visit and last sign-in back by d, in memory only, so that
// an e2e test sees its pairing expire without waiting 14 days.
func (ds *Devices) Age(ctx context.Context, id string, d time.Duration) error {
	ds.mu.Lock()
	defer ds.mu.Unlock()
	if err := ds.loadLocked(ctx); err != nil {
		return err
	}
	dev, ok := ds.devices[id]
	if !ok {
		return store.ErrNotFound
	}
	dev.PairedAt = dev.PairedAt.Add(-d)
	dev.LastSeen = dev.LastSeen.Add(-d)
	dev.SignedInAt = dev.SignedInAt.Add(-d)
	dev.stepUpUntil, dev.passkeyUntil = time.Time{}, time.Time{}
	return nil
}
