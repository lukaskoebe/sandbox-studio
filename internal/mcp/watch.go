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
	"unicode"
	"unicode/utf8"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/untrusted"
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
	// WatchesPerComputer and WatchesPerEnvironment cap the live watches; WatchesPerHour the
	// watches a computer starts an hour, as each that fires is news for its chat or Home.
	WatchesPerComputer    = 5
	WatchesPerEnvironment = 20
	WatchesPerHour        = 30
	// watchCardFor is how long a watch's card waits for the user; its --for starts on Allow.
	watchCardFor = 24 * time.Hour
	// maxHomeNews is how many watches' news one computer's card on Home keeps.
	maxHomeNews = 20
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
// or failed. With no chat to tell, a watch that fired or failed is news on Home instead: one
// card per computer (subject homeNewsSubject), which gathers its news until the user has
// seen it.
const KindWatched = "mcp.watched"

const homeNewsSubject = "news"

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
	Reason string `json:"reason,omitempty" doc:"Why it ended, when it didn't fire, as its agent reads it"`
	Cause  string `json:"cause,omitempty" enum:"stopped-user,stopped-agent,scripting-off,server-off,unassigned,deleted,tool-off,tool-review,tool-changed,tool-gone,not-read,refused,dismissed,unanswered,time,errors" doc:"Why it ended, for the user's words"`
	// Delivered says where a fired or failed watch's news went.
	Delivered string `json:"delivered,omitempty" enum:"wait,chat,home"`
	// EndedAt is when it ended, for news.
	EndedAt *time.Time `json:"endedAt,omitempty"`
	// State is an mcp.watch card's, once decided.
	State string `json:"state,omitempty" enum:"allowed,refused,dismissed"`
	// Earlier is the computer's news on Home before this one, newest first.
	Earlier []WatchPayload `json:"earlier,omitempty" doc:"On Home, the computer's earlier news the user hasn't seen, newest first"`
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
	// SendDeniedNote writes the user's note on a call they denied into the chat whose agent
	// made it, as their own message: approval is the call's card, title its tool and server.
	SendDeniedNote(ctx context.Context, env, chatID, note, approval, title string) error
	// SendDeclinedNote writes the user's note on a proposal they declined (an MCP server's
	// setup) into the chat it came from, as a declined suggestion's: title is what it proposed.
	SendDeclinedNote(ctx context.Context, env, chatID, note, approval, title string) error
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
	// sending is the watches whose news Studio sends now, and where: a --wait command that
	// asks meanwhile leaves it to them.
	sending map[string]string
	// home serializes the changes of the news cards on Home.
	home sync.Mutex
	// resend sends, once after a start, the news that went nowhere before Studio stopped.
	resend sync.Once
	// waitFor is how long one wait of a command lasts (its call has two minutes);
	// newsGrace how long a fired watch's news waits for a command between its waits.
	waitFor, newsGrace time.Duration
}

// join counts a command that waits for the watch, and returns what is closed when it ends:
// one channel for all of them, kept until the last one leaves.
func (w *watchState) join(id string) chan struct{} {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.ended == nil {
		w.ended, w.waiters, w.left = map[string]chan struct{}{}, map[string]int{}, map[string]time.Time{}
	}
	ch := w.ended[id]
	if ch == nil {
		ch = make(chan struct{})
		w.ended[id] = ch
	}
	w.waiters[id]++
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

func (w *watchState) leave(id string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	now := time.Now()
	if w.waiters[id]--; w.waiters[id] <= 0 {
		delete(w.waiters, id)
		// No command waits on its end now; one that comes makes another.
		delete(w.ended, id)
		w.left[id] = now
	}
	for k, at := range w.left {
		if now.Sub(at) > time.Minute {
			delete(w.left, k)
		}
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
	Status   string       `json:"status" doc:"watching, awaiting approval, limited (too many started this hour), or invalid (a usage error)"`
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
	case in.EverySeconds < 0 || in.ForSeconds < 0:
		return usage("--every and --for are durations, as 2m or 1h")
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
	if strings.TrimSpace(in.Select) != "" || strings.TrimSpace(in.Until) != "" {
		if err := jqUsable(ctx); err != nil {
			var f *jqFault
			if errors.As(err, &f) {
				s.log().Warn("MCP watches can't run --select or --until", "err", f.detail)
			}
			hint := ""
			if err.Error() == jqUpdated {
				hint = " Ask the user to restart Studio."
			}
			return nil, integrations.ToolError("%v, so it can't take --select or --until.%s Without them, a watch fires when the tool's answer changes.", err, hint)
		}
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
	if !countsAsRead(t) {
		return nil, integrations.ToolError("Only read tools can be watched: %s doesn't say it only reads (readOnlyHint), so each of its calls "+
			"could change something. Call it with `studio mcp %s %s` instead. If its calls only read, the user can turn on Treat as read "+
			"for it on the server's page in Studio.", t.Name, m.Slug, t.Name)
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
	d, err := s.decide(ctx, t, in.Arguments)
	if err != nil {
		return nil, toolErr(err)
	}
	if d.denied {
		return nil, integrations.ToolError("%s", deniedByRule(t.Name, *d.rule))
	}
	review := d.policy == store.MCPReview
	if review {
		if last, err := s.Store.LastEndedMCPWatch(ctx, sb.ID, m.ID, t.Name, store.CauseRefused); err == nil && now.Sub(last.EndedAt) < notNowFor {
			msg := fmt.Sprintf("The user said not now to watching %s of %s at %s: don't ask again before %s.", t.Name, m.Slug,
				clockAt(last.EndedAt, now), clockAt(last.EndedAt.Add(notNowFor), now))
			if note := refusedNote(last.Reason); note != "" {
				msg += " Their note: " + note
			}
			return nil, integrations.ToolError("%s", msg)
		}
	}
	w := store.MCPWatch{ID: store.NewID(), EnvironmentID: sb.EnvironmentID, SandboxID: sb.ID, MCPID: m.ID, Tool: t.Name, Arguments: in.Arguments,
		EverySeconds: int(every / time.Second), ForSeconds: int(dur / time.Second), EndsAt: now.Add(dur), Select: strings.TrimSpace(in.Select),
		Until: strings.TrimSpace(in.Until), Note: strings.TrimSpace(in.Note), ChatID: agentproto.CallerChat(ctx), State: store.WatchActive,
		NextAt: now, CreatedAt: now}
	if review {
		// Its time runs from the user's Allow; until then, EndsAt is when the card gives up.
		w.State, w.NextAt, w.EndsAt = store.WatchPending, time.Time{}, now.Add(watchCardFor)
	}
	if err := s.Store.CreateMCPWatch(ctx, w, store.WatchCaps{PerSandbox: WatchesPerComputer, PerEnv: WatchesPerEnvironment, PerHour: WatchesPerHour}); err != nil {
		var capped *store.WatchCapError
		if errors.As(err, &capped) && capped.Hour {
			return WatchAnswer{Status: "limited", Message: fmt.Sprintf("Studio's limit: this computer started %d watches in the last hour. "+
				"Start the next at %s (in %s), or wait on one with --wait instead of starting more.", capped.Max, clockAt(capped.Next, now),
				spell(max(time.Second, capped.Next.Sub(now))))}, nil
		}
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
		news := "its news comes to this chat"
		if w.ChatID == "" {
			news = "its news shows on the user's Home"
		}
		return WatchAnswer{Status: "awaiting approval", Watch: &v, Approval: a.ID, Message: fmt.Sprintf("Waiting for the user: %s is at Review, "+
			"so Studio asked the user for the whole watch (approval %s). Once they allow it, it runs for %s from then and %s; "+
			"`studio wait %s` waits for their answer.", t.Name, a.ID, spell(dur), news, a.ID)}, nil
	}
	s.recordWatch(ctx, w, p, WatchStarted)
	s.publish(sb.EnvironmentID, m.ID)
	v := s.watchView(ctx, w)
	return WatchAnswer{Status: "watching", Watch: &v, Message: watchingMessage(w, m, now)}, nil
}

func watchingMessage(w store.MCPWatch, m store.MCPServer, now time.Time) string {
	news := "its news comes to this chat"
	if w.ChatID == "" {
		news = "its news shows on the user's Home, as no chat started it"
	}
	what := "when its answer changes"
	if w.Until != "" {
		what = "when --until holds"
	}
	return fmt.Sprintf("Watch %s: Studio calls %s of %s every %s. It fires %s, and ends at %s if it hasn't; %s. "+
		"`studio mcp watch stop %s` stops it.", w.ID, w.Tool, m.Slug, spell(time.Duration(w.EverySeconds)*time.Second), what,
		clockAt(w.EndsAt, now), news, w.ID)
}

func (s *Service) watchPayload(ctx context.Context, sb store.Sandbox, m store.MCPServer, w store.MCPWatch) WatchPayload {
	p := WatchPayload{WatchID: w.ID, MCPID: m.ID, Slug: m.Slug, Title: m.Title, SandboxID: sb.ID, Computer: sb.Name, Teammate: s.teammateName(ctx, sb),
		Tool: w.Tool, Arguments: w.Arguments, EverySeconds: w.EverySeconds, ForSeconds: w.ForSeconds, Select: w.Select, Until: w.Until,
		Note: w.Note, ChatID: w.ChatID, Result: w.Result, Reason: w.Reason, Cause: w.Cause, Delivered: w.Delivered}
	if !w.EndedAt.IsZero() {
		p.EndedAt = &w.EndedAt
	}
	return p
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
	if !wait {
		return s.watchView(ctx, w), nil
	}
	id, env := w.ID, w.EnvironmentID
	if w.Live() {
		ended := s.watches.join(id)
		defer s.watches.leave(id)
		// The watch may have ended between the read and the channel.
		if cur, err := s.Store.MCPWatch(ctx, env, id); err == nil && cur.Live() {
			t := time.NewTimer(s.watchWaitFor())
			select {
			case <-ended:
			case <-t.C:
			case <-ctx.Done():
			}
			t.Stop()
		}
		if w, err = s.Store.MCPWatch(ctx, env, id); err != nil {
			return nil, err
		}
	}
	if w.State == store.WatchFired || w.State == store.WatchFailed {
		// A command that waits takes the news, unless it went already: also when the watch
		// ended between two of its waits.
		to, err := s.claimForWait(ctx, w)
		if err != nil {
			return nil, err
		}
		w.Delivered = to
	}
	return s.watchView(ctx, w), nil
}

// claimForWait takes a fired or failed watch's news for the --wait command, unless Studio
// sends it elsewhere now or did: then it says where.
func (s *Service) claimForWait(ctx context.Context, w store.MCPWatch) (string, error) {
	s.watches.mu.Lock()
	defer s.watches.mu.Unlock()
	if to := s.watches.sending[w.ID]; to != "" {
		return to, nil
	}
	ok, err := s.Store.ClaimMCPWatchNews(ctx, w.ID, store.WatchToWait)
	if err != nil || ok {
		return store.WatchToWait, err
	}
	cur, err := s.Store.MCPWatch(ctx, w.EnvironmentID, w.ID)
	return cur.Delivered, err
}

// takeNews has Studio send a watch's news to: unless a --wait command took it, or it went.
func (s *Service) takeNews(ctx context.Context, w store.MCPWatch, to string) (string, bool, error) {
	s.watches.mu.Lock()
	defer s.watches.mu.Unlock()
	if cur := s.watches.sending[w.ID]; cur != "" {
		return cur, false, nil
	}
	cur, err := s.Store.MCPWatch(ctx, w.EnvironmentID, w.ID)
	if err != nil || cur.Delivered != "" {
		return cur.Delivered, false, err
	}
	if s.watches.sending == nil {
		s.watches.sending = map[string]string{}
	}
	s.watches.sending[w.ID] = to
	return to, true, nil
}

// sendingNews says where the news Studio sends goes now, or with to empty, that it's done.
func (s *Service) sendingNews(id, to string) {
	s.watches.mu.Lock()
	defer s.watches.mu.Unlock()
	if to == "" {
		delete(s.watches.sending, id)
	} else {
		s.watches.sending[id] = to
	}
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
	if err := s.endWatch(ctx, w, stopped(store.CauseStoppedAgent, "the agent stopped it"), runOf(w)); err != nil {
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
		if err := s.endWatch(ctx, w, stopped(store.CauseStoppedUser, "the user stopped it"), runOf(w)); err != nil {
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

// stopped is a watch's end for cause, as its agent reads reason.
func stopped(cause, reason string) store.WatchEnd {
	return store.WatchEnd{State: store.WatchStopped, Cause: cause, Reason: reason}
}

// endWatch ends a live watch as e says, and records it. Its card, if one still waits, closes;
// a fired or failed watch's news goes out.
func (s *Service) endWatch(ctx context.Context, w store.MCPWatch, e store.WatchEnd, run store.WatchRun) error {
	now := s.now()
	ended, err := s.Store.EndMCPWatch(ctx, w.ID, e, run, now)
	if err != nil || !ended {
		return err
	}
	w.State, w.Cause, w.Reason, w.Result, w.EndedAt = e.State, e.Cause, e.Reason, e.Result, now
	w.Calls, w.Errors, w.LastError = max(w.Calls, run.Calls), run.Errors, run.LastError
	if w.ApprovalID != "" {
		s.closeWatchCard(ctx, w)
	}
	p := s.payloadOf(ctx, w)
	switch e.State {
	case store.WatchStopped:
		s.recordWatch(ctx, w, p, WatchStopEv)
	case store.WatchExpired:
		s.recordWatch(ctx, w, p, WatchExpEv)
	}
	s.watches.closeEnded(w.ID)
	s.publish(w.EnvironmentID, w.MCPID)
	if e.State == store.WatchFired || e.State == store.WatchFailed {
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
		s.waits().Changed(a.ID)
	}
}

// deliverNews sends a fired or failed watch's news where it goes: to the --wait command that
// waits for it, else into the chat that started it, else onto Home. The news counts as
// delivered once it went: in the chat (or its queue, behind the turn that runs), or on Home.
// News that went nowhere when Studio stopped goes after the next start (resendNews).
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
	went, ok, err := s.takeNews(ctx, w, to)
	if err != nil {
		s.log().Warn("delivering an MCP watch's news", "watch", w.ID, "err", err)
		return
	}
	if !ok {
		// A --wait command took it.
		p.Delivered = went
		s.recordWatch(ctx, w, p, event)
		return
	}
	defer s.sendingNews(w.ID, "")
	if to == store.WatchToChat {
		err := s.messenger().SendWatchNews(ctx, w.EnvironmentID, w.ChatID, newsText(w, p), WatchFrom{ID: w.ID, Server: p.Slug, Tool: w.Tool, Event: event})
		if err == nil {
			s.newsWent(ctx, w, p, event, store.WatchToChat)
			return
		}
		s.log().Warn("writing an MCP watch's news into its chat", "watch", w.ID, "chat", w.ChatID, "err", err)
		p.Reason = strings.TrimSpace(p.Reason + " Studio couldn't write into its chat: " + err.Error())
		to = store.WatchToHome
		s.sendingNews(w.ID, to)
	}
	if err := s.homeCard(ctx, w, p, event); err != nil {
		s.log().Warn("showing an MCP watch's news on Home", "watch", w.ID, "err", err)
		return
	}
	s.newsWent(ctx, w, p, event, to)
}

// newsWent records where a watch's news went.
func (s *Service) newsWent(ctx context.Context, w store.MCPWatch, p WatchPayload, event, to string) {
	if _, err := s.Store.ClaimMCPWatchNews(ctx, w.ID, to); err != nil {
		s.log().Warn("delivering an MCP watch's news", "watch", w.ID, "err", err)
	}
	p.Delivered = to
	s.recordWatch(ctx, w, p, event)
	s.publish(w.EnvironmentID, w.MCPID)
}

// resendNews sends the news of the watches that ended while Studio stopped before it went.
func (s *Service) resendNews(ctx context.Context) {
	list, err := s.Store.UndeliveredMCPWatches(ctx)
	if err != nil {
		s.log().Warn("sending MCP watches' news", "err", err)
		return
	}
	for _, w := range list {
		p := s.payloadOf(ctx, w)
		s.watches.wg.Go(func() { s.deliverNews(w, p) })
	}
}

// homeCard shows a watch's news on Home, for a watch no chat started or whose chat Studio
// couldn't write into: on the computer's one card of news, newest first, until the user saw it.
func (s *Service) homeCard(ctx context.Context, w store.MCPWatch, p WatchPayload, event string) error {
	p.Event, p.Delivered = event, store.WatchToHome
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	s.watches.home.Lock()
	defer s.watches.home.Unlock()
	a, created, err := s.Store.RequestApproval(ctx, store.Approval{EnvironmentID: w.EnvironmentID, SandboxID: w.SandboxID, Kind: KindWatched,
		Subject: homeNewsSubject, Payload: raw})
	if err != nil {
		return err
	}
	if !created {
		if old, err := ReadWatch(a); err == nil {
			earlier := old.Earlier
			old.Earlier = nil
			p.Earlier = append([]WatchPayload{*old}, earlier...)
			if len(p.Earlier) > maxHomeNews-1 {
				p.Earlier = p.Earlier[:maxHomeNews-1]
			}
		}
		if raw, err = json.Marshal(p); err != nil {
			return err
		}
		if err := s.Store.SetApprovalPayload(ctx, w.EnvironmentID, a.ID, raw); err != nil {
			return err
		}
	}
	s.publishApproval(w.EnvironmentID, a.ID, w.SandboxID)
	return nil
}

// newsText is the message a watch's news is in its chat.
func newsText(w store.MCPWatch, p WatchPayload) string {
	var b strings.Builder
	if w.State == store.WatchFailed {
		fmt.Fprintf(&b, "Watch stopped: %s on %s (watch %s). %s", w.Tool, p.Slug, w.ID, upperFirst(w.Reason))
	} else {
		how := "its answer changed"
		if w.Until != "" {
			how = "its --until held"
		}
		fmt.Fprintf(&b, "Watch fired: %s on %s (watch %s). %s.", w.Tool, p.Slug, w.ID, upperFirst(how))
	}
	if w.Note != "" {
		fmt.Fprintf(&b, "\n\nYour note: %s", w.Note)
	}
	if w.Result != "" {
		fence := "```"
		for strings.Contains(w.Result, fence) {
			fence += "`"
		}
		title := p.Title
		if title == "" {
			title = p.Slug
		}
		fmt.Fprintf(&b, "\n\n%s\n%s\n%s\n%s", untrusted.Source("the MCP server "+title+" ("+w.Tool+")"), fence, w.Result, fence)
	}
	if w.State == store.WatchFired {
		b.WriteString("\n\nIt ended; `studio mcp watch` starts another.")
	}
	return b.String()
}

// upperFirst is s with its first letter in upper case, for a sentence that starts with it.
func upperFirst(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	if r == utf8.RuneError {
		return s
	}
	return string(unicode.ToUpper(r)) + s[n:]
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
	if s.messenger() == nil {
		// Studio starts its jobs before the API server that writes into chats: until then a
		// watch's news would go to Home instead of its chat. The next tick runs them.
		return nil
	}
	s.watches.resend.Do(func() { s.resendNews(ctx) })
	s.closePastLimitCards(ctx)
	list, err := s.Store.LiveMCPWatches(ctx)
	if err != nil {
		return err
	}
	now := s.now()
	for _, w := range list {
		switch {
		case w.State == store.WatchPending && !now.Before(w.EndsAt):
			end := store.WatchEnd{State: store.WatchExpired, Cause: store.CauseUnanswered, Reason: "the user didn't answer its card in time"}
			if err := s.endWatch(ctx, w, end, runOf(w)); err != nil {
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
		return s.endWatch(ctx, w, store.WatchEnd{State: store.WatchExpired, Cause: store.CauseTime, Reason: "its time ran out"}, run)
	}
	if w.Errors >= watchErrorsToStop {
		// Studio stopped in the middle of its last rounds.
		return s.endWatch(ctx, w, failedEnd(w.Errors, w.LastError), run)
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
	t, end, err := s.watchBlocked(ctx, sb, m, w)
	if err != nil {
		return err
	}
	if end != nil {
		return s.endWatch(ctx, w, *end, run)
	}
	run.LastAt, run.NextAt = now, now.Add(time.Duration(w.EverySeconds)*time.Second)
	if run.NextAt.After(w.EndsAt) {
		run.NextAt = w.EndsAt
	}
	failed := func(msg string) error {
		run.Errors, run.LastError = w.Errors+1, msg
		if run.Errors >= watchErrorsToStop {
			return s.endWatch(ctx, w, failedEnd(run.Errors, msg), run)
		}
		return s.Store.RecordMCPWatchRun(ctx, w.ID, run)
	}
	if err := usable(m); err != nil {
		return failed(err.Error())
	}
	g, err := s.checkLimits(ctx, sb, m, t)
	if err != nil {
		return err
	}
	if g != nil {
		// A limit skips this round, and the daily cap's card waits for the user: no error.
		s.logLimited(m, sb, t.Name, w.Arguments)
		run.LastAt = w.LastAt
		return s.Store.RecordMCPWatchRun(ctx, w.ID, run)
	}
	run.Calls = w.Calls + 1
	// The round counts as an error until it ends: a Studio that dies in the call or the
	// condition finds the watch one error nearer its end when it starts again, not due at once.
	pending := run
	pending.Errors, pending.LastError = w.Errors+1, errDiedInRound
	if err := s.Store.RecordMCPWatchRun(ctx, w.ID, pending); err != nil {
		return err
	}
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
	d, err := judgeAnswer(ctx, w.Select, w.Until, res)
	if errors.Is(err, errJQNotReady) {
		// The condition's process didn't start in time, on a busy host: the round doesn't
		// count, and the next tries again.
		s.log().Warn("an MCP watch's condition didn't start in time; its next round tries again", "watch", w.ID)
		run.Errors, run.LastError = w.Errors, w.LastError
		return s.Store.RecordMCPWatchRun(ctx, w.ID, run)
	}
	if f := (*jqFault)(nil); errors.As(err, &f) {
		s.log().Warn("an MCP watch's condition can't run", "watch", w.ID, "err", f.detail)
		jqBroke(f)
	}
	if err != nil {
		return failed(err.Error())
	}
	run.Errors, run.LastError = 0, ""
	fired := d.Fired
	if w.Until == "" {
		if w.Baseline == "" {
			run.Baseline = d.Key
		} else {
			fired = d.Key != w.Baseline
		}
	}
	if fired {
		return s.endWatch(ctx, w, store.WatchEnd{State: store.WatchFired, Result: d.Shown}, run)
	}
	return s.Store.RecordMCPWatchRun(ctx, w.ID, run)
}

// failedEnd is the end of a watch after n errors in a row, the last one last.
func failedEnd(n int, last string) store.WatchEnd {
	return store.WatchEnd{State: store.WatchFailed, Cause: store.CauseErrors, Reason: fmt.Sprintf("%s in a row, the last: %s", plural(n, "error"), last)}
}

// refusedNote is the user's note in the reason of a watch they said Not now to.
func refusedNote(reason string) string {
	_, note, _ := strings.Cut(reason, ": ")
	return note
}

// errDiedInRound is a watch's last error while its round runs: what it stays if Studio stops
// in the middle.
const errDiedInRound = "Studio stopped in the middle of its call"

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

// watchBlocked says why a watch may not run any more, if so: the user turned the server off,
// took it from the computer, turned CLI usage off, or turned its tool off or to Review since.
func (s *Service) watchBlocked(ctx context.Context, sb store.Sandbox, m store.MCPServer, w store.MCPWatch) (store.MCPTool, *store.WatchEnd, error) {
	end := func(cause, format string, args ...any) *store.WatchEnd {
		e := stopped(cause, fmt.Sprintf(format, args...))
		return &e
	}
	if m.Status == "off" {
		return store.MCPTool{}, end(store.CauseServerOff, "the user turned %s off", m.Slug), nil
	}
	if !m.Scripting {
		return store.MCPTool{}, end(store.CauseScriptingOff, "CLI usage was turned off for %s", m.Slug), nil
	}
	if got, err := s.assigned(ctx, sb, m.Slug); err != nil || got.ID != m.ID {
		return store.MCPTool{}, end(store.CauseUnassigned, "%s was taken from this computer", m.Slug), nil
	}
	t, err := s.Store.MCPTool(ctx, m.ID, w.Tool)
	if errors.Is(err, store.ErrNotFound) || err == nil && t.State == store.MCPToolRemoved {
		return t, end(store.CauseToolGone, "%s no longer lists %s", m.Slug, w.Tool), nil
	}
	if err != nil {
		return t, nil, err
	}
	d, err := s.decide(ctx, t, w.Arguments)
	if err != nil {
		return t, nil, err
	}
	switch {
	case d.denied:
		return t, end(store.CauseToolOff, "a rule of the user's refuses this call of %s", t.Name), nil
	case t.Policy == store.MCPOff:
		return t, end(store.CauseToolOff, "the user turned %s off", t.Name), nil
	case t.State == store.MCPToolChanged:
		return t, end(store.CauseToolChanged, "%s's definition changed", t.Name), nil
	case !countsAsRead(t):
		return t, end(store.CauseNotRead, "%s no longer counts as a read: its server doesn't mark it read-only, and the user doesn't treat it as one", t.Name), nil
	case d.policy == store.MCPReview && w.ApprovalID == "":
		return t, end(store.CauseToolReview, "the user put %s at Review: start the watch again to ask them", t.Name), nil
	}
	return t, nil, nil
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
		if _, end, err := s.watchBlocked(ctx, sb, m, w); err == nil && end != nil {
			if err := s.endWatch(ctx, w, *end, runOf(w)); err != nil {
				s.log().Warn("ending an MCP watch", "watch", w.ID, "err", err)
			}
		}
	}
}

// endWatchesOf ends a server's live watches, as it goes, or its Scripting.
func (s *Service) endWatchesOf(ctx context.Context, m store.MCPServer, end store.WatchEnd) {
	list, err := s.Store.MCPWatches(ctx, m.EnvironmentID, store.WatchFilter{MCPID: m.ID, Live: true}, WatchesPerEnvironment*2)
	if err != nil {
		return
	}
	for _, w := range list {
		if err := s.endWatch(ctx, w, end, runOf(w)); err != nil {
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
			now := s.now()
			if ok, err := s.Store.ActivateMCPWatch(ctx, w.ID, now); err == nil && ok {
				// Its time runs from now.
				w.State, w.NextAt, w.EndsAt = store.WatchActive, now, now.Add(time.Duration(w.ForSeconds)*time.Second)
				s.recordWatch(ctx, w, s.payloadOf(ctx, w), WatchStarted)
			}
		} else {
			end := stopped(store.CauseRefused, "the user said no to it")
			if d.Action == Dismiss {
				end = stopped(store.CauseDismissed, "the user closed its card without an answer")
			} else if note := strings.TrimSpace(d.Note); note != "" {
				end.Reason += ": " + note
			}
			if _, err := s.Store.EndMCPWatch(ctx, w.ID, end, runOf(w), s.now()); err == nil {
				s.watches.closeEnded(w.ID)
			}
		}
		s.publish(a.EnvironmentID, w.MCPID)
	}
	s.publishApproval(a.EnvironmentID, a.ID, a.SandboxID)
	s.waits().Changed(a.ID)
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
		return map[string]any{"status": WatchAllowed, "watch": p.WatchID, "message": fmt.Sprintf("The user allowed watch %s: it runs for %s from then, and %s.",
			p.WatchID, spell(time.Duration(p.ForSeconds)*time.Second), news)}, true, nil
	}
	return map[string]any{"status": WatchRefused, "watch": p.WatchID, "message": fmt.Sprintf("The user said no to watch %s of %s.", p.WatchID, p.Tool)}, true, nil
}

// decideWatched closes a watch's news on Home: Seen. It keeps the card's payload as it is
// then, with news that came in after the user's page read it, and waits for news being added
// (homeCard), which after it goes on a new card.
func (s *Service) decideWatched(ctx context.Context, a store.Approval, d Decision) error {
	if d.Action != Dismiss && d.Action != Allow && d.Action != Deny {
		return fmt.Errorf("%w: %s", ErrAction, d.Action)
	}
	s.watches.home.Lock()
	err := s.Store.DecideApproval(ctx, a.EnvironmentID, a.ID, store.StatusDismissed, "")
	s.watches.home.Unlock()
	if err != nil {
		return err
	}
	s.publishApproval(a.EnvironmentID, a.ID, a.SandboxID)
	s.waits().Changed(a.ID)
	return nil
}
