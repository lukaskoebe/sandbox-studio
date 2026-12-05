package hostsleep

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agenthook"
	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

const (
	// slack widens the window of a tool call for the time its hook took to reach Studio and
	// for a sleep's end, which is known only to within a look of the clocks.
	slack = 2 * time.Second
	// maxSessions bounds the sessions remembered; the least recently heard go first.
	maxSessions = 4096
	maxHarness  = 32
)

// Notes decides what to tell an agent about the host's sleeps. It hears every hook of every
// session and keeps, per session, when it last heard from it, when its turn began, when its
// agent last worked, and the end of the last sleep it told it about, so each sleep is told
// once.
//
// All times are Studio's: a tool call's window is now minus the duration the guest measured,
// a difference within the guest's clock, so the guest's clock may be off by any amount.
type Notes struct {
	Sleeps   func() []Sleep
	Now      func() time.Time
	Location *time.Location // where the times are given; nil is Studio's local zone
	Log      *slog.Logger

	mu       sync.Mutex
	sessions map[string]*session
}

type session struct {
	heard  time.Time // the last hook of any kind
	worked time.Time // the last tool event or turn's end: the agent was at work until then
	turn   time.Time // the last user prompt
	told   time.Time // the end of the last sleep told
}

// Note returns what to tell the agent with its answer to ev, or "". The sandbox is the
// calling sandbox's ID, part of the session's key with the harness and session ID.
//
// A tool event is told about a sleep that ended after the call began: Studio's now minus
// the call's duration. Whether the guest's clock counted the sleep or not, a call that was
// running when the host slept ends less than its duration after the wake. Without a
// duration (Codex), the call began after the last hook Studio heard from the session.
//
// A user prompt is told about a sleep during the last turn that no tool event told: the turn
// began before the sleep ended, and the agent was still at work after it, as a tool event or
// the turn's stop says (the guest sends every stop, with a transcript or without). That covers
// harnesses without tool hooks, a tool hook that failed at the wake while a later one got
// through, and a sleep while the model was answering. A turn that was over before the host
// slept hears nothing, nor does a session only started or resumed after it.
func (n *Notes) Note(sandbox string, ev agenthook.Event) string {
	// The event comes from the guest: bound what is kept of it.
	if ev.SessionID == "" || len(ev.SessionID) > agenthook.MaxSessionID || len(ev.Harness) > maxHarness {
		return ""
	}
	now := n.now()
	sleeps := n.Sleeps()
	n.mu.Lock()
	defer n.mu.Unlock()
	st := n.session(sandbox+"\x00"+ev.Harness+"\x00"+ev.SessionID, now)
	defer func() { st.heard = now }()
	var from time.Time
	switch {
	case agenthook.IsTool(ev.Event):
		defer func() { st.worked = now }()
		switch {
		case ev.DurationMs > 0 && ev.DurationMs <= agenthook.MaxDuration:
			from = now.Add(-time.Duration(ev.DurationMs) * time.Millisecond)
		case !st.heard.IsZero():
			from = st.heard
		default:
			return ""
		}
		from = from.Add(-slack)
		told := n.untold(sleeps, st, func(s Sleep) bool { return s.End.After(from) && s.Start.Before(now) })
		return n.tell(st, told, "while this ran; it was paused, so a timeout may come from the sleep, not from the command. Run it again if needed.")
	case ev.Event == agenthook.UserPrompt:
		turn := st.turn
		st.turn = now
		if turn.IsZero() {
			return ""
		}
		told := n.untold(sleeps, st, func(s Sleep) bool {
			return turn.Before(s.End) && !st.worked.Before(s.End.Add(-slack))
		})
		return n.tell(st, told, "during your last turn. Tool calls that ran then were paused, so a timeout may come from the sleep, not from the command. Run them again if needed.")
	case ev.Event == agenthook.Stop:
		st.worked = now
	}
	return ""
}

func (n *Notes) now() time.Time {
	if n.Now != nil {
		return n.Now().Round(0)
	}
	return time.Now().Round(0)
}

// session returns the session's state, making room for it if it is new.
func (n *Notes) session(key string, now time.Time) *session {
	if st, ok := n.sessions[key]; ok {
		return st
	}
	if n.sessions == nil {
		n.sessions = map[string]*session{}
	}
	if len(n.sessions) >= maxSessions {
		for k, st := range n.sessions {
			if now.Sub(st.heard) > keepFor {
				delete(n.sessions, k)
			}
		}
	}
	if len(n.sessions) >= maxSessions {
		keys := make([]string, 0, len(n.sessions))
		for k := range n.sessions {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool { return n.sessions[keys[i]].heard.Before(n.sessions[keys[j]].heard) })
		for _, k := range keys[:len(keys)-maxSessions+1] {
			delete(n.sessions, k)
		}
	}
	st := &session{}
	n.sessions[key] = st
	return st
}

// untold picks the sleeps the session wasn't told about that match.
func (n *Notes) untold(sleeps []Sleep, st *session, match func(Sleep) bool) []Sleep {
	var out []Sleep
	for _, s := range sleeps {
		if s.End.After(st.told) && match(s) {
			out = append(out, s)
		}
	}
	return out
}

// tell words the sleeps and marks them told.
func (n *Notes) tell(st *session, sleeps []Sleep, rest string) string {
	if len(sleeps) == 0 {
		return ""
	}
	first, last := sleeps[0], sleeps[len(sleeps)-1]
	st.told = last.End
	loc := n.Location
	if loc == nil {
		loc = time.Local
	}
	now := n.now()
	if len(sleeps) == 1 {
		span := spanText(first.Start, last.End, now, loc, "from", "to")
		return fmt.Sprintf("The host computer was asleep %s (%s) %s", span, durationText(last.End.Sub(first.Start)), rest)
	}
	var asleep time.Duration
	for _, s := range sleeps {
		asleep += s.End.Sub(s.Start)
	}
	span := spanText(first.Start, last.End, now, loc, "between", "and")
	return fmt.Sprintf("The host computer slept %d times %s (%s in all) %s", len(sleeps), span, durationText(asleep), rest)
}

// spanText is "from 14:02 to 16:10 CET", with the day for a time that isn't today.
func spanText(start, end, now time.Time, loc *time.Location, from, to string) string {
	start, end, now = start.In(loc), end.In(loc), now.In(loc)
	at := func(t time.Time) string {
		if y, m, d := t.Date(); y == now.Year() && m == now.Month() && d == now.Day() {
			return t.Format("15:04")
		}
		return t.Format("Mon 2 Jan 15:04")
	}
	return fmt.Sprintf("%s %s %s %s %s", from, at(start), to, at(end), end.Format("MST"))
}

// durationText is "2 h 8 min", "45 min", "40 s" or "1 d 3 h".
func durationText(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%d s", int(d.Round(time.Second)/time.Second))
	}
	m := int(d.Round(time.Minute) / time.Minute)
	switch {
	case m < 60:
		return fmt.Sprintf("%d min", m)
	case m < 24*60:
		if m%60 == 0 {
			return fmt.Sprintf("%d h", m/60)
		}
		return fmt.Sprintf("%d h %d min", m/60, m%60)
	}
	h := int(d.Round(time.Hour) / time.Hour)
	if h%24 == 0 {
		return fmt.Sprintf("%d d", h/24)
	}
	return fmt.Sprintf("%d d %d h", h/24, h%24)
}

// Handler answers a guest's call, like hub.OnCall's route.
type Handler func(ctx context.Context, sandbox, method string, params json.RawMessage) (any, error)

// Route wraps next, the memory's hook handler, with the notes. A tool event, and a stop
// without a transcript, are answered here and never reach next: they have no memory. A user
// prompt's note comes before the memory's context, and stays when the memory fails.
func (n *Notes) Route(next Handler) Handler {
	return func(ctx context.Context, sandbox, method string, params json.RawMessage) (any, error) {
		if method != agentproto.MethodHook {
			return next(ctx, sandbox, method, params)
		}
		var ev agenthook.Event
		if err := json.Unmarshal(params, &ev); err != nil {
			return next(ctx, sandbox, method, params)
		}
		note := n.Note(sandbox, ev)
		if note != "" && n.Log != nil {
			n.Log.Info("telling an agent the host slept", "sandbox", sandbox, "harness", ev.Harness, "event", ev.Event)
		}
		if agenthook.IsTool(ev.Event) || ev.Event == agenthook.Stop && ev.Transcript == "" {
			return agenthook.Result{Event: ev.Event, Context: note}, nil
		}
		res, err := next(ctx, sandbox, method, params)
		if note == "" {
			return res, err
		}
		r, ok := res.(agenthook.Result)
		if err != nil || !ok {
			if n.Log != nil && err != nil {
				n.Log.Warn("memory hook failed; sending the sleep note alone", "sandbox", sandbox, "event", ev.Event, "err", err)
			}
			return agenthook.Result{Event: ev.Event, Context: note}, nil
		}
		if r.Context == "" {
			r.Context = note
		} else {
			r.Context = note + "\n\n" + r.Context
		}
		return r, nil
	}
}
