package tasks

import (
	"errors"
	"fmt"
	"hash/fnv"
	"slices"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/cron"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/teammates"
)

// MaxScheduled bounds a teammate's tasks with a schedule that are not done. Every run calls a
// model on the user's key.
const MaxScheduled = 20

// MaxRuns bounds the runs a schedule may end after.
const MaxRuns = 1000

// ErrCannotRun refuses a run that can't start now, such as Run now while the teammate is busy.
// The error says why.
var ErrCannotRun = errors.New("the run can't start")

// weekdays are a schedule's days in the order the week shows them.
var weekdays = []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}

var weekdayOf = map[string]time.Weekday{
	"mon": time.Monday, "tue": time.Tuesday, "wed": time.Wednesday, "thu": time.Thursday,
	"fri": time.Friday, "sat": time.Saturday, "sun": time.Sunday,
}

// CheckSchedule validates a task's schedule: a day and time once, some weekdays and a time,
// or every 1 to 24 hours within a window of local hours that ends after it starts.
func CheckSchedule(s store.TaskSchedule) error {
	switch s.Repeat {
	case store.RepeatOnce:
		if _, err := time.Parse(time.DateOnly, s.Date); err != nil || len(s.Date) != len(time.DateOnly) {
			return fmt.Errorf("%w: a schedule that runs once needs a day as YYYY-MM-DD", teammates.ErrInvalid)
		}
		if _, _, ok := clock(s.Time); !ok {
			return fmt.Errorf("%w: the time must be HH:MM", teammates.ErrInvalid)
		}
	case store.RepeatDays:
		if len(s.Days) == 0 {
			return fmt.Errorf("%w: choose at least one day", teammates.ErrInvalid)
		}
		for _, d := range s.Days {
			if _, ok := weekdayOf[d]; !ok {
				return fmt.Errorf("%w: %q is not a day: use mon, tue, wed, thu, fri, sat or sun", teammates.ErrInvalid, d)
			}
		}
		if _, _, ok := clock(s.Time); !ok {
			return fmt.Errorf("%w: the time must be HH:MM", teammates.ErrInvalid)
		}
	case store.RepeatHours:
		switch {
		case s.EveryHours < 1 || s.EveryHours > 24:
			return fmt.Errorf("%w: runs are every 1 to 24 hours", teammates.ErrInvalid)
		case s.FromHour < 0 || s.FromHour > 23:
			return fmt.Errorf("%w: the window starts at an hour from 0 to 23", teammates.ErrInvalid)
		case s.ToHour < 1 || s.ToHour > 24:
			return fmt.Errorf("%w: the window ends at an hour from 1 to 24", teammates.ErrInvalid)
		case s.FromHour >= s.ToHour:
			return fmt.Errorf("%w: the window must end after it starts", teammates.ErrInvalid)
		}
	case store.RepeatCron:
		if _, err := cron.Parse(s.Cron); err != nil {
			return fmt.Errorf("%w: %v", teammates.ErrInvalid, err)
		}
	default:
		return fmt.Errorf("%w: a schedule repeats once, on days or every few hours", teammates.ErrInvalid)
	}
	if s.Thread != "" && s.Thread != store.ThreadSame && s.Thread != store.ThreadNew {
		return fmt.Errorf("%w: runs go into the task's one thread (same) or each into a new one (new)", teammates.ErrInvalid)
	}
	if s.JitterMinutes != nil && (*s.JitterMinutes < 0 || *s.JitterMinutes > 60) {
		return fmt.Errorf("%w: a run moves at most 60 minutes from its set time", teammates.ErrInvalid)
	}
	if s.Until != "" {
		if _, err := time.Parse(time.DateOnly, s.Until); err != nil || len(s.Until) != len(time.DateOnly) {
			return fmt.Errorf("%w: the last day must be YYYY-MM-DD", teammates.ErrInvalid)
		}
	}
	if s.Runs < 0 || s.Runs > MaxRuns {
		return fmt.Errorf("%w: a schedule ends after 1 to %d runs, or 0 for no limit", teammates.ErrInvalid, MaxRuns)
	}
	return nil
}

// Ends reports whether a schedule ends by itself: it runs once, or has a last day or a number
// of runs. A schedule a teammate proposes must.
func Ends(s store.TaskSchedule) bool {
	return s.Repeat == store.RepeatOnce || s.Until != "" || s.Runs > 0
}

// normalizeSchedule keeps only the fields s's repeat uses, and its days once each, in the
// week's order.
func normalizeSchedule(s store.TaskSchedule) store.TaskSchedule {
	out := store.TaskSchedule{Repeat: s.Repeat, Paused: s.Paused, Until: strings.TrimSpace(s.Until), Runs: s.Runs, Quiet: s.Quiet, Model: strings.TrimSpace(s.Model),
		JitterMinutes: s.JitterMinutes, Thread: strings.TrimSpace(s.Thread)}
	if out.Thread == store.ThreadSame {
		out.Thread = "" // the default
	}
	switch s.Repeat {
	case store.RepeatOnce:
		out.Date, out.Time = s.Date, s.Time
		out.Until, out.Runs = "", 0 // it ends by itself
	case store.RepeatDays:
		out.Time = s.Time
		for _, d := range weekdays {
			if slices.Contains(s.Days, d) {
				out.Days = append(out.Days, d)
			}
		}
		for _, d := range s.Days {
			if _, ok := weekdayOf[d]; !ok {
				out.Days = append(out.Days, d) // kept for CheckSchedule to name
			}
		}
	case store.RepeatHours:
		out.EveryHours, out.FromHour, out.ToHour = s.EveryHours, s.FromHour, s.ToHour
	case store.RepeatCron:
		out.Cron = strings.Join(strings.Fields(s.Cron), " ")
	}
	return out
}

// Next returns the first run of s, the schedule of task id, after after, in after's location:
// the scheduler passes the host's local time. A run is at the schedule's time plus the task's
// Jitter. A later run comes after after when its set time does: a run's own time, or a set time
// that passed a moment ago, is never next. An earlier run (set days) comes after after itself,
// so the run made a few minutes before its set time doesn't find that set time next again. It
// is zero when there is none: s is paused, runs once at a time that has passed, or its last day
// has passed. A time that doesn't exist on a day the clocks go forward runs when it would have.
// Next doesn't know how many runs s made: NextRun does.
func Next(s store.TaskSchedule, id string, after time.Time) time.Time {
	j := Jitter(s, id)
	from := after
	if j < 0 {
		from = after.Add(-j)
	}
	at := next(s, from)
	if at.IsZero() || s.Until != "" && at.Format(time.DateOnly) > s.Until {
		return time.Time{}
	}
	return at.Add(j)
}

// The most a run is moved from its set time, so that the runs Studio starts at a round hour
// don't all start in the same minute. Every N hours and check-ins move later; a time on set
// days moves earlier, so its result is there by the time the user chose.
const (
	hoursJitter   = 20 * time.Minute
	daysJitter    = 10 * time.Minute
	checkInJitter = 20 * time.Minute
)

// Jitter is how far from its set times the task id with schedule s runs, the same for the task
// every time: 0 to 20 whole minutes later for every few hours, 0 to 10 earlier (negative) for set
// days. A schedule that runs once runs at its time. A cron line that runs more than once a day
// moves later as every few hours does, any other earlier as set days do; a schedule's own
// JitterMinutes replaces the most it moves.
func Jitter(s store.TaskSchedule, id string) time.Duration {
	most := func(usual time.Duration) time.Duration {
		if s.JitterMinutes != nil {
			return time.Duration(*s.JitterMinutes) * time.Minute
		}
		return usual
	}
	switch s.Repeat {
	case store.RepeatHours:
		return spread(id, most(hoursJitter))
	case store.RepeatDays:
		return -spread(id, most(daysJitter))
	case store.RepeatCron:
		e, err := cron.Parse(s.Cron)
		if err != nil {
			return 0
		}
		if e.RunsPerDay() > 1 {
			return spread(id, most(hoursJitter))
		}
		return -spread(id, most(daysJitter))
	}
	return 0
}

// CheckInJitter is how much later than the start of its window the check-ins of teammate id
// start: whole minutes, from 0 to 20, the same every day.
func CheckInJitter(id string) time.Duration { return spread(id, checkInJitter) }

// spread is a stable offset of key, in whole minutes from 0 to most.
func spread(key string, most time.Duration) time.Duration {
	if key == "" {
		return 0
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(key))
	return time.Duration(h.Sum32()%uint32(most/time.Minute+1)) * time.Minute
}

func next(s store.TaskSchedule, after time.Time) time.Time {
	if s.Paused {
		return time.Time{}
	}
	loc := after.Location()
	y, m, d := after.Date()
	switch s.Repeat {
	case store.RepeatOnce:
		day, err := time.ParseInLocation(time.DateOnly, s.Date, loc)
		hh, mm, ok := clock(s.Time)
		if err != nil || !ok {
			return time.Time{}
		}
		if at := time.Date(day.Year(), day.Month(), day.Day(), hh, mm, 0, 0, loc); at.After(after) {
			return at
		}
	case store.RepeatDays:
		hh, mm, ok := clock(s.Time)
		if !ok {
			return time.Time{}
		}
		for i := range 8 {
			at := time.Date(y, m, d+i, hh, mm, 0, 0, loc)
			if slices.ContainsFunc(s.Days, func(day string) bool { return weekdayOf[day] == at.Weekday() }) && at.After(after) {
				return at
			}
		}
	case store.RepeatCron:
		e, err := cron.Parse(s.Cron)
		if err != nil {
			return time.Time{}
		}
		return e.Next(after)
	case store.RepeatHours:
		if s.EveryHours < 1 {
			return time.Time{}
		}
		for i := range 2 {
			for h := s.FromHour; h < s.ToHour; h += s.EveryHours {
				if at := time.Date(y, m, d+i, h, 0, 0, 0, loc); at.After(after) {
					return at
				}
			}
		}
	}
	return time.Time{}
}

// NextRun is Next as task id keeps it, for a schedule that started runs runs: nil for none, and
// nil once it made the runs it ends after.
func NextRun(s *store.TaskSchedule, id string, runs int, after time.Time) *time.Time {
	if s == nil || s.Runs > 0 && runs >= s.Runs {
		return nil
	}
	at := Next(*s, id, after)
	if at.IsZero() {
		return nil
	}
	return &at
}

// clock reads a time of day, HH:MM.
func clock(s string) (hour, minute int, ok bool) {
	t, err := time.Parse("15:04", s)
	if err != nil || len(s) != 5 {
		return 0, 0, false
	}
	return t.Hour(), t.Minute(), true
}
