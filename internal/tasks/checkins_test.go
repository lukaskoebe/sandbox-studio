package tasks

import (
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

func TestCheckInDueFollowsTheWindowAndTheInterval(t *testing.T) {
	h := &store.Heartbeat{EveryHours: 4, FromHour: 9, ToHour: 18}
	at := func(hour, minute int) time.Time { return time.Date(2026, 10, 13, hour, minute, 0, 0, time.Local) }
	never := time.Unix(0, 0)
	for _, tc := range []struct {
		name string
		h    *store.Heartbeat
		last time.Time
		now  time.Time
		want bool
	}{
		{"off", nil, never, at(10, 0), false},
		{"the window opens", h, never, at(9, 0), true},
		{"before the window", h, never, at(8, 59), false},
		{"the window closes before 18", h, never, at(18, 0), false},
		{"inside the window, never checked in", h, never, at(17, 59), true},
		{"three hours and 59 minutes later", h, at(9, 0), at(12, 59), false},
		{"four hours later", h, at(9, 0), at(13, 0), true},
	} {
		if got := CheckInDue(tc.h, "", tc.last, tc.now); got != tc.want {
			t.Errorf("%s: CheckInDue = %v", tc.name, got)
		}
	}
}

func TestNextCheckIn(t *testing.T) {
	h := store.Heartbeat{EveryHours: 4, FromHour: 9, ToHour: 18}
	at := func(d, hour, minute int) time.Time { return time.Date(2026, 10, d, hour, minute, 0, 0, time.Local) }
	for _, c := range []struct {
		name      string
		last, now time.Time
		want      time.Time
	}{
		{"four hours after the last", at(13, 10, 0), at(13, 11, 0), at(13, 14, 0)},
		{"never checked in, inside the window", time.Time{}, at(13, 11, 30), at(13, 11, 30)},
		{"before the window", time.Time{}, at(13, 7, 0), at(13, 9, 0)},
		{"past the window", at(13, 16, 0), at(13, 17, 0), at(14, 9, 0)},
	} {
		if got := NextCheckIn(h, "", c.last, c.now); !got.Equal(c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// A teammate's check-ins start the same few minutes past the window's hour every day, and
// NextCheckIn says when CheckInDue will be true.
func TestCheckInJitter(t *testing.T) {
	h := store.Heartbeat{EveryHours: 2, FromHour: 9, ToHour: 18}
	id := jitteredID(t, func(id string) time.Duration { return CheckInJitter(id) })
	j := CheckInJitter(id)
	if j != CheckInJitter(id) || j <= 0 || j > checkInJitter || j%time.Minute != 0 {
		t.Fatalf("jitter %v", j)
	}
	morning := time.Date(2026, 10, 13, 8, 0, 0, 0, time.Local)
	next := NextCheckIn(h, id, time.Time{}, morning)
	if want := time.Date(2026, 10, 13, 9, 0, 0, 0, time.Local).Add(j); !next.Equal(want) {
		t.Fatalf("next %v, want %v", next, want)
	}
	if CheckInDue(&h, id, time.Time{}, next.Add(-time.Minute)) || !CheckInDue(&h, id, time.Time{}, next) {
		t.Fatal("due before its jittered time, or not at it")
	}
	// The window ends as late as it starts.
	if !CheckInDue(&h, id, time.Time{}, time.Date(2026, 10, 13, 18, 0, 0, 0, time.Local).Add(j-time.Minute)) {
		t.Fatal("not due in the window's last minute")
	}
}

// jitteredID returns a task or teammate ID that jitter moves by at least a minute.
func jitteredID(t *testing.T, jitter func(string) time.Duration) string {
	t.Helper()
	for _, id := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
		if jitter(id) != 0 {
			return id
		}
	}
	t.Fatal("no ID is jittered")
	return ""
}
