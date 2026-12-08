package mcp

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

// An environment may have any number of servers from the same source: two sites of one
// tracker, two workspaces of one chat. Each is its own server, with its own slug, secrets
// (named by the slug), broker VM, companions, network rules, tool policies and computers. A
// server.json, template or registry entry only suggests a slug and a title: freeName makes them
// the environment's next free ones, so a second instance is one more Add away.

// maxInstances bounds the numbers freeName tries.
const maxInstances = 99

// freeName answers slug and title as they are when the environment has no server with the slug
// and the slug is free to take, and otherwise the first free slug-N, from 2 up, with "title (N)"
// when another server has the slug (a name Studio keeps for itself keeps its title).
func (s *Service) freeName(ctx context.Context, envID, slug, title string) (string, string, error) {
	list, err := s.Store.MCPServers(ctx, envID)
	if err != nil {
		return slug, title, err
	}
	taken := map[string]bool{}
	for _, m := range list {
		taken[m.Slug] = true
	}
	if !taken[slug] && !isReserved(slug) {
		return slug, title, nil
	}
	for n := 2; n <= maxInstances; n++ {
		end := fmt.Sprintf("-%d", n)
		base := slug
		if len(base)+len(end) > 32 {
			base = strings.TrimRight(base[:32-len(end)], "-")
		}
		if next := base + end; !taken[next] && !isReserved(next) && Slug.MatchString(next) {
			if taken[slug] {
				title = numbered(title, n)
			}
			return next, title, nil
		}
	}
	return slug, title, nil
}

// numbered is a title with an instance's number: "Tracker (2)".
func numbered(title string, n int) string {
	if title == "" {
		return ""
	}
	return fmt.Sprintf("%s (%d)", title, n)
}

// Suggest fills in a parsed server's slug and title as the environment's next free ones, for
// the setup form.
func (s *Service) Suggest(ctx context.Context, envID string, p *Parsed) error {
	slug, title, err := s.freeName(ctx, envID, p.Slug, p.Title)
	if err != nil {
		return err
	}
	p.Slug, p.Title = slug, title
	return nil
}

// isReserved tells whether a slug is a name no server may take.
func isReserved(slug string) bool {
	return slug == "studio" || slices.Contains(ReservedSlugs, slug)
}
