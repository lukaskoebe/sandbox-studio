package teammates

import (
	"fmt"
	"strings"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// CheckHeartbeat validates a check-in schedule: every 1 to 24 hours, within a window of local
// hours that ends after it starts.
func CheckHeartbeat(h store.Heartbeat) error {
	switch {
	case h.EveryHours < 1 || h.EveryHours > 24:
		return fmt.Errorf("%w: check-ins are every 1 to 24 hours", ErrInvalid)
	case h.FromHour < 0 || h.FromHour > 23:
		return fmt.Errorf("%w: the window starts at an hour from 0 to 23", ErrInvalid)
	case h.ToHour < 1 || h.ToHour > 24:
		return fmt.Errorf("%w: the window ends at an hour from 1 to 24", ErrInvalid)
	case h.FromHour >= h.ToHour:
		return fmt.Errorf("%w: the window must end after it starts", ErrInvalid)
	case h.Thread != "" && h.Thread != store.ThreadSame && h.Thread != store.ThreadNew:
		return fmt.Errorf("%w: thread is same or new", ErrInvalid)
	}
	return nil
}

// CheckRunModel validates the model of a check-in or a scheduled task's runs: empty for the
// teammate's default, else one tm offers in chats.
func CheckRunModel(tm store.Teammate, model string) error {
	if model == "" || tm.Offers(model) {
		return nil
	}
	offered := append([]string{tm.Model + " (its default)"}, tm.Models...)
	if tm.Model == "" {
		offered[0] = "its default"
	}
	return fmt.Errorf("%w: %s doesn't offer the model %q; it offers %s", ErrInvalid, tm.Name, model, strings.Join(offered, ", "))
}

// RunModel is the model a check-in or a scheduled run of tm starts on, for its schedule's
// model: that one while tm still offers it, else "" for its default.
func RunModel(tm store.Teammate, model string) string {
	if model == "" || model == tm.Model || !tm.Offers(model) {
		return ""
	}
	return model
}
