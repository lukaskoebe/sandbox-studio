package approvals

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Grant is an answer that stays: what a decision, a person in the settings or the reviewer left
// behind, so that the requests it covers aren't asked about. Every kind keeps its own in a
// store of its own; this is what they have in common, for one list of what stays allowed
// (docs/approvals.md#standing-answers).
type Grant struct {
	ID     string `json:"id" doc:"The source and the source's own ID, as rule:<rule ID>"`
	Source string `json:"source" doc:"Where it is kept: rule, browser-pattern, browser-session, mcp-tool, mcp-rule, credential, credential-run, teammate-ask or git-rule"`
	Kind   string `json:"kind" doc:"The approval kind whose requests it answers, such as network or mcp.call"`
	Effect string `json:"effect" enum:"allow,deny"`
	What   string `json:"what" doc:"What it covers, in words: a host with its ports, an action on an origin, a server's tool, a secret"`
	// Scope is whom it covers, with the sandbox or teammate that it names.
	Scope      string `json:"scope" enum:"sandbox,teammate,environment"`
	SandboxID  string `json:"sandboxId,omitempty"`
	TeammateID string `json:"teammateId,omitempty"`
	// Sandbox and Teammate are their names, which the API fills in.
	Sandbox  string `json:"sandbox,omitempty" doc:"The name of the sandbox it covers"`
	Teammate string `json:"teammate,omitempty" doc:"The name of the teammate it covers"`
	// Lifetime is Always, Session or Timed; ExpiresAt is set for Timed.
	Lifetime  string     `json:"lifetime" enum:"always,session,time"`
	ExpiresAt *time.Time `json:"expiresAt,omitempty" doc:"When it stops holding, for the lifetime time"`
	Origin    string     `json:"origin,omitempty" enum:"manual,approval,reviewer,curated" doc:"Who made it: a person in the settings, an answer to an approval, the AI reviewer or the curated list. Absent when Studio didn't record it"`
	Hits      *int       `json:"hits,omitempty" doc:"Requests it decided, where its kind counts them"`
	LastHitAt *time.Time `json:"lastHitAt,omitempty"`
	CreatedAt *time.Time `json:"createdAt,omitempty"`
	// Refs name what the grant belongs to, for a link to where its kind shows it.
	Refs map[string]string `json:"refs,omitempty" doc:"IDs of what it belongs to, by what they are: rule, pattern, mcp, tool, secret"`
}

// Source is one store of kept answers.
type Source interface {
	// GrantSource names the source; it starts the ID of each of its grants.
	GrantSource() string
	// Grants lists the environment's kept answers that still hold, with IDs of the source's
	// own.
	Grants(ctx context.Context, envID string) ([]Grant, error)
	// RevokeGrant removes one, so what it covered is asked about again. store.ErrNotFound if
	// the environment has no such grant.
	RevokeGrant(ctx context.Context, envID, id string) error
}

// Sources are every store of kept answers.
type Sources []Source

// List lists what stays answered in an environment, across sources: by kind, then by what it
// covers.
func (ss Sources) List(ctx context.Context, envID string) ([]Grant, error) {
	out := []Grant{}
	for _, s := range ss {
		list, err := s.Grants(ctx, envID)
		if err != nil {
			return nil, fmt.Errorf("%s grants: %w", s.GrantSource(), err)
		}
		for _, g := range list {
			g.Source = s.GrantSource()
			g.ID = g.Source + ":" + g.ID
			out = append(out, g)
		}
	}
	slices.SortStableFunc(out, func(a, b Grant) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.What, b.What), cmp.Compare(a.ID, b.ID))
	})
	return out, nil
}

// Revoke removes the grant with an ID as List gives it.
func (ss Sources) Revoke(ctx context.Context, envID, id string) error {
	source, own, ok := strings.Cut(id, ":")
	if !ok || own == "" {
		return store.ErrNotFound
	}
	for _, s := range ss {
		if s.GrantSource() == source {
			return s.RevokeGrant(ctx, envID, own)
		}
	}
	return store.ErrNotFound
}

// LifetimeOf is a grant's lifetime from when it expires: Timed with an expiry, Always without.
func LifetimeOf(expiresAt *time.Time) string {
	if expiresAt != nil {
		return Timed
	}
	return Always
}
