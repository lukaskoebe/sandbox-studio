package cron

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestParseErrors(t *testing.T) {
	for line, want := range map[string]string{
		"":                              "no schedule",
		"0 7 * *":                       "4 fields; a schedule has 5",
		"0 7 * * * *":                   "6 fields; a schedule has 5",
		"60 7 * * *":                    "60 is not a minute",
		"0 24 * * *":                    "24 is not an hour",
		"0 7 0 * *":                     "0 is not a day",
		"0 7 * 13 *":                    "13 is not a month",
		"0 7 * * 8":                     "8 is not a weekday",
		"0 7 * * mo":                    `"mo" is not a weekday`,
		"0 17-9 * * *":                  "runs backwards",
		"*/0 * * * *":                   "is not a step",
		"0 7 31 feb *":                  "no month has these days",
		"@daily":                        "write its five fields: 0 0 * * *",
		"0,,5 * * * *":                  "an empty item",
		"0 9-17/x * * *":                `"x" is not a step`,
		"0 7 30,31 2 mon":               "", // a weekday reaches it
		"1/9223372036854775807 * * * *": "a step is at most 59",
		"*/60 * * * *":                  "a step is at most 59",
		"0 0 1/32 * *":                  "a step is at most 31",
		"0 9 * * 7/2":                   "names no weekday",
		"0 9 * * */7":                   "", // Sunday
	} {
		_, err := Parse(line)
		if want == "" {
			if err != nil {
				t.Errorf("Parse(%q): %v", line, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Parse(%q) = %v; want %q", line, err, want)
		}
	}
	_, err := Parse("0 7 * * 9")
	var ce *Error
	if !errors.As(err, &ce) || ce.Field != 5 {
		t.Errorf("field of %v", err)
	}
}

func TestNext(t *testing.T) {
	loc := time.FixedZone("here", 3600)
	at := func(s string) time.Time {
		t.Helper()
		v, err := time.ParseInLocation("2006-01-02 15:04", s, loc)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, c := range []struct{ line, after, want string }{
		{"0 7 * * 1-5", "2026-12-11 06:59", "2026-12-11 07:00"},    // a Friday
		{"0 7 * * 1-5", "2026-12-11 07:00", "2026-12-14 07:00"},    // past it: Monday
		{"0 9-17/2 * * *", "2026-12-11 10:00", "2026-12-11 11:00"}, // 9, 11, 13, 15, 17
		{"0 9-17/2 * * *", "2026-12-11 17:00", "2026-12-12 09:00"},
		{"*/15 * * * *", "2026-12-11 10:07", "2026-12-11 10:15"},
		{"30 8 1 * *", "2026-12-11 00:00", "2027-01-01 08:30"},
		{"0 0 29 2 *", "2026-03-01 00:00", "2028-02-29 00:00"},
		{"0 12 13 * fri", "2026-12-11 13:00", "2026-12-13 12:00"}, // the 13th or a Friday
		{"0 7 * * 0", "2026-12-11 00:00", "2026-12-13 07:00"},
		{"0 7 * * 7", "2026-12-11 00:00", "2026-12-13 07:00"},
		{"0 7 * jan mon", "2026-12-11 00:00", "2027-01-04 07:00"},
	} {
		e, err := Parse(c.line)
		if err != nil {
			t.Fatalf("%s: %v", c.line, err)
		}
		if got := e.Next(at(c.after)); !got.Equal(at(c.want)) {
			t.Errorf("%s after %s = %s; want %s", c.line, c.after, got.Format("2006-01-02 15:04"), c.want)
		}
	}
}

func TestNextAcrossDST(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip("no zone data")
	}
	e, _ := Parse("30 2 * * *")
	// 2027-03-28: the clocks go from 02:00 to 03:00; 02:30 runs when it would have.
	got := e.Next(time.Date(2027, 3, 28, 0, 0, 0, 0, loc))
	if got.Format("15:04") != "03:30" || got.Day() != 28 {
		t.Errorf("spring forward: %s", got)
	}
	next := e.Next(got)
	if next.Day() != 29 || next.Format("15:04") != "02:30" {
		t.Errorf("after it: %s", next)
	}
}

func TestDescribe(t *testing.T) {
	for line, want := range map[string]string{
		"0 7 * * 1-5":        "at 07:00 on Monday to Friday",
		"30 7,19 * * *":      "at 07:30 and 19:30",
		"0 9-17/2 * * *":     "every 2 hours from 09:00 to 17:00",
		"0 * * * *":          "every hour",
		"15 * * * *":         "every hour at :15",
		"*/15 * * * *":       "every 15 minutes",
		"0 8 1,15 * *":       "at 08:00 on the 1st and 15th",
		"0 8 * 1 *":          "at 08:00 in January",
		"0 7 * * mon,wed":    "at 07:00 on Monday and Wednesday",
		"5,10 1,3,8,9 * * *": "at the times of 5,10 1,3,8,9 * * *",
	} {
		e, err := Parse(line)
		if err != nil {
			t.Fatalf("%s: %v", line, err)
		}
		if got := e.Describe(); got != want {
			t.Errorf("%s: %q; want %q", line, got, want)
		}
	}
	e, _ := Parse("0 9-17/2 * * *")
	if e.RunsPerDay() != 5 {
		t.Errorf("runs per day %d", e.RunsPerDay())
	}
}
