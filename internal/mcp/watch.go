package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Watches (docs/design/mcp-scripting.md#watches): `studio mcp watch` has Studio call a read
// tool of a server on the host, every so often, until its answer changes from the first one,
// or a jq condition holds. Then the `--wait` command that started it prints the answer, or,
// with none waiting, Studio writes into the chat that started it, as Lead's plans do. Watches
// live in the database, so a restart resumes them; their calls pass the limits like any.

const (
	minWatchEvery     = 30 * time.Second
	defaultWatchEvery = 2 * time.Minute
	defaultWatchFor   = time.Hour
	maxWatchFor       = 24 * time.Hour
	// WatchesPerComputer and WatchesPerEnvironment cap the live watches.
	WatchesPerComputer    = 5
	WatchesPerEnvironment = 20
	// watchErrorsToStop is how many errors in a row end a watch.
	watchErrorsToStop = 3
	// maxWatchResult is how much of a fired watch's answer its news carries.
	maxWatchResult = 8 << 10
	maxWatchNote   = 1000
	// keepWatchesFor is how long Studio keeps the watches that ended.
	keepWatchesFor = 7 * 24 * time.Hour
	// watchTick is how often Studio looks for watches whose call is due.
	watchTick = 5 * time.Second
)

// KindWatch is the card a watch of a tool at Review raises: one for the whole watch, after
// which its calls run without cards of their own.
const KindWatch = "mcp.watch"

// KindWatched records what became of a watch, for Activity: started, fired, stopped, expired
// or failed. With no chat to tell, a watch that fired or failed is a card on Home instead.
const KindWatched = "mcp.watched"

// Events of a watch, in an mcp.watched record.
const (
	WatchStarted = "started"
	WatchFiredEv = "fired"
	WatchStopEv  = "stopped"
	WatchExpEv   = "expired"
	WatchFailEv  = "failed"
)

// What became of an mcp.watch card.
const (
	WatchAllowed   = "allowed"
	WatchRefused   = "refused"
	WatchDismissed = "dismissed"
)

// WatchPayload is what an mcp.watch card shows, and an mcp.watched record.
type WatchPayload struct {
	WatchID      string          `json:"watchId"`
	MCPID        string          `json:"mcpId"`
	Slug         string          `json:"mcp" doc:"The server's slug"`
	Title        string          `json:"title"`
	SandboxID    string          `json:"sandboxId"`
	Computer     string          `json:"computer"`
	Teammate     string          `json:"teammate,omitempty"`
	Tool         string          `json:"tool"`
	Arguments    json.RawMessage `json:"arguments,omitempty"`
	EverySeconds int             `json:"everySeconds"`
	ForSeconds   int             `json:"forSeconds"`
	Select       string          `json:"select,omitempty"`
	Until        string          `json:"until,omitempty"`
	Note         string          `json:"note,omitempty"`
	ChatID       string          `json:"chatId,omitempty"`
	// Event is an mcp.watched record's.
	Event  string `json:"event,omitempty" enum:"started,fired,stopped,expired,failed"`
	Result string `json:"result,omitempty" doc:"What it fired with, cut to about 8 KB"`
	Reason string `json:"reason,omitempty" doc:"Why it ended, when it didn't fire"`
	// Delivered says where a fired or failed watch's news went.
	Delivered string `json:"delivered,omitempty" enum:"wait,chat,home"`
	// State is an mcp.watch card's, once decided.
	State string `json:"state,omitempty" enum:"allowed,refused,dismissed"`
}

// ReadWatch decodes an mcp.watch card or an mcp.watched record.
func ReadWatch(a store.Approval) (*WatchPayload, error) {
	var p WatchPayload
	if err := json.Unmarshal(a.Payload, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

// WatchFrom is what a watch's news says it is from, for the chat.
type WatchFrom struct {
	ID     string
	Server string
	Tool   string
	Event  string
}

// Messenger writes a watch's news into a chat: after the turn that runs, starting the computer
// if it is off, as Lead's plans write.
type Messenger interface {
	SendWatchNews(ctx context.Context, env, chatID, text string, from WatchFrom) error
}

// SetMessenger gives the service what writes into chats, once the API server is up.
func (s *Service) SetMessenger(m Messenger) { s.watches.messenger.Store(&m) }

func (s *Service) messenger() Messenger {
	if p := s.watches.messenger.Load(); p != nil {
		return *p
	}
	return nil
}

// watchState is the watches in flight, and who waits for them.
type watchState struct {
	mu sync.Mutex
	// running is the watches whose call runs now.
	running map[string]bool
	// ended is closed when a watch ends, for the commands that wait for it.
	ended map[string]chan struct{}
	// waiters counts the commands that wait for a watch now; left is when the last one left,
	// as a command asks again at once.
	waiters map[string]int
	left    map[string]time.Time
	wg      sync.WaitGroup
	// messenger writes the news into chats (SetMessenger).
	messenger atomic.Pointer[Messenger]
	// waitFor is how long one wait of a command lasts (its call has two minutes);
	// newsGrace how long a fired watch's news waits for a command between its waits.
	waitFor, newsGrace time.Duration
}

func (w *watchState) endedCh(id string) chan struct{} {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.ended == nil {
		w.ended = map[string]chan struct{}{}
	}
	ch := w.ended[id]
	if ch == nil {
		ch = make(chan struct{})
		w.ended[id] = ch
	}
	return ch
}

func (w *watchState) closeEnded(id string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if ch := w.ended[id]; ch != nil {
		close(ch)
		delete(w.ended, id)
	}
}

func (w *watchState) wait(id string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.waiters == nil {
		w.waiters, w.left = map[string]int{}, map[string]time.Time{}
	}
	w.waiters[id]++
}

func (w *watchState) leave(id string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.waiters[id]--; w.waiters[id] <= 0 {
		delete(w.waiters, id)
		w.left[id] = time.Now()
	}
}

// waiting says whether a command waits for the watch, or left within the grace and may ask
// again.
func (w *watchState) waiting(id string, grace time.Duration) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.waiters[id] > 0 || time.Since(w.left[id]) < grace
}

func (w *watchState) start(id string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.running == nil {
		w.running = map[string]bool{}
	}
	if w.running[id] {
		return false
	}
	w.running[id] = true
	return true
}

func (w *watchState) done(id string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.running, id)
}

func (s *Service) watchWaitFor() time.Duration {
	if s.watches.waitFor > 0 {
		return s.watches.waitFor
	}
	return 90 * time.Second
}

func (s *Service) newsGrace() time.Duration {
	if s.watches.newsGrace > 0 {
		return s.watches.newsGrace
	}
	return 3 * time.Second
}

// ScriptWatch is a watch as `studio mcp watches` and the API list it.
type ScriptWatch struct {
	store.MCPWatch
	Server   string `json:"server" doc:"The MCP server's slug"`
	Title    string `json:"title" doc:"The MCP server's title"`
	Computer string `json:"computer" doc:"The computer whose agent started it"`
}

// WatchAnswer is what mcp_watch answers.
type WatchAnswer struct {
	Status   string       `json:"status" doc:"watching, awaiting approval, or invalid (a usage error)"`
	Watch    *ScriptWatch `json:"watch,omitempty"`
	Approval string       `json:"approval,omitempty"`
	Message  string       `json:"message,omitempty"`
}

func (s *Service) watchView(ctx context.Context, w store.MCPWatch) ScriptWatch {
	v := ScriptWatch{MCPWatch: w}
	if m, err := s.Store.MCPServer(ctx, w.EnvironmentID, w.MCPID); err == nil {
		v.Server, v.Title = m.Slug, m.Title
	}
	if sb, err := s.Store.LookupSandbox(ctx, w.SandboxID); err == nil {
		v.Computer = sb.Name
	}
	return v
}

// scriptWatch is mcp_watch: it starts a watch, after the Scripting switch and, for a tool at
// Review, the user's card.
func (s *Service) scriptWatch(ctx context.Context, sb store.Sandbox, params json.RawMessage) (any, error) {
	var in struct {
		Server       string          `json:"server"`
		Tool         string          `json:"tool"`
		Arguments    json.RawMessage `json:"arguments"`
		EverySeconds int             `json:"everySeconds"`
		ForSeconds   int             `json:"forSeconds"`
		Select       string          `json:"select"`
		Until        string          `json:"until"`
		Note         string          `json:"note"`
	}
	if err := json.Unmarshal(params, &in); err != nil {
		return nil, integrations.ToolError("invalid arguments: %v", err)
	}
	usage := func(format string, args ...any) (any, error) {
		return WatchAnswer{Status: "invalid", Message: fmt.Sprintf(format, args...)}, nil
	}
	every, dur := time.Duration(in.EverySeconds)*time.Second, time.Duration(in.ForSeconds)*time.Second
	if every == 0 {
		every = defaultWatchEvery
	}
	if dur == 0 {
		dur = defaultWatchFor
	}
	switch {
	case every < minWatchEvery:
		return usage("--every is at least %s", minWatchEvery)
	case dur > maxWatchFor:
		return usage("--for is at most %s", maxWatchFor)
	case dur < every:
		return usage("--for is shorter than --every, so the watch would end after its first call")
	case utf8.RuneCountInString(in.Note) > maxWatchNote:
		return usage("--note is longer than %d characters", maxWatchNote)
	}
	if _, err := compileCondition(in.Select, in.Until); err != nil {
		return usage("%v", err)
	}
	if len(in.Arguments) == 0 || string(in.Arguments) == "null" {
		in.Arguments = json.RawMessage("{}")
	}
	if err := checkArgs(in.Arguments); err != nil {
		return nil, toolErr(err)
	}
	m, t, err := s.scriptTarget(ctx, sb, in.Server, in.Tool)
	if err != nil {
		return nil, err
	}
	if !readOnly(t.Def) {
		return nil, integrations.ToolError("Only read tools can be watched: %s doesn't say it only reads (readOnlyHint), so each of its calls "+
			"could change something. Call it with `studio mcp %s %s` instead.", t.Name, m.Slug, t.Name)
	}
	if !m.Scripting {
		g, err := s.requestScripting(ctx, sb, m, "watch", t.Name)
		if err != nil {
			return nil, err
		}
		if g != nil {
			if g.kind == gateWaiting {
				return WatchAnswer{Status: "awaiting approval", Approval: g.approval, Message: g.message +
					" Start the watch again once the user allows it, or with --wait to wait for them."}, nil
			}
			return nil, integrations.ToolError("%s", g.message)
		}
	}
	now := s.now()
	w := store.MCPWatch{ID: store.NewID(), EnvironmentID: sb.EnvironmentID, SandboxID: sb.ID, MCPID: m.ID, Tool: t.Name, Arguments: in.Arguments,
		EverySeconds: int(every / time.Second), EndsAt: now.Add(dur), Select: strings.TrimSpace(in.Select), Until: strings.TrimSpace(in.Until),
		Note: strings.TrimSpace(in.Note), ChatID: agentproto.CallerChat(ctx), State: store.WatchActive, NextAt: now, CreatedAt: now}
	review := t.Policy == store.MCPReview
	if review {
		w.State, w.NextAt = store.WatchPending, time.Time{}
	}
	if err := s.Store.CreateMCPWatch(ctx, w, WatchesPerComputer, WatchesPerEnvironment); err != nil {
		var capped *store.WatchCapError
		if errors.As(err, &capped) {
			return nil, integrations.ToolError("%s: `studio mcp watches` lists them, `studio mcp watch stop <id>` stops one.", capped.Error())
		}
		return nil, err
	}
	p := s.watchPayload(ctx, sb, m, w)
	if review {
		raw, err := json.Marshal(p)
		if err != nil {
			return nil, err
		}
		a, _, err := s.Store.RequestApproval(ctx, store.Approval{EnvironmentID: sb.EnvironmentID, SandboxID: sb.ID, Kind: KindWatch,
			Subject: "watch " + w.ID, Payload: raw})
		if err != nil {
			return nil, err
		}
		if err := s.Store.SetMCPWatchApproval(ctx, w.ID, a.ID); err != nil {
			return nil, err
		}
		w.ApprovalID = a.ID
		s.publishApproval(sb.EnvironmentID, a.ID, sb.ID)
		s.publish(sb.EnvironmentID, m.ID)
		v := s.watchView(ctx, w)
		return WatchAnswer{Status: "awaiting approval", Watch: &v, Approval: a.ID, Message: fmt.Sprintf("Waiting for the user: %s is at Review, "+
			"so Studio asked the user for the whole watch (approval %s). Once they allow it, it runs and its news comes to this chat; "+
			"`studio wait %s` waits for their answer.", t.Name, a.ID, a.ID)}, nil
	}
	s.recordWatch(ctx, w, p, WatchStarted)
	s.publish(sb.EnvironmentID, m.ID)
	v := s.watchView(ctx, w)
	return WatchAnswer{Status: "watching", Watch: &v, Message: watchingMessage(w, m)}, nil
}

func watchingMessage(w store.MCPWatch, m store.MCPServer) string {
	news := "its news comes to this chat"
	if w.ChatID == "" {
		news = "its news shows on the user's Home, as no chat started it"
	}
	what := "until its answer changes"
	if w.Until != "" {
		what = "until --until holds"
	}
	return fmt.Sprintf("Watch %s: Studio calls %s of %s every %s %s, until %s at the latest; %s. "+
		"`studio mcp watch stop %s` stops it.", w.ID, w.Tool, m.Slug, time.Duration(w.EverySeconds)*time.Second, what,
		w.EndsAt.Local().Format("15:04"), news, w.ID)
}

func (s *Service) watchPayload(ctx context.Context, sb store.Sandbox, m store.MCPServer, w store.MCPWatch) WatchPayload {
	return WatchPayload{WatchID: w.ID, MCPID: m.ID, Slug: m.Slug, Title: m.Title, SandboxID: sb.ID, Computer: sb.Name, Teammate: s.teammateName(ctx, sb),
		Tool: w.Tool, Arguments: w.Arguments, EverySeconds: w.EverySeconds, ForSeconds: int(w.EndsAt.Sub(w.CreatedAt) / time.Second),
		Select: w.Select, Until: w.Until, Note: w.Note, ChatID: w.ChatID, Result: w.Result, Reason: w.Reason, Delivered: w.Delivered}
}

// payloadOf is a watch's payload, its server and computer looked up; with either gone, what
// the watch itself says.
func (s *Service) payloadOf(ctx context.Context, w store.MCPWatch) WatchPayload {
	sb, err := s.Store.LookupSandbox(ctx, w.SandboxID)
	if err != nil {
		sb = store.Sandbox{ID: w.SandboxID, EnvironmentID: w.EnvironmentID}
	}
	m, err := s.Store.MCPServer(ctx, w.EnvironmentID, w.MCPID)
	if err != nil {
		m = store.MCPServer{ID: w.MCPID, EnvironmentID: w.EnvironmentID}
	}
	return s.watchPayload(ctx, sb, m, w)
}

// recordWatch records a watch's event for Activity.
func (s *Service) recordWatch(ctx context.Context, w store.MCPWatch, p WatchPayload, event string) {
	p.Event = event
	raw, err := json.Marshal(p)
	if err != nil {
		return
	}
	status := store.StatusApproved
	switch event {
	case WatchStopEv, WatchExpEv:
		status = store.StatusDismissed
	case WatchFailEv:
		status = store.StatusDenied
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if _, err := s.Store.RecordDecided(ctx, store.Approval{EnvironmentID: w.EnvironmentID, SandboxID: w.SandboxID, Kind: KindWatched,
		Subject: w.ID + " " + event, Payload: raw}, status, ""); err != nil {
		s.log().Warn("recording an MCP watch", "watch", w.ID, "err", err)
		return
	}
	s.publishApproval(w.EnvironmentID, "", w.SandboxID)
}

// ownWatch is a watch of the computer's, by the ID a command gives.
func (s *Service) ownWatch(ctx context.Context, sb store.Sandbox, params json.RawMessage) (store.MCPWatch, bool, error) {
	var in struct {
		Watch string `json:"watch"`
		Wait  bool   `json:"wait"`
	}
	if err := json.Unmarshal(params, &in); err != nil {
		return store.MCPWatch{}, false, integrations.ToolError("invalid arguments: %v", err)
	}
	w, err := s.Store.MCPWatch(ctx, sb.EnvironmentID, strings.TrimSpace(in.Watch))
	if errors.Is(err, store.ErrNotFound) || err == nil && w.SandboxID != sb.ID {
		return w, false, integrations.ToolError("this computer has no watch %q; `studio mcp watches` lists them", in.Watch)
	}
	return w, in.Wait, err
}

// scriptWatchStatus is mcp_watch_status: how a watch stands. With wait, it waits up to
// watchWaitFor for it to end; a fired or failed watch's news then goes to this command
// rather than the chat.
func (s *Service) scriptWatchStatus(ctx context.Context, sb store.Sandbox, params json.RawMessage) (any, error) {
	w, wait, err := s.ownWatch(ctx, sb, params)
	if err != nil {
		return nil, err
	}
	if wait && w.Live() {
		ended := s.watches.endedCh(w.ID)
		s.watches.wait(w.ID)
		// The watch may have ended between the read and the channel.
		if cur, err := s.Store.MCPWatch(ctx, w.EnvironmentID, w.ID); err == nil && cur.Live() {
			t := time.NewTimer(s.watchWaitFor())
			select {
			case <-ended:
			case <-t.C:
			case <-ctx.Done():
			}
			t.Stop()
		}
		if w, err = s.Store.MCPWatch(ctx, w.EnvironmentID, w.ID); err != nil {
			s.watches.leave(w.ID)
			return nil, err
		}
		if w.State == store.WatchFired || w.State == store.WatchFailed {
			if ok, _ := s.Store.ClaimMCPWatchNews(ctx, w.ID, store.WatchToWait); ok {
				w.Delivered = store.WatchToWait
			}
		}
		s.watches.leave(w.ID)
	}
	return s.watchView(ctx, w), nil
}

// scriptWatches is mcp_watches: the computer's watches, live ones first.
func (s *Service) scriptWatches(ctx context.Context, sb store.Sandbox, _ json.RawMessage) (any, error) {
	list, err := s.Store.MCPWatches(ctx, sb.EnvironmentID, store.WatchFilter{SandboxID: sb.ID}, 50)
	if err != nil {
		return nil, err
	}
	out := []ScriptWatch{}
	for _, w := range list {
		out = append(out, s.watchView(ctx, w))
	}
	return map[string]any{"watches": out}, nil
}

// scriptWatchStop is mcp_watch_stop: the agent stops a watch of its computer's.
func (s *Service) scriptWatchStop(ctx context.Context, sb store.Sandbox, params json.RawMessage) (any, error) {
	w, _, err := s.ownWatch(ctx, sb, params)
	if err != nil {
		return nil, err
	}
	if !w.Live() {
		return nil, integrations.ToolError("watch %s ended already: %s", w.ID, w.State)
	}
	if err := s.endWatch(ctx, w, store.WatchStopped, "the agent stopped it", "", runOf(w)); err != nil {
		return nil, err
	}
	return map[string]any{"stopped": w.ID}, nil
}

// StopWatch stops a watch for the user.
func (s *Service) StopWatch(ctx context.Context, envID, id string) (store.MCPWatch, error) {
	w, err := s.Store.MCPWatch(ctx, envID, id)
	if err != nil {
		return w, err
	}
	if w.Live() {
		if err := s.endWatch(ctx, w, store.WatchStopped, "the user stopped it", "", runOf(w)); err != nil {
			return w, err
		}
	}
	return s.Store.MCPWatch(ctx, envID, id)
}

// Watches lists an environment's watches for the API: of a computer, of a server, or all.
func (s *Service) Watches(ctx context.Context, envID string, f store.WatchFilter, limit int) ([]ScriptWatch, error) {
	list, err := s.Store.MCPWatches(ctx, envID, f, limit)
	if err != nil {
		return nil, err
	}
	out := []ScriptWatch{}
	for _, w := range list {
		out = append(out, s.watchView(ctx, w))
	}
	return out, nil
}

func runOf(w store.MCPWatch) store.WatchRun {
	return store.WatchRun{Calls: w.Calls, Errors: w.Errors, LastError: w.LastError, Baseline: w.Baseline, LastAt: w.LastAt, NextAt: w.NextAt}
}

// endWatch ends a live watch as state, for reason, or fired with result, and records it. Its
// card, if one still waits, closes; a fired or failed watch's news goes out.
func (s *Service) endWatch(ctx context.Context, w store.MCPWatch, state, reason, result string, run store.WatchRun) error {
	ended, err := s.Store.EndMCPWatch(ctx, w.ID, state, reason, result, run, s.now())
	if err != nil || !ended {
		return err
	}
	w.State, w.Reason, w.Result = state, reason, result
	w.Calls, w.Errors, w.LastError = max(w.Calls, run.Calls), run.Errors, run.LastError
	if w.ApprovalID != "" {
		s.closeWatchCard(ctx, w)
	}
	p := s.payloadOf(ctx, w)
	switch state {
	case store.WatchStopped:
		s.recordWatch(ctx, w, p, WatchStopEv)
	case store.WatchExpired:
		s.recordWatch(ctx, w, p, WatchExpEv)
	}
	s.watches.closeEnded(w.ID)
	s.publish(w.EnvironmentID, w.MCPID)
	if state == store.WatchFired || state == store.WatchFailed {
		s.watches.wg.Go(func() { s.deliverNews(w, p) })
	}
	return nil
}

// closeWatchCard dismisses a watch's card that still waits, as the watch ended without it.
func (s *Service) closeWatchCard(ctx context.Context, w store.MCPWatch) {
	a, err := s.Store.Approval(ctx, w.EnvironmentID, w.ApprovalID)
	if err != nil || a.Status != store.StatusPending {
		return
	}
	p, err := ReadWatch(a)
	if err != nil {
		return
	}
	p.State = WatchDismissed
	raw, err := json.Marshal(p)
	if err != nil {
		return
	}
	if err := s.Store.DecideApprovalPayload(ctx, a.EnvironmentID, a.ID, store.StatusDismissed, raw); err == nil {
		s.publishApproval(a.EnvironmentID, a.ID, a.SandboxID)
		s.settled(a.ID)
	}
}

// deliverNews sends a fired or failed watch's news where it goes: to the --wait command that
// waits for it, else into the chat that started it, else onto Home.
func (s *Service) deliverNews(w store.MCPWatch, p WatchPayload) {
	if s.watches.waiting(w.ID, s.newsGrace()) {
		time.Sleep(s.newsGrace())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	event := WatchFiredEv
	if w.State == store.WatchFailed {
		event = WatchFailEv
	}
	to := store.WatchToChat
	if w.ChatID == "" || s.messenger() == nil {
		to = store.WatchToHome
	}
	ok, err := s.Store.ClaimMCPWatchNews(ctx, w.ID, to)
	if err != nil {
		s.log().Warn("delivering an MCP watch's news", "watch", w.ID, "err", err)
		return
	}
	if !ok {
		// The --wait command took it.
		p.Delivered = store.WatchToWait
		s.recordWatch(ctx, w, p, event)
		return
	}
	if to == store.WatchToChat {
		err := s.messenger().SendWatchNews(ctx, w.EnvironmentID, w.ChatID, newsText(w, p), WatchFrom{ID: w.ID, Server: p.Slug, Tool: w.Tool, Event: event})
		if err == nil {
			p.Delivered = store.WatchToChat
			s.recordWatch(ctx, w, p, event)
			return
		}
		s.log().Warn("writing an MCP watch's news into its chat", "watch", w.ID, "chat", w.ChatID, "err", err)
		p.Reason = strings.TrimSpace(p.Reason + " Studio couldn't write into its chat: " + err.Error())
		if err := s.Store.MoveMCPWatchNews(ctx, w.ID, store.WatchToChat, store.WatchToHome); err != nil {
			s.log().Warn("delivering an MCP watch's news", "watch", w.ID, "err", err)
		}
		s.publish(w.EnvironmentID, w.MCPID)
	}
	s.homeCard(ctx, w, p, event)
}

// homeCard shows a watch's news on Home, for a watch no chat started or whose chat Studio
// couldn't write into.
func (s *Service) homeCard(ctx context.Context, w store.MCPWatch, p WatchPayload, event string) {
	p.Event, p.Delivered = event, store.WatchToHome
	raw, err := json.Marshal(p)
	if err != nil {
		return
	}
	a, _, err := s.Store.RequestApproval(ctx, store.Approval{EnvironmentID: w.EnvironmentID, SandboxID: w.SandboxID, Kind: KindWatched,
		Subject: w.ID + " " + event, Payload: raw})
	if err != nil {
		s.log().Warn("showing an MCP watch's news on Home", "watch", w.ID, "err", err)
		return
	}
	s.publishApproval(w.EnvironmentID, a.ID, w.SandboxID)
}

// newsText is the message a watch's news is in its chat.
func newsText(w store.MCPWatch, p WatchPayload) string {
	var b strings.Builder
	if w.State == store.WatchFailed {
		fmt.Fprintf(&b, "Studio stopped your watch %s of `%s` on %s: %s", w.ID, w.Tool, p.Slug, w.Reason)
	} else {
		how := "its answer changed"
		if w.Until != "" {
			how = "--until held"
		}
		fmt.Fprintf(&b, "Your watch %s of `%s` on %s fired: %s.", w.ID, w.Tool, p.Slug, how)
	}
	if w.Note != "" {
		fmt.Fprintf(&b, "\n\nYour note: %s", w.Note)
	}
	if w.Result != "" {
		fence := "```"
		for strings.Contains(w.Result, fence) {
			fence += "`"
		}
		fmt.Fprintf(&b, "\n\n%s\n%s\n%s", fence, w.Result, fence)
	}
	if w.State == store.WatchFired {
		b.WriteString("\n\nIt ended; `studio mcp watch` starts another.")
	}
	return b.String()
}

// cut is a watch's result as its news carries it: at most maxWatchResult bytes.
func cut(s string) string {
	if len(s) <= maxWatchResult {
		return s
	}
	i := maxWatchResult
	for i > 0 && !utf8.RuneStart(s[i]) {
		i--
	}
	return s[:i] + "\n… (cut: the answer is longer)"
}

// runWatches is the job that runs the watches: due calls, and pending ones whose time ran out.
func (s *Service) runWatches(ctx context.Context) error {
	list, err := s.Store.LiveMCPWatches(ctx)
	if err != nil {
		return err
	}
	now := s.now()
	for _, w := range list {
		switch {
		case w.State == store.WatchPending && !now.Before(w.EndsAt):
			if err := s.endWatch(ctx, w, store.WatchExpired, "the user didn't answer its card in time", "", runOf(w)); err != nil {
				s.log().Warn("ending an MCP watch", "watch", w.ID, "err", err)
			}
		case w.State == store.WatchActive && !now.Before(w.NextAt):
			if !s.watches.start(w.ID) {
				continue
			}
			s.watches.wg.Go(func() {
				defer s.watches.done(w.ID)
				s.tickWatch(ctx, w)
			})
		}
	}
	return nil
}

// tickWatch makes one call of a watch and judges its answer.
func (s *Service) tickWatch(ctx context.Context, w store.MCPWatch) {
	if err := s.tick(ctx, w); err != nil && ctx.Err() == nil {
		s.log().Warn("running an MCP watch", "watch", w.ID, "err", err)
	}
}

func (s *Service) tick(ctx context.Context, w store.MCPWatch) error {
	now := s.now()
	run := runOf(w)
	if !now.Before(w.EndsAt) {
		return s.endWatch(ctx, w, store.WatchExpired, "its time ran out", "", run)
	}
	sb, err := s.Store.LookupSandbox(ctx, w.SandboxID)
	if errors.Is(err, store.ErrNotFound) {
		return nil // deleted with its watches
	}
	if err != nil {
		return err
	}
	m, err := s.Store.MCPServer(ctx, w.EnvironmentID, w.MCPID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	t, reason, err := s.watchBlocked(ctx, sb, m, w)
	if err != nil {
		return err
	}
	if reason != "" {
		return s.endWatch(ctx, w, store.WatchStopped, reason, "", run)
	}
	run.LastAt, run.NextAt = now, now.Add(time.Duration(w.EverySeconds)*time.Second)
	if run.NextAt.After(w.EndsAt) {
		run.NextAt = w.EndsAt
	}
	failed := func(msg string) error {
		run.Errors, run.LastError = w.Errors+1, msg
		if run.Errors >= watchErrorsToStop {
			return s.endWatch(ctx, w, store.WatchFailed, fmt.Sprintf("%d errors in a row, the last: %s", run.Errors, msg), "", run)
		}
		return s.Store.RecordMCPWatchRun(ctx, w.ID, run)
	}
	if err := usable(m); err != nil {
		return failed(err.Error())
	}
	cond, err := compileCondition(w.Select, w.Until)
	if err != nil {
		return failed(err.Error())
	}
	g, err := s.checkLimits(ctx, sb, m, t)
	if err != nil {
		return err
	}
	if g != nil {
		// A limit skips this round, and the daily cap's card waits for the user: no error.
		s.logCall(m, sb, t.Name, w.Arguments, "limit", "limited", 0)
		run.LastAt = w.LastAt
		return s.Store.RecordMCPWatchRun(ctx, w.ID, run)
	}
	run.Calls = w.Calls + 1
	start := time.Now()
	res, err := s.callUpstream(ctx, m, sb.ID, t.Name, t.Hash, w.Arguments)
	if err != nil {
		s.logCall(m, sb, t.Name, w.Arguments, "watch", "error", time.Since(start))
		return failed(studioMessage(s.upstreamError(m, err)))
	}
	if res.IsError {
		s.logCall(m, sb, t.Name, w.Arguments, "watch", "error", time.Since(start))
		return failed(firstLineOf(resultText(res)))
	}
	s.logCall(m, sb, t.Name, w.Arguments, "watch", "ok", time.Since(start))
	d, err := cond.judge(ctx, res)
	if err != nil {
		return failed(err.Error())
	}
	run.Errors, run.LastError = 0, ""
	fired := d.fired
	if w.Until == "" {
		if w.Baseline == "" {
			run.Baseline = d.key
		} else {
			fired = d.key != w.Baseline
		}
	}
	if fired {
		return s.endWatch(ctx, w, store.WatchFired, "", cut(shown(d.value)), run)
	}
	return s.Store.RecordMCPWatchRun(ctx, w.ID, run)
}

// studioMessage is an error as the agent reads it, without the JSON-RPC wrapping.
func studioMessage(err error) string {
	if te := toolErr(err); te != nil {
		return te.Error()
	}
	return ""
}

func firstLineOf(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 300 {
		s = cut(s[:300])
	}
	if s == "" {
		return "the tool answered with an error"
	}
	return s
}

// watchBlocked says why a watch may not run any more, if so: the user took the server from the
// computer, turned Scripting off, or turned its tool off or to Review since.
func (s *Service) watchBlocked(ctx context.Context, sb store.Sandbox, m store.MCPServer, w store.MCPWatch) (store.MCPTool, string, error) {
	if !m.Scripting {
		return store.MCPTool{}, fmt.Sprintf("Scripting was turned off for %s", m.Slug), nil
	}
	if got, err := s.assigned(ctx, sb, m.Slug); err != nil || got.ID != m.ID {
		return store.MCPTool{}, fmt.Sprintf("%s was taken from this computer", m.Slug), nil
	}
	t, err := s.Store.MCPTool(ctx, m.ID, w.Tool)
	if errors.Is(err, store.ErrNotFound) || err == nil && t.State == store.MCPToolRemoved {
		return t, fmt.Sprintf("%s no longer lists %s", m.Slug, w.Tool), nil
	}
	if err != nil {
		return t, "", err
	}
	switch {
	case t.Policy == store.MCPOff:
		return t, fmt.Sprintf("the user turned %s off", t.Name), nil
	case t.State == store.MCPToolChanged:
		return t, fmt.Sprintf("%s's definition changed", t.Name), nil
	case !readOnly(t.Def):
		return t, fmt.Sprintf("%s no longer says it only reads", t.Name), nil
	case t.Policy == store.MCPReview && w.ApprovalID == "":
		return t, fmt.Sprintf("the user put %s at Review: start the watch again to ask them", t.Name), nil
	}
	return t, "", nil
}

// sweepWatches ends the live watches of a server that may not run any more, after a change
// of its computers, its Scripting or its tools.
func (s *Service) sweepWatches(ctx context.Context, envID, mcpID string) {
	list, err := s.Store.MCPWatches(ctx, envID, store.WatchFilter{MCPID: mcpID, Live: true}, WatchesPerEnvironment*2)
	if err != nil || len(list) == 0 {
		return
	}
	m, err := s.Store.MCPServer(ctx, envID, mcpID)
	if err != nil {
		return
	}
	for _, w := range list {
		sb, err := s.Store.LookupSandbox(ctx, w.SandboxID)
		if err != nil {
			continue
		}
		if _, reason, err := s.watchBlocked(ctx, sb, m, w); err == nil && reason != "" {
			if err := s.endWatch(ctx, w, store.WatchStopped, reason, "", runOf(w)); err != nil {
				s.log().Warn("ending an MCP watch", "watch", w.ID, "err", err)
			}
		}
	}
}

// endWatchesOf ends a server's live watches, as it goes.
func (s *Service) endWatchesOf(ctx context.Context, m store.MCPServer, reason string) {
	list, err := s.Store.MCPWatches(ctx, m.EnvironmentID, store.WatchFilter{MCPID: m.ID, Live: true}, WatchesPerEnvironment*2)
	if err != nil {
		return
	}
	for _, w := range list {
		if err := s.endWatch(ctx, w, store.WatchStopped, reason, "", runOf(w)); err != nil {
			s.log().Warn("ending an MCP watch", "watch", w.ID, "err", err)
		}
	}
}

// decideWatch settles an mcp.watch card: Allow starts the watch, whose calls then run without
// cards; Deny or Dismiss ends it.
func (s *Service) decideWatch(ctx context.Context, a store.Approval, d Decision) error {
	p, err := ReadWatch(a)
	if err != nil {
		return fmt.Errorf("mcp.watch card: %w", err)
	}
	var status string
	switch d.Action {
	case Allow:
		status, p.State = store.StatusApproved, WatchAllowed
	case Deny:
		status, p.State = store.StatusDenied, WatchRefused
	case Dismiss:
		status, p.State = store.StatusDismissed, WatchDismissed
	default:
		return fmt.Errorf("%w: %s", ErrAction, d.Action)
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if err := s.Store.DecideApprovalPayload(ctx, a.EnvironmentID, a.ID, status, raw); err != nil {
		return err
	}
	w, err := s.Store.MCPWatch(ctx, a.EnvironmentID, p.WatchID)
	if err == nil && w.State == store.WatchPending {
		if d.Action == Allow {
			if ok, err := s.Store.ActivateMCPWatch(ctx, w.ID, s.now()); err == nil && ok {
				s.recordWatch(ctx, w, *p, WatchStarted)
			}
		} else {
			reason := "the user said no to it"
			if note := strings.TrimSpace(d.Note); note != "" {
				reason += ": " + note
			}
			if _, err := s.Store.EndMCPWatch(ctx, w.ID, store.WatchStopped, reason, "", runOf(w), s.now()); err == nil {
				s.watches.closeEnded(w.ID)
			}
		}
		s.publish(a.EnvironmentID, w.MCPID)
	}
	s.publishApproval(a.EnvironmentID, a.ID, a.SandboxID)
	s.settled(a.ID)
	return nil
}

// watchResult is what approval_status and `studio wait` say of a decided watch card.
func (s *Service) watchResult(ctx context.Context, a store.Approval) (map[string]any, bool, error) {
	if a.Status == store.StatusPending {
		return nil, false, nil
	}
	p, err := ReadWatch(a)
	if err != nil {
		return nil, true, err
	}
	if a.Kind == KindWatched {
		return map[string]any{"status": "seen"}, true, nil
	}
	if a.Status == store.StatusApproved {
		news := "its news comes to the chat that started it"
		if p.ChatID == "" {
			news = "its news shows on the user's Home"
		}
		return map[string]any{"status": WatchAllowed, "watch": p.WatchID, "message": fmt.Sprintf("The user allowed watch %s: it runs, and %s.", p.WatchID, news)}, true, nil
	}
	return map[string]any{"status": WatchRefused, "watch": p.WatchID, "message": fmt.Sprintf("The user said no to watch %s of %s.", p.WatchID, p.Tool)}, true, nil
}

// decideWatched closes a watch's news on Home: Seen.
func (s *Service) decideWatched(ctx context.Context, a store.Approval, d Decision) error {
	if d.Action != Dismiss && d.Action != Allow && d.Action != Deny {
		return fmt.Errorf("%w: %s", ErrAction, d.Action)
	}
	if err := s.Store.DecideApprovalPayload(ctx, a.EnvironmentID, a.ID, store.StatusDismissed, a.Payload); err != nil {
		return err
	}
	s.publishApproval(a.EnvironmentID, a.ID, a.SandboxID)
	s.settled(a.ID)
	return nil
}
