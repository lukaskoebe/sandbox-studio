package agentmem

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/memory"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

func day(d int) time.Time { return time.Date(2026, 9, d, 9, 0, 0, 0, time.UTC) }

// mk writes a fact directly.
func (f *fixture) mk(scope, text, tier, author, entity, attr string, observed time.Time) memory.Fact {
	f.t.Helper()
	in := memory.FactInput{Scope: scope, Kind: memory.KindFact, Text: text, Attribute: attr, ObservedAt: &observed}
	if entity != "" {
		in.EntityIDs = []string{entity}
	}
	fact, err := f.mem.CreateFact(f.ctx, f.env, in, memory.Origin{Tier: tier, AuthorTeammate: author, Evidence: "test"})
	if err != nil {
		f.t.Fatal(err)
	}
	return fact
}

func (f *fixture) get(id string) memory.Fact {
	f.t.Helper()
	fact, err := f.mem.Fact(f.ctx, f.env, id)
	if err != nil {
		f.t.Fatal(err)
	}
	return fact
}

func (f *fixture) dream(scope string) DreamRun {
	f.t.Helper()
	r, err := f.svc.Dream(f.ctx, f.env, scope, TriggerManual)
	if err != nil {
		f.t.Fatalf("dream %s: %v", scope, err)
	}
	return r
}

func (f *fixture) pending(kind string) []store.Approval {
	f.t.Helper()
	list, err := f.st.Approvals(f.ctx, f.env, store.StatusPending, 100)
	if err != nil {
		f.t.Fatal(err)
	}
	var out []store.Approval
	for _, a := range list {
		if a.Kind == kind {
			out = append(out, a)
		}
	}
	return out
}

// judge answers with verdict when the prompt has both texts, else no_conflict.
func judge(rules ...[3]string) func(Request) (string, error) {
	return func(r Request) (string, error) {
		for _, rule := range rules {
			if strings.Contains(r.User, rule[0]) && strings.Contains(r.User, rule[1]) {
				return fmt.Sprintf(`{"verdict": %q, "reason": "test rule"}`, rule[2]), nil
			}
		}
		return `{"verdict": "no_conflict", "reason": "unrelated"}`, nil
	}
}

func TestDreamAcceptance(t *testing.T) {
	f := newFixture(t)
	ada := memory.TeammateScope(f.ada.ID)
	// Contradictory facts from two sources: ada's session and the user in shared memory.
	mine := f.mk(ada, "Deploy the api with make ship", memory.TierInferred, f.ada.ID, "api", "deploy.command", day(1))
	shared := f.mk(memory.SharedScope, "Deploy the api with make release", memory.TierUser, "", "api", "deploy.command", day(2))
	// A change over time from equally trusted sources.
	pg15 := f.mk(ada, "The api database is Postgres 15", memory.TierUser, "", "api", "db.version", day(3))
	pg16 := f.mk(ada, "The api database is Postgres 16", memory.TierUser, "", "api", "db.version", day(20))
	f.llm.respond = judge([3]string{"make ship", "make release", VerdictContradiction}, [3]string{"Postgres 15", "Postgres 16", VerdictSupersedes})

	r := f.dream(ada)
	if r.Status != DreamDone || r.Stats.Conflicts != 1 || r.Stats.Superseded != 1 || r.Stats.Pages < 1 || r.Stats.Model != "claude-haiku-4-5" {
		t.Fatalf("run %+v", r)
	}

	// The time-based change was applied with a timeline entry.
	if got := f.get(pg15.ID); got.Status != memory.StatusSuperseded || got.ValidUntil == nil || !got.ValidUntil.Equal(day(20)) {
		t.Fatalf("pg15 %+v", got)
	}
	page, err := f.mem.PageBySlug(f.ctx, f.env, ada, "topic/api")
	if err != nil {
		t.Fatal(err)
	}
	page, _ = f.mem.Page(f.ctx, f.env, page.ID)
	found := false
	for _, e := range page.Timeline {
		found = found || (strings.Contains(e.Text, "Postgres 16") && e.FactID == pg16.ID)
	}
	if !found || !strings.Contains(page.Compiled, "Postgres 16") || strings.Contains(page.Compiled, "Postgres 15") {
		t.Fatalf("page %q timeline %+v", page.Compiled, page.Timeline)
	}

	// The contradiction became a conflict with an approval in the inbox.
	conflicts, _ := f.mem.Conflicts(f.ctx, f.env, ada)
	if len(conflicts) != 1 || conflicts[0].Verdict != "contradiction" || conflicts[0].FactA.ID != mine.ID || conflicts[0].FactB.ID != shared.ID {
		t.Fatalf("conflicts %+v", conflicts)
	}
	c := conflicts[0]
	approvals := f.pending(ConflictApprovalKind)
	if len(approvals) != 1 || c.ApprovalID != approvals[0].ID {
		t.Fatalf("approvals %+v conflict %+v", approvals, c)
	}
	var payload ConflictPayload
	if err := json.Unmarshal(approvals[0].Payload, &payload); err != nil || payload.ConflictID != c.ID || payload.FactB.Scope != memory.SharedScope {
		t.Fatalf("payload %+v %v", payload, err)
	}

	// Until resolved, the shared fact wins at recall.
	hits, err := f.mem.Search(f.ctx, f.env, memory.SearchRequest{Query: "make ship", Teammate: f.ada.ID})
	hits = factHits(hits)
	if err != nil || len(hits) != 2 || hits[0].ID != shared.ID || hits[1].ID != mine.ID || hits[1].OverriddenBy != shared.ID {
		t.Fatalf("recall before %+v %v", hits, err)
	}

	// Resolving changes recall and closes the approval.
	if _, err := f.svc.ResolveConflict(f.ctx, f.env, c.ID, memory.ConflictResolution{Resolution: "keep_a", Note: "ship is right"}); err != nil {
		t.Fatal(err)
	}
	hits, _ = f.mem.Search(f.ctx, f.env, memory.SearchRequest{Query: "make ship", Teammate: f.ada.ID})
	hits = factHits(hits)
	if len(hits) == 0 || hits[0].ID != mine.ID || hits[0].Disputed || contains(hits, shared.ID) {
		t.Fatalf("recall after %+v", hits)
	}
	if a, _ := f.st.Approval(f.ctx, f.env, c.ApprovalID); a.Status != store.StatusApproved {
		t.Fatalf("approval %s", a.Status)
	}
	detail, err := f.svc.ConflictDetail(f.ctx, f.env, c.ID)
	if err != nil || len(detail.SourcesA) == 0 || len(detail.SourcesB) == 0 || len(detail.Timeline) < 2 {
		t.Fatalf("detail %+v %v", detail, err)
	}

	// A second run finds nothing new and asks the model nothing again.
	calls := f.llm.n()
	if r := f.dream(ada); r.Status != DreamDone || r.Stats.Conflicts != 0 || r.Stats.Superseded != 0 || f.llm.n() != calls {
		t.Fatalf("second run %+v, %d calls", r, f.llm.n()-calls)
	}
	runs, _ := f.svc.DreamRuns(f.ctx, f.env, ada, 10)
	if len(runs) != 2 {
		t.Fatalf("runs %+v", runs)
	}
}

func factHits(hits []memory.Hit) []memory.Hit {
	var out []memory.Hit
	for _, h := range hits {
		if h.Type == "fact" {
			out = append(out, h)
		}
	}
	return out
}

func contains(hits []memory.Hit, id string) bool {
	for _, h := range hits {
		if h.ID == id {
			return true
		}
	}
	return false
}

func TestParseVerdictIsStrict(t *testing.T) {
	a := memory.Fact{ObservedAt: day(1)}
	b := memory.Fact{ObservedAt: day(2)}
	ok := []string{
		`{"verdict": "contradiction", "reason": "x"}`,
		"```json\n{\"verdict\": \"supersedes\", \"reason\": \"newer\"}\n```",
	}
	for _, s := range ok {
		if _, err := parseVerdict(s, a, b); err != nil {
			t.Errorf("%q: %v", s, err)
		}
	}
	bad := []string{
		``,
		`I think they conflict.`,
		`{"verdict": "maybe", "reason": "x"}`,
		`{"verdict": "temporal_supersession", "reason": "x"}`,
		`{"verdict": "contradiction"}`,
		`{"verdict": "contradiction", "reason": ""}`,
		`{"verdict": "contradiction", "reason": "x", "confidence": 0.9}`,
		`{"verdict": "contradiction", "reason": "x"} {"verdict": "duplicate", "reason": "y"}`,
		`{"verdict": "contradiction", "reason": "x"} and more`,
		`["contradiction"]`,
		`{"verdict": "contradiction", "reason": "key sk-ant-api03-abcdefghijklmnopqrstuvwxyz0123456789"}`,
	}
	for _, s := range bad {
		if v, err := parseVerdict(s, a, b); err == nil {
			t.Errorf("%q accepted as %+v", s, v)
		}
	}
	// supersedes needs B observed after A.
	if _, err := parseVerdict(`{"verdict": "supersedes", "reason": "x"}`, b, b); err == nil {
		t.Error("supersedes accepted for facts observed together")
	}
}

func TestMalformedVerdictChangesNothing(t *testing.T) {
	f := newFixture(t)
	ada := memory.TeammateScope(f.ada.ID)
	x := f.mk(ada, "CI runs on GitHub Actions", memory.TierUser, "", "ci", "ci.system", day(1))
	y := f.mk(ada, "CI runs on Buildkite", memory.TierUser, "", "ci", "ci.system", day(2))
	f.llm.reply = `{"verdict": "supersedes", "reason": "newer", "extra": true}`
	r := f.dream(ada)
	if r.Status != DreamDone || r.Stats.Judged != 1 || r.Stats.Rejected != 1 || r.Stats.Superseded != 0 || r.Stats.Conflicts != 0 {
		t.Fatalf("run %+v", r)
	}
	if f.get(x.ID).Status != memory.StatusActive || f.get(y.ID).Status != memory.StatusActive {
		t.Fatal("facts changed")
	}
	var n int
	if err := f.st.DB().QueryRow("SELECT COUNT(*) FROM memory_judgments").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("a rejected verdict was cached")
	}
	if list, _ := f.mem.Conflicts(f.ctx, f.env, ""); len(list) != 0 {
		t.Fatalf("conflicts %+v", list)
	}

	// A later run over the same facts asks once more, as a malformed answer can be a one-off;
	// after the second rejection the pair is left as it is and no run pays for it again.
	r = f.dream(ada)
	if r.Stats.Judged != 1 || r.Stats.Rejected != 1 || f.llm.n() != 2 {
		t.Fatalf("second run %+v, %d calls", r, f.llm.n())
	}
	r = f.dream(ada)
	if r.Status != DreamDone || r.Stats.Judged != 0 || r.Stats.Cached != 1 || f.llm.n() != 2 {
		t.Fatalf("third run %+v, %d calls", r, f.llm.n())
	}
	if f.get(x.ID).Status != memory.StatusActive || f.get(y.ID).Status != memory.StatusActive {
		t.Fatal("facts changed")
	}
	// Another model judges the pair afresh.
	f.svc.Utility = func(p store.Provider, _ string) (LLM, UtilityModel, error) {
		m, _ := UtilityFor(p)
		m.Model += "-next"
		return f.llm, m, nil
	}
	f.llm.reply = `{"verdict": "contradiction", "reason": "both cannot hold"}`
	if r = f.dream(ada); r.Stats.Judged != 1 || r.Stats.Conflicts != 1 {
		t.Fatalf("run with another model %+v", r)
	}
}

// sixFacts writes six related facts of one scope: 15 pairs.
func (f *fixture) sixFacts(scope string) []memory.Fact {
	var out []memory.Fact
	for i, s := range []string{"listens on port 80", "listens on port 81", "is written in Rust", "stores data in Redis", "deploys on Fridays", "has an on-call rotation"} {
		out = append(out, f.mk(scope, "The billing service "+s, memory.TierUser, "", "billing", "", day(i+1)))
	}
	return out
}

func TestBudgetStopsDreamCleanly(t *testing.T) {
	f := newFixture(t)
	ada := memory.TeammateScope(f.ada.ID)
	facts := f.sixFacts(ada)
	f.llm.respond = judge()
	f.svc.Budget = Budget{MaxCostMicros: 16_000, MaxCalls: 200} // three calls of $0.002 with headroom for the estimate
	r := f.dream(ada)
	if r.Status != DreamStopped || !strings.Contains(r.Note, "budget") || r.Stats.Pairs != 15 || r.Stats.Judged != 3 || f.llm.n() != 3 || r.FinishedAt == nil {
		t.Fatalf("run %+v, %d calls", r, f.llm.n())
	}
	if u, _ := f.svc.usage(f.ctx, f.env); u.Skipped != 1 || u.Calls != 3 {
		t.Fatalf("usage %+v", u)
	}
	for _, x := range facts {
		if f.get(x.ID).Status != memory.StatusActive {
			t.Fatal("a fact changed")
		}
	}
	// With more budget the next run covers the same window and reuses the verdicts.
	f.svc.Budget = DefaultBudget
	r = f.dream(ada)
	if r.Status != DreamDone || r.Stats.Cached != 3 || r.Stats.Judged != 12 || f.llm.n() != 15 || !r.WindowStart.Equal(time.Unix(0, 0).UTC()) {
		t.Fatalf("second run %+v", r)
	}
}

func TestInterruptedDreamResumesIdempotently(t *testing.T) {
	f := newFixture(t)
	ada := memory.TeammateScope(f.ada.ID)
	f.sixFacts(ada)
	ctx, cancel := context.WithCancel(f.ctx)
	defer cancel()
	rule := judge([3]string{"port 80", "port 81", VerdictContradiction})
	calls := 0
	f.llm.respond = func(r Request) (string, error) {
		calls++
		if calls == 4 {
			cancel() // Studio shuts down while the fourth pair is judged
		}
		return rule(r)
	}
	if _, err := f.svc.Dream(ctx, f.env, ada, TriggerManual); !errors.Is(err, context.Canceled) {
		t.Fatalf("interrupted: %v", err)
	}
	runs, _ := f.svc.DreamRuns(f.ctx, f.env, ada, 10)
	if len(runs) != 1 || runs[0].Status != DreamRunning {
		t.Fatalf("runs %+v", runs)
	}
	r := f.dream(ada)
	if r.ID != runs[0].ID || r.Resumes != 1 || r.Status != DreamDone {
		t.Fatalf("resumed %+v", r)
	}
	if f.llm.n() > 16 {
		t.Fatalf("%d calls for 15 pairs", f.llm.n())
	}
	conflicts, _ := f.mem.Conflicts(f.ctx, f.env, ada)
	if len(conflicts) != 1 || len(f.pending(ConflictApprovalKind)) != 1 {
		t.Fatalf("conflicts %d approvals %d", len(conflicts), len(f.pending(ConflictApprovalKind)))
	}
	page, err := f.mem.PageBySlug(f.ctx, f.env, ada, "topic/billing")
	if err != nil || strings.Count(page.Compiled, "<!-- studio:compiled") != 1 {
		t.Fatalf("page %q %v", page.Compiled, err)
	}
}

func TestDreamScopeIsolation(t *testing.T) {
	f := newFixture(t)
	ada, bob := memory.TeammateScope(f.ada.ID), memory.TeammateScope(f.bob.ID)
	a1 := f.mk(ada, "The api uses REST", memory.TierUser, "", "api", "api.style", day(1))
	a2 := f.mk(ada, "The api uses gRPC", memory.TierUser, "", "api", "api.style", day(2))
	b1 := f.mk(bob, "The api uses GraphQL", memory.TierUser, "", "api", "api.style", day(1))
	b2 := f.mk(bob, "The api uses SOAP", memory.TierUser, "", "api", "api.style", day(2))
	f.llm.respond = func(Request) (string, error) { return `{"verdict": "contradiction", "reason": "they differ"}`, nil }
	if r := f.dream(ada); r.Stats.Conflicts != 1 {
		t.Fatalf("run %+v", r)
	}
	for _, c := range f.llm.calls {
		if strings.Contains(c.User, "GraphQL") || strings.Contains(c.User, "SOAP") {
			t.Fatal("bob's facts reached ada's dream")
		}
	}
	for _, x := range []memory.Fact{b1, b2} {
		if got := f.get(x.ID); got.Status != memory.StatusActive || !got.UpdatedAt.Equal(x.UpdatedAt) {
			t.Fatalf("bob's fact changed: %+v", got)
		}
	}
	if list, _ := f.mem.Conflicts(f.ctx, f.env, bob); len(list) != 0 {
		t.Fatalf("bob conflicts %+v", list)
	}
	if pages, _ := f.mem.Pages(f.ctx, f.env, bob); len(pages) != 0 {
		t.Fatalf("bob pages %+v", pages)
	}
	if f.get(a1.ID).Status != memory.StatusDisputed || f.get(a2.ID).Status != memory.StatusDisputed {
		t.Fatal("ada's facts not disputed")
	}
}

func TestDreamWithoutUtilityModel(t *testing.T) {
	f := newFixture(t)
	bob := memory.TeammateScope(f.bob.ID)
	keep := f.mk(bob, "Bob prefers dark mode in the editor", memory.TierInferred, f.bob.ID, "editor", "", day(1))
	f.mk(bob, "Bob prefers dark mode in the editor.", memory.TierUser, "", "editor", "", day(2))
	f.mk(bob, "Bob uses vim keybindings in the editor", memory.TierUser, "", "editor", "", day(3))
	r := f.dream(bob)
	if r.Status != DreamDone || r.Stats.Merged != 1 || f.llm.n() != 0 || !strings.Contains(r.Note, "has no key yet") || r.Stats.Pages != 1 {
		t.Fatalf("run %+v", r)
	}
	if got := f.get(keep.ID); got.SupportCount != 2 || got.Tier != memory.TierUser {
		t.Fatalf("merged %+v", got)
	}
}

func TestSharedSupersedesTeammateInTeammateDream(t *testing.T) {
	f := newFixture(t)
	ada := memory.TeammateScope(f.ada.ID)
	old := f.mk(ada, "Staging is at staging.old.example", memory.TierInferred, f.ada.ID, "staging", "staging.url", day(1))
	f.dream(ada) // old is not new any more
	newer := f.mk(memory.SharedScope, "Staging is at staging.new.example", memory.TierUser, "", "staging", "staging.url", day(5))
	f.llm.respond = judge([3]string{"old.example", "new.example", VerdictSupersedes})
	r := f.dream(ada)
	if r.Stats.Superseded != 1 || f.get(old.ID).Status != memory.StatusSuperseded || f.get(newer.ID).Status != memory.StatusActive {
		t.Fatalf("run %+v", r)
	}
	// The other way round, a newer teammate fact never replaces a shared one by itself.
	f2 := newFixture(t)
	ada2 := memory.TeammateScope(f2.ada.ID)
	s := f2.mk(memory.SharedScope, "Staging is at staging.old.example", memory.TierUser, "", "staging", "staging.url", day(1))
	p := f2.mk(ada2, "Staging is at staging.new.example", memory.TierUser, f2.ada.ID, "staging", "staging.url", day(5))
	f2.llm.respond = judge([3]string{"old.example", "new.example", VerdictSupersedes})
	r = f2.dream(ada2)
	if r.Stats.Superseded != 0 || r.Stats.Conflicts != 1 || f2.get(s.ID).Status != memory.StatusActive || f2.get(p.ID).Status != memory.StatusDisputed {
		t.Fatalf("teammate over shared %+v", r)
	}
	if c, _ := f2.mem.Conflicts(f2.ctx, f2.env, ""); c[0].Verdict != "temporal_supersession" {
		t.Fatalf("verdict %s", c[0].Verdict)
	}
}

// mkAs writes a fact of kind with an origin of its own.
func (f *fixture) mkAs(scope, kind, text, entity, attr string, observed time.Time, o memory.Origin) memory.Fact {
	f.t.Helper()
	in := memory.FactInput{Scope: scope, Kind: kind, Text: text, Attribute: attr, ObservedAt: &observed, EntityIDs: []string{entity}}
	fact, err := f.mem.CreateFact(f.ctx, f.env, in, o)
	if err != nil {
		f.t.Fatal(err)
	}
	return fact
}

func TestLowerTierNewerFactOpensConflict(t *testing.T) {
	f := newFixture(t)
	ada := memory.TeammateScope(f.ada.ID)
	f.mkAs(ada, memory.KindDecision, "Releases are tagged vMAJOR.MINOR", "release", "release.tag", day(1), memory.UserOrigin)
	f.mkAs(ada, memory.KindDecision, "Releases are tagged with dates", "release", "release.tag", day(9),
		memory.Origin{Tier: memory.TierInferred, AuthorTeammate: f.ada.ID, Evidence: "test"})
	f.llm.respond = judge([3]string{"MAJOR", "dates", VerdictSupersedes})
	r := f.dream(ada)
	if r.Stats.Superseded != 0 || r.Stats.Conflicts != 1 || len(f.pending(ConflictApprovalKind)) != 1 {
		t.Fatalf("run %+v", r)
	}
}

// What the user wants keeps winning over what an agent inferred, but a state the user once
// mentioned gives way to a newer one, and a conflict's resolution doesn't lock it.
func TestNewerStateReplacesWhatTheUserSaid(t *testing.T) {
	f := newFixture(t)
	ada := memory.TeammateScope(f.ada.ID)
	said := memory.Origin{Tier: memory.TierUser, AuthorTeammate: f.ada.ID, SessionRef: "s1", Evidence: "it listens on 5173"}
	inferred := memory.Origin{Tier: memory.TierInferred, AuthorTeammate: f.ada.ID, SessionRef: "s2", Evidence: "test"}
	port := f.mkAs(ada, memory.KindFact, "The dev server listens on port 5173", "web", "dev.port", day(1), said)
	f.mkAs(ada, memory.KindPreference, "The user prefers pnpm", "web", "package.manager", day(1), said)
	moved := f.mkAs(ada, memory.KindFact, "The dev server listens on port 3000", "web", "dev.port", day(9), inferred)
	npm := f.mkAs(ada, memory.KindPreference, "The user prefers npm", "web", "package.manager", day(9), inferred)
	f.llm.respond = judge([3]string{"5173", "3000", VerdictSupersedes}, [3]string{"pnpm", "prefers npm", VerdictSupersedes})
	r := f.dream(ada)
	if r.Stats.Superseded != 1 || f.get(port.ID).Status != memory.StatusSuperseded || f.get(moved.ID).Status != memory.StatusActive {
		t.Fatalf("state: run %+v, %s", r.Stats, f.get(port.ID).Status)
	}
	conflicts, _ := f.mem.Conflicts(f.ctx, f.env, ada)
	if r.Stats.Conflicts != 1 || len(conflicts) != 1 || conflicts[0].Verdict != "temporal_supersession" || conflicts[0].FactB.ID != npm.ID {
		t.Fatalf("preference: run %+v, conflicts %+v", r.Stats, conflicts)
	}

	// The user settles a conflict about a state with their own words; a later change still
	// replaces what they wrote.
	a := f.mkAs(ada, memory.KindFact, "The api runs on Node 20", "api", "node.version", day(10), inferred)
	b := f.mkAs(ada, memory.KindFact, "The api runs on Node 18", "api", "node.version", day(10), inferred)
	f.llm.respond = judge([3]string{"Node 20", "Node 18", VerdictContradiction})
	f.dream(ada)
	c, err := f.mem.ConflictBetween(f.ctx, f.env, a.ID, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.ResolveConflict(f.ctx, f.env, c.ID, memory.ConflictResolution{Resolution: "edit", Text: "The api runs on Node 22"}); err != nil {
		t.Fatal(err)
	}
	list, _ := f.mem.Facts(f.ctx, f.env, memory.FactFilter{Scope: ada, Status: memory.StatusActive})
	var mine memory.Fact
	for _, x := range list {
		if x.Text == "The api runs on Node 22" {
			mine = x
		}
	}
	if mine.ID == "" || mine.Tier != memory.TierUser {
		t.Fatalf("resolution %+v", mine)
	}
	// The resolution is observed on memory's own clock; the change comes after it.
	later := f.mkAs(ada, memory.KindFact, "The api runs on Node 24", "api", "node.version", time.Now().Add(48*time.Hour), inferred)
	f.llm.respond = judge([3]string{"Node 22", "Node 24", VerdictSupersedes})
	f.dream(ada)
	if f.get(mine.ID).Status != memory.StatusSuperseded || f.get(later.ID).Status != memory.StatusActive {
		t.Fatalf("after the resolution: %s %s", f.get(mine.ID).Status, f.get(later.ID).Status)
	}
}

// Tidying forgets working state the user only mentioned in a session, whatever its tier,
// and keeps what the user wrote in Studio.
func TestTidyForgetsWorkingStateTheUserMentioned(t *testing.T) {
	f := newFixture(t)
	ada := memory.TeammateScope(f.ada.ID)
	said := f.mkAs(ada, memory.KindFact, "In sandbox tektara, the fix is committed on branch fix-login and not pushed.", "tektara", "", day(1),
		memory.Origin{Tier: memory.TierUser, AuthorTeammate: f.ada.ID, SessionRef: "s1", Evidence: "committed on fix-login, not pushed"})
	wrote := f.mkAs(ada, memory.KindFact, "The release branch is not merged into main until QA signs off.", "release", "", day(1), memory.UserOrigin)
	// Two inferred states the user kept with qualifiers of their own.
	x := f.mkAs(ada, memory.KindFact, "In sandbox tektara, the api repo is on branch beispielhaus.", "tektara", "", day(2),
		memory.Origin{Tier: memory.TierInferred, AuthorTeammate: f.ada.ID, SessionRef: "s2", Evidence: "test"})
	y := f.mkAs(ada, memory.KindFact, "In sandbox tektara, the api repo is on branch main.", "tektara", "", day(3),
		memory.Origin{Tier: memory.TierInferred, AuthorTeammate: f.ada.ID, SessionRef: "s3", Evidence: "test"})
	c, _, err := f.mem.OpenConflict(f.ctx, f.env, x.ID, y.ID, "contradiction", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.ResolveConflict(f.ctx, f.env, c.ID, memory.ConflictResolution{Resolution: "keep_both",
		TextA: "In sandbox tektara, the api repo is on branch beispielhaus while the house is built."}); err != nil {
		t.Fatal(err)
	}
	r := f.dream(ada)
	if r.Stats.Forgotten != 2 || f.get(said.ID).Status != memory.StatusRetracted || f.get(y.ID).Status != memory.StatusRetracted {
		t.Fatalf("forgotten %d: said %s, kept as it was %s", r.Stats.Forgotten, f.get(said.ID).Status, f.get(y.ID).Status)
	}
	if f.get(wrote.ID).Status != memory.StatusActive || f.get(x.ID).Status != memory.StatusActive {
		t.Fatalf("written by the user: %s, rewritten %s", f.get(wrote.ID).Status, f.get(x.ID).Status)
	}
	// A rewrite from before rewrites recorded a source: the user tier and the resolved conflict
	// say the user wrote it.
	old := f.mkAs(ada, memory.KindFact, "In sandbox tektara, the web repo is on branch beispielhaus.", "tektara", "", day(4),
		memory.Origin{Tier: memory.TierInferred, AuthorTeammate: f.ada.ID, SessionRef: "s4", Evidence: "test"})
	other := f.mkAs(ada, memory.KindFact, "In sandbox tektara, the web repo is on branch main.", "tektara", "", day(5),
		memory.Origin{Tier: memory.TierInferred, AuthorTeammate: f.ada.ID, SessionRef: "s5", Evidence: "test"})
	c2, _, err := f.mem.OpenConflict(f.ctx, f.env, old.ID, other.ID, "contradiction", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.DB().Exec(`UPDATE memory_facts SET tier = 'user', status = 'active', text = 'In sandbox tektara, the web repo is on branch beispielhaus while the house is built.' WHERE id = ?`, old.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.DB().Exec(`UPDATE memory_conflicts SET status = 'resolved', resolution = 'keep_both' WHERE id = ?`, c2.ID); err != nil {
		t.Fatal(err)
	}
	f.dream(ada)
	if f.get(old.ID).Status != memory.StatusActive {
		t.Fatalf("an older rewrite was forgotten: %s", f.get(old.ID).Status)
	}
}

func TestDreamLockAndManualStart(t *testing.T) {
	f := newFixture(t)
	ada := memory.TeammateScope(f.ada.ID)
	if !f.svc.lockScope(f.env, ada) {
		t.Fatal("lock")
	}
	if _, err := f.svc.Dream(f.ctx, f.env, ada, TriggerManual); !errors.Is(err, ErrDreamRunning) {
		t.Fatalf("second dream: %v", err)
	}
	if _, err := f.svc.StartDream(f.ctx, f.env, ada); !errors.Is(err, ErrDreamRunning) {
		t.Fatalf("start: %v", err)
	}
	f.svc.unlockScope(f.env, ada)
	if _, err := f.svc.Dream(f.ctx, f.env, "teammate:nobody", TriggerManual); !errors.Is(err, memory.ErrInvalid) {
		t.Fatalf("unknown teammate: %v", err)
	}
	r, err := f.svc.StartDream(f.ctx, f.env, ada)
	if err != nil || r.Status != DreamRunning || r.Trigger != TriggerManual {
		t.Fatalf("start %+v %v", r, err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		runs, _ := f.svc.DreamRuns(f.ctx, f.env, ada, 1)
		if len(runs) == 1 && runs[0].Status == DreamDone {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("runs %+v", runs)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestDueDreams(t *testing.T) {
	f := newFixture(t)
	ada := memory.TeammateScope(f.ada.ID)
	for i := range DreamAfterFacts {
		f.mk(ada, fmt.Sprintf("Fact number %d", i), memory.TierUser, "", "", "", day(1))
	}
	f.mk(memory.SharedScope, "One shared fact", memory.TierUser, "", "", "", day(1))
	due := func() map[string]string {
		list, err := f.svc.dueDreams(f.ctx)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, d := range list {
			out[d.scope] = d.trigger
		}
		return out
	}
	f.now = time.Date(2026, 10, 10, 1, 0, 0, 0, time.Local) // before the nightly hour
	if got := due(); len(got) != 1 || got[ada] != TriggerFacts {
		t.Fatalf("due at 01:00: %v", got)
	}
	f.now = time.Date(2026, 10, 10, 4, 0, 0, 0, time.Local)
	// A teammate whose dreams are off gets none on its own, neither after facts nor nightly.
	off, on := false, true
	if _, err := f.st.SetTeammateMemory(f.ctx, f.env, f.ada.ID, nil, &off); err != nil {
		t.Fatal(err)
	}
	if got := due(); len(got) != 1 || got[memory.SharedScope] != TriggerNightly {
		t.Fatalf("due at 04:00 with Ada's dreams off: %v", got)
	}
	if _, err := f.st.SetTeammateMemory(f.ctx, f.env, f.ada.ID, nil, &on); err != nil {
		t.Fatal(err)
	}
	if got := due(); len(got) != 2 || got[ada] != TriggerFacts || got[memory.SharedScope] != TriggerNightly {
		t.Fatalf("due at 04:00: %v", got)
	}
	f.svc.DreamDue(f.ctx)
	if got := due(); len(got) != 0 {
		t.Fatalf("due after running: %v", got)
	}
	runs, _ := f.svc.DreamRuns(f.ctx, f.env, "", 10)
	if len(runs) != 2 {
		t.Fatalf("runs %+v", runs)
	}
	// An interrupted run is due again at once.
	if _, err := f.st.DB().Exec("UPDATE memory_dream_runs SET status = 'running', finished_at = NULL WHERE scope = ?", ada); err != nil {
		t.Fatal(err)
	}
	if got := due(); got[ada] != "" || len(got) != 1 {
		t.Fatalf("resume due: %v", got)
	}
}

func TestConflictApprovalDecisions(t *testing.T) {
	f := newFixture(t)
	ada := memory.TeammateScope(f.ada.ID)
	f.mk(ada, "Use tabs", memory.TierUser, "", "style", "indent", day(1))
	f.mk(ada, "Use spaces", memory.TierUser, "", "style", "indent", day(2))
	f.llm.respond = judge([3]string{"tabs", "spaces", VerdictContradiction})
	f.dream(ada)
	a := f.pending(ConflictApprovalKind)[0]
	var decide func(context.Context, store.Approval, integrations.Decision) error
	for _, k := range f.svc.ApprovalKinds() {
		if k.Kind == ConflictApprovalKind {
			decide = k.Decide
		}
	}
	if err := decide(f.ctx, a, integrations.Decision{Action: integrations.Allow}); !errors.Is(err, integrations.ErrAction) {
		t.Fatalf("allow: %v", err)
	}
	if err := decide(f.ctx, a, integrations.Decision{Action: integrations.Dismiss}); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.st.Approval(f.ctx, f.env, a.ID); got.Status != store.StatusDismissed {
		t.Fatalf("status %s", got.Status)
	}
	c, _ := f.mem.Conflicts(f.ctx, f.env, ada)
	if c[0].Status != "open" {
		t.Fatal("dismissing resolved the conflict")
	}
	// Resolving after a dismiss still works.
	if _, err := f.svc.ResolveConflict(f.ctx, f.env, c[0].ID, memory.ConflictResolution{Resolution: "keep_b"}); err != nil {
		t.Fatal(err)
	}
}

func TestPromote(t *testing.T) {
	f := newFixture(t)
	mine := f.mk(memory.TeammateScope(f.ada.ID), "The api has rate limits of 100 rps", memory.TierVerified, f.ada.ID, "api", "", day(1))
	a, err := f.svc.Promote(f.ctx, f.env, mine.ID)
	if err != nil || a.Kind != ApprovalKind || a.Status != store.StatusPending || a.SandboxID != "" {
		t.Fatalf("promote %+v %v", a, err)
	}
	var p SharePayload
	if err := json.Unmarshal(a.Payload, &p); err != nil || p.FactID != mine.ID || p.TeammateID != f.ada.ID || p.Tier != memory.TierVerified {
		t.Fatalf("payload %+v", p)
	}
	fact, err := f.svc.DecideShare(f.ctx, a, store.StatusApproved)
	if err != nil || fact.Scope != memory.SharedScope || fact.Text != mine.Text {
		t.Fatalf("approved %+v %v", fact, err)
	}
	if _, err := f.svc.Promote(f.ctx, f.env, fact.ID); !errors.Is(err, memory.ErrInvalid) {
		t.Fatalf("promote shared: %v", err)
	}
}

// A share is decided only together with its write: a failed write leaves the approval
// pending, with nothing in shared memory, and deciding again works.
func TestShareDecisionIsAtomic(t *testing.T) {
	f := newFixture(t)
	mine := f.mk(memory.TeammateScope(f.ada.ID), "Releases are tagged from main", memory.TierVerified, f.ada.ID, "api", "", day(1))
	a, err := f.svc.Promote(f.ctx, f.env, mine.ID)
	if err != nil {
		t.Fatal(err)
	}
	notified := 0
	f.svc.Notify = func(string) { notified++ }
	shared := func() int {
		list, err := f.mem.Facts(f.ctx, f.env, memory.FactFilter{Scope: memory.SharedScope})
		if err != nil {
			t.Fatal(err)
		}
		return len(list)
	}
	status := func() string {
		got, err := f.st.Approval(f.ctx, f.env, a.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got.Status
	}

	// Force the shared write to fail.
	if _, err := f.st.DB().ExecContext(f.ctx, `CREATE TRIGGER fail_shared BEFORE INSERT ON memory_facts WHEN NEW.scope = 'shared'
		BEGIN SELECT RAISE(ABORT, 'disk on fire'); END`); err != nil {
		t.Fatal(err)
	}
	allow := integrations.Decision{Action: integrations.Allow}
	if err := f.svc.decide(f.ctx, a, allow); err == nil || !strings.Contains(err.Error(), "disk on fire") {
		t.Fatalf("decide with a failing write: %v", err)
	}
	if s := status(); s != store.StatusPending || shared() != 0 || notified != 0 {
		t.Fatalf("after a failed write: status %s, %d shared, notified %d", s, shared(), notified)
	}

	// Retry once the write works.
	if _, err := f.st.DB().ExecContext(f.ctx, "DROP TRIGGER fail_shared"); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.decide(f.ctx, a, allow); err != nil {
		t.Fatal(err)
	}
	if s := status(); s != store.StatusApproved || shared() != 1 || notified != 1 {
		t.Fatalf("after the retry: status %s, %d shared, notified %d", s, shared(), notified)
	}

	// An approval decided meanwhile writes nothing: the write rolls back with the decision.
	b, err := f.svc.Promote(f.ctx, f.env, f.mk(memory.TeammateScope(f.ada.ID), "The staging database is reset nightly", memory.TierVerified, f.ada.ID, "db", "", day(2)).ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.DecideApproval(f.ctx, f.env, b.ID, store.StatusDismissed, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.DecideShare(f.ctx, b, store.StatusApproved); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("deciding a decided share: %v", err)
	}
	if n := shared(); n != 1 {
		t.Fatalf("a decided share wrote: %d shared facts", n)
	}
}

// Shared memory is consolidated with the utility model of the teammate that has had one the
// longest (by creation time, then ID), whatever the names, and the usage report says whose.
func TestSharedJudgeIsTheOldestTeammateWithAUtilityModel(t *testing.T) {
	f := newFixture(t)
	created := func(p store.Teammate, at time.Time) {
		if _, err := f.st.DB().ExecContext(f.ctx, "UPDATE teammates SET created_at = ? WHERE id = ?", at.Unix(), p.ID); err != nil {
			t.Fatal(err)
		}
	}
	judgeOf := func() string {
		t.Helper()
		v, err := f.svc.UsageReport(f.ctx, f.env)
		if err != nil {
			t.Fatal(err)
		}
		if v.SharedJudge == nil {
			return ""
		}
		if v.SharedJudge.Model != "claude-haiku-4-5" {
			t.Fatalf("judge %+v", v.SharedJudge)
		}
		return v.SharedJudge.TeammateID
	}
	// Bob is the oldest but has a subscription, which has no utility model.
	created(f.bob, day(1))
	created(f.ada, day(5))
	if got := judgeOf(); got != f.ada.ID {
		t.Fatalf("judge %s, want ada", got)
	}
	// aaron sorts first by name but is younger than ada.
	aaron, err := f.st.CreateTeammate(f.ctx, store.Teammate{EnvironmentID: f.env, Name: "aaron", Harness: "claude", ProviderID: "anth"})
	if err != nil {
		t.Fatal(err)
	}
	created(aaron, day(9))
	if got := judgeOf(); got != f.ada.ID {
		t.Fatalf("judge %s, want ada over the younger aaron", got)
	}
	// At the same creation time the lower ID wins.
	created(aaron, day(5))
	want := min(f.ada.ID, aaron.ID)
	for range 3 {
		if got := judgeOf(); got != want {
			t.Fatalf("judge %s, want %s", got, want)
		}
	}
	created(aaron, day(2))

	f.mk(memory.SharedScope, "The api listens on port 8080", memory.TierUser, "", "api", "api.port", day(3))
	f.mk(memory.SharedScope, "The api listens on port 9090", memory.TierUser, "", "api", "api.port", day(4))
	f.llm.respond = judge()
	r := f.dream(memory.SharedScope)
	if r.Status != DreamDone || r.Stats.Judged != 1 || r.Stats.Teammate != aaron.ID || judgeOf() != aaron.ID {
		t.Fatalf("run %+v", r)
	}
	// The calls count against the environment's daily budget.
	if u, _ := f.svc.usage(f.ctx, f.env); u.Calls != 1 || u.CostMicros == 0 {
		t.Fatalf("usage %+v", u)
	}

	// Without any utility model there is no judge to name.
	if _, err := f.st.DB().ExecContext(f.ctx, "UPDATE teammates SET provider_id = 'sub'"); err != nil {
		t.Fatal(err)
	}
	if got := judgeOf(); got != "" {
		t.Fatalf("judge %s with no utility model", got)
	}
}

// Two facts that hold in different contexts are kept, each with the context it holds in: no
// conflict, and only searches that name a context surface the fact.
func TestContextDependentKeepsBothInTheirContexts(t *testing.T) {
	f := newFixture(t)
	ada := memory.TeammateScope(f.ada.ID)
	npm := f.mk(ada, "Install packages with npm", memory.TierUser, "", "tooling", "install.tool", day(1))
	pnpm := f.mk(ada, "Install packages with pnpm", memory.TierUser, "", "tooling", "install.tool", day(2))
	f.llm.respond = func(r Request) (string, error) {
		if strings.Contains(r.User, "npm") && strings.Contains(r.User, "pnpm") {
			return `{"verdict": "context_dependent", "reason": "each tool belongs to its own repo", "contextA": "renart", "contextB": "sandbox studio"}`, nil
		}
		return `{"verdict": "no_conflict", "reason": "unrelated"}`, nil
	}

	r := f.dream(ada)
	if r.Status != DreamDone || r.Stats.Contextual != 2 || r.Stats.Conflicts != 0 || r.Stats.Superseded != 0 {
		t.Fatalf("run %+v", r)
	}
	if a := f.get(npm.ID); a.Status != memory.StatusActive || a.Context != "renart" {
		t.Fatalf("npm %+v", a)
	}
	if b := f.get(pnpm.ID); b.Status != memory.StatusActive || b.Context != "sandbox studio" {
		t.Fatalf("pnpm %+v", b)
	}
	if list, _ := f.mem.Conflicts(f.ctx, f.env, ada); len(list) != 0 {
		t.Fatalf("conflicts %+v", list)
	}

	// Recall names the context: the fact surfaces only for prompts that name it.
	recalled := func(query string) []string {
		hits, err := f.mem.Search(f.ctx, f.env, memory.SearchRequest{Query: query, Teammate: f.ada.ID})
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, h := range factHits(hits) {
			out = append(out, h.ID)
		}
		return out
	}
	if got := recalled("how do I install packages"); len(got) != 0 {
		t.Fatalf("recalled outside the contexts: %v", got)
	}
	if got := recalled("install packages in renart"); len(got) != 1 || got[0] != npm.ID {
		t.Fatalf("renart recall %v", got)
	}
	if got := recalled("install packages sandbox studio"); len(got) != 1 || got[0] != pnpm.ID {
		t.Fatalf("sandbox studio recall %v", got)
	}

	// The cache key holds the contexts the judge saw, so the run after they were attached asks
	// once more; the run after that is answered from the cache.
	f.dream(ada)
	calls := f.llm.n()
	if r := f.dream(ada); r.Status != DreamDone || r.Stats.Contextual != 0 || r.Stats.Cached != 1 || f.llm.n() != calls {
		t.Fatalf("cached run %+v, %d calls", r, f.llm.n()-calls)
	}
	if a := f.get(npm.ID); a.Context != "renart" {
		t.Fatalf("context lost: %+v", a)
	}
}

// A context-dependent verdict must name a context for at least one fact, and only then.
func TestContextVerdictParsing(t *testing.T) {
	a := memory.Fact{ObservedAt: day(1)}
	b := memory.Fact{ObservedAt: day(2)}
	ok := []string{
		`{"verdict": "context_dependent", "reason": "x", "contextA": "renart"}`,
		`{"verdict": "context_dependent", "reason": "x", "contextA": "", "contextB": "staging"}`,
		`{"verdict": "no_conflict", "reason": "x", "contextA": ""}`,
	}
	for _, s := range ok {
		if _, err := parseVerdict(s, a, b); err != nil {
			t.Errorf("%q: %v", s, err)
		}
	}
	bad := []string{
		`{"verdict": "context_dependent", "reason": "x"}`,
		`{"verdict": "context_dependent", "reason": "x", "contextA": ""}`,
		`{"verdict": "contradiction", "reason": "x", "contextA": "renart"}`,
		`{"verdict": "context_dependent", "reason": "x", "contextA": "the"}`,
		`{"verdict": "context_dependent", "reason": "x", "contextA": 7}`,
		`{"verdict": "context_dependent", "reason": "x", "contextA": "key sk-ant-api03-abcdefghijklmnopqrstuvwxyz0123456789"}`,
		`{"verdict": "context_dependent", "reason": "x", "contextA": "` + strings.Repeat("a", 201) + `"}`,
	}
	for _, s := range bad {
		if v, err := parseVerdict(s, a, b); err == nil {
			t.Errorf("%q accepted as %+v", s, v)
		}
	}
}

func TestNearDuplicatesKeepTheirContexts(t *testing.T) {
	plain := memory.Fact{Kind: memory.KindFact, Text: "Deploy with make ship"}
	inContext := plain
	inContext.Context = "renart"
	if nearDuplicate(plain, inContext) || !nearDuplicate(plain, plain) {
		t.Fatal("facts of different contexts count as duplicates")
	}
}

// recalled records that a fact was injected into sessions sessions, as recall logs it.
func (f *fixture) recalled(factID string, sessions int) {
	f.t.Helper()
	for i := range sessions {
		sid := fmt.Sprintf("recall-%d-%s", i, factID)
		if _, err := f.st.DB().ExecContext(f.ctx, `INSERT INTO memory_agent_sessions (id, environment_id, teammate_id, sandbox_id, harness, session_ref, started_at, last_event_at)
			VALUES (?, ?, ?, ?, 'claude', ?, ?, ?)`, sid, f.env, f.ada.ID, f.sbAda.ID, sid, f.now.Unix(), f.now.Unix()); err != nil {
			f.t.Fatal(err)
		}
		if _, err := f.st.DB().ExecContext(f.ctx, `INSERT INTO memory_session_log (environment_id, session_id, teammate_id, sandbox_id, at, kind, item_type, item_id, summary)
			VALUES (?, ?, ?, ?, ?, 'recall', 'fact', ?, 'test')`, f.env, sid, f.ada.ID, f.sbAda.ID, f.now.Unix(), factID); err != nil {
			f.t.Fatal(err)
		}
	}
}

// A fact the sessions keep recalling suggests its page as a core page; the user accepts or
// dismisses it, and a decided suggestion is never made again.
func TestCoreSuggestionIsAcceptedOrDismissed(t *testing.T) {
	f := newFixture(t)
	shared := memory.SharedScope
	api, err := f.mem.CreatePage(f.ctx, f.env, memory.PageInput{Scope: shared, Slug: "topic/api", Title: "api", Kind: "topic"}, memory.UserOrigin)
	if err != nil {
		t.Fatal(err)
	}
	billing, err := f.mem.CreatePage(f.ctx, f.env, memory.PageInput{Scope: shared, Slug: "topic/billing", Title: "billing", Kind: "topic"}, memory.UserOrigin)
	if err != nil {
		t.Fatal(err)
	}
	port := f.mk(shared, "The api listens on port 8080", memory.TierUser, "", "api", "api.port", day(1))
	f.mk(shared, "The api logs to stdout", memory.TierUser, "", "api", "", day(2))
	invoices := f.mk(shared, "Invoices go out on the first day of the month", memory.TierUser, "", "billing", "", day(3))
	f.recalled(port.ID, 5)
	f.recalled(invoices.ID, 5)
	f.recalled(f.mk(shared, "Nobody reads this", memory.TierUser, "", "api", "", day(4)).ID, 4)

	if r := f.dream(shared); r.Status != DreamDone || r.Stats.Suggested != 2 {
		t.Fatalf("run %+v", r.Stats)
	}
	list, err := f.mem.Suggestions(f.ctx, f.env, shared)
	byFact := map[string]memory.Suggestion{}
	for _, sg := range list {
		byFact[sg.Fact.ID] = sg
	}
	if err != nil || len(list) != 2 || byFact[port.ID].Kind != memory.SuggestCore || byFact[port.ID].Status != memory.SuggestOpen {
		t.Fatalf("suggestions %+v %v", list, err)
	}
	if r := f.dream(shared); r.Stats.Suggested != 0 {
		t.Fatalf("suggested again: %+v", r.Stats)
	}

	// Accepting makes the fact's page a core page; the other suggestion is dismissed.
	if _, err := f.svc.DecideSuggestion(f.ctx, f.env, byFact[port.ID].ID, true); err != nil {
		t.Fatal(err)
	}
	if p, _ := f.mem.Page(f.ctx, f.env, api.ID); !p.AlwaysLoad {
		t.Fatal("accepted page is not a core page")
	}
	if _, err := f.svc.DecideSuggestion(f.ctx, f.env, byFact[invoices.ID].ID, false); err != nil {
		t.Fatal(err)
	}
	if p, _ := f.mem.Page(f.ctx, f.env, billing.ID); p.AlwaysLoad {
		t.Fatal("dismissed page became a core page")
	}
	if left, _ := f.mem.Suggestions(f.ctx, f.env, shared); len(left) != 0 {
		t.Fatalf("open suggestions left: %+v", left)
	}
	if _, err := f.svc.DecideSuggestion(f.ctx, f.env, byFact[invoices.ID].ID, true); err == nil {
		t.Fatal("a decided suggestion was decided again")
	}
	if r := f.dream(shared); r.Stats.Suggested != 0 {
		t.Fatalf("decided suggestions came back: %+v", r.Stats)
	}
}

// A teammate fact that recurs is suggested for shared memory, but nothing is proposed until the
// user accepts, and accepting only opens the memory.share approval.
func TestPromoteSuggestionNeverAppliesItself(t *testing.T) {
	f := newFixture(t)
	ada := memory.TeammateScope(f.ada.ID)
	bob := memory.TeammateScope(f.bob.ID)
	reinforce := func(id string, n int) {
		t.Helper()
		for range n {
			if _, err := f.mem.Reinforce(f.ctx, f.env, id, memory.Origin{Tier: memory.TierInferred, AuthorTeammate: f.ada.ID, Evidence: "again"}); err != nil {
				t.Fatal(err)
			}
		}
	}
	build := f.mk(ada, "Build with make all", memory.TierInferred, f.ada.ID, "", "", day(1))
	reinforce(build.ID, 2) // learned three times
	once := f.mk(ada, "Lint with make lint", memory.TierInferred, f.ada.ID, "", "", day(2))
	f.mk(memory.SharedScope, "Test with make test", memory.TierUser, "", "", "", day(1))
	tested := f.mk(ada, "Test with make test", memory.TierInferred, f.ada.ID, "", "", day(3))
	reinforce(tested.ID, 2) // recurs, but shared memory has it
	f.mk(ada, "Ship with make release", memory.TierInferred, f.ada.ID, "release", "", day(4))
	f.mk(bob, "Ship with make release", memory.TierInferred, f.bob.ID, "release", "", day(4)) // bob has it too

	if r := f.dream(ada); r.Status != DreamDone || r.Stats.Suggested != 2 {
		t.Fatalf("run %+v", r.Stats)
	}
	list, err := f.mem.Suggestions(f.ctx, f.env, ada)
	if err != nil || len(list) != 2 {
		t.Fatalf("suggestions %+v %v", list, err)
	}
	for _, sg := range list {
		if sg.Kind != memory.SuggestPromote || sg.Fact.ID == once.ID || sg.Fact.ID == tested.ID {
			t.Fatalf("suggested %+v", sg)
		}
	}
	if got := f.pending(ApprovalKind); len(got) != 0 {
		t.Fatalf("a suggestion proposed something by itself: %+v", got)
	}
	if facts, _ := f.mem.Facts(f.ctx, f.env, memory.FactFilter{Scope: memory.SharedScope}); len(facts) != 1 {
		t.Fatalf("shared facts changed: %+v", facts)
	}

	// Accepting proposes the fact through the inbox, as Promote does.
	var accepted memory.Suggestion
	for _, sg := range list {
		if sg.Fact.ID == build.ID {
			accepted = sg
		}
	}
	if sg, err := f.svc.DecideSuggestion(f.ctx, f.env, accepted.ID, true); err != nil || sg.Status != memory.SuggestAccepted {
		t.Fatalf("accept %+v %v", sg, err)
	}
	if got := f.pending(ApprovalKind); len(got) != 1 {
		t.Fatalf("approvals %+v", got)
	}
	if facts, _ := f.mem.Facts(f.ctx, f.env, memory.FactFilter{Scope: memory.SharedScope}); len(facts) != 1 {
		t.Fatalf("accepting wrote shared memory before the inbox approved it")
	}
	if r := f.dream(ada); r.Stats.Suggested != 0 {
		t.Fatalf("accepted suggestion came back: %+v", r.Stats)
	}
}
