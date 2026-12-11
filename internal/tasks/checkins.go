package tasks

import (
	"fmt"
	"slices"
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

// Pickup says what starts work on a teammate's tasks by itself, as task_create and tasks_list
// answer it: the teammate's check-ins, off or their schedule and the next one. A task with a
// schedule runs at its own times, which the task shows.
type Pickup struct {
	CheckIns string `json:"checkIns" doc:"off, or as every 2 h, 09–18"`
	Next     string `json:"next,omitempty" doc:"The next check-in, in Studio's local time"`
	Note     string `json:"note,omitempty"`
}

// NoPickup is Pickup's note for a teammate whose check-ins are off and that has a task without a
// schedule.
const NoPickup = "Check-ins are off for you: nothing starts work on a task without a schedule by itself. " +
	"Do it now, set a reminder, propose a schedule, or tell the user."

// PickupOf is what starts work on the tasks of teammate tm at now. unscheduled says whether the
// tasks in question include one, not done, without a schedule, which only a check-in starts.
func PickupOf(tm store.Teammate, unscheduled bool, now time.Time) Pickup {
	if tm.Heartbeat == nil {
		p := Pickup{CheckIns: "off"}
		if unscheduled {
			p.Note = NoPickup
		}
		return p
	}
	h := *tm.Heartbeat
	next := NextCheckIn(h, tm.ID, tm.HeartbeatAt, now)
	return Pickup{
		CheckIns: fmt.Sprintf("every %d h, %02d–%02d", h.EveryHours, h.FromHour, h.ToHour),
		Next:     next.In(time.Local).Format("Mon 2 Jan 2006 15:04"),
	}
}

// Unscheduled reports whether list has a task, not done, without a schedule.
func Unscheduled(list []store.Task) bool {
	return slices.ContainsFunc(list, func(t store.Task) bool { return t.Status != store.TaskDone && t.Schedule == nil })
}
