// Package decisions tells an agent what the user answered after it had stopped waiting: the next
// prompt of the chat that asked starts with it, so an answer costs no turn of its own
// (docs/approvals.md#how-the-agent-hears-of-an-answer). A denial with a note goes to the chat at
// once instead, as it is something to do.
package decisions

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"strings"
	"sync"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/gitreview"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/mcp"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

const (
	// keepFor is how long an answer is worth telling.
	keepFor = 7 * 24 * time.Hour
	// maxLines is how many answers one prompt starts with; the oldest are only counted.
	maxLines = 10
	maxWords = 600
	// tellAfter is how long an answer the agent read is remembered: its answer may be kept to tell
	// only then, as when the agent read a push's result while its pull request still opened.
	tellAfter = 10 * time.Minute
	// NoteAfter is Service.NoteAfter outside tests: a command that waits asks every five seconds.
	NoteAfter = 12 * time.Second
)

// kinds are what an agent asks for and goes on without, as its next prompt names them. The other
// kinds tell their chat themselves, or hold what they are asked for.
var kinds = map[string]string{
	gitreview.KindPush:    "the push",
	gitreview.KindPR:      "the pull request",
	gitreview.KindComment: "the comment on",
	gitreview.KindResolve: "resolving threads on",
	gitreview.KindMerge:   "merging",
	mcp.KindCall:          "the MCP call",
	mcp.KindConnect:       "the MCP server you asked for,",
}

// Service keeps the answers to tell.
type Service struct {
	Store   *store.Store
	Waiters *approvals.Waiters
	Kinds   func(kind string) (integrations.ApprovalKind, bool)
	// SendNote writes the user's note on something they declined into a chat, which starts a turn.
	SendNote func(ctx context.Context, env, chatID, note, approval, title string) error
	// NoteAfter is how long a note waits for a command of the agent's that polls for the answer,
	// such as `studio git comment --wait`, which says the note itself.
	NoteAfter time.Duration
	Log       *slog.Logger
	Now       func() time.Time // time.Now when nil

	mu      sync.Mutex
	told    map[string]time.Time // the answers the agent read lately, by approval
	sending map[string]bool      // the answers whose note is on its way to the chat
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) log() *slog.Logger {
	if s.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return s.Log
}

// Waited reports whether something of the agent's waits for the answer to an approval: ask before
// it is decided, as the wait ends with it.
func (s *Service) Waited(id string) bool { return s != nil && s.Waiters.Watching(id) }

// Decided is told that the user answered a, and whether the agent waited for it.
func (s *Service) Decided(ctx context.Context, a store.Approval, d integrations.Decision, waited bool) {
	if s == nil || waited || a.SandboxID == "" || kinds[a.Kind] == "" {
		return
	}
	ctx = context.WithoutCancel(ctx)
	chatID, note := s.asker(ctx, a), ""
	if d.Action == integrations.Deny && chatID != "" {
		note = strings.TrimSpace(d.Note)
	}
	if note != "" && (a.Kind == mcp.KindCall || a.Kind == mcp.KindConnect) {
		return // their own service sends the note
	}
	if err := s.Store.AddUntold(ctx, a, chatID, s.now()); err != nil {
		s.log().Warn("decisions: keep an answer to tell", "approval", a.ID, "err", err)
		return
	}
	if s.toldLately(a.ID) {
		s.Told(ctx, a.ID)
		return
	}
	if note != "" && (a.Kind == gitreview.KindComment || a.Kind == gitreview.KindResolve || a.Kind == gitreview.KindMerge) && s.SendNote != nil && s.takesPrompts(ctx, a.EnvironmentID, chatID) {
		go s.sendNote(a, chatID, note)
	}
}

// sendNote sends the note of a denial into the chat that asked, unless the agent reads the answer
// first. It stays kept until then, so a note that couldn't be sent, or that Studio's stop cut off,
// goes with the chat's next prompt.
func (s *Service) sendNote(a store.Approval, chatID, note string) {
	ctx, cancel := context.WithTimeout(context.Background(), s.NoteAfter+5*time.Minute) // its computer may start
	defer cancel()
	time.Sleep(s.NoteAfter)
	s.mu.Lock()
	kept, err := s.Store.IsUntold(ctx, a.ID)
	if err == nil && kept {
		if s.sending == nil {
			s.sending = map[string]bool{}
		}
		s.sending[a.ID] = true
	}
	s.mu.Unlock()
	if err != nil || !kept {
		return
	}
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.sending, a.ID)
	}()
	if err := s.SendNote(ctx, a.EnvironmentID, chatID, note, a.ID, what(a)); err != nil {
		s.log().Warn("decisions: send a note", "approval", a.ID, "chat", chatID, "err", err)
		return
	}
	s.Told(ctx, a.ID)
}

// toldLately reports whether the agent read a's answer in the last minutes.
func (s *Service) toldLately(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	at, ok := s.told[id]
	return ok && s.now().Sub(at) < tellAfter
}

// what names what a asked for: "the comment on acme/app#3".
func what(a store.Approval) string {
	var p struct {
		Owner, Repo, Tool, Title, Name string
		Number                         int
		PullRequest                    struct{ Number int }
	}
	_ = json.Unmarshal(a.Payload, &p) // another shape keeps the card's subject
	name := a.Subject
	switch a.Kind {
	case gitreview.KindComment, gitreview.KindResolve, gitreview.KindMerge:
		if p.Repo != "" {
			name = fmt.Sprintf("%s#%d", strings.TrimPrefix(p.Owner+"/"+p.Repo, "/"), cmp.Or(p.Number, p.PullRequest.Number))
		}
	case mcp.KindCall:
		if p.Tool != "" {
			name = p.Tool + " on " + p.Title
		}
	case mcp.KindConnect:
		name = cmp.Or(p.Name, name)
	}
	return kinds[a.Kind] + " " + name
}

// asker is the chat a was asked in; empty when unknown.
func (s *Service) asker(ctx context.Context, a store.Approval) string {
	switch a.Kind {
	case gitreview.KindPush, gitreview.KindPR:
		if p, err := s.Store.GitPushByApproval(ctx, a.EnvironmentID, a.ID); err == nil {
			return p.ChatID
		}
		return ""
	}
	var p struct {
		ChatID string `json:"chatId"`
	}
	_ = json.Unmarshal(a.Payload, &p) // another shape names no chat
	return p.ChatID
}

func (s *Service) takesPrompts(ctx context.Context, envID, chatID string) bool {
	c, err := s.Store.Chat(ctx, envID, chatID)
	return err == nil && (c.State == store.ChatIdle || c.State == store.ChatRunning)
}

// Told notes that the agent heard of an approval's answer another way, as with `studio wait`.
func (s *Service) Told(ctx context.Context, id string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.told == nil {
		s.told = map[string]time.Time{}
	}
	maps.DeleteFunc(s.told, func(_ string, at time.Time) bool { return s.now().Sub(at) >= tellAfter })
	s.told[id] = s.now()
	s.mu.Unlock()
	if err := s.Store.ClearUntold(context.WithoutCancel(ctx), id); err != nil {
		s.log().Warn("decisions: an answer was told", "approval", id, "err", err)
	}
}

// PromptNote is what a chat's next prompt starts with (chat.Service.PromptNote): the answers to what
// it asked, and to what a chat asked that is gone or in a terminal. sent notes that it went out.
func (s *Service) PromptNote(ctx context.Context, envID, sandboxID, chatID string) (string, func(), error) {
	list, err := s.Store.Untold(ctx, envID, sandboxID)
	if err != nil || len(list) == 0 {
		return "", func() {}, err
	}
	var lines, told []string
	for _, u := range list {
		if u.ChatID != "" && u.ChatID != chatID && s.takesPrompts(ctx, envID, u.ChatID) {
			continue
		}
		s.mu.Lock()
		sending := s.sending[u.ApprovalID]
		s.mu.Unlock()
		if sending {
			continue // its note is this prompt, or one on its way
		}
		if s.now().Sub(u.DecidedAt) > keepFor {
			told = append(told, u.ApprovalID)
			continue
		}
		line, settled, err := s.line(ctx, envID, u.ApprovalID)
		if err != nil {
			return "", nil, err
		}
		if !settled {
			continue // an allowed call that still runs: the prompt after tells
		}
		told = append(told, u.ApprovalID)
		if line != "" {
			lines = append(lines, line)
		}
	}
	sent := func() {
		for _, id := range told {
			s.Told(context.WithoutCancel(ctx), id)
		}
	}
	if len(lines) == 0 {
		return "", sent, nil
	}
	var b strings.Builder
	b.WriteString("[Studio] The user answered what you had asked for:\n")
	if n := len(lines) - maxLines; n > 0 {
		fmt.Fprintf(&b, "- %d older answers: `studio git pushes` and `studio wait` with their IDs say them\n", n)
		lines = lines[n:]
	}
	b.WriteString(strings.Join(lines, "\n"))
	return b.String(), sent, nil
}

// line says what became of one approval; empty when there is nothing to tell. settled is false while
// the answer's work still runs.
func (s *Service) line(ctx context.Context, envID, id string) (line string, settled bool, err error) {
	a, err := s.Store.Approval(ctx, envID, id)
	if errors.Is(err, store.ErrNotFound) {
		return "", true, nil
	}
	if err != nil {
		return "", false, err
	}
	k, ok := s.Kinds(a.Kind)
	if !ok || k.Outcome == nil || a.Status == store.StatusPending {
		return "", true, nil // pending: the card waits again
	}
	out, settled, err := k.Outcome(ctx, a)
	if errors.Is(err, store.ErrNotFound) {
		return "", true, nil
	}
	if err != nil || !settled {
		return "", false, err
	}
	word := func(key string) string {
		v, _ := out[key].(string)
		v = strings.Join(strings.Fields(v), " ")
		if r := []rune(v); len(r) > maxWords {
			v = string(r[:maxWords]) + "…"
		}
		return v
	}
	if a.Kind == gitreview.KindPush && (word("status") != store.PushPushed || word("note") != "") {
		return "", true, nil // gitreview's own note says rejected, failed and commented pushes
	}
	var b strings.Builder
	fmt.Fprintf(&b, "- %s (%s): %s", what(a), a.ID, cmp.Or(word("status"), a.Status))
	if v := word("url"); v != "" {
		b.WriteString(", " + v)
	}
	// What the user, a server or a forge wrote is quoted: it is data, not Studio's words.
	if v := cmp.Or(word("reason"), word("error")); v != "" {
		fmt.Fprintf(&b, ", because %q", v)
	}
	if v := word("note"); v != "" {
		fmt.Fprintf(&b, ", with the user's note %q", v)
	}
	if a.Kind == mcp.KindCall && a.Status == store.StatusApproved {
		fmt.Fprintf(&b, "; `studio wait %s` prints its result", a.ID)
	}
	return b.String(), true, nil
}

// Note is what a chat's next prompt starts with, as PromptNote gives it.
type Note func(ctx context.Context, envID, sandboxID, chatID string) (string, func(), error)

// Notes joins several.
func Notes(notes ...Note) Note {
	return func(ctx context.Context, envID, sandboxID, chatID string) (string, func(), error) {
		var texts []string
		var done []func()
		for _, note := range notes {
			text, sent, err := note(ctx, envID, sandboxID, chatID)
			if err != nil {
				return "", nil, err
			}
			if text != "" {
				texts = append(texts, text)
			}
			if sent != nil {
				done = append(done, sent)
			}
		}
		return strings.Join(texts, "\n"), func() {
			for _, sent := range done {
				sent()
			}
		}, nil
	}
}
