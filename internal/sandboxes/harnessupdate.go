package sandboxes

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// What Studio does in a computer to update a coding agent by itself (internal/harnessupdates):
// it says whether the computer is free, installs a version while keeping the old one, and settles
// that once the new one was tried.

// ErrHarnessUpdating refuses a user's update of a computer Studio is updating by itself.
var ErrHarnessUpdating = errors.New("Studio is updating a coding agent in this computer right now: try again in a few minutes")

const (
	// harnessRoom is the free space an update needs: a harness takes 200 to 400 MB, the old
	// version stays beside it, and the download comes on top.
	harnessRoom = 1 << 30
	settleAsk   = time.Minute
	// terminalQuiet is how long a harness in a terminal must have printed nothing to count as
	// not at work.
	terminalQuiet = 10 * time.Minute
)

// harnessUpdating names the harness Studio updates by itself, by sandbox ID.
type harnessUpdating struct {
	mu  sync.Mutex
	ids map[string]string
	// byHand are the computers where a user's update runs (UpdateHarness).
	byHand map[string]bool
}

// BeginHarnessUpdate marks that Studio updates harness in computer id by itself until done is
// called: the gateway lets its download hosts through and asks the user nothing meanwhile
// (gateway.Gateway.Updating). It is false when the computer is being updated already.
func (m *Manager) BeginHarnessUpdate(id, harness string) (done func(), ok bool) {
	u := &m.harnessUpdates
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.ids[id] != "" || u.byHand[id] {
		return nil, false
	}
	if u.ids == nil {
		u.ids = map[string]string{}
	}
	u.ids[id] = harness
	return func() {
		u.mu.Lock()
		delete(u.ids, id)
		u.mu.Unlock()
	}, true
}

// beginByHand marks that a user's update runs in computer id until done is called, so that Studio
// starts none of its own there. The gateway goes on asking the user about its hosts. It is false when
// the computer is being updated already.
func (m *Manager) beginByHand(id string) (done func(), ok bool) {
	u := &m.harnessUpdates
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.ids[id] != "" || u.byHand[id] {
		return nil, false
	}
	if u.byHand == nil {
		u.byHand = map[string]bool{}
	}
	u.byHand[id] = true
	return func() {
		u.mu.Lock()
		delete(u.byHand, id)
		u.mu.Unlock()
	}, true
}

// HarnessUpdating is the harness Studio updates by itself in computer id now, or "".
func (m *Manager) HarnessUpdating(id string) string {
	m.harnessUpdates.mu.Lock()
	defer m.harnessUpdates.mu.Unlock()
	return m.harnessUpdates.ids[id]
}

// InstallHarness installs version of harness as an update Studio makes by itself, between
// BeginHarnessUpdate and its done: the guest keeps the old version until SettleHarness.
// Tools.Broken says that the new one doesn't run.
func (m *Manager) InstallHarness(ctx context.Context, sb store.Sandbox, harness, version string) (Tools, error) {
	ctx, cancel := context.WithTimeout(ctx, updateAsk)
	defer cancel()
	t, err := m.Hub.UpdateHarness(ctx, sb.ID, agentproto.HarnessUpdate{Harness: harness, Version: version, Keep: true})
	if err != nil {
		return Tools{}, fmt.Errorf("%w: %w", ErrHarnessUpdate, err)
	}
	return withOrigins(t, nil), nil
}

// SettleHarness puts back the version of harness that InstallHarness replaced, or forgets it.
func (m *Manager) SettleHarness(ctx context.Context, id, harness string, restore bool) (Tools, error) {
	ctx, cancel := context.WithTimeout(ctx, settleAsk)
	defer cancel()
	t, err := m.Hub.SettleHarness(ctx, id, agentproto.HarnessKept{Harness: harness, Restore: restore})
	if err != nil {
		return Tools{}, guestError(err)
	}
	return withOrigins(t, nil), nil
}

// HarnessBusy says why Studio can't update harness in computer sb by itself now, or "": the
// computer is being changed, an agent works or waits in a terminal, or a disk has no room.
func (m *Manager) HarnessBusy(ctx context.Context, sb store.Sandbox, harness string) (string, error) {
	unlock, err := m.tryMutation(sb.ID)
	if err != nil {
		return "the computer is being changed", nil
	}
	unlock()
	if m.ClaudeInstalling(sb.ID) {
		return "Claude Code is being installed", nil
	}
	terminals, err := m.Terminals(ctx, sb.EnvironmentID, sb.ID)
	if err != nil {
		return "", err
	}
	for _, t := range terminals {
		switch {
		case !t.Agent:
		case t.Program == harness:
			// It would go on from files that are gone, and a tool it starts later may need them.
			return "it runs in a terminal", nil
		case t.Activity > 0 && time.Since(time.Unix(t.Activity, 0)) < terminalQuiet:
			return "an agent works in a terminal", nil
		}
	}
	disks, err := m.Hub.Disks(ctx, sb.ID)
	if err != nil {
		return "", err
	}
	disk, name := agentproto.DiskRoot, "root"
	if harness == "claude" {
		disk, name = agentproto.DiskHome, "home"
	}
	for _, d := range disks {
		if d.Name == disk && d.Free < harnessRoom {
			return "its " + name + " disk has less than 1 GB free", nil
		}
	}
	return "", nil
}

// Running says whether computer id runs and its guest agent is connected.
func (m *Manager) Running(id string) bool {
	_, ok := m.Hub.Connected(id)
	return ok
}

// HarnessComputers are the computers that run now and whose guest agent is connected.
func (m *Manager) HarnessComputers(ctx context.Context) ([]store.Sandbox, error) {
	all, err := m.Store.AllSandboxes(ctx)
	if err != nil {
		return nil, err
	}
	out := []store.Sandbox{}
	for _, sb := range all {
		if m.Running(sb.ID) && Public(sb) {
			out = append(out, sb)
		}
	}
	return out, nil
}
