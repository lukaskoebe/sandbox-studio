package approvals

import (
	"context"
	"fmt"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Records is what Asks reads; *store.Store is one.
type Records interface {
	Environment(ctx context.Context, id string) (store.Environment, error)
	LookupSandbox(ctx context.Context, id string) (store.Sandbox, error)
	Teammate(ctx context.Context, envID, id string) (store.Teammate, error)
	Sandboxes(ctx context.Context, envID string) ([]store.Sandbox, error)
	WorkingChats(ctx context.Context, envID, sandboxID, teammateID string) ([]store.WorkingChat, error)
}

// Presence is what tells that the user is at a teammate's work beyond the turns on record. A nil
// one, or a missing part, can't tell, and then Asks asks.
type Presence struct {
	// Agent reports whether an agent runs in a terminal of a computer: there, someone started it.
	Agent func(ctx context.Context, sandboxID string) (bool, error)
	// Drives reports whether the user has a teammate's browser in hand.
	Drives func(envID, teammateID string) bool
}

// presenceFor bounds how long a computer gets to say what runs in its terminals.
const presenceFor = 3 * time.Second

// From is where a request comes from.
type From struct {
	Environment string
	// Sandbox is the computer, or the teammate's browser.
	Sandbox string
	// Chat is the chat whose agent asks, where the request names one; "" when it can't be told.
	Chat string
}

// Answer is whether somebody is asked about a request nothing has answered.
type Answer int

const (
	// Ask holds the request for the user's answer.
	Ask Answer = iota
	// Deny records it and fails at once: the environment asks nobody (store.UnknownDeny).
	Deny
	// Alone records it and fails at once: the teammate works on its own, and nobody is there.
	Alone
)

// Asks reports whether a person is asked about a request that nothing has answered: no standing
// answer, nothing allowed without asking, no reviewer. They are, unless
//   - the environment is set to deny such requests, or
//   - the computer's teammate acts on its own (store.OwnActs) and nobody is there: every turn that
//     runs on the computer was started without the user, and no agent runs in a terminal.
//
// Then the request is recorded as any other and the action fails at once instead of being held
// (docs/approvals.md#nobody-to-ask). A request that names its chat is judged by that chat. It
// only ever refuses what would have waited, and allows nothing: so whatever can't be read or told
// asks, as a held action can still be answered and a failed one can't.
func Asks(ctx context.Context, r Records, there *Presence, from From) Answer {
	if r == nil {
		return Ask
	}
	if e, err := r.Environment(ctx, from.Environment); err == nil && e.Unknown == store.UnknownDeny {
		return Deny
	}
	if alone(ctx, r, there, from) {
		return Alone
	}
	return Ask
}

// alone reports whether the request comes from a teammate that acts on its own while nobody is
// there. Anything it can't tell is false.
func alone(ctx context.Context, r Records, there *Presence, from From) bool {
	if from.Sandbox == "" {
		return false
	}
	sb, err := r.LookupSandbox(ctx, from.Sandbox)
	if err != nil || sb.EnvironmentID != from.Environment || sb.TeammateID == "" {
		return false
	}
	tm, err := r.Teammate(ctx, sb.EnvironmentID, sb.TeammateID)
	if err != nil || tm.OnItsOwn != store.OwnActs {
		return false
	}
	// A browser runs no chat of its own: whoever works on any of its teammate's computers may be
	// the one whose page asks.
	browser, computers, all := sb.Kind == store.SandboxKindBrowser, []string{sb.ID}, ""
	if browser {
		if there == nil || there.Drives == nil || there.Drives(sb.EnvironmentID, tm.ID) {
			return false
		}
		list, err := r.Sandboxes(ctx, sb.EnvironmentID)
		if err != nil {
			return false
		}
		computers, all = nil, tm.ID
		for _, c := range list {
			if c.TeammateID == tm.ID && c.Kind == "" {
				computers = append(computers, c.ID)
			}
		}
	}
	working, err := r.WorkingChats(ctx, sb.EnvironmentID, sb.ID, all)
	if err != nil || len(working) == 0 {
		return false
	}
	if from.Chat != "" {
		for _, c := range working {
			if c.ID == from.Chat {
				return c.WorksAlone()
			}
		}
	}
	for _, c := range working {
		if !c.WorksAlone() {
			return false
		}
	}
	if there == nil || there.Agent == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, presenceFor)
	defer cancel()
	for _, id := range computers {
		if agent, err := there.Agent(ctx, id); err != nil || agent {
			return false
		}
	}
	return true
}

// Hold is how long a request waits for a person: hold when somebody is asked, else not at all.
func (a Answer) Hold(hold time.Duration) time.Duration {
	if a != Ask {
		return 0
	}
	return hold
}

// Refusal is what the one who asked hears when nobody is asked: what wasn't allowed, that waiting
// won't help, that the request is on record, and what to do instead.
func (a Answer) Refusal(what string) string {
	if a == Alone {
		return fmt.Sprintf("%s isn't allowed ahead, and you work on your own right now: the user started none of the turns that run here, so Studio refused it at once instead of waiting for them. "+
			"The request is recorded for the user. Retrying won't help until they have allowed it. Go on with what is allowed, or end your turn and say what you need and why", what)
	}
	return fmt.Sprintf("%s isn't allowed ahead, and this environment asks nobody: it denies whatever nothing allows yet. "+
		"The request is recorded for the user. Retrying won't help until they have allowed it", what)
}
