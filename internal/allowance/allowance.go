// Package allowance reads how much of its week a subscription has used from what its provider
// answers, and estimates each teammate's part of it (docs/teammates.md#a-share-of-the-week).
//
// A provider only says how much of the week is gone, whoever used it: Studio's teammates, or the
// user's own agents on the same subscription. What it rises by while a teammate's agent calls
// counts as that teammate's. A rise seen after a pause doesn't: somebody else may have used it.
package allowance

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/teammates"
)

const (
	// pause is how long after an answer a rise still counts as the next caller's.
	pause = 10 * time.Minute
	// sameWeek is how far two resets of one week may lie apart, as a provider rounds them.
	sameWeek = 12 * time.Hour
	// saveEvery is how often an unchanged week is written, for when it was seen.
	saveEvery = 5 * time.Minute
	// fellAfter is how long every answer must say less than the week kept before it counts: the
	// plan changed, or the provider gave usage back. An answer overtaken by a later one says less
	// too, but only for a moment.
	fellAfter = 2 * time.Minute
)

// Watch keeps the subscriptions' weeks.
type Watch struct {
	Store *store.Store
	Log   *slog.Logger
	Now   func() time.Time // nil means time.Now
	// Running lists the providers of a sandbox's running chat agents, the last used first
	// (chat.Service.Providers): whose answer it is when its teammate has several of one host.
	Running func(sandboxID string) []string

	mu   sync.Mutex
	seen map[string]time.Time // each provider's last answer since Studio started
	less map[string]time.Time // since when each provider's answers say less than what is kept
}

// Answered is told what host answered a sandbox's call. It returns at once; the gateway's
// answer doesn't wait for the database.
func (w *Watch) Answered(sb store.Sandbox, host string, h http.Header) {
	used, resets, ok := Week(h)
	if !ok || sb.TeammateID == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := w.count(ctx, sb, host, used, resets); err != nil {
			w.Log.Warn("counting a subscription's week", "sandbox", sb.ID, "err", err)
		}
	}()
}

func (w *Watch) count(ctx context.Context, sb store.Sandbox, host string, used float64, resets time.Time) error {
	tm, err := w.Store.Teammate(ctx, sb.EnvironmentID, sb.TeammateID)
	if err != nil {
		return err
	}
	p, ok, err := w.answers(ctx, sb, tm, host)
	if err != nil || !ok {
		return err // its fallback's, say
	}
	now := time.Now()
	if w.Now != nil {
		now = w.Now()
	}
	// One at a time: two answers read the same week and would count its rise twice.
	w.mu.Lock()
	defer w.mu.Unlock()
	last := w.seen[p.ID]
	if w.seen == nil {
		w.seen = map[string]time.Time{}
	}
	w.seen[p.ID] = now
	week := store.ProviderWeek{Used: used, ResetsAt: resets, SeenAt: now}
	before, err := w.Store.ProviderWeek(ctx, p.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	part := 0.0
	same := resets.Sub(before.ResetsAt).Abs() < sameWeek
	fell := false
	if err == nil && (same && used < before.Used || !same && resets.Before(before.ResetsAt)) {
		since, ok := w.less[p.ID]
		if !ok {
			if w.less == nil {
				w.less = map[string]time.Time{}
			}
			since = now
			w.less[p.ID] = now
		}
		fell = now.Sub(since) >= fellAfter
	}
	if fell || err != nil || same && used >= before.Used || !same && resets.After(before.ResetsAt) {
		delete(w.less, p.ID)
	}
	switch {
	case err != nil:
	case fell: // counted on from here; the same week keeps its end, and so the teammates' parts
		if same {
			week.ResetsAt = before.ResetsAt
		}
	case same:
		week.ResetsAt = before.ResetsAt
		if used <= before.Used { // unchanged, or an answer overtaken by a later one
			if now.Sub(before.SeenAt) < saveEvery {
				return nil
			}
			week.Used = before.Used
		} else if now.Sub(last) <= pause {
			part = used - before.Used
		}
	case resets.Before(before.ResetsAt):
		return nil // of the week before
	case now.Sub(last) <= pause:
		part = used // the first of a new week
	}
	return w.Store.SetProviderWeek(ctx, p.ID, week, tm.ID, part)
}

// answers is the subscription of tm's that host answers for in sb.
func (w *Watch) answers(ctx context.Context, sb store.Sandbox, tm store.Teammate, host string) (store.Provider, bool, error) {
	var mine []store.Provider
	for _, id := range tm.Providers() {
		p, err := w.Store.Provider(ctx, sb.EnvironmentID, id)
		if err != nil {
			return p, false, err
		}
		if Subscription(p.Kind) && teammates.HostOf(p.Kind) == host {
			mine = append(mine, p)
		}
	}
	if len(mine) == 0 {
		return store.Provider{}, false, nil
	}
	if len(mine) > 1 && w.Running != nil {
		for _, id := range w.Running(sb.ID) {
			if i := slices.IndexFunc(mine, func(p store.Provider) bool { return p.ID == id }); i >= 0 {
				return mine[i], true, nil
			}
		}
	}
	return mine[0], true, nil
}

// Subscription reports whether a provider of kind is a subscription whose answers say how much
// of its week is used. One signed in inside a computer (claude_terminal) answers it alone.
func Subscription(kind string) bool {
	return kind == teammates.KindClaudeSubscription || kind == teammates.KindChatGPTSubscription
}

// Week reads the percent of its week a subscription has used, and when the week ends, from an
// answer's headers: Claude's as a fraction, and Codex's as one of two windows, whose length says
// which is the week.
func Week(h http.Header) (used float64, resets time.Time, ok bool) {
	if used, resets, ok = read(h, "Anthropic-Ratelimit-Unified-7d-Utilization", "Anthropic-Ratelimit-Unified-7d-Reset"); ok {
		return min(used*100, 100), resets, true
	}
	for _, window := range []string{"X-Codex-Primary", "X-Codex-Secondary"} {
		minutes, err := strconv.Atoi(strings.TrimSpace(h.Get(window + "-Window-Minutes")))
		if err != nil || minutes < 6*24*60 || minutes > 8*24*60 {
			continue
		}
		if used, resets, ok = read(h, window+"-Used-Percent", window+"-Reset-At"); ok {
			return min(used, 100), resets, true
		}
	}
	return 0, time.Time{}, false
}

func read(h http.Header, used, reset string) (float64, time.Time, bool) {
	u, err := strconv.ParseFloat(strings.TrimSpace(h.Get(used)), 64)
	if err != nil || u < 0 || math.IsNaN(u) || math.IsInf(u, 0) {
		return 0, time.Time{}, false
	}
	at, err := strconv.ParseInt(strings.TrimSpace(h.Get(reset)), 10, 64)
	if err != nil || at <= 0 {
		return 0, time.Time{}, false
	}
	return u, time.Unix(at, 0), true
}
