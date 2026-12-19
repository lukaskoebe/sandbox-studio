package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Offline copies (docs/design/remote-access.md, "Offline on a device"): a paired browser keeps
// what Studio last showed it, for a number of days after its last contact, so that the installed
// web app opens without a connection. The host says how many, and the device learns it from
// /api/auth/status.

// offlineKey stores the number of days as JSON.
const offlineKey = "remote-offline"

// defaultOfflineDays is how long the copies last until the owner chooses.
const defaultOfflineDays = 3

// offlineChoices are the numbers of days the owner can choose; 0 keeps nothing.
var offlineChoices = []int{0, 1, 3, 7}

// loadOffline reads the setting. One that can't be read keeps nothing: the owner may have
// turned the copies off.
func (s *Server) loadOffline(ctx context.Context) error {
	days := defaultOfflineDays
	raw, err := s.Store.Setting(ctx, offlineKey)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return err
	default:
		if err := json.Unmarshal(raw, &days); err != nil || !slices.Contains(offlineChoices, days) {
			s.logger().Warn("remote access: unreadable setting for offline copies; devices keep none", "err", err)
			days = 0
		}
	}
	s.mu.Lock()
	s.offline = &days
	s.mu.Unlock()
	return nil
}

// OfflineDays is how many days after its last contact a device may show its copies; 0 is none.
func (s *Server) OfflineDays() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.offlineLocked()
}

func (s *Server) offlineLocked() int {
	if s.offline == nil {
		return defaultOfflineDays
	}
	return *s.offline
}

// SetOffline says how many days devices keep their copies. Devices that are connected hear it
// now, the others with their next contact.
func (s *Server) SetOffline(ctx context.Context, days int) (Access, error) {
	if !slices.Contains(offlineChoices, days) {
		return Access{}, fmt.Errorf("%w: offline copies last 1, 3 or 7 days, or 0 for none", ErrInvalid)
	}
	raw, err := json.Marshal(days)
	if err != nil {
		return Access{}, err
	}
	s.updateMu.Lock()
	defer s.updateMu.Unlock()
	if err := s.Store.SetSetting(ctx, offlineKey, raw); err != nil {
		return Access{}, err
	}
	s.mu.Lock()
	s.offline = &days
	s.mu.Unlock()
	s.publish()
	return s.View(ctx)
}

// clearSite tells a browser whose pairing is over to drop what it kept of Studio: the offline
// copies, the drafts, the cached pages and their service worker. The page wipes them itself as
// well; this reaches a browser whose page doesn't run.
func clearSite(w http.ResponseWriter) {
	w.Header().Set("Clear-Site-Data", `"cache", "storage"`)
}
