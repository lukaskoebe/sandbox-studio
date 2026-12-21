package fallback

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

// The words agents and providers end a limit's message with: "resets 11:10am (UTC)", "resets Dec
// 25 at 3pm (Europe/Berlin)", "try again at 3:05 PM", "try again in 4 hours 12 minutes".
var (
	resetsAt = regexp.MustCompile(`(?i)\b(?:resets?|try again)(?:\s+(?:at|on))?\s+(?:([a-z]{3,9})\.?\s+(\d{1,2})(?:st|nd|rd|th)?(?:,?\s+(\d{4}))?,?\s+(?:at\s+)?)?(\d{1,2})(?::(\d{2}))?\s*([ap]m)?\b(?:\s*\(([^)]+)\))?`)
	resetsIn = regexp.MustCompile(`(?i)\b(?:resets?|try again)\s+(?:in|after)\s+((?:\d+(?:\.\d+)?\s*(?:days?|hours?|hrs?|minutes?|mins?|seconds?|secs?|ms|d|h|m|s)\b?[\s,]*(?:and\s+)?)+)`)
	resetsN  = regexp.MustCompile(`(?i)(\d+(?:\.\d+)?)\s*(ms|[dhms])`)
)

// resetIn reads from an agent's error how long its provider's limit still holds; false when it
// doesn't say. A time without a zone is UTC, the computers' own.
func resetIn(text string, now time.Time) (time.Duration, bool) {
	if m := resetsIn.FindStringSubmatch(text); m != nil {
		units := map[string]time.Duration{"ms": time.Millisecond, "d": 24 * time.Hour, "h": time.Hour, "m": time.Minute, "s": time.Second}
		var d time.Duration
		for _, p := range resetsN.FindAllStringSubmatch(m[1], -1) {
			n, err := strconv.ParseFloat(p[1], 64)
			if err != nil || n > 1e6 {
				return 0, false
			}
			d += time.Duration(n * float64(units[strings.ToLower(p[2])]))
		}
		return d, true
	}
	m := resetsAt.FindStringSubmatch(text)
	if m == nil || m[5] == "" && m[6] == "" {
		return 0, false
	}
	zone := time.UTC
	if m[7] != "" {
		if z, err := time.LoadLocation(strings.TrimSpace(m[7])); err == nil {
			zone = z
		}
	}
	hour, _ := strconv.Atoi(m[4])
	minute, _ := strconv.Atoi(m[5])
	if m[6] != "" {
		if hour < 1 || hour > 12 {
			return 0, false
		}
		hour %= 12
		if strings.EqualFold(m[6], "pm") {
			hour += 12
		}
	}
	if hour > 23 || minute > 59 {
		return 0, false
	}
	now = now.In(zone)
	year, month, day := now.Date()
	if m[1] != "" {
		at, err := time.Parse("Jan", strings.ToUpper(m[1][:1])+strings.ToLower(m[1][1:3]))
		if err != nil {
			return 0, false
		}
		month = at.Month()
		day, _ = strconv.Atoi(m[2])
		if m[3] != "" {
			year, _ = strconv.Atoi(m[3])
		}
	}
	at := time.Date(year, month, day, hour, minute, 0, 0, zone)
	// Just past is now, as the message took a moment; long past is the next one.
	if now.Sub(at) > time.Hour {
		if m[1] == "" {
			at = time.Date(year, month, day+1, hour, minute, 0, 0, zone)
		} else if m[3] == "" {
			at = time.Date(year+1, month, day, hour, minute, 0, 0, zone)
		}
	}
	return max(at.Sub(now), 0), true
}
