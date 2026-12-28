package allowance

import (
	"context"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/teammates"
)

func TestWeek(t *testing.T) {
	for name, c := range map[string]struct {
		h    map[string]string
		used float64
		ok   bool
	}{
		"claude": {map[string]string{"anthropic-ratelimit-unified-5h-utilization": "0.9", "anthropic-ratelimit-unified-5h-reset": "1",
			"anthropic-ratelimit-unified-7d-utilization": "0.25", "anthropic-ratelimit-unified-7d-reset": "1800000000"}, 25, true},
		"claude over": {map[string]string{"anthropic-ratelimit-unified-7d-utilization": "1.2", "anthropic-ratelimit-unified-7d-reset": "1800000000"}, 100, true},
		"codex": {map[string]string{"x-codex-primary-used-percent": "80", "x-codex-primary-window-minutes": "300", "x-codex-primary-reset-at": "1",
			"x-codex-secondary-used-percent": "12.5", "x-codex-secondary-window-minutes": "10080", "x-codex-secondary-reset-at": "1800000000"}, 12.5, true},
		"codex with the week alone": {map[string]string{"x-codex-primary-used-percent": "7", "x-codex-primary-window-minutes": "10080", "x-codex-primary-reset-at": "1800000000"}, 7, true},
		"no week":                   {map[string]string{"x-codex-primary-used-percent": "80", "x-codex-primary-window-minutes": "300", "x-codex-primary-reset-at": "1"}, 0, false},
		"no reset":                  {map[string]string{"anthropic-ratelimit-unified-7d-utilization": "0.25"}, 0, false},
		"nonsense":                  {map[string]string{"anthropic-ratelimit-unified-7d-utilization": "NaN", "anthropic-ratelimit-unified-7d-reset": "1800000000"}, 0, false},
		"none":                      {nil, 0, false},
	} {
		h := http.Header{}
		for k, v := range c.h {
			h.Set(k, v)
		}
		used, resets, ok := Week(h)
		if used != c.used || ok != c.ok || ok && resets.Unix() != 1800000000 {
			t.Errorf("%s: %v %v %v", name, used, resets, ok)
		}
	}
}

// What the week rises by counts as the teammate's whose agent called, but for what it rose by
// while nobody here did.
func TestTheRiseIsTheCallers(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	env, err := st.CreateEnvironment(ctx, "Acme")
	if err != nil {
		t.Fatal(err)
	}
	p, err := st.CreateProvider(ctx, store.Provider{ID: store.NewID(), EnvironmentID: env.ID, Name: "Claude", Kind: teammates.KindClaudeSubscription}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var sbs []store.Sandbox
	for _, name := range []string{"Ada", "Bo"} {
		tm, err := st.CreateTeammate(ctx, store.Teammate{EnvironmentID: env.ID, Name: name, Harness: "claude", ProviderID: p.ID})
		if err != nil {
			t.Fatal(err)
		}
		sb, err := st.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: name, TeammateID: tm.ID})
		if err != nil {
			t.Fatal(err)
		}
		sbs = append(sbs, sb)
	}
	now := time.Unix(1_800_000_000, 0)
	w := &Watch{Store: st, Log: slog.New(slog.DiscardHandler), Now: func() time.Time { return now }}
	week := now.Add(72 * time.Hour)
	answer := func(sb store.Sandbox, host string, used float64, resets time.Time) {
		t.Helper()
		now = now.Add(time.Minute)
		if err := w.count(ctx, sb, host, used, resets); err != nil {
			t.Fatal(err)
		}
	}
	want := func(ada, bo, all float64) {
		t.Helper()
		for i, part := range []float64{ada, bo} {
			got, err := st.TeammateWeek(ctx, env.ID, sbs[i].TeammateID, now)
			if err != nil || math.Abs(got.Used-part) > 1e-9 || got.Provider.Used != all {
				t.Fatalf("teammate %d: %+v %v; want %v of %v", i, got, err, part, all)
			}
		}
	}
	const host = "api.anthropic.com"
	answer(sbs[0], host, 10, week)
	want(0, 0, 10) // who used the first 10 isn't known
	answer(sbs[0], host, 12, week.Add(time.Second))
	answer(sbs[1], host, 15, week)
	answer(sbs[0], host, 14, week) // overtaken
	want(2, 3, 15)
	answer(sbs[0], "other.example", 90, week)
	want(2, 3, 15)
	now = now.Add(time.Hour)
	answer(sbs[0], host, 30, week)
	want(2, 3, 30)
	answer(sbs[0], host, 31, week)
	want(3, 3, 31)
	answer(sbs[1], host, 1, week.Add(7*24*time.Hour))
	want(0, 1, 1)
	answer(sbs[0], host, 31, week) // an answer of the week before
	want(0, 1, 1)
	next := week.Add(7 * 24 * time.Hour)
	answer(sbs[0], host, 81, next)
	want(80, 1, 81)
	// A larger plan: the same week, less of it used. One low answer is an overtaken one.
	answer(sbs[0], host, 16, next)
	answer(sbs[0], host, 81, next)
	answer(sbs[0], host, 16, next)
	answer(sbs[0], host, 17, next)
	want(80, 1, 81)
	answer(sbs[0], host, 18, next)
	want(80, 1, 18)
	answer(sbs[1], host, 20, next)
	want(80, 3, 20)
	now = now.Add(20 * 24 * time.Hour)
	want(0, 0, 0)
}

func TestAnsweredCountsInTheBackground(t *testing.T) {
	w := &Watch{Log: slog.New(slog.DiscardHandler)}
	h := http.Header{}
	h.Set("anthropic-ratelimit-unified-7d-utilization", "0.5")
	h.Set("anthropic-ratelimit-unified-7d-reset", strconv.FormatInt(time.Now().Unix(), 10))
	w.Answered(store.Sandbox{ID: "sb"}, "api.anthropic.com", h) // no teammate: nothing to count
	w.Answered(store.Sandbox{ID: "sb", TeammateID: "tm"}, "api.anthropic.com", http.Header{})
}

// A teammate that also runs on a subscription uses that one's week too, counted apart. Of two on
// one host, the answer is the one's a chat's agent runs on.
func TestAnotherSubscriptionCounts(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	env, err := st.CreateEnvironment(ctx, "Acme")
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	for name, kind := range map[string]string{"api": teammates.KindAnthropicAPI, "one": teammates.KindChatGPTSubscription, "two": teammates.KindChatGPTSubscription} {
		p, err := st.CreateProvider(ctx, store.Provider{ID: store.NewID(), EnvironmentID: env.ID, Name: name, Kind: kind}, nil)
		if err != nil {
			t.Fatal(err)
		}
		ids[name] = p.ID
	}
	tm, err := st.CreateTeammate(ctx, store.Teammate{EnvironmentID: env.ID, Name: "Ada", Harness: "claude", ProviderID: ids["api"], Harnesses: []store.TeammateHarness{
		{Harness: "codex", ProviderID: ids["one"]}, {Harness: "codex", ProviderID: ids["two"]}}})
	if err != nil {
		t.Fatal(err)
	}
	sb, err := st.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: "Ada", TeammateID: tm.ID})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)
	running := []string{}
	w := &Watch{Store: st, Log: slog.New(slog.DiscardHandler), Now: func() time.Time { return now }, Running: func(string) []string { return running }}
	host := teammates.HostOf(teammates.KindChatGPTSubscription)
	for _, a := range []struct {
		on   []string
		used float64
	}{{nil, 10}, {nil, 13}, {[]string{ids["two"], ids["one"]}, 40}, {[]string{ids["two"]}, 41}} {
		now = now.Add(time.Minute)
		running = a.on
		if err := w.count(ctx, sb, host, a.used, time.Unix(1_800_300_000, 0)); err != nil {
			t.Fatal(err)
		}
	}
	for name, want := range map[string]float64{"one": 3, "two": 1} {
		if got, err := st.TeammateWeekOn(ctx, env.ID, tm.ID, ids[name], now); err != nil || math.Abs(got.Used-want) > 1e-9 || got.Kind != teammates.KindChatGPTSubscription {
			t.Errorf("%s: %+v, %v; want %v", name, got, err, want)
		}
	}
	if got, err := st.TeammateWeek(ctx, env.ID, tm.ID, now); err != nil || got.Used != 0 || got.Kind != teammates.KindAnthropicAPI {
		t.Errorf("the default: %+v, %v", got, err)
	}
}
