package policy

import (
	"context"
	"strconv"
	"strings"

	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// The engine is the source of the network's kept answers (docs/approvals.md#standing-answers):
// the rules that allow or deny. A rule that publishes a port through Caddy answers no request
// of a sandbox, so it isn't one.

// GrantSource names the rules as a source of grants.
func (e *Engine) GrantSource() string { return "rule" }

// ruleWhat says what a rule covers, as "GET api.example.com:443 /repos/*".
func ruleWhat(r store.Rule) string {
	var b strings.Builder
	if r.Method != "" {
		b.WriteString(r.Method + " ")
	}
	b.WriteString(r.Host)
	if len(r.Ports) > 0 {
		ports := make([]string, len(r.Ports))
		for i, p := range r.Ports {
			ports[i] = strconv.Itoa(p)
		}
		b.WriteString(":" + strings.Join(ports, ","))
	}
	if r.PathPrefix != "" {
		b.WriteString(" " + r.PathPrefix)
	}
	if r.Action == store.ActionProxy {
		b.WriteString(", with its secrets")
	}
	if r.BrowserOnly {
		b.WriteString(", in browsers")
	}
	return b.String()
}

// Grants lists the environment's rules that allow or deny and still hold.
func (e *Engine) Grants(ctx context.Context, envID string) ([]approvals.Grant, error) {
	rules, err := e.Store.Rules(ctx, envID)
	if err != nil {
		return nil, err
	}
	now := e.now()
	var out []approvals.Grant
	for _, r := range rules {
		if r.Action != store.ActionAllow && r.Action != store.ActionDeny && r.Action != store.ActionProxy {
			continue
		}
		if r.ExpiresAt != nil && !r.ExpiresAt.After(now) {
			continue
		}
		g := approvals.Grant{ID: r.ID, Kind: KindNetwork, Effect: store.ActionAllow, What: ruleWhat(r), Scope: "environment",
			Lifetime: approvals.LifetimeOf(r.ExpiresAt), ExpiresAt: r.ExpiresAt, Origin: r.Origin, LastHitAt: r.LastHitAt,
			Refs: map[string]string{"rule": r.ID}}
		if r.Action == store.ActionDeny {
			g.Effect = store.ActionDeny
		}
		switch {
		case r.SandboxID != "":
			g.Scope, g.SandboxID = "sandbox", r.SandboxID
		case r.TeammateID != "":
			g.Scope, g.TeammateID = "teammate", r.TeammateID
		}
		hits, at := r.Hits, r.CreatedAt
		g.Hits, g.CreatedAt = &hits, &at
		out = append(out, g)
	}
	return out, nil
}

// RevokeGrant deletes the rule, as the Rules page does, and settles what waits.
func (e *Engine) RevokeGrant(ctx context.Context, envID, id string) error {
	if err := e.Store.DeleteRule(ctx, envID, id); err != nil {
		return err
	}
	return e.Settle(ctx, envID)
}
