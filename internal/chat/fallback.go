package chat

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/acp"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// A turn whose model is at a limit or down goes on with the teammate's fallback
// (docs/teammates.md#fallback): the same turn, on the same session, with the agent started again
// on the other provider when it is another.

// modelError is why a turn's model failed, also when its agent is gone by then.
type modelError string

func (e modelError) Error() string { return string(e) }

// errStopped ends a turn the user stopped while its agent changed.
var errStopped = errors.New("stopped")

// startAlone waits until no other agent of the sandbox starts, and returns what lets the next.
func (s *Service) startAlone(ctx context.Context, sandboxID string) (done func(), err error) {
	v, _ := s.starts.LoadOrStore(sandboxID, make(chan struct{}, 1))
	line := v.(chan struct{})
	select {
	case line <- struct{}{}:
		return func() { <-line }, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("waiting for the computer's other agents to start: %w", ctx.Err())
	}
}

// Switch is what a failed turn goes on with.
type Switch struct {
	Launch Launch
	Text   string // the line the chat shows: what failed, and what it goes on with
}

// goOn is the prompt of a turn that had begun its work.
const goOn = "This message is from Sandbox Studio, not the user. Your last request to the model failed, so you now run on another model. " +
	"Go on with the user's last message where you stopped. What you finished is done: don't do it twice."

// fallBack moves a turn that ended with err to the teammate's fallback and prompts it there. It
// returns the agent that runs it, which is l itself when only the model changed, and its prompt's
// answer; a nil answer means that the turn ends, with the error returned.
func (l *live) fallBack(r *run, err error) (*live, <-chan acp.PromptResult, error) {
	s := l.s
	l.mu.Lock()
	skip := r.cancelled || r.own || l.fallback
	stalled := r.stall != ""
	if stalled { // Studio stopped it, so however that ended, this is why
		err = modelError(r.stall)
		r.stall = ""
	} else if errors.Is(err, acp.ErrClosed) || errors.Is(err, io.EOF) || isClosed(l.conn) {
		skip = true // the agent went away, not its model
	}
	l.mu.Unlock()
	if err == nil || skip || s.Fallback == nil {
		return l, nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*startTimeout) // others may start before it
	defer cancel()
	c, cerr := s.Store.Chat(ctx, l.envID, l.chatID)
	if cerr != nil {
		return l, nil, err
	}
	sw, ok := s.Fallback(ctx, c, failureText(err), stalled)
	if !ok {
		return l, nil, err
	}

	l.dismissAsks(r, "the model failed")
	l.mu.Lock()
	blocks := r.blocks
	for _, e := range r.f.entries {
		if e.kind == KindAgent || e.kind == KindThought || e.kind == KindTool {
			blocks = []acp.ContentBlock{{Type: "text", Text: goOn}} // the session has the prompt
			break
		}
	}
	l.write(r, r.f.finish())
	_, ch := r.f.add(KindMarker, &MarkerBody{Kind: MarkerFallback, Text: sw.Text})
	l.write(r, ch)
	l.mu.Unlock()

	next := l
	failed := func(why error) (*live, <-chan acp.PromptResult, error) {
		s.log().Warn("chat: go on with the fallback", "chat", l.chatID, "err", why)
		return next, nil, modelError(failureText(err) + " Going on with the fallback failed too: " + failureText(why))
	}
	if sw.Launch.Provider != l.provider || isClosed(l.conn) {
		// No agent holds the turn until the next one started: a stop meanwhile is noted here,
		// as while Send starts one.
		s.mu.Lock()
		if s.stops == nil {
			s.stops = map[string]bool{}
		}
		s.stops[l.chatID] = false
		s.mu.Unlock()
		l.mu.Lock()
		unattended := l.unattended
		l.turn = nil
		l.mu.Unlock()
		l.shutdown(ctx)
		n, _, serr := s.startAgent(ctx, c, sw.Launch, false)
		if serr != nil {
			s.started(l.chatID)
			return failed(serr)
		}
		next = n
		next.mu.Lock()
		next.turn, next.unattended, next.prompted = r, unattended, true
		next.idle.Stop()
		next.mu.Unlock()
		if s.started(l.chatID) {
			next.mu.Lock()
			r.cancelled = true
			next.mu.Unlock()
		}
	}
	next.mu.Lock()
	next.fallback = true
	next.mu.Unlock()
	if n, merr := s.useModel(ctx, c, next, sw.Launch); merr != nil {
		return failed(merr)
	} else if n != next { // started again for its default
		n.mu.Lock()
		n.turn, n.prompted, n.fallback = r, true, true
		n.idle.Stop()
		n.mu.Unlock()
		next = n
	}
	s.useEffort(ctx, next, sw.Launch)
	if next.textOnly {
		blocks = withoutImages(blocks)
	}
	if merr := s.Store.SetTurnModel(ctx, r.turn.ID, sw.Launch.ModelName); merr != nil {
		s.log().Warn("chat: a turn's model", "chat", l.chatID, "err", merr)
	}
	next.mu.Lock()
	cancelled := r.cancelled
	r.settled, r.updated = cancelled, time.Now()
	next.mu.Unlock()
	if cancelled { // stopped while the agent changed
		return next, nil, errStopped
	}
	s.changed(l.envID, l.chatID, true)
	answer, perr := next.conn.StartPrompt(context.Background(), next.session, blocks)
	if perr != nil {
		return failed(perr)
	}
	return next, answer, nil
}

func withoutImages(blocks []acp.ContentBlock) []acp.ContentBlock {
	var out []acp.ContentBlock
	for _, b := range blocks {
		if b.Type != "image" {
			out = append(out, b)
		}
	}
	return out
}

// Stalled ends the turns of a sandbox's chats on their teammate's default whose agent said nothing for at least quiet,
// though it goes on trying its model: they go on with the fallback. text says what failed.
func (s *Service) Stalled(sandboxID string, quiet time.Duration, text string) {
	s.mu.Lock()
	var list []*live
	for _, l := range s.live {
		if l.sandboxID == sandboxID {
			list = append(list, l)
		}
	}
	s.mu.Unlock()
	for _, l := range list {
		l.mu.Lock()
		r := l.turn
		waits := r != nil && !r.ended && !r.settled && !r.cancelled && !r.own && !l.fallback && l.launched.HarnessID == "" && r.stall == "" &&
			!r.f.busy() && len(l.asks) == 0 && time.Since(r.updated) >= quiet
		if waits {
			r.stall = text
		}
		l.mu.Unlock()
		if !waits {
			continue
		}
		<-r.promptSent
		if err := l.conn.Cancel(l.session); err != nil {
			l.conn.Close()
			continue
		}
		time.AfterFunc(cancelGrace, func() {
			l.mu.Lock()
			stuck := l.turn == r && r.stall != ""
			l.mu.Unlock()
			if stuck {
				l.conn.Close()
			}
		})
	}
}

// sameAgent says whether an agent started with a can go on with b: a session only changes its model
// and thinking level in place.
func sameAgent(a, b Launch) bool {
	name := func(l Launch) string {
		if l.Harness == nil {
			return ""
		}
		return l.Harness.Name()
	}
	return a.Provider == b.Provider && a.HarnessID == b.HarnessID && name(a) == name(b)
}

// Providers lists the providers of the sandbox's running agents, the last used first.
func (s *Service) Providers(sandboxID string) []string {
	type agent struct {
		provider string
		used     time.Time
	}
	s.mu.Lock()
	var all []*live
	for _, l := range s.live {
		if l.sandboxID == sandboxID {
			all = append(all, l)
		}
	}
	s.mu.Unlock()
	agents := make([]agent, 0, len(all))
	for _, l := range all {
		l.mu.Lock()
		a := agent{l.provider, l.used}
		if l.turn != nil {
			a.used = l.turn.updated
		}
		l.mu.Unlock()
		agents = append(agents, a)
	}
	slices.SortFunc(agents, func(a, b agent) int { return b.used.Compare(a.used) })
	out := []string{}
	for _, a := range agents {
		if !slices.Contains(out, a.provider) {
			out = append(out, a.provider)
		}
	}
	return out
}

// onLaunch makes the chat's running agent one of the launch's harness and provider: another's is
// stopped, and the next start resumes the session. One whose own background tasks still run
// stays as it is until they ended, as they would end with it; what it was launched with is
// returned then.
func (s *Service) onLaunch(ctx context.Context, c store.Chat, launch Launch) Launch {
	l := s.get(c.ID)
	if l == nil || isClosed(l.conn) || l.provider == launch.Provider && l.harness == launch.Harness.Name() {
		if l != nil {
			l.mu.Lock()
			l.fallback = launch.Fallback
			l.mu.Unlock()
		}
		return launch
	}
	l.mu.Lock()
	keep := len(l.background) > 0 && !launch.Fallback && l.harness == launch.Harness.Name()
	l.mu.Unlock()
	if keep {
		return l.launched
	}
	l.shutdown(ctx)
	return launch
}
