package cron

import (
	"fmt"
	"strings"
)

var (
	weekdayNames = []string{"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"}
	monthNames   = []string{"January", "February", "March", "April", "May", "June", "July", "August", "September", "October", "November", "December"}
)

// Describe says when e runs in a sentence for the user, such as "at 07:00 on Monday to
// Friday" or "every 2 hours from 09:00 to 17:00". A line no sentence fits reads as itself.
func (e Expr) Describe() string {
	if e.IsZero() {
		return ""
	}
	when := e.describeTimes()
	if when == "" {
		return "at the times of " + e.text
	}
	if days := e.describeDays(); days != "" {
		when += " " + days
	}
	return when
}

// describeTimes is the times of a day: "at 07:00", "at 07:00 and 19:30", "every 2 hours from
// 09:00 to 17:00", "every 15 minutes".
func (e Expr) describeTimes() string {
	mins, hours := e.Minutes(), e.Hours()
	if len(mins) == 1 {
		if step, ok := steps(hours); ok && len(hours) > 2 {
			span := ""
			if hours[0] != 0 || hours[len(hours)-1]+step < 24 {
				span = fmt.Sprintf(" from %02d:%02d to %02d:%02d", hours[0], mins[0], hours[len(hours)-1], mins[0])
			}
			if step == 1 {
				return "every hour" + atMinute(mins[0], span) + span
			}
			return fmt.Sprintf("every %d hours", step) + atMinute(mins[0], span) + span
		}
		if len(hours) <= 4 {
			var at []string
			for _, h := range hours {
				at = append(at, fmt.Sprintf("%02d:%02d", h, mins[0]))
			}
			return "at " + join(at)
		}
	}
	if step, ok := steps(mins); ok && len(mins) > 2 && mins[0] < step && mins[len(mins)-1]+step >= 60 {
		every := fmt.Sprintf("every %d minutes", step)
		if step == 1 {
			every = "every minute"
		}
		if len(hours) == 24 {
			return every
		}
		if hs, ok := steps(hours); ok && hs == 1 {
			return fmt.Sprintf("%s from %02d:00 to %02d:59", every, hours[0], hours[len(hours)-1])
		}
	}
	return ""
}

// atMinute says the minute of an hourly run when the span doesn't: "every hour at :15".
func atMinute(m int, span string) string {
	if m == 0 || span != "" {
		return ""
	}
	return fmt.Sprintf(" at :%02d", m)
}

// describeDays is the days: "on Monday to Friday", "on the 1st and 15th", "in January".
func (e Expr) describeDays() string {
	var parts []string
	wd := e.Weekdays()
	switch {
	case !e.domAny && !e.dowAny:
		parts = append(parts, "on the "+ordinals(e.Days())+" and on "+weekdays(wd))
	case !e.domAny:
		parts = append(parts, "on the "+ordinals(e.Days()))
	case !e.dowAny && len(wd) < 7:
		parts = append(parts, "on "+weekdays(wd))
	}
	if !e.AnyMonth() {
		var ms []string
		for _, m := range e.Months() {
			ms = append(ms, monthNames[m-1])
		}
		parts = append(parts, "in "+join(ms))
	}
	return strings.Join(parts, " ")
}

func weekdays(wd []int) string {
	if step, ok := steps(wd); ok && step == 1 && len(wd) > 2 {
		return weekdayNames[wd[0]] + " to " + weekdayNames[wd[len(wd)-1]]
	}
	var names []string
	for _, d := range wd {
		names = append(names, weekdayNames[d])
	}
	return join(names)
}

func ordinals(days []int) string {
	var out []string
	for _, d := range days {
		suffix := "th"
		switch {
		case d%10 == 1 && d != 11:
			suffix = "st"
		case d%10 == 2 && d != 12:
			suffix = "nd"
		case d%10 == 3 && d != 13:
			suffix = "rd"
		}
		out = append(out, fmt.Sprintf("%d%s", d, suffix))
	}
	return join(out)
}

// steps reports whether vs are evenly spaced, and by how much; one value is a step of 1.
func steps(vs []int) (int, bool) {
	if len(vs) < 2 {
		return 1, len(vs) == 1
	}
	step := vs[1] - vs[0]
	for i := 2; i < len(vs); i++ {
		if vs[i]-vs[i-1] != step {
			return 0, false
		}
	}
	return step, true
}

func join(items []string) string {
	switch len(items) {
	case 0:
		return ""
	case 1:
		return items[0]
	}
	return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
}
