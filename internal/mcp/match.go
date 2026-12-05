package mcp

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// How well a name has to fit to count as a match, and to answer a request at once with a
// server the computer has.
const (
	minMatch    = 50
	strongMatch = 85
)

// How many matches of each kind a card shows, and how long the registry may take for one.
const (
	maxMatches      = 3
	registryTimeout = 5 * time.Second
)

// productAliases are products an agent may ask for by name, and the provider whose MCP server
// serves them: "jira" finds Atlassian's.
var productAliases = map[string][]string{
	"jira":       {"atlassian"},
	"confluence": {"atlassian"},
	"bitbucket":  {"atlassian"},
	"trello":     {"atlassian"},
	"compass":    {"atlassian"},
	"gh":         {"github"},
	"copilot":    {"github"},
	"workers":    {"cloudflare"},
	"r2":         {"cloudflare"},
	"hf":         {"huggingface"},
	"postgres":   {"supabase", "neon"},
	"docs":       {"context7"},
}

// fillerWords are words that say nothing about which server: "the jira mcp server" is jira.
var fillerWords = []string{"mcp", "server", "servers", "the", "a", "an", "my", "our", "for", "official", "remote", "tool", "tools", "integration"}

// normName is a name in lower case, words of letters and digits, filler words left out.
func normName(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		} else {
			b.WriteByte(' ')
		}
	}
	words := strings.Fields(b.String())
	kept := slices.DeleteFunc(slices.Clone(words), func(w string) bool { return slices.Contains(fillerWords, w) })
	if len(kept) == 0 {
		kept = words
	}
	return strings.Join(kept, " ")
}

// query is one way to read what the agent asked for, and how much less it counts.
type query struct {
	text    string
	penalty int
}

// queries reads a name: as given, without its spaces, and as the providers of the products it
// names.
func queries(name string) []query {
	q := normName(name)
	if q == "" {
		return nil
	}
	out := []query{{q, 0}}
	if joined := strings.ReplaceAll(q, " ", ""); joined != q {
		out = append(out, query{joined, 0})
	}
	for _, w := range append([]string{q}, strings.Fields(q)...) {
		for _, a := range productAliases[w] {
			if !slices.ContainsFunc(out, func(x query) bool { return x.text == a }) {
				out = append(out, query{a, 5})
			}
		}
	}
	return out
}

// matchScore says how well a name fits a key, from 0 (not at all) to 100 (the same).
func matchScore(q, key string) int {
	key = normName(key)
	if q == "" || key == "" {
		return 0
	}
	if q == key || strings.ReplaceAll(q, " ", "") == strings.ReplaceAll(key, " ", "") {
		return 100
	}
	kw, qw := strings.Fields(key), strings.Fields(q)
	switch {
	case slices.Contains(kw, q):
		return 90 // "linear" in "linear app"
	case len(kw) == 1 && len(key) >= 3 && slices.Contains(qw, key):
		return 85 // "github" in "github issues"
	case len(q) >= 3 && strings.HasPrefix(key, q):
		return 80
	case len(q) >= 3 && strings.Contains(key, q), len(key) >= 4 && strings.Contains(q, key):
		return 60
	}
	if d := editDistance(q, key); len(q) >= 4 && d == 1 || len(q) >= 7 && d == 2 {
		return 50 // a typo: "githb"
	}
	return 0
}

// editDistance is the Levenshtein distance of two short strings, or 3 for one past 2.
func editDistance(a, b string) int {
	if d := len(a) - len(b); d > 2 || d < -2 {
		return 3
	}
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}

// best is how well any reading of a name fits any of the direct keys (a name, a title) or the
// aliases, and whether the best fit was direct.
func best(qs []query, direct, aliases []string) (int, bool) {
	score, isDirect := 0, false
	for _, q := range qs {
		for _, k := range direct {
			if v := matchScore(q.text, k) - q.penalty; v > score || v == score && !isDirect && v > 0 {
				score, isDirect = v, q.penalty == 0
			}
		}
		for _, k := range aliases {
			if v := matchScore(q.text, k) - q.penalty - 2; v > score {
				score, isDirect = v, false
			}
		}
	}
	return score, isDirect
}

// nameParts are the words of a registry name worth matching: io.github.owner/server-name has
// owner and server-name.
func nameParts(name string) []string {
	ns, last, ok := strings.Cut(name, "/")
	if !ok {
		return []string{name}
	}
	out := []string{last}
	parts := strings.Split(ns, ".")
	if n := len(parts); n >= 2 && (parts[0] == "io" || parts[0] == "com" && n > 2) {
		out = append(out, parts[n-1]) // io.github.owner, com.github.owner
	} else if n >= 2 {
		out = append(out, parts[1]) // com.atlassian, app.linear
	}
	return out
}

// Match finds what fits a request for name: servers the environment has, templates, and
// entries of the MCP Registry, each at most maxMatches, best first. A registry that fails
// leaves its matches out, and registryErr says why.
func (s *Service) Match(ctx context.Context, sb store.Sandbox, name string) (matches []ConnectMatch, registryErr string, err error) {
	qs := queries(name)
	if len(qs) == 0 {
		return []ConnectMatch{}, "", nil
	}
	servers, err := s.Store.MCPServers(ctx, sb.EnvironmentID)
	if err != nil {
		return nil, "", err
	}
	mine, err := s.Store.MCPServersFor(ctx, sb)
	if err != nil {
		return nil, "", err
	}
	templates := s.Templates()
	// Each server, template and registry entry once: by its server.json name.
	known := map[string]bool{}
	var found, fromTemplates, fromRegistry []ConnectMatch
	for _, m := range servers {
		var sj ServerJSON
		_ = json.Unmarshal(m.ServerJSON, &sj)
		known[sj.Name] = true
		direct := append([]string{m.Slug, m.Title, sj.Title}, nameParts(sj.Name)...)
		var aliases []string
		for _, t := range templates {
			if t.ID == m.Slug || templateName(t) == sj.Name {
				aliases = append(aliases, t.ID, t.Title)
				aliases = append(aliases, t.Aliases...)
			}
		}
		score, isDirect := best(qs, direct, aliases)
		if score < minMatch {
			continue
		}
		found = append(found, ConnectMatch{Kind: MatchServer, ID: m.ID, Title: m.Title, Slug: m.Slug, Description: sj.Description,
			Assigned: slices.ContainsFunc(mine, func(x store.MCPServer) bool { return x.ID == m.ID }), Off: m.Status == "off",
			score: score, direct: isDirect})
	}
	for _, t := range templates {
		n := templateName(t)
		if known[n] {
			continue
		}
		known[n] = true
		score, isDirect := best(qs, append([]string{t.ID, t.Title}, nameParts(n)...), t.Aliases)
		if score < minMatch {
			continue
		}
		fromTemplates = append(fromTemplates, ConnectMatch{Kind: MatchTemplate, ID: t.ID, Title: t.Title, Description: t.Description, Remote: true,
			score: score, direct: isDirect})
	}
	if s.Registry != nil {
		var rerr error
		if fromRegistry, rerr = s.matchRegistry(ctx, qs, known); rerr != nil {
			registryErr = rerr.Error()
		}
	}
	out := slices.Concat(top(found), top(fromTemplates), top(fromRegistry))
	if out == nil {
		out = []ConnectMatch{}
	}
	return out, registryErr, nil
}

// matchRegistry searches the registry for the first readings of a name that are long enough.
func (s *Service) matchRegistry(ctx context.Context, qs []query, known map[string]bool) ([]ConnectMatch, error) {
	ctx, cancel := context.WithTimeout(ctx, registryTimeout)
	defer cancel()
	var out []ConnectMatch
	searched := 0
	for _, q := range qs {
		term := strings.Fields(q.text)
		if len(term) == 0 || len(term[0]) < 3 || searched == 2 {
			continue
		}
		searched++
		page, err := s.Registry.Search(ctx, term[0], "")
		if err != nil {
			return out, err
		}
		for _, e := range page.Servers {
			if known[e.Name] {
				continue
			}
			score, isDirect := best(qs, append([]string{e.Title}, nameParts(e.Name)...), nil)
			if score < minMatch {
				continue
			}
			known[e.Name] = true
			if !e.Remote && !e.Local {
				score -= 10 // it can't be set up
			}
			out = append(out, ConnectMatch{Kind: MatchRegistry, ID: e.Name, Version: e.Version, Title: cmp.Or(e.Title, e.Name),
				Description: e.Description, Remote: e.Remote, Local: e.Local, score: score, direct: isDirect})
		}
	}
	return out, nil
}

// templateName is the server.json name of a template's server.
func templateName(t Template) string {
	var sj ServerJSON
	_ = json.Unmarshal(t.Server, &sj)
	return sj.Name
}

// top is the best maxMatches of a list, best first; a tie keeps the list's order.
func top(list []ConnectMatch) []ConnectMatch {
	slices.SortStableFunc(list, func(a, b ConnectMatch) int { return b.score - a.score })
	if len(list) > maxMatches {
		list = list[:maxMatches]
	}
	return list
}
