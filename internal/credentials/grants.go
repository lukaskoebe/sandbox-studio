package credentials

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// runGrant is an answer for a sandbox's run: it holds until the sandbox stops.
type runGrant struct {
	env, sandbox, secret string
	started              int64 // the run's start, as the approval named it
	at                   time.Time
}

// GrantSources are the credentials' kept answers (docs/approvals.md#standing-answers): those
// for good or for a time, and those that hold until a sandbox stops.
func (s *Service) GrantSources() []approvals.Source {
	return []approvals.Source{keptGrants{s}, runGrants{s}}
}

// secretNames are an environment's secrets by ID, for what a grant says it covers.
func (s *Service) secretNames(ctx context.Context, envID string) (map[string]string, error) {
	list, err := s.Store.Secrets(ctx, envID)
	if err != nil {
		return nil, err
	}
	names := make(map[string]string, len(list))
	for _, sec := range list {
		names[sec.ID] = sec.Name
	}
	return names, nil
}

func what(names map[string]string, secretID string) string {
	if n := names[secretID]; n != "" {
		return "credentials from " + n
	}
	return "credentials from a secret that is gone"
}

// keptGrants are the grants in the store: a teammate's, or a sandbox's.
type keptGrants struct{ s *Service }

func (keptGrants) GrantSource() string { return "credential" }

func (k keptGrants) Grants(ctx context.Context, envID string) ([]approvals.Grant, error) {
	list, err := k.s.Store.CredentialGrants(ctx, envID)
	if err != nil {
		return nil, err
	}
	names, err := k.s.secretNames(ctx, envID)
	if err != nil {
		return nil, err
	}
	out := make([]approvals.Grant, 0, len(list))
	for _, g := range list {
		at := g.CreatedAt
		gr := approvals.Grant{Kind: Kind, Effect: store.ActionAllow, What: what(names, g.SecretID), Lifetime: approvals.LifetimeOf(g.ExpiresAt),
			ExpiresAt: g.ExpiresAt, Origin: store.OriginApproval, CreatedAt: &at, Refs: map[string]string{"secret": g.SecretID}}
		if g.TeammateID != "" {
			gr.ID, gr.Scope, gr.TeammateID = g.SecretID+".t."+g.TeammateID, "teammate", g.TeammateID
		} else {
			gr.ID, gr.Scope, gr.SandboxID = g.SecretID+".s."+g.SandboxID, "sandbox", g.SandboxID
		}
		out = append(out, gr)
	}
	return out, nil
}

func (k keptGrants) RevokeGrant(ctx context.Context, envID, id string) error {
	parts := strings.Split(id, ".")
	if len(parts) != 3 {
		return store.ErrNotFound
	}
	g := store.CredentialGrant{EnvironmentID: envID, SecretID: parts[0]}
	switch parts[1] {
	case "t":
		g.TeammateID = parts[2]
	case "s":
		g.SandboxID = parts[2]
	default:
		return store.ErrNotFound
	}
	return k.s.Store.RevokeCredentialGrant(ctx, g)
}

// runGrants are the answers that hold until a sandbox stops. They live in memory, so a
// restart of Studio ends them too.
type runGrants struct{ s *Service }

func (runGrants) GrantSource() string { return "credential-run" }

func runID(g runGrant) string {
	return g.secret + "." + g.sandbox + "." + strconv.FormatInt(g.started, 10)
}

func (r runGrants) Grants(ctx context.Context, envID string) ([]approvals.Grant, error) {
	names, err := r.s.secretNames(ctx, envID)
	if err != nil {
		return nil, err
	}
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	var out []approvals.Grant
	for _, g := range r.s.granted {
		if g.env != envID {
			continue
		}
		at := g.at
		out = append(out, approvals.Grant{ID: runID(g), Kind: Kind, Effect: store.ActionAllow, What: what(names, g.secret), Scope: "sandbox",
			SandboxID: g.sandbox, Lifetime: approvals.Session, Origin: store.OriginApproval, CreatedAt: &at, Refs: map[string]string{"secret": g.secret}})
	}
	return out, nil
}

func (r runGrants) RevokeGrant(_ context.Context, envID, id string) error {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	for key, g := range r.s.granted {
		if g.env == envID && runID(g) == id {
			delete(r.s.granted, key)
			return nil
		}
	}
	return store.ErrNotFound
}
