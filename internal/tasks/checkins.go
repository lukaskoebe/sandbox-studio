package tasks

import (
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// CheckInDue reports whether a check-in of teammate id is due at now, for a schedule h whose
// last check-in was at last: the local time, less the teammate's CheckInJitter, is inside the
// window, and the interval has passed since last.
func CheckInDue(h *store.Heartbeat, id string, last, now time.Time) bool {
	if h == nil {
		return false
	}
	if hour := now.Add(-CheckInJitter(id)).In(time.Local).Hour(); hour < h.FromHour || hour >= h.ToHour {
		return false
	}
	return now.Sub(last) >= time.Duration(h.EveryHours)*time.Hour
}

// NextCheckIn is when a check-in of teammate id with schedule h, whose last check-in was at
// last, is next due after now: once the interval has passed, at the first moment inside the
// window, which starts CheckInJitter past its hour. The scheduler looks every minute, so the
// check-in starts within one of it.
func NextCheckIn(h store.Heartbeat, id string, last, now time.Time) time.Time {
	at := last.Add(time.Duration(h.EveryHours) * time.Hour)
	if at.Before(now) {
		at = now
	}
	jitter := CheckInJitter(id)
	set := at.Add(-jitter).In(time.Local)
	day := func(add int) time.Time {
		return time.Date(set.Year(), set.Month(), set.Day()+add, h.FromHour, 0, 0, 0, time.Local).Add(jitter)
	}
	switch {
	case set.Hour() < h.FromHour:
		return day(0)
	case set.Hour() >= h.ToHour:
		return day(1)
	}
	return at.In(time.Local)
}
