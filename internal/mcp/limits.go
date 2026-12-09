package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentcall"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Rate limits (docs/design/mcp-scripting.md#limits). Every call a computer makes to a server
// passes them, whatever its path: the harness's MCP client, `studio mcp`, a watch, or any
// program calling https://mcp.studio.internal/<slug>. They hold per computer and server, ahead
// of the Allow/Review gate, so a limited call never raises a card. A call of a tool the server
// marks read-only (readOnlyHint), or that the user treats as a read, is a read; any other a write.

// Limits are the rate limits on one computer's calls to one server: reads and writes a
// minute, each with a burst, and calls a day.
type Limits struct {
	Reads      int `json:"reads" doc:"Reads a minute"`
	ReadBurst  int `json:"readBurst" doc:"Reads at once, before the rate applies"`
	Writes     int `json:"writes" doc:"Writes a minute"`
	WriteBurst int `json:"writeBurst" doc:"Writes at once, before the rate applies"`
	Day        int `json:"day" doc:"Calls a day, Studio's local date"`
}

// DefaultLimits are the limits of a server whose user set none, by its Scripting switch.
func DefaultLimits(scripting bool) Limits {
	if scripting {
		return Limits{Reads: 120, ReadBurst: 30, Writes: 20, WriteBurst: 10, Day: 5000}
	}
	return Limits{Reads: 30, ReadBurst: 10, Writes: 5, WriteBurst: 5, Day: 1000}
}

// LimitsOf are the limits a server's calls pass: the user's own where set, else the defaults
// of its scripting state. A rate below the default burst is its own burst.
func LimitsOf(m store.MCPServer) Limits {
	l := DefaultLimits(m.Scripting)
	if n := m.Limits.Reads; n > 0 {
		l.Reads, l.ReadBurst = n, min(l.ReadBurst, n)
	}
	if n := m.Limits.Writes; n > 0 {
		l.Writes, l.WriteBurst = n, min(l.WriteBurst, n)
	}
	if n := m.Limits.Day; n > 0 {
		l.Day = n
	}
	return l
}

// KindLimit is the card a computer raises when it reaches a server's daily cap: Allow lets it
// make as many calls again that day, Not today refuses its calls until the next. One card per
// computer, server and day, and another once the calls allowed are made too.
const KindLimit = "mcp.limit"

// KindLimited records a call a per-minute limit refused, for Activity: at most one record per
// computer, server and minute.
const KindLimited = "mcp.limited"

// What became of a daily cap's card, in its payload: the user's answer, or it closed as its
// day ended (expired) or the user raised the cap past the day's calls (raised).
const (
	LimitAllowed   = "allowed"
	LimitRefused   = "refused"
	LimitDismissed = "dismissed"
	LimitExpired   = "expired"
	LimitRaised    = "raised"
)

// LimitPayload is what an mcp.limit card shows, and an mcp.limited record.
type LimitPayload struct {
	MCPID     string `json:"mcpId"`
	Slug      string `json:"mcp" doc:"The server's slug"`
	Title     string `json:"title"`
	SandboxID string `json:"sandboxId"`
	Computer  string `json:"computer" doc:"The computer that made the calls"`
	Teammate  string `json:"teammate,omitempty" doc:"The teammate the computer belongs to"`
	// Limit names the limit: reads or writes a minute (mcp.limited), or day (mcp.limit).
	Limit string `json:"limit" enum:"reads,writes,day"`
	// Max is the limit's number: calls a minute, or a day.
	Max int `json:"max" doc:"The limit: calls a minute, or a day"`
	// Day and Calls are a daily cap's: Studio's local date and the calls made on it.
	Day   string `json:"day,omitempty" doc:"Studio's local date, for the daily cap"`
	Calls int    `json:"calls,omitempty" doc:"The calls made that day when the card was raised"`
	State string `json:"state,omitempty" enum:"allowed,refused,dismissed,expired,raised" doc:"Empty while it waits"`
}

// ReadLimit decodes an mcp.limit card or an mcp.limited record for the inbox.
func ReadLimit(a store.Approval) (*LimitPayload, error) {
	var p LimitPayload
	if err := json.Unmarshal(a.Payload, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

// limitState is the per-minute buckets, which live in memory: a restart fills them again.
type limitState struct {
	mu      sync.Mutex
	buckets map[bucketKey]*bucket
	// recorded is the minute each computer and server last had a limit hit recorded.
	recorded map[string]string
	// swept is the day whose earlier days' cards were closed (closePastLimitCards).
	swept string
}

type bucketKey struct {
	sandbox, mcp string
	write        bool
}

// bucket is a token bucket: tokens up to the burst, refilled at the rate a minute.
type bucket struct {
	tokens float64
	at     time.Time
}

// take takes a token of the bucket at now, or says how long until one is there.
func (l *limitState) take(k bucketKey, rate, burst int, now time.Time) (time.Duration, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.buckets == nil {
		l.buckets = map[bucketKey]*bucket{}
	}
	b := l.buckets[k]
	if b == nil {
		b = &bucket{tokens: float64(burst), at: now}
		l.buckets[k] = b
	}
	perSecond := float64(rate) / 60
	b.tokens = min(float64(burst), b.tokens+max(0, now.Sub(b.at).Seconds())*perSecond)
	b.at = now
	if b.tokens >= 1 {
		b.tokens--
		return 0, true
	}
	return time.Duration((1 - b.tokens) / perSecond * float64(time.Second)), false
}

// give puts back a token taken for a call another limit refused.
func (l *limitState) give(k bucketKey, burst int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if b := l.buckets[k]; b != nil {
		b.tokens = min(float64(burst), b.tokens+1)
	}
}

// firstThisMinute reports whether key had no limit hit recorded in minute yet, and marks it.
func (l *limitState) firstThisMinute(key, minute string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.recorded == nil {
		l.recorded = map[string]string{}
	}
	if l.recorded[key] == minute {
		return false
	}
	if len(l.recorded) > 10000 {
		clear(l.recorded)
	}
	l.recorded[key] = minute
	return true
}

func (s *Service) now() time.Time {
	if s.clock != nil {
		return s.clock()
	}
	return time.Now()
}

// day is Studio's local date, which the daily cap counts by.
func (s *Service) day() string { return s.now().Local().Format(time.DateOnly) }

// What the gate made of a call that didn't run.
const (
	gateLimited = "limited" // a per-minute limit refused it: try again after retryAfter
	gateWaiting = "waiting" // it waits for the user: the daily cap's card, or the call's review
	gateRefused = "refused" // refused outright: the user said Not today
)

// gated is a call the gate stopped: why, for the agent, and the card it waits on.
type gated struct {
	kind       string
	message    string
	approval   string
	retryAfter time.Duration
}

// retrySeconds is retryAfter in whole seconds, at least 1.
func (g *gated) retrySeconds() int {
	return max(1, int(math.Ceil(g.retryAfter.Seconds())))
}

// checkLimits takes a call of t from sb against the server's limits. It returns nil when the
// call may go on to the gate.
func (s *Service) checkLimits(ctx context.Context, sb store.Sandbox, m store.MCPServer, t store.MCPTool) (*gated, error) {
	lim := s.limitsFor(m)
	write := !countsAsRead(t)
	rate, burst, name := lim.Reads, lim.ReadBurst, "reads"
	if write {
		rate, burst, name = lim.Writes, lim.WriteBurst, "writes"
	}
	key := bucketKey{sb.ID, m.ID, write}
	now := s.now()
	if wait, ok := s.limits.take(key, rate, burst, now); !ok {
		g := &gated{kind: gateLimited, retryAfter: wait}
		g.message = fmt.Sprintf("Studio's limit: %s a minute to %s from this computer. Try again in %d s.",
			plural(rate, strings.TrimSuffix(name, "s")), m.Slug, g.retrySeconds())
		s.recordLimitHit(ctx, sb, m, name, rate, now)
		return g, nil
	}
	g, err := s.checkDay(ctx, sb, m, lim)
	if g != nil || err != nil {
		s.limits.give(key, burst)
	}
	return g, err
}

// limitsFor are the limits of a server's calls now.
func (s *Service) limitsFor(m store.MCPServer) Limits {
	if s.limitsOf != nil {
		return s.limitsOf(m)
	}
	return LimitsOf(m)
}

// limitSubject is a daily cap's card's subject: one per computer, server and day, and another
// once the calls allowed are made too.
func limitSubject(m store.MCPServer, day string, calls int) string {
	return fmt.Sprintf("%s/%s/%d", m.Slug, day, calls)
}

// checkDay counts a call against the daily cap. At the cap it raises the day's card, and the
// calls wait for the user's answer.
func (s *Service) checkDay(ctx context.Context, sb store.Sandbox, m store.MCPServer, lim Limits) (*gated, error) {
	day := s.day()
	// The first call of a day closes the cards of the days before (and so does a job).
	s.closePastLimitCards(ctx)
	var d store.MCPCallDay
	for try := 0; ; try++ {
		var ok bool
		var err error
		d, ok, err = s.Store.CountMCPCall(ctx, sb.ID, m.ID, day, lim.Day)
		if err != nil {
			return nil, err
		}
		if ok {
			if d.ApprovalID != "" {
				// Its card asks for more, yet the call went through: the user raised the cap.
				s.closeLimitCard(ctx, sb.ID, m.ID, day, d.ApprovalID, LimitRaised)
			}
			return nil, nil
		}
		if d.Refused {
			return &gated{kind: gateRefused, message: fmt.Sprintf("Studio's daily limit: this computer made %s to %s today, and the user "+
				"said not today, so its calls to %s are refused until tomorrow.", plural(d.Calls, "call"), m.Slug, m.Slug)}, nil
		}
		if d.ApprovalID == "" {
			break
		}
		a, err := s.Store.Approval(ctx, sb.EnvironmentID, d.ApprovalID)
		if err == nil && a.Status == store.StatusPending {
			return s.limitWaiting(m, d, a.ID), nil
		}
		if try > 0 {
			break
		}
		// The user answered the card since the count: count again.
	}
	now := s.now()
	if last, err := s.Store.LastApprovalLike(ctx, sb.EnvironmentID, sb.ID, KindLimit, m.Slug+"/"+day+"/"); err == nil &&
		last.Status == store.StatusDismissed && now.Sub(last.UpdatedAt) < notNowFor {
		if p, err := ReadLimit(last); err == nil && p.State == LimitDismissed {
			return &gated{kind: gateRefused, message: fmt.Sprintf("Studio's daily limit: this computer made %s to %s today, and the user "+
				"closed the card asking for more without an answer, so its calls to %s are refused until %s, when Studio asks again.",
				plural(d.Calls, "call"), m.Slug, m.Slug, clockAt(last.UpdatedAt.Add(notNowFor), now))}, nil
		}
	}
	p := LimitPayload{MCPID: m.ID, Slug: m.Slug, Title: m.Title, SandboxID: sb.ID, Computer: sb.Name, Teammate: s.teammateName(ctx, sb),
		Limit: "day", Max: lim.Day, Day: day, Calls: d.Calls}
	raw, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	a, created, err := s.Store.RequestApproval(ctx, store.Approval{EnvironmentID: sb.EnvironmentID, SandboxID: sb.ID, Kind: KindLimit,
		Subject: limitSubject(m, day, d.Calls), Payload: raw})
	if err != nil {
		return nil, err
	}
	if err := s.Store.SetMCPCallDayApproval(ctx, sb.ID, m.ID, day, a.ID); err != nil {
		return nil, err
	}
	if created {
		s.publishApproval(sb.EnvironmentID, a.ID, sb.ID)
	}
	return s.limitWaiting(m, d, a.ID), nil
}

// limitWaiting is a call that waits for the daily cap's card.
func (s *Service) limitWaiting(m store.MCPServer, d store.MCPCallDay, id string) *gated {
	return &gated{kind: gateWaiting, approval: id, message: fmt.Sprintf("Waiting for the user: this computer made %s to %s today, "+
		"Studio's daily limit, and Studio asked the user for more (approval %s). `studio wait %s` waits for their answer; "+
		"don't call %s until then.", plural(d.Calls, "call"), m.Slug, id, id, m.Slug)}
}

// closeLimitCard closes a daily cap's card that no longer asks anything: its day ended
// (LimitExpired), or the user raised the cap past the day's calls (LimitRaised).
func (s *Service) closeLimitCard(ctx context.Context, sandboxID, mcpID, day, approvalID, state string) {
	sb, err := s.Store.LookupSandbox(ctx, sandboxID)
	if err != nil {
		return
	}
	var raw []byte
	if a, err := s.Store.Approval(ctx, sb.EnvironmentID, approvalID); err == nil {
		raw = a.Payload
		if p, err := ReadLimit(a); err == nil {
			p.State = state
			if b, err := json.Marshal(p); err == nil {
				raw = b
			}
		}
	}
	err = s.Store.DecideMCPLimitCard(ctx, store.LimitAnswer{EnvironmentID: sb.EnvironmentID, ApprovalID: approvalID, Status: store.StatusDismissed,
		Payload: raw, SandboxID: sandboxID, MCPID: mcpID, Day: day})
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			s.log().Warn("closing a daily limit's card", "approval", approvalID, "err", err)
		}
		return
	}
	s.publishApproval(sb.EnvironmentID, approvalID, sandboxID)
	s.waits().Changed(approvalID)
}

// closePastLimitCards closes the daily cap's cards of the days before today, once a day.
func (s *Service) closePastLimitCards(ctx context.Context) {
	today := s.day()
	s.limits.mu.Lock()
	swept := s.limits.swept == today
	s.limits.mu.Unlock()
	if swept {
		return
	}
	list, err := s.Store.AskingMCPCallDays(ctx, "", today)
	if err != nil {
		s.log().Warn("closing past days' limit cards", "err", err)
		return
	}
	for _, d := range list {
		s.closeLimitCard(ctx, d.SandboxID, d.MCPID, d.Day, d.ApprovalID, LimitExpired)
	}
	s.limits.mu.Lock()
	s.limits.swept = today
	s.limits.mu.Unlock()
}

// closeRaisedCards closes today's daily cap's cards of a server whose cap the user raised past
// the calls they ask about.
func (s *Service) closeRaisedCards(ctx context.Context, m store.MCPServer) {
	list, err := s.Store.AskingMCPCallDays(ctx, m.ID, "")
	if err != nil {
		return
	}
	lim, today := s.limitsFor(m), s.day()
	for _, d := range list {
		if d.Day == today && !d.Refused && d.Calls < lim.Day+d.Extra {
			s.closeLimitCard(ctx, d.SandboxID, d.MCPID, d.Day, d.ApprovalID, LimitRaised)
		}
	}
}

// recordLimitHit records a call a per-minute limit refused for Activity, once per computer,
// server and minute.
func (s *Service) recordLimitHit(ctx context.Context, sb store.Sandbox, m store.MCPServer, name string, rate int, now time.Time) {
	minute := now.Local().Format("2006-01-02 15:04")
	if !s.limits.firstThisMinute(sb.ID+"/"+m.ID, minute) {
		return
	}
	raw, err := json.Marshal(LimitPayload{MCPID: m.ID, Slug: m.Slug, Title: m.Title, SandboxID: sb.ID, Computer: sb.Name,
		Teammate: s.teammateName(ctx, sb), Limit: name, Max: rate})
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if _, err := s.Store.RecordDecided(ctx, store.Approval{EnvironmentID: sb.EnvironmentID, SandboxID: sb.ID, Kind: KindLimited,
		Subject: m.Slug + " " + minute, Payload: raw}, store.StatusDenied, ""); err != nil {
		s.log().Debug("recording a limited MCP call", "mcp", m.Slug, "err", err)
	}
}

// teammateName is the name of the teammate a computer belongs to, or "".
func (s *Service) teammateName(ctx context.Context, sb store.Sandbox) string {
	if sb.TeammateID == "" {
		return ""
	}
	tm, err := s.Store.Teammate(ctx, sb.EnvironmentID, sb.TeammateID)
	if err != nil {
		return ""
	}
	return tm.Name
}

// decideLimit settles a daily cap's card: Allow lets the computer make as many calls again
// that day, Deny (Not today) refuses its calls until the next, and Dismiss closes the card,
// so the next call raises another.
func (s *Service) decideLimit(ctx context.Context, a store.Approval, d Decision) error {
	var p LimitPayload
	if err := json.Unmarshal(a.Payload, &p); err != nil {
		return fmt.Errorf("mcp.limit card: %w", err)
	}
	var status string
	more, refused := 0, false
	switch d.Action {
	case Allow:
		status, p.State, more = store.StatusApproved, LimitAllowed, p.Max
	case Deny:
		status, p.State, refused = store.StatusDenied, LimitRefused, true
	case Dismiss:
		status, p.State = store.StatusDismissed, LimitDismissed
	default:
		return fmt.Errorf("%w: %s", ErrAction, d.Action)
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	// The card and its day in one: a call between them would find the card answered and the
	// day not, and raise another.
	if err := s.Store.DecideMCPLimitCard(ctx, store.LimitAnswer{EnvironmentID: a.EnvironmentID, ApprovalID: a.ID, Status: status, Payload: raw,
		SandboxID: p.SandboxID, MCPID: p.MCPID, Day: p.Day, More: more, Refused: refused}); err != nil {
		return err
	}
	s.publishApproval(a.EnvironmentID, a.ID, a.SandboxID)
	s.waits().Changed(a.ID)
	return nil
}

// limitResult is what approval_status and `studio wait` say of a decided daily cap's card.
func (s *Service) limitResult(_ context.Context, a store.Approval) (map[string]any, bool, error) { //nolint:unparam // the results' signature
	if a.Status == store.StatusPending {
		return nil, false, nil
	}
	p, err := ReadLimit(a)
	if err != nil {
		return nil, true, err
	}
	switch {
	case a.Status == store.StatusApproved:
		return map[string]any{"status": LimitAllowed, "message": fmt.Sprintf("The user allowed %s more to %s today: go on.", plural(p.Max, "call"), p.Slug)}, true, nil
	case a.Status == store.StatusDenied:
		return map[string]any{"status": LimitRefused, "message": fmt.Sprintf("The user said not today: no more calls to %s from this computer until tomorrow.", p.Slug)}, true, nil
	case p.State == LimitExpired:
		return map[string]any{"status": LimitExpired, "message": fmt.Sprintf("The card was for %s, which is over: today's calls to %s count anew.", p.Day, p.Slug)}, true, nil
	case p.State == LimitRaised:
		return map[string]any{"status": LimitRaised, "message": fmt.Sprintf("The user raised the daily limit of %s: go on.", p.Slug)}, true, nil
	}
	return map[string]any{"status": LimitDismissed, "message": fmt.Sprintf("The user closed the card without an answer: calls to %s are refused "+
		"until %s, when the next one asks again.", p.Slug, clockAt(a.UpdatedAt.Add(notNowFor), s.now()))}, true, nil
}

// The words of Studio's messages, as the `studio` command writes them.
var (
	plural  = agentcall.Plural
	clockAt = agentcall.ClockAt
	spell   = agentcall.Spell
)
