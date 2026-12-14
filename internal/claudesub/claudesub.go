// Package claudesub looks after the Claude subscriptions that sign in inside a computer
// (docs/harnesses.md, terminal only). Studio never holds such a sign-in, so it can only keep
// it where it belongs: a request that carries something shaped like it to a host other than
// Anthropic's is held until the user allows it once (the format guard), and a sign-in about to
// end, or ended, puts a card on Home.
package claudesub

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/gateway"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Approval kinds.
const (
	// KindToken holds a request that carries what looks like Claude Code's sign-in to a host
	// that isn't Anthropic's. Allow lets the same request go once, if it comes again within
	// onceFor.
	KindToken = "claude.token"
	// KindSignIn tells of a computer's sign-in that ends soon or ended. Nothing waits on it.
	KindSignIn = "claude.signin"
)

// HasToken reports whether text holds something shaped like Claude Code's sign-in.
func HasToken(text string) bool { return agentproto.HasClaudeToken(text) }

// bodyPeek is how much of a request's body the guard reads; the rest goes on unread.
const bodyPeek = 1 << 20

// Guard is the format guard on one request of computer sb to host, a host other than
// Anthropic's, on a connection the gateway terminated. It returns why the request is refused,
// or "". The body's first MiB is read and put back.
func (s *Service) Guard(r *http.Request, sb store.Sandbox, host string) string {
	if Anthropic(host) {
		return ""
	}
	where := ""
	switch {
	case HasToken(r.URL.RawQuery) || HasToken(r.URL.EscapedPath()):
		where = "address"
	case headerHasToken(r.Header):
		where = "headers"
	case r.Body != nil && r.Body != http.NoBody:
		peek, err := io.ReadAll(io.LimitReader(r.Body, bodyPeek))
		r.Body = readCloser{io.MultiReader(bytes.NewReader(peek), r.Body), r.Body}
		if err == nil && HasToken(string(peek)) {
			where = "body"
		}
	}
	if where == "" {
		return ""
	}
	return s.Hold(r.Context(), sb, host, r.Method, agentproto.MaskClaudeTokens(r.URL.Path), where)
}

// Anthropic reports whether host is one of Anthropic's, where a sign-in may go.
func Anthropic(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, d := range []string{"anthropic.com", "claude.ai", "claude.com"} {
		if host == d || strings.HasSuffix(host, "."+d) {
			return true
		}
	}
	return false
}

func headerHasToken(h http.Header) bool {
	for name, values := range h {
		for _, v := range values {
			if HasToken(v) {
				return true
			}
			if strings.EqualFold(name, "Authorization") && len(v) > 6 && strings.EqualFold(v[:6], "Basic ") {
				if decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(v[6:])); err == nil && HasToken(string(decoded)) {
					return true
				}
			}
		}
	}
	return false
}

type readCloser struct {
	io.Reader
	io.Closer
}

// TokenCard is a held request's card.
type TokenCard struct {
	Host     string `json:"host"`
	Method   string `json:"method,omitempty"`
	Path     string `json:"path,omitempty"`
	Computer string `json:"computer"`
	// Where is the part of the request it was found in: header, url or body.
	Where string `json:"where"`
}

// SignInCard is a computer's sign-in that ends soon, or ended, or a fork that may have kept the
// sign-in of the computer it was made from.
type SignInCard struct {
	Teammate   string     `json:"teammate"`
	TeammateID string     `json:"teammateId"`
	Computer   string     `json:"computer"`
	Ended      bool       `json:"ended,omitempty"`
	EndsBy     *time.Time `json:"endsBy,omitempty"`
	// Kept is a fork whose guest couldn't delete its copy of the sign-in, and Problem why.
	Kept    bool   `json:"kept,omitempty"`
	Problem string `json:"problem,omitempty"`
}

// SignIns asks a computer's Claude Code about its sign-in (sandboxes.Manager).
type SignIns interface {
	// ClaudeSignInState is whether Claude Code in a running computer is signed in, and when its
	// sign-in ends; ok is false when it couldn't say.
	ClaudeSignInState(ctx context.Context, sb store.Sandbox) (signedIn bool, endsBy *time.Time, ok bool)
}

// Service is the integration: it settles the cards and runs the sign-in check.
type Service struct {
	Store *store.Store
	Bus   *events.Bus
	Log   *slog.Logger
	// SignIns, once set, lets the check ask computers about their sign-ins.
	SignIns SignIns
	// Terminal reports whether a computer's owner is a terminal-only teammate.
	Terminal func(ctx context.Context, sb store.Sandbox) bool
	// Soon is how close to its end a sign-in gets a card: 3 days when zero.
	Soon time.Duration
	Now  func() time.Time

	mu sync.Mutex
	// once are the held requests the user allowed, by onceKey, until when they may come again.
	once map[string]time.Time
	// signedIn is what the last check saw, by sandbox: a sign-in that goes away gets a card.
	signedIn map[string]bool
	// carded is the card each sandbox last got, so that one is put up once, not every hour.
	carded map[string]string
}

var _ integrations.Integration = (*Service)(nil)

func (s *Service) ID() string                    { return "claude-subscription" }
func (s *Service) Routes() []gateway.VirtualHost { return nil }
func (s *Service) Tools() []integrations.Tool    { return nil }
func (s *Service) ApprovalKinds() []integrations.ApprovalKind {
	return []integrations.ApprovalKind{
		{Kind: KindToken, Decide: s.decideToken},
		{Kind: KindSignIn, Decide: s.seen, NoWait: true},
	}
}

func (s *Service) Jobs() []integrations.Job {
	return []integrations.Job{{Name: "check Claude sign-ins in computers", Every: time.Hour, Run: s.check}}
}

func (s *Service) log() *slog.Logger {
	if s.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return s.Log
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) publish(a store.Approval) {
	if s.Bus != nil {
		s.Bus.Publish(events.Event{Topic: events.TopicApprovals, EnvironmentID: a.EnvironmentID, ID: a.ID, SandboxID: a.SandboxID})
	}
}

func tokenSubject(host string) string { return "claude-token:" + host }

// onceFor is how long after Allow the held request may come again and go.
const onceFor = time.Minute

// onceKey names a held request: its computer, host, method, path (masked) and where in it the
// sign-in's shape was.
func onceKey(sandboxID string, c TokenCard) string {
	return strings.Join([]string{sandboxID, c.Host, c.Method, c.Path, c.Where}, "\x00")
}

// Hold is the format guard's answer to a request of computer sb to host whose where (headers, address or body)
// holds something shaped like Claude Code's sign-in. Unless the user allowed this request in the
// last minute, it is held: a card asks, and the message says why the request failed.
func (s *Service) Hold(ctx context.Context, sb store.Sandbox, host, method, path, where string) string {
	card := TokenCard{Host: host, Method: method, Path: path, Computer: sb.Name, Where: where}
	key := onceKey(sb.ID, card)
	s.mu.Lock()
	until, allowed := s.once[key]
	delete(s.once, key)
	s.mu.Unlock()
	if allowed && s.now().Before(until) {
		return ""
	}
	raw, _ := json.Marshal(card)
	a, created, err := s.Store.RequestApproval(ctx, store.Approval{EnvironmentID: sb.EnvironmentID, SandboxID: sb.ID, Kind: KindToken,
		Subject: tokenSubject(host), Payload: raw})
	if err != nil {
		s.log().Error("holding a request with a Claude sign-in", "sandbox", sb.ID, "host", host, "err", err)
	} else if created {
		s.publish(a)
	} else {
		_ = s.Store.SetApprovalPayload(ctx, a.EnvironmentID, a.ID, raw)
		s.publish(a)
	}
	return fmt.Sprintf("Sandbox Studio held this request to %s: its %s carries what looks like Claude Code's sign-in, "+
		"which only goes to Anthropic. The user can allow this request once in Sandbox Studio; send it again within a minute after that.", host, where)
}

// decideToken: Allow lets the card's request go once, when it comes again within onceFor; Deny
// and Dismiss only close the card.
func (s *Service) decideToken(ctx context.Context, a store.Approval, d integrations.Decision) error {
	status := store.StatusDenied
	switch d.Action {
	case integrations.Allow:
		status = store.StatusApproved
	case integrations.Deny:
	case integrations.Dismiss:
		status = store.StatusDismissed
	default:
		return fmt.Errorf("%w: %s", integrations.ErrAction, d.Action)
	}
	if err := s.Store.DecideApprovalOnce(ctx, a.EnvironmentID, a.ID, status); err != nil {
		return err
	}
	if status == store.StatusApproved {
		var c TokenCard
		if err := json.Unmarshal(a.Payload, &c); err == nil && c.Host != "" {
			s.mu.Lock()
			if s.once == nil {
				s.once = map[string]time.Time{}
			}
			now := s.now()
			for k, until := range s.once {
				if !now.Before(until) {
					delete(s.once, k)
				}
			}
			s.once[onceKey(a.SandboxID, c)] = now.Add(onceFor)
			s.mu.Unlock()
		}
	}
	s.publish(a)
	return nil
}

// seen closes a sign-in card.
func (s *Service) seen(ctx context.Context, a store.Approval, d integrations.Decision) error {
	if d.Action != integrations.Dismiss && d.Action != integrations.Allow && d.Action != integrations.Deny {
		return fmt.Errorf("%w: %s", integrations.ErrAction, d.Action)
	}
	if err := s.Store.DecideApproval(ctx, a.EnvironmentID, a.ID, store.StatusDismissed, ""); err != nil {
		return err
	}
	s.publish(a)
	return nil
}

// ReadToken reads a held request's card.
func ReadToken(a store.Approval) (*TokenCard, error) {
	var c TokenCard
	if err := json.Unmarshal(a.Payload, &c); err != nil {
		return nil, err
	}
	return &c, nil
}

// ReadSignIn reads a sign-in card.
func ReadSignIn(a store.Approval) (*SignInCard, error) {
	var c SignInCard
	if err := json.Unmarshal(a.Payload, &c); err != nil {
		return nil, err
	}
	return &c, nil
}

// check asks each running computer of a terminal-only teammate about its sign-in: one that ends
// within Soon, or that went away since the last check, gets a card on Home.
func (s *Service) check(ctx context.Context) error {
	if s.SignIns == nil || s.Terminal == nil {
		return nil
	}
	all, err := s.Store.AllSandboxes(ctx)
	if err != nil {
		return err
	}
	soon := s.Soon
	if soon == 0 {
		soon = 72 * time.Hour
	}
	for _, sb := range all {
		if sb.TeammateID == "" || !s.Terminal(ctx, sb) {
			continue
		}
		signedIn, endsBy, ok := s.SignIns.ClaudeSignInState(ctx, sb)
		if !ok {
			continue
		}
		s.mu.Lock()
		if s.signedIn == nil {
			s.signedIn = map[string]bool{}
		}
		was, seen := s.signedIn[sb.ID]
		s.signedIn[sb.ID] = signedIn
		s.mu.Unlock()
		switch {
		case !signedIn && seen && was:
			s.card(ctx, sb, SignInCard{Ended: true})
		case signedIn && endsBy != nil && endsBy.Sub(s.now()) < soon:
			s.card(ctx, sb, SignInCard{EndsBy: endsBy})
		}
	}
	return nil
}

// ForkSignInKept puts a card on Home for a fork whose guest couldn't delete the copy of Claude
// Code's sign-in it may have brought along (sandboxes.Manager.ForkSignInKept): signing it out by
// hand keeps the two computers from sharing one sign-in.
func (s *Service) ForkSignInKept(ctx context.Context, fork store.Sandbox, err error) {
	problem := err.Error()
	if len(problem) > 200 {
		problem = problem[:200]
	}
	s.card(ctx, fork, SignInCard{Kept: true, Problem: problem})
}

func (s *Service) card(ctx context.Context, sb store.Sandbox, c SignInCard) {
	what := "ended"
	switch {
	case c.Kept:
		what = "kept"
	case c.EndsBy != nil:
		what = c.EndsBy.UTC().Format(time.DateOnly)
	}
	s.mu.Lock()
	if s.carded == nil {
		s.carded = map[string]string{}
	}
	again := s.carded[sb.ID] == what
	s.carded[sb.ID] = what
	s.mu.Unlock()
	if again {
		return
	}
	c.Computer = sb.Name
	if sb.TeammateID != "" {
		t, err := s.Store.Teammate(ctx, sb.EnvironmentID, sb.TeammateID)
		if err != nil {
			return
		}
		c.Teammate, c.TeammateID = t.Name, t.ID
	}
	raw, _ := json.Marshal(c)
	a, created, err := s.Store.RequestApproval(ctx, store.Approval{EnvironmentID: sb.EnvironmentID, SandboxID: sb.ID, Kind: KindSignIn,
		Subject: "claude-signin:" + sb.ID, Payload: raw})
	if err != nil {
		s.log().Warn("a Claude sign-in card", "sandbox", sb.ID, "err", err)
		return
	}
	if !created {
		_ = s.Store.SetApprovalPayload(ctx, a.EnvironmentID, a.ID, raw)
	}
	s.publish(a)
}
