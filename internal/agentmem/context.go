package agentmem

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/lukaskoebe/sandbox-studio/internal/agenthook"
	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/memory"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/tasks"
	"github.com/lukaskoebe/sandbox-studio/internal/teammates"
	"github.com/lukaskoebe/sandbox-studio/internal/untrusted"
)

// Context budgets, in characters (about four per token).
const (
	PackBudget      = 12000 // a whole session-start pack
	projectBudget   = 3000
	indexBudget     = 1500 // the pages index: titles only, so it stays this size as memory grows
	maxChanges      = 10
	maxConflicts    = 5
	maxPastSessions = 3
	defaultLookback = 7 * 24 * time.Hour // shared changes shown to a teammate's first session

	// RecallBudget caps what one prompt injects: about 500 tokens.
	RecallBudget = 2000
	maxRecall    = 5
	// MinSimilarity is the cosine similarity a hit needs to be injected when it doesn't
	// share MinTerms words with the prompt.
	MinSimilarity = 0.45
	MinTerms      = 2
)

// Tags around everything Studio injects; the guest drops them from transcripts so
// memory isn't extracted again.
const (
	openTag  = "<studio-memory>"
	closeTag = "</studio-memory>"
)

// hookHarness is the harness whose hook ev is. The guest names it, so only a known one counts.
func hookHarness(c caller, ev agenthook.Event) string {
	if slices.Contains([]string{teammates.HarnessOpenCode, teammates.HarnessClaude, teammates.HarnessCodex}, ev.Harness) {
		return ev.Harness
	}
	return c.teammate.Harness
}

func (s *Service) hook(ctx context.Context, c caller, ev agenthook.Event) (agenthook.Result, error) {
	res := agenthook.Result{Event: ev.Event}
	if strings.HasPrefix(ev.Chat, agentproto.CheckChat) {
		return res, nil
	}
	if ev.SessionID == "" || len(ev.SessionID) > agenthook.MaxSessionID || !slices.Contains(agenthook.Events, ev.Event) {
		return res, nil
	}
	remote := ""
	if ev.Event == agenthook.SessionStart {
		remote = agenthook.NormalizeRemote("https://" + ev.GitRemote) // re-normalized: the guest is not trusted
	}
	se, err := s.session(ctx, c, hookHarness(c, ev), ev.SessionID, remote)
	if err != nil {
		return res, err
	}
	switch ev.Event {
	case agenthook.SessionStart:
		res.Context, err = s.sessionStart(ctx, c, se, remote, ev.Source, ev.Harness)
		if err == nil {
			if line := s.taskNotes(ctx, c, ev.Chat); line != "" {
				// Tagged as the pack is, so it isn't extracted as memory.
				res.Context = strings.TrimSpace(res.Context + "\n\n" + openTag + "\n" + line + "\n" + closeTag)
			}
		}
	case agenthook.UserPrompt:
		res.Context, err = s.recall(ctx, c, se, ev.Prompt)
	default:
		// A chat's conversation is extracted from the chat itself (chats.go).
		var inChat bool
		if inChat, err = s.isChatSession(ctx, c, ev.SessionID); err == nil && !inChat {
			err = s.enqueue(c, se, ev)
		}
	}
	return res, err
}

// budget collects sections up to a total size.
type budget struct {
	b    strings.Builder
	left int
}

// add writes text, cut to max and to what is left; it reports whether anything fit.
func (b *budget) add(text string, limit int) bool {
	n := min(limit, b.left)
	if n <= 0 {
		return false
	}
	if r := []rune(text); len(r) > n {
		text = string(r[:max(n-1, 0)]) + "…\n"
	}
	b.b.WriteString(text)
	b.left -= len([]rune(text))
	return true
}

// sessionStart answers a session-start. A session that resumes with its earlier pack still in
// its transcript gets only what changed since that pack, or nothing; every other start gets
// the whole pack: a new session, a cleared or compacted one (its context is gone), and one
// Studio gave no pack to. OpenCode's plugin puts the pack in the system prompt, which a
// restarted OpenCode builds anew, so a resume there gets the whole pack too.
func (s *Service) sessionStart(ctx context.Context, c caller, se session, remote, source, harness string) (string, error) {
	if source != "resume" || orDefault(harness, c.teammate.Harness) == "opencode" {
		return s.pack(ctx, c, se, remote, source, nil)
	}
	last, err := s.lastPack(ctx, se.id)
	if err != nil {
		return "", err
	}
	if last.IsZero() {
		return s.pack(ctx, c, se, remote, source, nil)
	}
	given, err := s.injectedIDs(ctx, se.id)
	if err != nil {
		return "", err
	}
	return s.pack(ctx, c, se, remote, source, &packUpdate{since: last, given: given})
}

// packUpdate makes pack an update to the pack a session already has: only the items
// changed since then or not given to it yet.
type packUpdate struct {
	since time.Time
	given map[string]bool
}

// wants reports whether an item goes in: always in a whole pack; in an update when the
// session doesn't have it yet or it changed after since (zero changed: only when new).
func (u *packUpdate) wants(id string, changed time.Time) bool {
	return u == nil || !u.given[id] || (!changed.IsZero() && changed.Unix() > u.since.Unix())
}

// pack is the session-start context: core pages, the project page, the summaries of the
// teammate's recent sessions, shared changes since its last session and open conflicts on them. The soul is not in it: it is in
// the harness's instructions file (harness.instructions), which every session reads.
// With upd it is the update for a resumed session instead (sessionStart).
func (s *Service) pack(ctx context.Context, c caller, se session, remote, source string, upd *packUpdate) (string, error) {
	b := &budget{left: PackBudget}
	var logged []entry
	if upd == nil {
		b.add(openTag+"\n# Memory from Sandbox Studio\n\n", 200)
	} else {
		b.add(openTag+"\n# Memory update from Sandbox Studio\n\nWhat changed since the memory given earlier in this session; the rest of it still holds.\n\n", 200)
	}
	if upd == nil {
		if line, err := s.unpickedTasks(ctx, c); err != nil {
			return "", err
		} else if line != "" && b.add(line, 400) {
			logged = append(logged, entry{kind: LogContext, summary: "open tasks with check-ins off"})
		}
	}

	// Core pages: the teammate's first, then shared.
	var core, listed []memory.Page
	for _, scope := range []string{c.scope, memory.SharedScope} {
		pages, err := s.Memory.Pages(ctx, c.env, scope)
		if err != nil {
			return "", err
		}
		for _, p := range pages {
			switch {
			case p.AlwaysLoad:
				if upd.wants(p.ID, p.UpdatedAt) {
					core = append(core, p)
				}
			case p.Kind != "teammate-self":
				if upd == nil || p.CreatedAt.Unix() > upd.since.Unix() {
					listed = append(listed, p)
				}
			}
		}
	}
	if len(core) > 0 {
		head := "## Core memory\n\n"
		if upd != nil {
			head = "## Core memory, changed\n\n"
		}
		b.add(head, 100)
		for _, p := range core {
			if b.add(fmt.Sprintf("### %s (%s, %s)\n\n%s\n\n", p.Title, scopeLabel(p.Scope), p.Slug, strings.TrimSpace(p.Compiled)), memory.CoreBudget+200) {
				logged = append(logged, entry{kind: LogContext, itemType: "page", itemID: p.ID, summary: "core page " + p.Scope + "/" + p.Slug})
			}
		}
	}

	if len(listed) > 0 && b.add(indexSection(listed, upd != nil), indexBudget) {
		logged = append(logged, entry{kind: LogContext, summary: fmt.Sprintf("pages index: %d pages", len(listed))})
	}

	if p, ok, err := s.projectPage(ctx, c, remote); err != nil {
		return "", err
	} else if ok && !p.AlwaysLoad && upd.wants(p.ID, p.UpdatedAt) {
		if b.add(fmt.Sprintf("## This project: %s (%s)\n\n%s\n\n", p.Title, scopeLabel(p.Scope), strings.TrimSpace(p.Compiled)), projectBudget) {
			logged = append(logged, entry{kind: LogContext, itemType: "page", itemID: p.ID, summary: "project page " + p.Slug + " for remote " + remote})
		}
	}

	past, err := s.recentSessions(ctx, c, se, maxPastSessions)
	if err != nil {
		return "", err
	}
	past = slices.DeleteFunc(past, func(p pastSession) bool { return !upd.wants(p.id, time.Time{}) })
	if len(past) > 0 {
		b.add("## Your recent sessions\n\nEach ran in its own sandbox; what one left on disk is only there.\n\n", 200)
		for _, p := range past {
			where := "sandbox " + p.sandbox
			if p.sandbox == c.sandbox.Name {
				where += " (this one)"
			}
			if b.add(fmt.Sprintf("- %s, %s: %s\n", p.at.Format(time.DateOnly), where, p.summary), maxSummary+100) {
				logged = append(logged, entry{kind: LogContext, itemType: "session", itemID: p.id, summary: "recent session in " + p.sandbox})
			}
		}
		b.add("\n", 1)
	}

	since, err := s.previousSessionStart(ctx, c, se)
	if err != nil {
		return "", err
	}
	sinceWhat := "your last session"
	switch {
	case upd != nil:
		since, sinceWhat = upd.since, "then"
	case since.IsZero():
		since, sinceWhat = se.startedAt.Add(-defaultLookback), "the last week"
	}
	changes, err := s.Memory.FactsChangedSince(ctx, c.env, memory.SharedScope, since, c.teammate.ID, maxChanges)
	if err != nil {
		return "", err
	}
	if len(changes) > 0 {
		b.add("## Shared memory changed since "+sinceWhat+"\n\n", 100)
		for _, f := range changes {
			if b.add("- "+factLine(f)+"\n", 400) {
				logged = append(logged, entry{kind: LogContext, itemType: "fact", itemID: f.ID,
					summary: fmt.Sprintf("shared change since %s by %s", since.Format(time.DateOnly), authorLabel(f.AuthorTeammate))})
			}
		}
		b.add("\n", 1)
	}

	conflicts, err := s.openConflicts(ctx, c, changes)
	if err != nil {
		return "", err
	}
	conflicts = slices.DeleteFunc(conflicts, func(cf memory.Conflict) bool { return !upd.wants(cf.ID, time.Time{}) })
	if len(conflicts) > 0 {
		b.add("## Open conflicts\n\nThe user hasn't resolved these yet. Until then the shared fact wins; check before relying on either.\n\n", 200)
		for _, cf := range conflicts {
			if b.add(fmt.Sprintf("- %s: %q (%s) vs %q (%s)\n", strings.ReplaceAll(cf.Verdict, "_", " "),
				truncate(cf.FactA.Text, 200), scopeLabel(cf.FactA.Scope), truncate(cf.FactB.Text, 200), scopeLabel(cf.FactB.Scope)), 600) {
				logged = append(logged, entry{kind: LogContext, itemType: "conflict", itemID: cf.ID, summary: "open conflict " + cf.Verdict})
			}
		}
		b.add("\n", 1)
	}
	if len(logged) == 0 {
		return "", nil
	}
	b.left += len(closeTag) + 1 // the closing tag always fits
	b.add(closeTag+"\n", len(closeTag)+1)
	how := " (session start: " + orDefault(source, "startup") + ")"
	if upd != nil {
		how = " (session resume: update)"
	}
	for i := range logged {
		logged[i].summary += how
	}
	s.log(ctx, c, se.id, logged...)
	return b.b.String(), nil
}

// unpickedTasks is the pack's line for a teammate whose check-ins are off and that has tasks
// without a schedule, not done: nothing starts work on them by itself (tasks.NoPickup). Empty
// otherwise.
func (s *Service) unpickedTasks(ctx context.Context, c caller) (string, error) {
	if c.teammate.Heartbeat != nil {
		return "", nil
	}
	list, err := s.Store.TeammateTasks(ctx, c.env, c.teammate.ID)
	if err != nil {
		return "", err
	}
	n := 0
	for _, t := range list {
		if t.Status != store.TaskDone && t.Schedule == nil {
			n++
		}
	}
	if n == 0 {
		return "", nil
	}
	return fmt.Sprintf("## Your tasks\n\n%d of your tasks have no schedule and aren't done (tasks_list). %s\n\n", n, tasks.NoPickup), nil
}

// taskNotes says, in a task's thread, where the task's latest notes are: the file in ~/studio, or
// tasks_list for the notes Studio keeps. Empty in any other chat, or when the chat isn't the
// caller's sandbox's.
func (s *Service) taskNotes(ctx context.Context, c caller, chatID string) string {
	if chatID == "" || s.TaskNotes == nil {
		return ""
	}
	ch, err := s.Store.Chat(ctx, c.env, chatID)
	if err != nil || ch.SandboxID != c.sandbox.ID || ch.TaskID == "" {
		return ""
	}
	t, err := s.Store.Task(ctx, c.env, ch.TaskID)
	if err != nil || t.TeammateID != c.teammate.ID {
		return ""
	}
	recent, err := s.TaskNotes.RecentNotes(ctx, t)
	if err != nil {
		s.Log.Warn("session start: reading a task's notes", "task", t.ID, "err", err)
		return ""
	}
	head := fmt.Sprintf("This chat is the thread of your task %q (id %s). ", plainTitle(t.Title), t.ID)
	switch {
	case recent.File != "":
		return head + "Your latest notes on it are in " + recent.File + "; task_add_note adds to them."
	case recent.Text != "":
		return head + "tasks_list with task_id " + t.ID + " has your notes on it; task_add_note adds to them."
	}
	return head + "It has no notes yet: task_add_note keeps what the next run should know."
}

// plainTitle is a task's title fit for a line inside Studio's tags: cleaned of what a reader
// can't see, without a "<" that could close the tag (%q leaves those as they are), and short.
func plainTitle(title string) string {
	title, _ = untrusted.Text(title)
	title = strings.ReplaceAll(title, "<", "‹")
	if r := []rune(title); len(r) > 120 {
		title = string(r[:120]) + "…"
	}
	return title
}

// indexSection lists the pages that aren't core by slug and title, so the teammate knows
// what exists and opens one with memory_get. Pages past the budget are counted. In an
// update (added) they are the pages new since the session's pack.
func indexSection(pages []memory.Page, added bool) string {
	head := "## Pages in memory\n\nOpen one with memory_get(slug). Pages link each other with [[slug]].\n\n"
	if added {
		head = "## New pages in memory\n\n"
	}
	var b strings.Builder
	b.WriteString(head)
	left := indexBudget - len(head) - 40
	for i, p := range pages {
		line := fmt.Sprintf("- %s: %s", p.Slug, p.Title)
		if p.Scope == memory.SharedScope {
			line += " (shared)"
		}
		line += "\n"
		if len(line) > left {
			fmt.Fprintf(&b, "- and %d more; memory_search finds them\n", len(pages)-i)
			break
		}
		b.WriteString(line)
		left -= len(line)
	}
	return b.String() + "\n"
}

// projectPage is the page of the repository at remote: by its full slug
// (project/github.com/acme/api), then by its name (project/api), the teammate's first.
func (s *Service) projectPage(ctx context.Context, c caller, remote string) (memory.Page, bool, error) {
	if remote == "" {
		return memory.Page{}, false, nil
	}
	remote = strings.ToLower(remote) // slugs are lowercase
	slugs := []string{"project/" + remote}
	if i := strings.LastIndex(remote, "/"); i >= 0 {
		slugs = append(slugs, "project/"+remote[i+1:])
	}
	for _, slug := range slugs {
		for _, scope := range []string{c.scope, memory.SharedScope} {
			p, err := s.Memory.PageBySlug(ctx, c.env, scope, slug)
			if err == nil {
				return p, true, nil
			}
			if !errors.Is(err, memory.ErrNotFound) {
				return p, false, err
			}
		}
	}
	return memory.Page{}, false, nil
}

// openConflicts are the open conflicts on the changed facts or their entities, and on the
// teammate's own facts.
func (s *Service) openConflicts(ctx context.Context, c caller, changes []memory.Fact) ([]memory.Conflict, error) {
	all, err := s.Memory.OpenConflicts(ctx, c.env, "")
	if err != nil {
		return nil, err
	}
	ids, entities := map[string]bool{}, map[string]bool{}
	for _, f := range changes {
		ids[f.ID] = true
		for _, e := range f.EntityIDs {
			entities[e] = true
		}
	}
	readable := func(f memory.Fact) bool { return f.Scope == memory.SharedScope || f.Scope == c.scope }
	touches := func(f memory.Fact) bool {
		if ids[f.ID] || f.Scope == c.scope {
			return true
		}
		return slices.ContainsFunc(f.EntityIDs, func(e string) bool { return entities[e] })
	}
	var out []memory.Conflict
	for _, cf := range all {
		// Facts that hold in a context only stay out of the pack, conflicts included.
		if cf.Status != "open" || !readable(cf.FactA) || !readable(cf.FactB) || (!touches(cf.FactA) && !touches(cf.FactB)) ||
			cf.FactA.Context != "" || cf.FactB.Context != "" {
			continue
		}
		out = append(out, cf)
		if len(out) == maxConflicts {
			break
		}
	}
	return out, nil
}

// recallWhy is why a hit was injected: the search's reasons plus the threshold it passed.
type recallWhy struct {
	memory.Why
	Passed       string   `json:"passed"`
	MatchedTerms []string `json:"matchedTerms,omitempty"`
}

// recall injects the memories relevant to a prompt: search hits that pass MinSimilarity or
// share MinTerms words with it, not yet given to the session, up to RecallBudget.
func (s *Service) recall(ctx context.Context, c caller, se session, prompt string) (string, error) {
	terms := queryTerms(prompt)
	if len(terms) == 0 {
		return "", nil
	}
	hits, err := s.Memory.Search(ctx, c.env, memory.SearchRequest{Query: prompt, Teammate: c.teammate.ID, Limit: 10})
	if errors.Is(err, memory.ErrInvalid) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	seen, err := s.injectedIDs(ctx, se.id)
	if err != nil {
		return "", err
	}
	var lines []string
	var logged []entry
	left := RecallBudget
	for _, h := range hits {
		if seen[h.ID] || len(lines) == maxRecall {
			continue
		}
		why := recallWhy{Why: h.Why}
		text := h.Snippet
		if h.Fact != nil {
			text = h.Fact.Text
		}
		why.MatchedTerms = matchedTerms(terms, text)
		switch {
		case h.Why.Similarity >= MinSimilarity:
			why.Passed = fmt.Sprintf("similarity %.2f ≥ %.2f", h.Why.Similarity, MinSimilarity)
		case len(why.MatchedTerms) >= MinTerms:
			why.Passed = fmt.Sprintf("%d prompt words matched (≥ %d)", len(why.MatchedTerms), MinTerms)
		default:
			continue
		}
		line := "- " + hitLine(h, text)
		if len([]rune(line))+1 > left {
			continue
		}
		left -= len([]rune(line)) + 1
		lines = append(lines, line)
		score := h.Score
		logged = append(logged, entry{kind: LogRecall, itemType: h.Type, itemID: h.ID, score: &score, why: why,
			summary: fmt.Sprintf("recalled for a prompt: %s; %s", why.Passed, h.Why.Summary)})
	}
	if len(lines) == 0 {
		return "", nil
	}
	s.log(ctx, c, se.id, logged...)
	return openTag + "\nFrom memory (Sandbox Studio), possibly relevant to this prompt:\n" + strings.Join(lines, "\n") + "\n" + closeTag + "\n", nil
}

func hitLine(h memory.Hit, text string) string {
	var tags []string
	if h.Type == "page" && h.Page != nil {
		tags = append(tags, "page "+h.Page.Slug)
	} else {
		tags = append(tags, h.Type+" "+h.ID)
	}
	tags = append(tags, scopeLabel(h.Scope), h.Why.Tier)
	if h.Disputed {
		tags = append(tags, "disputed")
	}
	return fmt.Sprintf("[%s] %s", strings.Join(tags, ", "), truncate(strings.Join(strings.Fields(text), " "), 400))
}

func factLine(f memory.Fact) string {
	disputed := ""
	if f.Status == memory.StatusDisputed {
		disputed = ", disputed"
	}
	return fmt.Sprintf("[fact %s, %s, by %s%s] %s", f.ID, f.Tier, authorLabel(f.AuthorTeammate), disputed, truncate(f.Text, 300))
}

func scopeLabel(scope string) string {
	if scope == memory.SharedScope {
		return "shared"
	}
	return "yours"
}

func authorLabel(teammate string) string {
	if teammate == "" {
		return "the user"
	}
	return "teammate " + teammate
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// stopwords are left out when matching prompt words.
var stopwords = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`the and for are but not you all any can had her was one our out has him his how its may new now old see two way who did get let put say she too use that with have this will your from they know want been good much some time very when come here just like long make many over such take than them well were what where which while would there their about could other into more only also then these those after should please thanks thank need does done using used make sure file files code`) {
		stopwords[w] = true
	}
}

func words(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

// queryTerms are the distinct words of a prompt that count for matching.
func queryTerms(prompt string) []string {
	var out []string
	for _, w := range words(prompt) {
		if len(w) >= 3 && !stopwords[w] && !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	return out
}

// matchedTerms are the query terms found in text, allowing a shared stem of four letters
// (deploy, deploys, deployment).
func matchedTerms(terms []string, text string) []string {
	tw := words(text)
	var out []string
	for _, t := range terms {
		if slices.ContainsFunc(tw, func(w string) bool { return w == t || (len(t) >= 4 && len(w) >= 4 && stem(w) == stem(t)) }) {
			out = append(out, t)
		}
	}
	return out
}

func stem(w string) string {
	for _, suf := range []string{"ments", "ment", "ings", "ing", "ers", "er", "ed", "es", "s"} {
		if r, ok := strings.CutSuffix(w, suf); ok && len(r) >= 4 {
			return r
		}
	}
	return w
}
