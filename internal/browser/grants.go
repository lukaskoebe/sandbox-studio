package browser

import (
	"context"
	"slices"
	"strings"

	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/policy"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// GrantSources are the browsers' kept answers (docs/approvals.md#standing-answers): the patterns
// that allow or deny an action, and what was allowed for a browser's session.
func (s *Service) GrantSources() []approvals.Source {
	return []approvals.Source{patternGrants{s}, sessionGrants{s}}
}

// patternGrants are the patterns that decide actions. A pattern that marks fields sensitive
// answers no request, so it isn't one.
type patternGrants struct{ s *Service }

// PatternGrantSource is the source of the patterns' grants.
const PatternGrantSource = "browser-pattern"

func (patternGrants) GrantSource() string { return PatternGrantSource }

// patternWhat says what a pattern covers, as "click on https://shop.example (button Buy*)".
func patternWhat(p store.BrowserPattern) string {
	action := p.Action
	if action == "*" {
		action = "every action"
	}
	what := action + " on " + p.Origin
	if el := strings.TrimSpace(p.Role + " " + p.Label); el != "" {
		what += " (" + el + ")"
	}
	return what
}

func (g patternGrants) Grants(ctx context.Context, envID string) ([]approvals.Grant, error) {
	list, err := g.s.Store.EnvironmentBrowserPatterns(ctx, envID)
	if err != nil {
		return nil, err
	}
	var out []approvals.Grant
	for _, p := range list {
		if p.Verdict != store.BrowserAllow && p.Verdict != store.BrowserDeny {
			continue
		}
		at := p.CreatedAt
		out = append(out, approvals.Grant{ID: p.ID, Kind: KindAction, Effect: p.Verdict, What: patternWhat(p), Scope: "teammate", TeammateID: p.TeammateID,
			Lifetime: approvals.LifetimeOf(p.ExpiresAt), ExpiresAt: p.ExpiresAt, Origin: p.Source, CreatedAt: &at, Refs: map[string]string{"pattern": p.ID}})
	}
	return out, nil
}

func (g patternGrants) RevokeGrant(ctx context.Context, envID, id string) error {
	list, err := g.s.Store.EnvironmentBrowserPatterns(ctx, envID)
	if err != nil {
		return err
	}
	for _, p := range list {
		if p.ID == id && (p.Verdict == store.BrowserAllow || p.Verdict == store.BrowserDeny) {
			return g.s.Store.DeleteBrowserPattern(ctx, envID, p.TeammateID, id)
		}
	}
	return store.ErrNotFound
}

// sessionGrants are the sites and hosts the user allowed for a browser's session (scope.go):
// network answers that hold until the browser stops, kept in memory.
type sessionGrants struct{ s *Service }

func (sessionGrants) GrantSource() string { return "browser-session" }

func (g sessionGrants) Grants(_ context.Context, envID string) ([]approvals.Grant, error) {
	g.s.mu.Lock()
	defer g.s.mu.Unlock()
	var out []approvals.Grant
	for teammate, st := range g.s.states {
		if st == nil || st.env != envID {
			continue
		}
		for _, site := range st.sites {
			out = append(out, approvals.Grant{ID: teammate + ".site." + site, Kind: policy.KindRequest, Effect: store.ActionAllow,
				What: "the site " + site + ", in the browser", Scope: "teammate", TeammateID: teammate, Lifetime: approvals.Session, Origin: store.OriginApproval})
		}
		for _, host := range st.hosts {
			out = append(out, approvals.Grant{ID: teammate + ".host." + host, Kind: policy.KindRequest, Effect: store.ActionAllow,
				What: host + ", in the browser", Scope: "teammate", TeammateID: teammate, Lifetime: approvals.Session, Origin: store.OriginApproval})
		}
	}
	return out, nil
}

func (g sessionGrants) RevokeGrant(_ context.Context, envID, id string) error {
	teammate, rest, ok := strings.Cut(id, ".")
	if !ok {
		return store.ErrNotFound
	}
	what, value, ok := strings.Cut(rest, ".")
	if !ok {
		return store.ErrNotFound
	}
	g.s.mu.Lock()
	defer g.s.mu.Unlock()
	st := g.s.states[teammate]
	if st == nil || st.env != envID {
		return store.ErrNotFound
	}
	list := &st.sites
	if what == "host" {
		list = &st.hosts
	} else if what != "site" {
		return store.ErrNotFound
	}
	i := slices.Index(*list, value)
	if i < 0 {
		return store.ErrNotFound
	}
	*list = slices.Delete(*list, i, i+1)
	return nil
}
