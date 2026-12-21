package fallback

import (
	"testing"
	"time"
	_ "time/tzdata" // the zones on hosts without a zone database
)

func TestResetIn(t *testing.T) {
	now := time.Date(2026, 12, 21, 9, 40, 0, 0, time.UTC)
	for text, want := range map[string]time.Duration{
		"You've hit your 5-hour limit · resets 11:10am (UTC)":             90 * time.Minute,
		"You've hit your 5-hour limit · resets 9:30am (UTC)":              0, // a moment ago
		"You've hit your session limit · resets 3am (UTC)":                17*time.Hour + 20*time.Minute,
		"You've hit your weekly limit · resets Dec 25 at 3pm (UTC)":       4*24*time.Hour + 5*time.Hour + 20*time.Minute,
		"You've hit your weekly limit · resets Jan 2, 12am (UTC)":         11*24*time.Hour + 14*time.Hour + 20*time.Minute,
		"You've hit your limit · resets 11:40am (Europe/Berlin)":          time.Hour,
		"You've hit your usage limit. Try again at 3:05 PM.":              5*time.Hour + 25*time.Minute,
		"usage limit … try again at Dec 25th, 2026 9:40 AM.":              4 * 24 * time.Hour,
		"usage limit reached, try again in 3 days 2 hours and 5 minutes.": 74*time.Hour + 5*time.Minute,
		"Rate limit reached. Please try again in 1.5s.":                   1500 * time.Millisecond,
		"Rate limit reached. Please try again in 6m0s":                    6 * time.Minute,
	} {
		if d, ok := resetIn(text, now); !ok || d != want {
			t.Errorf("%q: %v, %v; want %v", text, d, ok, want)
		}
	}
	for _, text := range []string{"You've hit your limit", "resets soon", "try again later", "resets 5", "resets 44:99", "resets 15pm", "resets Foo 3 at 3pm"} {
		if d, ok := resetIn(text, now); ok {
			t.Errorf("%q: %v", text, d)
		}
	}
}

func TestWhyReadsTheReset(t *testing.T) {
	now := time.Date(2026, 12, 21, 9, 40, 0, 0, time.UTC)
	w := &Watch{Now: func() time.Time { return now }}
	const text = "The request failed: You've hit your 5-hour limit · resets 11:10am (UTC)"
	if f, ok := w.Why("sb", "h", text); !ok || !f.Limit || f.For != 90*time.Minute {
		t.Errorf("from the text: %+v, %v", f, ok)
	}
	w.Answered("env", "sb", "h", "/v1/messages", 429, nil) // without a word on when
	if f, ok := w.Why("sb", "h", text); !ok || !f.Limit || f.For != 90*time.Minute {
		t.Errorf("a bare 429: %+v, %v", f, ok)
	}
}
