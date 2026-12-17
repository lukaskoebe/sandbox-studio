package fallback

import (
	"net/http"
	"strconv"
	"testing"
	"time"
)

func TestWhy(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	w := &Watch{Now: func() time.Time { return now }}
	const path = "/v1/messages"
	if _, ok := w.Why("sb", "h", "agent error: something else"); ok {
		t.Error("a failure nobody explains")
	}
	w.Answered("env", "sb", "h", "/api/event_logging/batch", 503, nil)
	if _, ok := w.Why("sb", "h", ""); ok {
		t.Error("telemetry counted")
	}
	w.Answered("env", "sb", "h", path, 429, http.Header{"Retry-After": {"3600"}})
	if f, ok := w.Why("sb", "h", ""); !ok || !f.Limit || f.For != time.Hour {
		t.Errorf("a limit: %+v, %v", f, ok)
	}
	if _, ok := w.Why("other", "h", ""); ok {
		t.Error("another sandbox's")
	}
	w.Answered("env", "sb", "h", path, 429, http.Header{"Anthropic-Ratelimit-Unified-Reset": {strconv.FormatInt(now.Add(5*time.Hour).Unix(), 10)}})
	if f, _ := w.Why("sb", "h", ""); f.For != 5*time.Hour {
		t.Errorf("until the reset: %+v", f)
	}
	w.Answered("env", "sb", "h", path, 529, http.Header{"Retry-After": {"3"}, "Anthropic-Ratelimit-Unified-Reset": {strconv.FormatInt(now.Add(4*time.Hour).Unix(), 10)}})
	if f, ok := w.Why("sb", "h", ""); !ok || f.Limit || f.For != OutageFor {
		t.Errorf("an outage: %+v, %v", f, ok)
	}
	w.Answered("env", "sb", "h", path, 200, nil)
	if _, ok := w.Why("sb", "h", ""); ok {
		t.Error("it answered since")
	}
	w.Answered("env", "sb", "h", path, 0, nil)
	now = now.Add(recent + time.Second)
	if _, ok := w.Why("sb", "h", ""); ok {
		t.Error("an old failure")
	}
	for text, limit := range map[string]bool{"API Error: 429 slow down": true, "You've hit your session limit": true, "Overloaded": false, "stream error: 503": false} {
		if f, ok := w.Why("sb", "h", text); !ok || f.Limit != limit {
			t.Errorf("%q: %+v, %v", text, f, ok)
		}
	}
	for _, text := range []string{"Sandbox Studio refused the connection: 503", "invalid model", "port 5000 in use", "401 unauthorized"} {
		if _, ok := w.Why("sb", "h", text); ok {
			t.Errorf("%q counted", text)
		}
	}
}

// An agent that tries again for ever is told of after a while, at most once each while.
func TestStalled(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	told := make(chan Failure, 10)
	w := &Watch{Now: func() time.Time { return now }, Stalled: func(_, _, _ string, f Failure) { told <- f }}
	for range 12 { // three minutes
		w.Answered("env", "sb", "h", "/v1/responses", 429, nil)
		now = now.Add(15 * time.Second)
	}
	select {
	case f := <-told:
		if !f.Limit {
			t.Errorf("told %+v", f)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("not told")
	}
	time.Sleep(20 * time.Millisecond)
	if len(told) != 0 {
		t.Error("told twice")
	}
}
