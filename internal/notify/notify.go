// Package notify tells the user elsewhere that something needs them: Studio calls one tool
// of an MCP server the user picked (a messenger, mail, a webhook) with a line that says what
// waits and a link to it (docs/notifications.md). The channel only notifies. Nothing that
// comes back from it is read, so nobody who can write into it can answer for the user: the
// user decides in Studio or on a paired device.
package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/acp"
	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// What says what Studio tells: each choice takes in the one before it.
const (
	WhatNeeds     = "needs"     // requests that wait for the user's answer
	WhatProposals = "proposals" // and the changes agents propose
	WhatFinished  = "finished"  // and a chat's turn that ended with its answer
)

// kindNext is the card of a step an agent proposed with `studio next` (internal/nextstep).
const kindNext = "chat.next"

// Item kinds.
const (
	KindRequest  = "request"
	KindProposal = "proposal"
	KindFinished = "finished"
)

// Settings are an environment's "Also tell me in" (Settings → Notifications).
type Settings struct {
	MCPID     string          `json:"mcpId,omitempty" doc:"The MCP server Studio calls; empty while it tells nobody elsewhere"`
	Tool      string          `json:"tool,omitempty" doc:"The server's tool Studio calls"`
	Arguments json.RawMessage `json:"arguments,omitempty" doc:"The tool's arguments as a template: a JSON object whose strings may hold {text} (what waits, in a line) and {link} (where to answer it)"`
	What      string          `json:"what,omitempty" enum:"needs,proposals,finished" doc:"needs: requests that wait for you; proposals: also the changes agents propose; finished: also a chat's turn that ended with its answer. Empty is needs"`
}

// On says whether the settings tell anyone.
func (s Settings) On() bool { return s.MCPID != "" && s.Tool != "" }

// Tells says whether the settings tell about an item of a kind.
func (s Settings) Tells(kind string) bool {
	switch kind {
	case KindRequest:
		return true
	case KindProposal:
		return s.What == WhatProposals || s.What == WhatFinished
	case KindFinished:
		return s.What == WhatFinished
	}
	return false
}

// Status is how the last message went.
type Status struct {
	LastAt    *time.Time `json:"lastAt,omitempty" doc:"When Studio last called the tool"`
	OK        bool       `json:"ok" doc:"The last call reached the server and its answer wasn't an error"`
	Error     string     `json:"error,omitempty" doc:"Why the last call failed"`
	Test      bool       `json:"test,omitempty" doc:"The last call was a test"`
	Held      int        `json:"held,omitempty" doc:"Things that wait to be told, held by the limit of messages a minute"`
	PerMinute int        `json:"perMinute" doc:"The most messages Studio sends an environment's channel in a minute; more wait and go together"`
}

// Item is one thing to tell: its line and where to answer it.
type Item struct {
	Kind string
	Text string
	Link string // a path of Studio's, such as /e/<env>
}

// Message is what one call says.
type Message struct {
	Text string
	Link string // a full URL
}

// Result is what became of one call.
type Result struct {
	OK     bool   `json:"ok" doc:"The server answered and its answer isn't an error"`
	Error  string `json:"error,omitempty" doc:"Why the call failed"`
	Answer string `json:"answer,omitempty" doc:"The server's answer, as text, cut to 500 characters"`
}

// Caller calls tool of server mcpID of env with args, as Studio, with no review: it is
// Studio's own call (mcp.Service.Notify). err is a call that couldn't be made at all, such as
// a server that is off; a call the server refused is a Result that isn't OK.
type Caller func(ctx context.Context, env, mcpID, tool string, args json.RawMessage) (Result, error)

// Defaults of a Service's limits.
const (
	DefaultGather     = 3 * time.Second
	DefaultPerMinute  = 6
	DefaultRetryAfter = time.Minute
)

// settingKey and statusKey are where an environment's settings and last status are kept.
func settingKey(env string) string { return "notify.elsewhere." + env }
func statusKey(env string) string  { return "notify.elsewhere-status." + env }

// Service watches for what needs the user and tells them elsewhere.
type Service struct {
	Store *store.Store
	Bus   *events.Bus
	Log   *slog.Logger
	Call  Caller
	// Describe says what an approval asks in a line, the path that answers it, and whether
	// it is a proposal (api.Server.NotifyApproval).
	Describe func(ctx context.Context, a store.Approval) (line, path string, proposal bool)
	// Who names the teammate and the computer of a chat: "Iris (web-app)".
	Who func(ctx context.Context, env, sandboxID string) string
	// Origin is the address links start with: remote access's while it is on, else Studio's
	// own on this machine.
	Origin func() string

	// Gather is how long Studio waits for more before it sends, so a burst goes in one
	// message; PerMinute the most messages an environment's channel gets a minute; RetryAfter
	// when a failed message is tried once more. Zero is the default.
	Gather     time.Duration
	PerMinute  int
	RetryAfter time.Duration

	mu      sync.Mutex
	started time.Time
	seen    map[string]time.Time // approvals told, or found waiting at the start
	onSince map[string]time.Time // when an environment's settings were last kept
	queues  map[string]*queue
	status  map[string]Status
}

func (s *Service) log() *slog.Logger {
	if s.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return s.Log
}

func (s *Service) gather() time.Duration {
	if s.Gather > 0 {
		return s.Gather
	}
	return DefaultGather
}

func (s *Service) perMinute() int {
	if s.PerMinute > 0 {
		return s.PerMinute
	}
	return DefaultPerMinute
}

func (s *Service) retryAfter() time.Duration {
	if s.RetryAfter > 0 {
		return s.RetryAfter
	}
	return DefaultRetryAfter
}

func (s *Service) init() {
	if s.seen == nil {
		s.seen, s.onSince, s.queues, s.status = map[string]time.Time{}, map[string]time.Time{}, map[string]*queue{}, map[string]Status{}
		s.started = time.Now()
	}
}

// Settings reads an environment's settings; none is off.
func (s *Service) Settings(ctx context.Context, env string) (Settings, error) {
	raw, err := s.Store.Setting(ctx, settingKey(env))
	if errors.Is(err, store.ErrNotFound) {
		return Settings{What: WhatNeeds}, nil
	}
	if err != nil {
		return Settings{}, err
	}
	var out Settings
	if err := json.Unmarshal(raw, &out); err != nil {
		return Settings{}, err
	}
	if out.What == "" {
		out.What = WhatNeeds
	}
	return out, nil
}

// SetSettings keeps an environment's settings; ones that aren't On turn it off.
func (s *Service) SetSettings(ctx context.Context, env string, st Settings) error {
	if err := Check(st); err != nil {
		return err
	}
	if !st.On() {
		st = Settings{What: st.What}
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	if err := s.Store.SetSetting(ctx, settingKey(env), raw); err != nil {
		return err
	}
	// What waited before isn't news: only what comes from now on is told.
	s.mu.Lock()
	s.init()
	s.onSince[env] = time.Now()
	s.mu.Unlock()
	return nil
}

// ErrInvalid is settings that can't be kept.
var ErrInvalid = errors.New("invalid")

// Check says what is wrong with settings, if anything: arguments that aren't an object, or
// that don't say {text} anywhere, and an unknown choice of what to tell.
func Check(st Settings) error {
	switch st.What {
	case "", WhatNeeds, WhatProposals, WhatFinished:
	default:
		return fmt.Errorf("%w: what to tell is needs, proposals or finished", ErrInvalid)
	}
	if !st.On() {
		return nil
	}
	var args map[string]any
	if err := json.Unmarshal(orEmpty(st.Arguments), &args); err != nil || args == nil {
		return fmt.Errorf("%w: the tool's arguments are a JSON object", ErrInvalid)
	}
	if !strings.Contains(string(st.Arguments), "{text}") {
		return fmt.Errorf("%w: put {text} in one of the tool's fields, where the message goes", ErrInvalid)
	}
	return nil
}

func orEmpty(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return json.RawMessage("{}")
	}
	return raw
}

// Fill puts text and link into a template's strings in place of {text} and {link}.
func Fill(tmpl json.RawMessage, text, link string) (json.RawMessage, error) {
	var v any
	dec := json.NewDecoder(strings.NewReader(string(orEmpty(tmpl))))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	r := strings.NewReplacer("{text}", text, "{link}", link)
	var walk func(any) any
	walk = func(v any) any {
		switch x := v.(type) {
		case string:
			return r.Replace(x)
		case map[string]any:
			for k, e := range x {
				x[k] = walk(e)
			}
		case []any:
			for i, e := range x {
				x[i] = walk(e)
			}
		}
		return v
	}
	return json.Marshal(walk(v))
}

// Status is how an environment's last message went.
func (s *Service) Status(ctx context.Context, env string) Status {
	s.mu.Lock()
	s.init()
	st, ok := s.status[env]
	held := 0
	if q := s.queues[env]; q != nil {
		held = len(q.items)
	}
	s.mu.Unlock()
	if !ok {
		if raw, err := s.Store.Setting(ctx, statusKey(env)); err == nil {
			_ = json.Unmarshal(raw, &st)
		}
	}
	st.Held, st.PerMinute = held, s.perMinute()
	return st
}

func (s *Service) setStatus(env string, st Status) {
	s.mu.Lock()
	s.init()
	s.status[env] = st
	s.mu.Unlock()
	st.Held = 0
	raw, _ := json.Marshal(st)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.Store.SetSetting(ctx, statusKey(env), raw); err != nil {
		s.log().Debug("notify: keep status", "env", env, "err", err)
	}
	if s.Bus != nil {
		s.Bus.Publish(events.Event{Topic: events.TopicNotify, EnvironmentID: env})
	}
}

// ErrTooMany is a test while the limit of messages a minute is used up.
var ErrTooMany = errors.New("too many messages")

// TestText is what a test says.
const TestText = "A test from Sandbox Studio: when something needs you, it says so here in a line like this one."

// Test sends a test message with st, which needn't be kept yet: its answer, or why it failed.
// It counts toward the limit of messages a minute.
func (s *Service) Test(ctx context.Context, env string, st Settings) (Result, error) {
	if err := Check(st); err != nil {
		return Result{}, err
	}
	if !st.On() {
		return Result{}, fmt.Errorf("%w: pick a server and a tool first", ErrInvalid)
	}
	s.mu.Lock()
	s.init()
	q := s.queue(env)
	now := time.Now()
	if wait := q.room(now, s.perMinute()); wait > 0 {
		s.mu.Unlock()
		return Result{}, fmt.Errorf("%w: Studio sent %d messages to this environment's channel in the last minute; try again in %d s",
			ErrTooMany, s.perMinute(), int(wait.Round(time.Second)/time.Second))
	}
	q.sent = append(q.sent, now)
	s.mu.Unlock()
	res, err := s.send(ctx, env, st, Message{Text: TestText, Link: s.link("/e/" + env)})
	at := time.Now()
	stat := Status{LastAt: &at, OK: err == nil && res.OK, Test: true}
	switch {
	case err != nil:
		stat.Error = err.Error()
	case !res.OK:
		stat.Error = res.Error
	}
	s.setStatus(env, stat)
	if err != nil {
		return Result{Error: err.Error()}, nil
	}
	return res, nil
}

func (s *Service) send(ctx context.Context, env string, st Settings, m Message) (Result, error) {
	args, err := Fill(st.Arguments, m.Text, m.Link)
	if err != nil {
		return Result{}, err
	}
	return s.Call(ctx, env, st.MCPID, st.Tool, args)
}

// link is a path of Studio's as a full URL.
func (s *Service) link(path string) string {
	origin := ""
	if s.Origin != nil {
		origin = strings.TrimSuffix(s.Origin(), "/")
	}
	return origin + path
}

// Run follows approvals until ctx ends: a new one that waits for the user is told, as the
// environment's settings say. Approvals that waited when Studio started aren't news.
func (s *Service) Run(ctx context.Context) {
	s.mu.Lock()
	s.init()
	s.mu.Unlock()
	for ctx.Err() == nil {
		ch, unsubscribe := s.Bus.Subscribe()
		s.follow(ctx, ch)
		unsubscribe()
		// Dropped for falling behind: look at every environment once more.
		if ctx.Err() == nil {
			if envs, err := s.Store.Environments(ctx); err == nil {
				for _, e := range envs {
					s.approvalsChanged(ctx, e.ID)
				}
			}
		}
	}
}

func (s *Service) follow(ctx context.Context, ch <-chan events.Event) {
	for {
		select {
		case <-ctx.Done():
			return
		case e, ok := <-ch:
			if !ok {
				return
			}
			if e.Topic == events.TopicApprovals && e.EnvironmentID != "" {
				s.approvalsChanged(ctx, e.EnvironmentID)
			}
		}
	}
}

// approvalsChanged tells the environment's new waiting approvals.
func (s *Service) approvalsChanged(ctx context.Context, env string) {
	st, err := s.Settings(ctx, env)
	if err != nil || !st.On() {
		return
	}
	list, err := s.Store.Approvals(ctx, env, store.StatusPending, 200)
	if err != nil {
		s.log().Debug("notify: list approvals", "env", env, "err", err)
		return
	}
	s.mu.Lock()
	s.init()
	since := s.started
	if t := s.onSince[env]; t.After(since) {
		since = t
	}
	var fresh []store.Approval
	for _, a := range list {
		if _, ok := s.seen[a.ID]; ok {
			continue
		}
		if a.Alone {
			continue // refused while its teammate worked alone: Home's line, until an attempt with the user there
		}
		s.seen[a.ID] = time.Now()
		if a.CreatedAt.Before(since.Add(-time.Second)) {
			continue // it waited before Studio started, or before the settings were kept
		}
		if a.Kind == kindNext {
			continue // nobody waits on a proposed next step
		}
		fresh = append(fresh, a)
	}
	// Forget what was told a day ago: it isn't pending, or it's been told.
	for id, at := range s.seen {
		if time.Since(at) > 24*time.Hour {
			delete(s.seen, id)
		}
	}
	s.mu.Unlock()
	// The oldest first, as they came.
	slices.Reverse(fresh)
	slices.SortStableFunc(fresh, func(a, b store.Approval) int { return a.CreatedAt.Compare(b.CreatedAt) })
	for _, a := range fresh {
		line, path, proposal := s.Describe(ctx, a)
		kind := KindRequest
		if proposal {
			kind = KindProposal
		}
		if st.Tells(kind) {
			s.Add(env, Item{Kind: kind, Text: line, Link: path})
		}
	}
}

// TurnEnded tells that a chat's turn ended with the agent's answer, when the environment's
// settings ask for finished work. Check-ins aren't told; the user's turns in the check-in thread
// are, as a chat's. Every turn of a task's chat is: the user's in its thread as a chat's, and a
// run's, Run now's too, unless the run was quiet or was Studio's /compact (the caller asks
// heartbeat.Service.TurnEnded first).
func (s *Service) TurnEnded(c store.Chat, t store.ChatTurn, _ bool) {
	if t.StopReason != acp.StopEndTurn || c.Heartbeat && !c.RoutineThread() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if c.Heartbeat {
		if run, err := s.Store.RunTurn(ctx, c.ID, t.ID); err != nil || run {
			return
		}
	}
	st, err := s.Settings(ctx, c.EnvironmentID)
	if err != nil || !st.On() || !st.Tells(KindFinished) {
		return
	}
	who := ""
	if s.Who != nil {
		who = s.Who(ctx, c.EnvironmentID, c.SandboxID)
	}
	s.Add(c.EnvironmentID, Item{Kind: KindFinished, Text: FinishedLine(who, c.Title), Link: "/e/" + c.EnvironmentID + "/chats/" + c.ID})
}

// FinishedLine says that a chat's turn ended: `Iris (web-app) finished: “Fix coupon rounding”.`
func FinishedLine(who, title string) string {
	if who == "" {
		who = "A chat"
	}
	title = strings.Join(strings.Fields(title), " ")
	if title == "" {
		return who + " finished its turn."
	}
	return who + " finished: “" + clip(title, 120) + "”."
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return strings.TrimSpace(string(r[:n-1])) + "…"
}

// Add queues an item for its environment's channel. It goes after Gather with whatever else
// came by then, or once the limit of messages a minute leaves room.
func (s *Service) Add(env string, it Item) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.init()
	q := s.queue(env)
	q.items = append(q.items, it)
	if q.timer == nil {
		q.timer = time.AfterFunc(s.gather(), func() { s.flush(env) })
	}
}

func (s *Service) queue(env string) *queue {
	q := s.queues[env]
	if q == nil {
		q = &queue{}
		s.queues[env] = q
	}
	return q
}

// flush sends what waits for env, or waits for room.
func (s *Service) flush(env string) {
	s.mu.Lock()
	q := s.queue(env)
	q.timer = nil
	now := time.Now()
	if wait := q.room(now, s.perMinute()); wait > 0 {
		if len(q.items) > 0 {
			q.timer = time.AfterFunc(wait, func() { s.flush(env) })
		}
		s.mu.Unlock()
		return
	}
	items := q.items
	q.items = nil
	if len(items) == 0 {
		s.mu.Unlock()
		return
	}
	q.sent = append(q.sent, now)
	s.mu.Unlock()
	text, path := Batch(items, "/e/"+env)
	s.deliver(env, Message{Text: text, Link: s.link(path)}, true)
}

// deliver sends m with the environment's settings now, and tries once more after RetryAfter
// when retry is set and it failed.
func (s *Service) deliver(env string, m Message, retry bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	st, err := s.Settings(ctx, env)
	if err != nil || !st.On() {
		return // turned off since
	}
	res, err := s.send(ctx, env, st, m)
	at := time.Now()
	stat := Status{LastAt: &at, OK: err == nil && res.OK}
	switch {
	case err != nil:
		stat.Error = err.Error()
	case !res.OK:
		stat.Error = res.Error
	}
	s.setStatus(env, stat)
	if stat.OK {
		return
	}
	s.log().Warn("notify: message not sent", "env", env, "mcp", st.MCPID, "tool", st.Tool, "err", stat.Error, "again", retry)
	if !retry {
		return
	}
	time.AfterFunc(s.retryAfter(), func() {
		s.mu.Lock()
		q := s.queue(env)
		now := time.Now()
		if q.room(now, s.perMinute()) > 0 {
			s.mu.Unlock()
			return // the limit is used up: the next message says what waits
		}
		q.sent = append(q.sent, now)
		s.mu.Unlock()
		s.deliver(env, m, false)
	})
}

// queue is what waits for an environment's channel, and when it was last sent to.
type queue struct {
	items []Item
	sent  []time.Time // within the last minute
	timer *time.Timer
}

// room is how long until the limit of messages a minute lets one more go; 0 is now.
func (q *queue) room(now time.Time, perMinute int) time.Duration {
	keep := q.sent[:0]
	for _, t := range q.sent {
		if now.Sub(t) < time.Minute {
			keep = append(keep, t)
		}
	}
	q.sent = keep
	if len(q.sent) < perMinute {
		return 0
	}
	return q.sent[0].Add(time.Minute).Sub(now)
}

// Batch is the message for items that go together: the first item's line, and how many more
// wait, with the first one's link alone or home's for several.
func Batch(items []Item, home string) (text, path string) {
	if len(items) == 0 {
		return "", home
	}
	first := items[0]
	if len(items) == 1 {
		return first.Text, first.Link
	}
	more := len(items) - 1
	requests := true
	for _, it := range items[1:] {
		if it.Kind == KindFinished {
			requests = false
		}
	}
	tail := fmt.Sprintf("%d more requests wait.", more)
	switch {
	case requests && more == 1:
		tail = "1 more request waits."
	case !requests && more == 1:
		tail = "1 more thing to see."
	case !requests:
		tail = fmt.Sprintf("%d more things to see.", more)
	}
	return first.Text + " " + tail, home
}
