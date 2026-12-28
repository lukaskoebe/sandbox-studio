package sandboxes

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/teammates"
)

// Claude Code isn't in the base image, nor its chat adapter. A computer whose owner teammate
// runs it installs them on its first start, when its guest connects: the guest installs
// Anthropic's native build in the home (agentproto.ClaudeCodeVersion), and the adapter with npm
// (agentproto.ClaudeACPVersion). A session start waits for an install that runs.

// claudeRetry is how long a failed install waits before a connect tries again.
const claudeRetry = 5 * time.Minute

// claudeWait is how long a session start waits for an install before it gives up.
const claudeWait = 3 * time.Minute

// ErrClaudeInstalling refuses a session start while Claude Code is still being installed.
var ErrClaudeInstalling = errors.New("Claude Code is still being installed in this computer")

type claudeInstalls struct {
	mu      sync.Mutex
	running map[string]*claudeInstall // sandbox ID → the install that runs
	has     map[string]bool           // sandbox ID → it has Claude Code
	failed  map[string]time.Time      // sandbox ID → when its last install failed
}

// ClaudeKinds tells the gateway which computers run Claude Code, and which of those belong to a
// terminal-only teammate (gateway.Gateway.ClaudeCode).
type ClaudeKinds struct {
	Store *store.Store
	mu    sync.Mutex
	seen  map[string]claudeKind // sandbox ID → what Of last found
}

type claudeKind struct {
	runs, terminal bool
	at             time.Time
}

// claudeKindTTL is how long Of trusts what it found: a teammate's harness or provider rarely
// changes, and the gateway asks on every connection.
const claudeKindTTL = 10 * time.Second

// Of reports whether computer sb's owner teammate runs Claude Code, and whether its provider
// makes it terminal only (teammates.TerminalOnly).
func (c *ClaudeKinds) Of(ctx context.Context, sb store.Sandbox) (runs, terminal bool) {
	if sb.Kind != "" || sb.TeammateID == "" {
		return false, false
	}
	c.mu.Lock()
	k, ok := c.seen[sb.ID]
	c.mu.Unlock()
	if ok && time.Since(k.at) < claudeKindTTL {
		return k.runs, k.terminal
	}
	k = claudeKind{at: time.Now()}
	if t, err := c.Store.Teammate(ctx, sb.EnvironmentID, sb.TeammateID); err == nil && t.Runs(teammates.HarnessClaude) {
		k.runs = true
		// Only the default can be terminal only: chats run on the others.
		if p, err := c.Store.Provider(ctx, sb.EnvironmentID, t.ProviderID); err == nil {
			k.terminal = teammates.TerminalOnly(p.Kind)
		}
	}
	c.mu.Lock()
	if c.seen == nil {
		c.seen = map[string]claudeKind{}
	}
	c.seen[sb.ID] = k
	c.mu.Unlock()
	return k.runs, k.terminal
}

type claudeInstall struct {
	done chan struct{}
	err  error
}

// runsClaude reports whether sb is a computer whose owner teammate runs Claude Code, by default or
// besides.
func (m *Manager) runsClaude(ctx context.Context, sb store.Sandbox) bool {
	if sb.Kind != "" || sb.TeammateID == "" {
		return false
	}
	t, err := m.Store.Teammate(ctx, sb.EnvironmentID, sb.TeammateID)
	return err == nil && t.Runs(teammates.HarnessClaude)
}

// claudeCodeSoon starts installing Claude Code in a connected computer that needs it, without
// waiting. Configure calls it on every connect; an install runs once.
func (m *Manager) claudeCodeSoon(ctx context.Context, sb store.Sandbox) {
	if !m.runsClaude(ctx, sb) {
		return
	}
	m.claude.mu.Lock()
	defer m.claude.mu.Unlock()
	if m.claude.has[sb.ID] || m.claude.running[sb.ID] != nil || time.Since(m.claude.failed[sb.ID]) < claudeRetry {
		return
	}
	m.startClaudeInstall(sb)
}

// startClaudeInstall runs one install of sb; m.claude.mu is held.
func (m *Manager) startClaudeInstall(sb store.Sandbox) *claudeInstall {
	if m.claude.running == nil {
		m.claude.running, m.claude.has, m.claude.failed = map[string]*claudeInstall{}, map[string]bool{}, map[string]time.Time{}
	}
	in := &claudeInstall{done: make(chan struct{})}
	m.claude.running[sb.ID] = in
	go func() {
		in.err = m.installClaude(sb)
		m.claude.mu.Lock()
		delete(m.claude.running, sb.ID)
		if in.err == nil {
			m.claude.has[sb.ID] = true
		} else {
			m.claude.failed[sb.ID] = time.Now()
		}
		m.claude.mu.Unlock()
		close(in.done)
	}()
	return in
}

// installClaude asks the guest whether it has Claude Code and installs it if not.
func (m *Manager) installClaude(sb store.Sandbox) error {
	ctx, cancel := context.WithTimeout(context.Background(), updateAsk)
	defer cancel()
	t, err := m.Hub.Tools(ctx, sb.ID)
	if err != nil {
		if errors.Is(guestError(err), ErrGuestTooOld) {
			return nil // a guest that old has the image's Claude Code
		}
		return err
	}
	version := agentproto.ClaudeCodeVersion
	i := slices.IndexFunc(t.Harnesses, func(h agentproto.HarnessVersion) bool { return h.Harness == teammates.HarnessClaude })
	if i >= 0 && t.ClaudeACP != "" {
		return nil
	}
	if i >= 0 {
		// Claude Code is there, its chat adapter isn't, as after a rebase brought a new root
		// disk: the guest installs only the adapter for the version it has.
		version = t.Harnesses[i].Version
	}
	m.Log.Info("installing Claude Code", "sandbox", sb.ID, "version", version, "adapter", t.ClaudeACP == "")
	if _, err := m.Hub.UpdateHarness(ctx, sb.ID, agentproto.HarnessUpdate{Harness: teammates.HarnessClaude, Version: version, Adapter: true}); err != nil {
		m.Log.Warn("installing Claude Code", "sandbox", sb.ID, "err", err)
		return err
	}
	m.Log.Info("installed Claude Code", "sandbox", sb.ID)
	return nil
}

// ClaudeInstalling reports whether Claude Code's install runs in computer id: the gateway lets
// it reach npm's registry only then, for the chat adapter (gateway.Gateway.ClaudeInstalling).
func (m *Manager) ClaudeInstalling(id string) bool {
	m.claude.mu.Lock()
	defer m.claude.mu.Unlock()
	return m.claude.running[id] != nil
}

// EnsureClaudeCode makes sure a computer whose teammate runs Claude Code has it before a
// session starts: it waits for an install that runs, or runs one. ErrClaudeInstalling means it
// took longer than a session start waits.
func (m *Manager) EnsureClaudeCode(ctx context.Context, sb store.Sandbox) error {
	// A computer whose guest isn't connected fails the start on its own.
	if _, ok := m.Hub.Connected(sb.ID); !ok || !m.runsClaude(ctx, sb) {
		return nil
	}
	m.claude.mu.Lock()
	if m.claude.has[sb.ID] {
		m.claude.mu.Unlock()
		return nil
	}
	in := m.claude.running[sb.ID]
	if in == nil {
		in = m.startClaudeInstall(sb)
	}
	m.claude.mu.Unlock()
	wait := time.NewTimer(claudeWait)
	defer wait.Stop()
	select {
	case <-in.done:
		if in.err != nil {
			return fmt.Errorf("installing Claude Code: %w", in.err)
		}
		return nil
	case <-wait.C:
		return ErrClaudeInstalling
	case <-ctx.Done():
		return ctx.Err()
	}
}
