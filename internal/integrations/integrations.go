// Package integrations is the seam between Studio's core and the services it offers
// sandboxes on the host (docs/git-review.md). An integration serves virtual hosts under
// studio.internal through the gateway and settles the approvals it raises; the core
// knows nothing else about it. The git review remote is the first one.
package integrations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentcall"
	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/gateway"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Decision actions, as the inbox sends them.
const (
	Allow   = "allow"
	Deny    = "deny"
	Dismiss = "dismiss"
)

// ErrAction marks a decision an approval kind does not support.
var ErrAction = errors.New("unsupported action")

// Decision is the user's answer to an approval, in the one form every kind takes
// (docs/design/gates-and-grants.md). What kinds share is spelled out; a kind's own options,
// such as an edited pull request title, come as JSON that the kind reads into a type of its own.
type Decision struct {
	Action string // Allow, Deny or Dismiss
	Note   string // optional, passed on to the sandbox where the integration can
	// Lifetime is how long the answer holds, one of the kind's Lifetimes. Zero is the kind's
	// usual one: once for most, and for credentials until the sandbox stops.
	Lifetime approvals.Lifetime
	// Scope is whom a kept answer covers: sandbox, teammate or environment. Empty is the
	// kind's usual one, and a kind whose scope is fixed takes no other.
	Scope string
	// Options are the kind's own, checked against ApprovalKind.Options before Decide runs when
	// they came through the API. Empty: none.
	Options json.RawMessage
}

// Always reports whether the answer is to be kept until someone removes it.
func (d Decision) Always() bool { return d.Lifetime.Kind == approvals.Always }

// Read reads the decision's options into v, a pointer to the kind's options. Without options
// v stays as it is.
func (d Decision) Read(v any) error {
	if len(d.Options) == 0 || string(d.Options) == "null" {
		return nil
	}
	if err := json.Unmarshal(d.Options, v); err != nil {
		return fmt.Errorf("%w: options: %v", ErrAction, err)
	}
	return nil
}

// Options writes a kind's options for a Decision.
func Options(v any) json.RawMessage {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(fmt.Sprintf("integrations: options %T: %v", v, err))
	}
	return raw
}

// ApprovalKind settles approvals of one kind. Decide moves a pending approval out of
// pending (store.ErrNotFound if it is not pending) and does whatever the decision implies.
type ApprovalKind struct {
	Kind   string
	Decide func(ctx context.Context, a store.Approval, d Decision) error
	// Lifetimes are how long an answer to this kind can hold: approvals.Once, Session, Always,
	// and Timed for a time. Empty: the kind keeps no answer, and a decision names once or none.
	Lifetimes []string
	// Options is a zero value of the kind's own options, such as PushOptions{}. A decision's
	// options are checked against its fields and their tags (maxLength, enum and the like, as
	// in the API's types) before Decide gets them. Nil: the kind takes none.
	Options any
	// Outcome, where the kind has one, is what became of a decided approval for the agent's
	// approval_status (docs/agent-cli.md#waiting-for-the-user): a pull request opened or a
	// review posted, with failed as its status when the forge refused it. settled is false
	// while the decision is still being carried out. Nil: an approval is settled once decided.
	Outcome func(ctx context.Context, a store.Approval) (result map[string]any, settled bool, err error)
	// NoWait marks a kind the agent waits on no answer to: news for the user, or a request only
	// the user acts on. Such cards don't hold up the computer's scheduled runs and check-ins.
	NoWait bool
	// Proposed, for a kind with which an agent proposes a change to configuration, says what
	// every such card has in common (approvals.ProposedChange): what it changes and where in
	// the environment file, the change as lines of that file, and why it can't be applied once
	// what it was proposed against changed. For a decided approval it names the change only.
	// Nil: the kind proposes nothing.
	Proposed func(ctx context.Context, a store.Approval) (*approvals.ProposedChange, error)
}

// Takes reports whether an answer to this kind can hold for l. The zero Lifetime, the kind's
// usual one, always can; so can once for a kind that keeps nothing.
func (k ApprovalKind) Takes(l approvals.Lifetime) bool {
	if l.IsZero() {
		return true
	}
	if len(k.Lifetimes) == 0 {
		return l.Kind == approvals.Once
	}
	return slices.Contains(k.Lifetimes, l.Class())
}

// Tool is an MCP tool an integration serves to agents. Def is its definition in the
// guest's `studio-agent mcp` (agentcall.Tools); a call the agent makes comes back to Handle
// under Def.Name, with the sandbox that made it, as the channel named it. Handle returns a
// result, which the agent reads as JSON, or an error: a ToolError is shown to the agent as it
// is, any other error is logged and the agent gets only "<tool> failed".
type Tool struct {
	Def    agentcall.Tool
	Handle func(ctx context.Context, sb store.Sandbox, params json.RawMessage) (any, error)
}

// Job is periodic background work of an integration. Run goes every Every until the
// context ends; a failed run is logged and the next one still goes on time.
type Job struct {
	Name  string
	Every time.Duration
	Run   func(ctx context.Context) error
}

// toolError is a tool error the agent reads as it is.
type toolError struct{ msg string }

func (e toolError) Error() string { return e.msg }

// ToolError is an error from a tool's handler whose message is meant for the agent.
func ToolError(format string, args ...any) error {
	return toolError{fmt.Sprintf(format, args...)}
}

// IsToolError reports whether err is a ToolError.
func IsToolError(err error) bool {
	var te toolError
	return errors.As(err, &te)
}

// Integration is a host-side service for sandboxes. An integration without MCP tools or
// jobs returns nil from Tools or Jobs.
type Integration interface {
	ID() string
	Routes() []gateway.VirtualHost
	ApprovalKinds() []ApprovalKind
	Tools() []Tool
	Jobs() []Job
}

// Set is the integrations Studio runs.
type Set []Integration

// Routes collects every integration's virtual hosts.
func (s Set) Routes() []gateway.VirtualHost {
	var out []gateway.VirtualHost
	for _, i := range s {
		out = append(out, i.Routes()...)
	}
	return out
}

// GrantSources are the stores of kept answers of the integrations that have one: an
// integration with a GrantSources method (docs/approvals.md#standing-answers).
func (s Set) GrantSources() approvals.Sources {
	var out approvals.Sources
	for _, in := range s {
		if g, ok := in.(interface{ GrantSources() []approvals.Source }); ok {
			out = append(out, g.GrantSources()...)
		}
	}
	return out
}

// Kind returns the settler for an approval kind, if an integration owns it.
func (s Set) Kind(kind string) (ApprovalKind, bool) {
	for _, i := range s {
		for _, k := range i.ApprovalKinds() {
			if k.Kind == kind {
				return k, true
			}
		}
	}
	return ApprovalKind{}, false
}

// Proposed is what an approval proposes to change, if its kind is a proposal's: nil for any
// other kind, and when the kind can't read the approval.
func (s Set) Proposed(ctx context.Context, a store.Approval) *approvals.ProposedChange {
	k, ok := s.Kind(a.Kind)
	if !ok || k.Proposed == nil {
		return nil
	}
	p, err := k.Proposed(ctx, a)
	if err != nil {
		return nil
	}
	return p
}

// NoWaitKinds lists the approval kinds the agent waits on no answer to (ApprovalKind.NoWait).
func (s Set) NoWaitKinds() []string {
	var out []string
	for _, i := range s {
		for _, k := range i.ApprovalKinds() {
			if k.NoWait {
				out = append(out, k.Kind)
			}
		}
	}
	return out
}

// Tool returns the MCP tool a guest's call names, if an integration serves it.
func (s Set) Tool(name string) (Tool, bool) {
	for _, i := range s {
		for _, t := range i.Tools() {
			if t.Def.Name == name {
				return t, true
			}
		}
	}
	return Tool{}, false
}

// RunJobs runs every integration's jobs until ctx ends. Jobs with a non-positive interval
// are not run.
func (s Set) RunJobs(ctx context.Context, log *slog.Logger) {
	var wg sync.WaitGroup
	for _, i := range s {
		for _, j := range i.Jobs() {
			if j.Every <= 0 {
				continue
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				runJob(ctx, j, log)
			}()
		}
	}
	wg.Wait()
}

func runJob(ctx context.Context, j Job, log *slog.Logger) {
	t := time.NewTicker(j.Every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if err := j.Run(ctx); err != nil && ctx.Err() == nil {
			log.Warn("integration job failed", "job", j.Name, "err", err)
		}
	}
}
