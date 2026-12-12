// Package cron reads the five fields of a cron line (minute hour day month weekday) and finds
// the times it names. A task's schedule file in the Studio repository is one such line
// (docs/design/studio-repository.md#schedules); the scheduler and the push checker read it
// with this package.
//
// The fields take numbers, ranges (1-5), lists (1,3,5), steps (*/2, 9-17/2, 5/15) and *;
// months and weekdays also take their English names' first three letters (jan, mon). Weekday
// 0 and 7 are Sunday. As in every cron, when both day and weekday are restricted a time
// matches either.
package cron

import (
	"fmt"
	"math/bits"
	"strconv"
	"strings"
	"time"
)

// Expr is a parsed cron line.
type Expr struct {
	minute, hour, dom, month, dow uint64
	// domAny and dowAny say a field was *: a time then needs to match the other only.
	domAny, dowAny bool
	text           string
}

// Error is a problem with a cron line; Field is the 1-based field it is in, 0 for the line.
type Error struct {
	Field int
	Msg   string
}

func (e *Error) Error() string {
	if e.Field == 0 {
		return e.Msg
	}
	return fmt.Sprintf("%s (field %d, %s)", e.Msg, e.Field, fields[e.Field-1].name)
}

type field struct {
	name     string
	min, max int
	names    []string // index + min is the value
}

var fields = []field{
	{name: "minute", min: 0, max: 59},
	{name: "hour", min: 0, max: 23},
	{name: "day", min: 1, max: 31},
	{name: "month", min: 1, max: 12, names: []string{"jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec"}},
	{name: "weekday", min: 0, max: 7, names: []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}},
}

// macros are the @ lines other crons take, with the five fields they stand for.
var macros = map[string]string{
	"@yearly": "0 0 1 1 *", "@annually": "0 0 1 1 *", "@monthly": "0 0 1 * *", "@weekly": "0 0 * * 0",
	"@daily": "0 0 * * *", "@midnight": "0 0 * * *", "@hourly": "0 * * * *",
}

// Parse reads a cron line of five fields.
func Parse(line string) (Expr, error) {
	line = strings.TrimSpace(line)
	if m, ok := macros[strings.ToLower(line)]; ok {
		return Expr{}, &Error{Msg: fmt.Sprintf("%s is not taken here; write its five fields: %s", line, m)}
	}
	parts := strings.Fields(line)
	switch {
	case len(parts) == 0:
		return Expr{}, &Error{Msg: "no schedule: one line of five fields, such as 0 7 * * 1-5 (minute hour day month weekday)"}
	case len(parts) != 5:
		return Expr{}, &Error{Msg: fmt.Sprintf("%d fields; a schedule has 5 (minute hour day month weekday)", len(parts))}
	}
	e := Expr{text: strings.Join(parts, " ")}
	targets := []*uint64{&e.minute, &e.hour, &e.dom, &e.month, &e.dow}
	for i, p := range parts {
		set, err := parseField(fields[i], p)
		if err != nil {
			return Expr{}, &Error{Field: i + 1, Msg: err.Error()}
		}
		*targets[i] = set
	}
	if e.dow&(1<<7) != 0 {
		e.dow = e.dow&^(1<<7) | 1 // 7 is Sunday too
	}
	e.domAny, e.dowAny = parts[2] == "*", parts[4] == "*"
	if !e.domAny && e.dowAny {
		// A day that no month has can't be reached.
		if !e.reachable() {
			return Expr{}, &Error{Field: 3, Msg: "no month has these days"}
		}
	}
	return e, nil
}

// reachable reports whether a day of the expression exists in one of its months.
func (e Expr) reachable() bool {
	days := []int{31, 29, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31}
	for m := 1; m <= 12; m++ {
		if e.month&(1<<m) == 0 {
			continue
		}
		for d := 1; d <= days[m-1]; d++ {
			if e.dom&(1<<d) != 0 {
				return true
			}
		}
	}
	return false
}

func parseField(f field, s string) (uint64, error) {
	var set uint64
	for _, part := range strings.Split(s, ",") {
		if part == "" {
			return 0, fmt.Errorf("an empty item in %q", s)
		}
		rng, stepText, hasStep := strings.Cut(part, "/")
		step := 1
		if hasStep {
			n, err := strconv.Atoi(stepText)
			if err != nil || n < 1 {
				return 0, fmt.Errorf("%q is not a step: a step is a whole number of 1 or more", stepText)
			}
			if n > f.max {
				return 0, fmt.Errorf("%d is too big a step: a step is at most %d", n, f.max)
			}
			step = n
		}
		lo, hi := f.min, f.max
		switch rng {
		case "*":
			if f.name == "weekday" {
				hi = 6
			}
		default:
			a, b, isRange := strings.Cut(rng, "-")
			var err error
			if lo, err = value(f, a); err != nil {
				return 0, err
			}
			hi = lo
			if isRange {
				if hi, err = value(f, b); err != nil {
					return 0, err
				}
				if hi < lo {
					return 0, fmt.Errorf("%s runs backwards; write the smaller first", rng)
				}
			} else if hasStep {
				hi = f.max // 5/15: from 5 to the end, every 15
				if f.name == "weekday" {
					hi = 6
				}
			}
		}
		// lo, hi and step are at most 59 here, so v stays far from overflowing and every
		// shift is below 64.
		for v := lo; v <= hi && v < 64; v += step {
			set |= 1 << v
		}
		if lo > hi {
			return 0, fmt.Errorf("%s names no %s", part, f.name)
		}
	}
	return set, nil
}

// article is the field's name with its article: an hour, a day.
func (f field) article() string {
	if f.name == "hour" {
		return "an hour"
	}
	return "a " + f.name
}

func value(f field, s string) (int, error) {
	for i, n := range f.names {
		if strings.EqualFold(s, n) {
			return f.min + i, nil
		}
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		if len(f.names) > 0 {
			return 0, fmt.Errorf("%q is not %s: a number from %d to %d, or a name such as %s", s, f.article(), f.min, f.max, f.names[1])
		}
		return 0, fmt.Errorf("%q is not %s: a number from %d to %d", s, f.article(), f.min, f.max)
	}
	if n < f.min || n > f.max {
		return 0, fmt.Errorf("%d is not %s: %ss run from %d to %d", n, f.article(), f.name, f.min, f.max)
	}
	return n, nil
}

// String is the line as parsed, its fields separated by one space.
func (e Expr) String() string { return e.text }

// IsZero reports whether e is no expression.
func (e Expr) IsZero() bool { return e.text == "" }

// dayMatches reports whether day t is one of e's: its month, and its day or its weekday.
func (e Expr) dayMatches(t time.Time) bool {
	if e.month&(1<<int(t.Month())) == 0 {
		return false
	}
	dom := e.dom&(1<<t.Day()) != 0
	dow := e.dow&(1<<int(t.Weekday())) != 0
	switch {
	case e.domAny && e.dowAny:
		return true
	case e.domAny:
		return dow
	case e.dowAny:
		return dom
	}
	return dom || dow
}

// searchDays bounds the search for a next time: a leap day on a Monday comes back within 28
// years, and nothing else takes as long.
const searchDays = 366 * 29

// Next is the first time of e after after, in after's location, to the minute; zero when there
// is none. A time the clocks skip on a day they go forward runs when it would have (02:30
// becomes 03:30); a time they pass twice runs the first time.
func (e Expr) Next(after time.Time) time.Time {
	if e.IsZero() {
		return time.Time{}
	}
	loc := after.Location()
	y, m, d := after.Date()
	for i := 0; i < searchDays; i++ {
		day := time.Date(y, m, d+i, 12, 0, 0, 0, loc)
		if !e.dayMatches(day) {
			continue
		}
		for h := 0; h < 24; h++ {
			if e.hour&(1<<h) == 0 {
				continue
			}
			for mi := 0; mi < 60; mi++ {
				if e.minute&(1<<mi) == 0 {
					continue
				}
				at := time.Date(day.Year(), day.Month(), day.Day(), h, mi, 0, 0, loc)
				if at.After(after) {
					return at
				}
			}
		}
	}
	return time.Time{}
}

// RunsPerDay is how many times e runs on a day it runs: its minutes times its hours.
func (e Expr) RunsPerDay() int { return bits.OnesCount64(e.minute) * bits.OnesCount64(e.hour) }

// Minutes, Hours, Days, Months and Weekdays list what each field names, in order.
func (e Expr) Minutes() []int  { return list(e.minute, 0, 59) }
func (e Expr) Hours() []int    { return list(e.hour, 0, 23) }
func (e Expr) Days() []int     { return list(e.dom, 1, 31) }
func (e Expr) Months() []int   { return list(e.month, 1, 12) }
func (e Expr) Weekdays() []int { return list(e.dow, 0, 6) }

// AnyDay, AnyMonth and AnyWeekday report whether the field was *.
func (e Expr) AnyDay() bool     { return e.domAny }
func (e Expr) AnyWeekday() bool { return e.dowAny }
func (e Expr) AnyMonth() bool   { return e.month == fullSet(1, 12) }

func list(set uint64, lo, hi int) []int {
	var out []int
	for v := lo; v <= hi; v++ {
		if set&(1<<v) != 0 {
			out = append(out, v)
		}
	}
	return out
}

func fullSet(lo, hi int) uint64 {
	var s uint64
	for v := lo; v <= hi; v++ {
		s |= 1 << v
	}
	return s
}
