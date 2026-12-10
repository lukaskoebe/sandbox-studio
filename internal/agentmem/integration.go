package agentmem

import (
	"context"
	"encoding/json"

	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/gateway"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// The service is an integration only to settle memory.share and memory.conflict
// approvals; it serves no hosts.
var _ integrations.Integration = (*Service)(nil)

func (s *Service) ID() string                    { return "memory" }
func (s *Service) Routes() []gateway.VirtualHost { return nil }

func (s *Service) ApprovalKinds() []integrations.ApprovalKind {
	return []integrations.ApprovalKind{{Kind: ApprovalKind, Decide: s.decide, NoWait: true, Proposed: shareProposed},
		{Kind: ConflictApprovalKind, Decide: s.decideConflict, NoWait: true}}
}

// shareProposed is a proposal for shared memory as the proposals' frame shows it. Memory
// isn't part of the environment file, so it has no path and no lines of it.
func shareProposed(_ context.Context, a store.Approval) (*approvals.ProposedChange, error) {
	var p SharePayload
	if err := json.Unmarshal(a.Payload, &p); err != nil {
		return nil, err
	}
	out := &approvals.ProposedChange{What: "Shared memory", Verb: approvals.Adds, By: p.TeammateName}
	if p.Page != nil && p.Page.PageID != "" {
		out.Verb = approvals.Changes
	}
	return out, nil
}

// Tools and Jobs: memory's tools are answered by HandleCall, which the hub routes to by
// method name, and it runs no integration job.
func (s *Service) Tools() []integrations.Tool { return nil }
func (s *Service) Jobs() []integrations.Job   { return nil }

// decide settles a memory.share request: DecideShare marks it decided together with the
// write, so a failed write leaves it pending and a second click can't write it twice.
func (s *Service) decide(ctx context.Context, a store.Approval, d integrations.Decision) error {
	status := map[string]string{integrations.Allow: store.StatusApproved, integrations.Deny: store.StatusDenied,
		integrations.Dismiss: store.StatusDismissed}[d.Action]
	if status == "" {
		return integrations.ErrAction
	}
	if _, err := s.DecideShare(ctx, a, status); err != nil {
		return err
	}
	if s.Notify != nil {
		s.Notify(a.EnvironmentID)
	}
	return nil
}
