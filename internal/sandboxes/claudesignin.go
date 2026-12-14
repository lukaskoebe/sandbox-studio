package sandboxes

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// A terminal-only teammate signs in inside its computer, in Claude Code's own first run or
// /login (docs/harnesses.md, terminal only). Studio never reads the sign-in: it asks Claude Code
// whether there is one and when it ends (`claude auth status`, which prints no token), finds the
// sign-in page's address in the terminal so the web app can open it, and signs out with
// `claude auth logout`.

// ClaudeSignIn is what Studio knows of the Claude Code sign-in in one computer.
type ClaudeSignIn struct {
	SignedIn bool `json:"signedIn"`
	// Ends is Claude Code's own words for when the sign-in ends, such as "between 12 Feb and 15
	// Feb"; EndsBy the earliest of those dates when Studio could read it.
	Ends   string     `json:"ends,omitempty" doc:"When the sign-in ends, in Claude Code's words"`
	EndsBy *time.Time `json:"endsBy,omitempty" doc:"The earliest the sign-in may end, when Studio could read the date"`
	// SignInURL is the sign-in page Claude Code shows in a terminal of the computer, while it
	// isn't signed in.
	SignInURL string    `json:"signInUrl,omitempty" doc:"The sign-in page Claude Code shows in the computer's terminal, for the browser"`
	Checked   time.Time `json:"checked"`
}

// ErrClaudeNotInstalled means the computer has no Claude Code yet: it installs it on its first
// start.
var ErrClaudeNotInstalled = errors.New("Claude Code isn't installed in this computer yet")

const claudeAuthTimeout = 30 // seconds

// claudeSignIns keeps the last ClaudeSignIn per sandbox, for the sign-in-ends card.
type claudeSignIns struct {
	mu   sync.Mutex
	last map[string]ClaudeSignIn
}

// ClaudeSignInOf asks Claude Code in a running computer whether it is signed in, and when not,
// which sign-in page its terminal shows.
func (m *Manager) ClaudeSignInOf(ctx context.Context, envID, id string) (ClaudeSignIn, error) {
	if _, err := m.PublicSandbox(ctx, envID, id); err != nil {
		return ClaudeSignIn{}, err
	}
	res, err := m.Hub.Run(ctx, id, agentproto.RunRequest{Args: []string{"claude", "auth", "status", "--text"}, TimeoutSec: claudeAuthTimeout})
	if err != nil {
		return ClaudeSignIn{}, err
	}
	if res.ExitCode == 127 {
		return ClaudeSignIn{}, ErrClaudeNotInstalled
	}
	s := ParseClaudeAuthStatus(res.Stdout+"\n"+res.Stderr, res.ExitCode)
	s.Checked = time.Now()
	if !s.SignedIn {
		s.SignInURL = m.claudeSignInURL(ctx, envID, id)
	}
	m.signIns.mu.Lock()
	if m.signIns.last == nil {
		m.signIns.last = map[string]ClaudeSignIn{}
	}
	m.signIns.last[id] = s
	m.signIns.mu.Unlock()
	return s, nil
}

// LastClaudeSignIn is what ClaudeSignInOf last found in a computer.
func (m *Manager) LastClaudeSignIn(id string) (ClaudeSignIn, bool) {
	m.signIns.mu.Lock()
	defer m.signIns.mu.Unlock()
	s, ok := m.signIns.last[id]
	return s, ok
}

// ClaudeSignOut signs Claude Code out in a running computer: `claude auth logout` removes the
// sign-in from the home and revokes it.
func (m *Manager) ClaudeSignOut(ctx context.Context, envID, id string) error {
	if _, err := m.PublicSandbox(ctx, envID, id); err != nil {
		return err
	}
	res, err := m.Hub.Run(ctx, id, agentproto.RunRequest{Args: []string{"claude", "auth", "logout"}, TimeoutSec: claudeAuthTimeout})
	switch {
	case err != nil:
		return err
	case res.ExitCode == 127:
		return ErrClaudeNotInstalled
	case res.ExitCode != 0:
		return errors.New("claude auth logout failed: " + firstLine(res.Stderr+res.Stdout))
	}
	m.signIns.mu.Lock()
	delete(m.signIns.last, id)
	m.signIns.mu.Unlock()
	return nil
}

// claudeSignInURL is the first Claude sign-in page a Claude Code terminal of the computer shows,
// or "". Only the address leaves this function.
func (m *Manager) claudeSignInURL(ctx context.Context, envID, id string) string {
	terms, err := m.Terminals(ctx, envID, id)
	if err != nil {
		return ""
	}
	for _, t := range terms {
		if t.Harness != "claude" || !safeName.MatchString(t.Name) {
			continue
		}
		res, err := m.Hub.Run(ctx, id, agentproto.RunRequest{Args: []string{"tmux", "capture-pane", "-p", "-J", "-t", "=" + t.Name + ":"}, TimeoutSec: 10})
		if err != nil || res.ExitCode != 0 {
			continue
		}
		if u := SignInURL(res.Stdout); u != "" {
			return u
		}
	}
	return ""
}

// signInPage is the start of a Claude sign-in page's address as Claude Code prints it.
var signInPage = regexp.MustCompile(`https://(claude\.ai|claude\.com|platform\.claude\.com)/[^\s]*oauth[^\s]*`)

// urlChars is a line that can continue an address Claude Code broke over lines.
var urlChars = regexp.MustCompile(`^[A-Za-z0-9\-._~:/?#\[\]@!$&'()*+,;=%]+$`)

// completeState is a sign-in page's address that ends in its state parameter, which Claude Code
// puts last: nothing after it belongs to the address.
var completeState = regexp.MustCompile(`[?&]state=[A-Za-z0-9_-]{32,}$`)

// SignInURL returns the Claude sign-in page that terminal text shows, with the lines Claude
// Code broke it over joined, or "". Claude Code breaks it at the terminal's width, so every line
// of it but the last is as long as the first: a shorter line is the last, and a blank line, a
// line with a space or an address that already ends in its state ends it too. What the user
// typed after it, such as the code, is never taken for part of it.
func SignInURL(text string) string {
	loc := signInPage.FindStringIndex(text)
	if loc == nil {
		return ""
	}
	start := strings.LastIndex(text[:loc[0]], "\n") + 1
	out := text[loc[0]:loc[1]]
	rest := text[loc[1]:]
	width := len(strings.TrimRight(text[start:loc[1]], " "))
	for {
		line, after, found := strings.Cut(rest, "\n")
		if strings.TrimSpace(line) != "" || !found || completeState.MatchString(out) {
			break
		}
		next, _, _ := strings.Cut(after, "\n")
		next = strings.TrimRight(next, " \r")
		trimmed := strings.TrimSpace(next)
		if !urlChars.MatchString(trimmed) || strings.HasPrefix(trimmed, "http") || len(next) > width {
			break
		}
		out += trimmed
		rest = after[len(next):]
		if len(next) < width {
			break // a shorter line is the address's last
		}
	}
	return strings.TrimRight(out, ".,;:)")
}

// ParseClaudeAuthStatus reads `claude auth status --text`. A non-zero exit, or a line that says
// it isn't logged in, is signed out. "Sign-in ends: between A and B" gives Ends, and A, when it
// is a date Studio reads, EndsBy. verify (spike 0): the exact wording of the pinned version.
func ParseClaudeAuthStatus(text string, exit int) ClaudeSignIn {
	var s ClaudeSignIn
	lower := strings.ToLower(text)
	s.SignedIn = exit == 0 && !strings.Contains(lower, "not logged in") && !strings.Contains(lower, "not signed in")
	if !s.SignedIn {
		return s
	}
	for _, line := range strings.Split(text, "\n") {
		_, after, ok := strings.Cut(line, "ends:")
		if !ok {
			_, after, ok = strings.Cut(line, "Ends:")
		}
		if !ok {
			continue
		}
		s.Ends = strings.TrimSpace(after)
		if len(s.Ends) > 120 {
			s.Ends = s.Ends[:120]
		}
		first := strings.TrimPrefix(s.Ends, "between ")
		first, _, _ = strings.Cut(first, " and ")
		if t, ok := parseDay(strings.TrimSpace(first)); ok {
			s.EndsBy = &t
		}
		break
	}
	return s
}

// parseDay reads a date as Claude Code may print one.
func parseDay(s string) (time.Time, bool) {
	for _, layout := range []string{time.RFC3339, "2006-01-02 15:04", "2006-01-02", "Jan 2, 2006", "January 2, 2006", "2 Jan 2006", "2 January 2006", "Mon, Jan 2, 2006", "1/2/2006"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	line, _, _ := strings.Cut(s, "\n")
	if len(line) > 200 {
		line = line[:200]
	}
	return line
}

// claudeSignOutFork deletes a fork's copy of Claude Code's sign-in, so it starts signed out
// (agentproto.KindClaudeSignOut). Every fork is asked, whoever owns it and whatever it runs: a
// home may hold a sign-in from an earlier owner, and the guest does nothing without one. A fork
// whose guest couldn't do it is told of (ForkSignInKept), not only logged.
func (m *Manager) claudeSignOutFork(ctx context.Context, rec store.Sandbox) {
	err := m.Hub.ClaudeSignOut(ctx, rec.ID)
	if err == nil {
		return
	}
	m.Log.Warn("signing the fork's Claude Code out", "sandbox", rec.ID, "err", err)
	if m.ForkSignInKept != nil {
		m.ForkSignInKept(ctx, rec, err)
	}
}

// ClaudeSignInState is ClaudeSignInOf for the sign-in check (internal/claudesub): ok is false
// when the computer doesn't run or Claude Code couldn't say.
func (m *Manager) ClaudeSignInState(ctx context.Context, sb store.Sandbox) (signedIn bool, endsBy *time.Time, ok bool) {
	if _, connected := m.Hub.Connected(sb.ID); !connected {
		return false, nil, false
	}
	si, err := m.ClaudeSignInOf(ctx, sb.EnvironmentID, sb.ID)
	if err != nil {
		return false, nil, false
	}
	return si.SignedIn, si.EndsBy, true
}
