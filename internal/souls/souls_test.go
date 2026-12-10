package souls

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/teammates"
)

func newService(t *testing.T) (*Service, store.Sandbox, <-chan events.Event) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	env, err := st.CreateEnvironment(ctx, "Acme")
	if err != nil {
		t.Fatal(err)
	}
	tm, err := st.CreateTeammate(ctx, store.Teammate{EnvironmentID: env.ID, Name: "Ada", Harness: "claude", Role: "Backend",
		Soul: "Careful and terse."})
	if err != nil {
		t.Fatal(err)
	}
	sb, err := st.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: "api", TeammateID: tm.ID})
	if err != nil {
		t.Fatal(err)
	}
	bus := &events.Bus{}
	ch, stop := bus.Subscribe()
	t.Cleanup(stop)
	return &Service{Store: st, Bus: bus}, sb, ch
}

func (s *Service) call(t *testing.T, sb store.Sandbox, soul, reason string) (map[string]any, error) {
	t.Helper()
	raw, _ := json.Marshal(map[string]string{"soul": soul, "reason": reason})
	out, err := s.propose(context.Background(), sb, raw)
	if err != nil {
		return nil, err
	}
	return out.(map[string]any), nil
}

func (s *Service) approval(t *testing.T, sb store.Sandbox, id string) (store.Approval, Payload) {
	t.Helper()
	a, err := s.Store.Approval(context.Background(), sb.EnvironmentID, id)
	if err != nil {
		t.Fatal(err)
	}
	var p Payload
	if err := json.Unmarshal(a.Payload, &p); err != nil {
		t.Fatal(err)
	}
	return a, p
}

func (s *Service) soul(t *testing.T, sb store.Sandbox) string {
	t.Helper()
	tm, err := s.Store.Teammate(context.Background(), sb.EnvironmentID, sb.TeammateID)
	if err != nil {
		t.Fatal(err)
	}
	return tm.Soul
}

// drain returns the events published so far.
func drain(ch <-chan events.Event) []events.Event {
	var out []events.Event
	for {
		select {
		case e := <-ch:
			out = append(out, e)
		default:
			return out
		}
	}
}

// A proposal waits for the user and changes nothing yet: the card holds the old soul, the new
// one and the reason, and the agent gets the approval to wait on.
func TestAProposalWaitsForTheUser(t *testing.T) {
	s, sb, ch := newService(t)
	res, err := s.call(t, sb, "  Careful and terse.\n\nAsk before renaming public APIs.\n", "You corrected two renames of\npublic APIs today.")
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res["approval"].(string)
	if res["status"] != "awaiting approval" || id == "" || !strings.Contains(res["message"].(string), "studio wait "+id) {
		t.Fatalf("result %v", res)
	}
	a, p := s.approval(t, sb, id)
	if a.Status != store.StatusPending || a.Kind != Kind || a.SandboxID != sb.ID || !strings.Contains(a.Subject, "Ada") {
		t.Fatalf("approval %+v", a)
	}
	want := Payload{TeammateID: sb.TeammateID, TeammateName: "Ada", SandboxID: sb.ID, SandboxName: "api", Old: "Careful and terse.",
		Soul: "Careful and terse.\n\nAsk before renaming public APIs.", Reason: "You corrected two renames of public APIs today."}
	if p != want {
		t.Errorf("payload\n got %+v\nwant %+v", p, want)
	}
	if got := s.soul(t, sb); got != "Careful and terse." {
		t.Errorf("the soul changed before the user said so: %q", got)
	}
	if evs := drain(ch); len(evs) != 1 || evs[0].Topic != events.TopicApprovals || evs[0].ID != id {
		t.Errorf("events %+v", evs)
	}
	if _, settled, err := s.outcome(context.Background(), a); settled || err != nil {
		t.Errorf("a waiting proposal settled: %v %v", settled, err)
	}
	d, err := ReadProposal(context.Background(), s.Store, a)
	if err != nil || d.Current == nil || *d.Current != "Careful and terse." {
		t.Errorf("detail %+v %v", d, err)
	}
}

// Only a teammate's own soul can change, by a real change of bounded size with a reason.
func TestAProposalIsRefused(t *testing.T) {
	s, sb, _ := newService(t)
	bare, err := s.Store.CreateSandbox(context.Background(), store.Sandbox{EnvironmentID: sb.EnvironmentID, Name: "scratch"})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name         string
		sb           store.Sandbox
		soul, reason string
		want         string
	}{
		{"no teammate", bare, "Kind.", "why", "no teammate"},
		{"empty", sb, " \n", "why", "whole new soul"},
		{"no reason", sb, "Kind.", "  ", "why"},
		{"long reason", sb, "Kind.", strings.Repeat("a", MaxReason+1), "longer than 500"},
		{"unchanged", sb, "Careful and terse.\n", "why", "as it is"},
		{"too large", sb, strings.Repeat("a", teammates.MaxSoulBytes+1), "why", "larger than 16 KiB"},
		{"NUL", sb, "a\x00b", "why", "NUL"},
	} {
		_, err := s.call(t, c.sb, c.soul, c.reason)
		if !integrations.IsToolError(err) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want a tool error saying %q", c.name, err, c.want)
		}
	}
	if as, _ := s.Store.Approvals(context.Background(), sb.EnvironmentID, store.StatusPending, 100); len(as) != 0 {
		t.Errorf("refused proposals left %d approvals", len(as))
	}
}

// One proposal per teammate waits: a newer one, from any of its computers, replaces the card,
// and the replaced one tells the agent so. The same proposal again counts an attempt instead.
func TestANewProposalReplacesTheOld(t *testing.T) {
	s, sb, _ := newService(t)
	ctx := context.Background()
	other, err := s.Store.CreateSandbox(ctx, store.Sandbox{EnvironmentID: sb.EnvironmentID, Name: "web", TeammateID: sb.TeammateID})
	if err != nil {
		t.Fatal(err)
	}
	tm2, err := s.Store.CreateTeammate(ctx, store.Teammate{EnvironmentID: sb.EnvironmentID, Name: "Grace", Harness: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	theirs, err := s.Store.CreateSandbox(ctx, store.Sandbox{EnvironmentID: sb.EnvironmentID, Name: "docs", TeammateID: tm2.ID})
	if err != nil {
		t.Fatal(err)
	}
	first, err := s.call(t, sb, "One.", "first")
	if err != nil {
		t.Fatal(err)
	}
	again, err := s.call(t, sb, "One.", "first")
	if err != nil {
		t.Fatal(err)
	}
	if again["approval"] != first["approval"] {
		t.Errorf("the same proposal made a second card: %v, %v", first["approval"], again["approval"])
	}
	grace, err := s.call(t, theirs, "Grace's.", "hers")
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.call(t, other, "Two.", "second")
	if err != nil {
		t.Fatal(err)
	}
	a, p := s.approval(t, sb, first["approval"].(string))
	if a.Status != store.StatusDismissed || p.State != Replaced {
		t.Errorf("the first proposal is %s/%s, want dismissed/replaced", a.Status, p.State)
	}
	if out, settled, _ := s.outcome(ctx, a); !settled || out["status"] != Replaced {
		t.Errorf("outcome of the replaced one: %v %v", out, settled)
	}
	pending, err := s.Store.Approvals(ctx, sb.EnvironmentID, store.StatusPending, 100)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, a := range pending {
		ids = append(ids, a.ID)
	}
	if len(ids) != 2 || !strings.Contains(strings.Join(ids, " "), second["approval"].(string)) ||
		!strings.Contains(strings.Join(ids, " "), grace["approval"].(string)) {
		t.Errorf("pending %v, want the second proposal and Grace's", ids)
	}
	if err := s.decide(ctx, a, integrations.Decision{Action: integrations.Allow}); !errors.Is(err, store.ErrApprovalReplaced) {
		t.Errorf("approving the replaced card: %v, want ErrApprovalReplaced", err)
	}
	if got := s.soul(t, sb); got != "Careful and terse." {
		t.Errorf("soul %q", got)
	}
}

// Approving saves the proposal as the teammate's soul, touching nothing else of the teammate,
// and tells its computers as a save in the settings does; the agent reads that it was saved.
func TestApprovingSavesTheSoul(t *testing.T) {
	s, sb, ch := newService(t)
	ctx := context.Background()
	res, err := s.call(t, sb, "Careful, terse and kind.", "You asked for kinder reviews.")
	if err != nil {
		t.Fatal(err)
	}
	a, _ := s.approval(t, sb, res["approval"].(string))
	drain(ch)
	if err := s.decide(ctx, a, integrations.Decision{Action: integrations.Allow}); err != nil {
		t.Fatal(err)
	}
	tm, err := s.Store.Teammate(ctx, sb.EnvironmentID, sb.TeammateID)
	if err != nil {
		t.Fatal(err)
	}
	if tm.Soul != "Careful, terse and kind." || tm.Role != "Backend" || tm.Name != "Ada" {
		t.Errorf("teammate %+v", tm)
	}
	a, p := s.approval(t, sb, a.ID)
	if a.Status != store.StatusApproved || p.State != Saved || p.Saved != "Careful, terse and kind." || p.Edited {
		t.Errorf("approval %s, payload %+v", a.Status, p)
	}
	evs := drain(ch)
	var topics []string
	for _, e := range evs {
		topics = append(topics, e.Topic)
		if e.Topic == events.TopicTeammates && e.TeammateID != sb.TeammateID {
			t.Errorf("teammates event %+v", e)
		}
	}
	if strings.Join(topics, ",") != "teammates,approvals" {
		t.Errorf("topics %v", topics)
	}
	out, settled, err := s.outcome(ctx, a)
	if err != nil || !settled || out["status"] != Saved || out["edited"] != nil {
		t.Errorf("outcome %v %v %v", out, settled, err)
	}
	if err := s.decide(ctx, a, integrations.Decision{Action: integrations.Deny}); !errors.Is(err, store.ErrApprovalDecided) {
		t.Errorf("deciding twice: %v", err)
	}
}

// The user can edit the proposal before saving it: Studio saves the edit, and the agent reads
// the soul as saved. An edit past the limits is refused as an unsupported answer.
func TestApprovingAnEditSavesTheEdit(t *testing.T) {
	s, sb, _ := newService(t)
	ctx := context.Background()
	res, err := s.call(t, sb, "Careful, terse and kind.", "You asked for kinder reviews.")
	if err != nil {
		t.Fatal(err)
	}
	a, _ := s.approval(t, sb, res["approval"].(string))
	big := strings.Repeat("a", teammates.MaxSoulBytes+1)
	if err := s.decide(ctx, a, integrations.Decision{Action: integrations.Allow, Options: integrations.Options(Options{Soul: &big})}); !errors.Is(err, integrations.ErrAction) {
		t.Errorf("too large an edit: %v, want ErrAction", err)
	}
	edit := "  Careful and kind; terse in commits.\n"
	if err := s.decide(ctx, a, integrations.Decision{Action: integrations.Allow, Options: integrations.Options(Options{Soul: &edit})}); err != nil {
		t.Fatal(err)
	}
	if got := s.soul(t, sb); got != "Careful and kind; terse in commits." {
		t.Errorf("soul %q", got)
	}
	a, p := s.approval(t, sb, a.ID)
	if !p.Edited || p.Saved != "Careful and kind; terse in commits." || p.Soul != "Careful, terse and kind." {
		t.Errorf("payload %+v", p)
	}
	out, _, _ := s.outcome(ctx, a)
	if out["status"] != Saved || out["edited"] != true || out["soul"] != "Careful and kind; terse in commits." {
		t.Errorf("outcome %v", out)
	}
}

// Declining keeps the soul and passes the user's note to the agent; dismissing closes it.
func TestDecliningKeepsTheSoul(t *testing.T) {
	s, sb, _ := newService(t)
	ctx := context.Background()
	res, err := s.call(t, sb, "Loud.", "why not")
	if err != nil {
		t.Fatal(err)
	}
	a, _ := s.approval(t, sb, res["approval"].(string))
	if err := s.decide(ctx, a, integrations.Decision{Action: integrations.Deny, Note: " That was one task only. "}); err != nil {
		t.Fatal(err)
	}
	a, p := s.approval(t, sb, a.ID)
	if a.Status != store.StatusDenied || p.State != Declined || p.Note != "That was one task only." {
		t.Errorf("approval %s, payload %+v", a.Status, p)
	}
	out, settled, _ := s.outcome(ctx, a)
	if !settled || out["status"] != Declined || out["note"] != "That was one task only." {
		t.Errorf("outcome %v", out)
	}

	res, err = s.call(t, sb, "Quiet.", "why not")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := s.approval(t, sb, res["approval"].(string))
	if err := s.decide(ctx, b, integrations.Decision{Action: integrations.Dismiss, Note: "ignored"}); err != nil {
		t.Fatal(err)
	}
	b, p = s.approval(t, sb, b.ID)
	if b.Status != store.StatusDismissed || p.State != Dismissed || p.Note != "" {
		t.Errorf("approval %s, payload %+v", b.Status, p)
	}
	if got := s.soul(t, sb); got != "Careful and terse." {
		t.Errorf("soul %q", got)
	}
}

// A proposal of a teammate the user deleted since, after giving its computer away, can't be
// saved, only declined or dismissed.
func TestApprovingForAGoneTeammate(t *testing.T) {
	s, sb, _ := newService(t)
	ctx := context.Background()
	res, err := s.call(t, sb, "Kind.", "why")
	if err != nil {
		t.Fatal(err)
	}
	a, _ := s.approval(t, sb, res["approval"].(string))
	if err := s.Store.SetSandboxTeammate(ctx, sb.EnvironmentID, sb.ID, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.Store.DeleteTeammate(ctx, sb.EnvironmentID, sb.TeammateID); err != nil {
		t.Fatal(err)
	}
	if err := s.decide(ctx, a, integrations.Decision{Action: integrations.Allow}); !errors.Is(err, integrations.ErrAction) ||
		!strings.Contains(err.Error(), "no longer a teammate") {
		t.Errorf("approving: %v", err)
	}
	if a, _ := s.approval(t, sb, a.ID); a.Status != store.StatusPending {
		t.Errorf("status %s after a refused approval", a.Status)
	}
	if err := s.decide(ctx, a, integrations.Decision{Action: integrations.Dismiss}); err != nil {
		t.Errorf("dismissing: %v", err)
	}
}

// A teammate proposes at most MaxPerHour souls an hour: past that the agent hears why and the
// card waiting stays, though the same proposal again still answers with it. Another teammate
// has its own count, and of the replaced proposals only the newest stay.
func TestProposalsAreCapped(t *testing.T) {
	s, sb, _ := newService(t)
	ctx := context.Background()
	var last map[string]any
	for i := range MaxPerHour {
		res, err := s.call(t, sb, fmt.Sprintf("Careful, take %d.", i), "why")
		if err != nil {
			t.Fatalf("proposal %d: %v", i, err)
		}
		last = res
	}
	_, err := s.call(t, sb, "Careful, once more.", "why")
	if !integrations.IsToolError(err) || !strings.Contains(err.Error(), fmt.Sprint(MaxPerHour)) {
		t.Fatalf("one past the cap: %v", err)
	}
	if a, _ := s.approval(t, sb, last["approval"].(string)); a.Status != store.StatusPending {
		t.Errorf("the refused proposal closed the waiting one: %s", a.Status)
	}
	if again, err := s.call(t, sb, fmt.Sprintf("Careful, take %d.", MaxPerHour-1), "why"); err != nil || again["approval"] != last["approval"] {
		t.Errorf("the waiting proposal again: %v, %v", again, err)
	}
	tm2, err := s.Store.CreateTeammate(ctx, store.Teammate{EnvironmentID: sb.EnvironmentID, Name: "Grace", Harness: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	theirs, err := s.Store.CreateSandbox(ctx, store.Sandbox{EnvironmentID: sb.EnvironmentID, Name: "docs", TeammateID: tm2.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.call(t, theirs, "Grace's.", "hers"); err != nil {
		t.Errorf("another teammate's proposal: %v", err)
	}
	dismissed, err := s.Store.Approvals(ctx, sb.EnvironmentID, store.StatusDismissed, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(dismissed) != min(MaxPerHour-1, keepClosed) {
		t.Errorf("%d replaced proposals, want %d", len(dismissed), min(MaxPerHour-1, keepClosed))
	}
}

// A decision on a proposal the user declined since, from a card left open elsewhere, says so and
// saves nothing.
func TestDecidingADecidedProposal(t *testing.T) {
	s, sb, _ := newService(t)
	ctx := context.Background()
	res, err := s.call(t, sb, "Kind.", "why")
	if err != nil {
		t.Fatal(err)
	}
	a, _ := s.approval(t, sb, res["approval"].(string))
	if err := s.decide(ctx, a, integrations.Decision{Action: integrations.Deny}); err != nil {
		t.Fatal(err)
	}
	if err := s.decide(ctx, a, integrations.Decision{Action: integrations.Allow}); !errors.Is(err, store.ErrApprovalDecided) {
		t.Errorf("saving the declined proposal: %v, want ErrApprovalDecided", err)
	}
	if got := s.soul(t, sb); got != "Careful and terse." {
		t.Errorf("soul %q", got)
	}
}

// A soul proposal is a proposal for the teammate's instructions in the environment file. Once
// the instructions changed after it was made, saving it as it is would undo that change unseen:
// it is refused, and only the user's own edit of it saves.
func TestAProposalAgainstChangedInstructions(t *testing.T) {
	s, sb, _ := newService(t)
	ctx := context.Background()
	res, err := s.call(t, sb, "Careful, terse and kind.", "You asked for kinder reviews.")
	if err != nil {
		t.Fatal(err)
	}
	a, _ := s.approval(t, sb, res["approval"].(string))
	p := integrations.Set{s}.Proposed(ctx, a)
	if p == nil || p.What != "Instructions" || p.Verb != approvals.Changes || p.Path != "teammates.ada.instructions" || p.By != "Ada" || p.On != "api" ||
		!p.Editable || !p.Again || p.Stale != "" {
		t.Fatalf("proposal %+v", p)
	}
	var lines []string
	for _, l := range p.Patch {
		lines = append(lines, l.Op+" "+strings.TrimSpace(l.Text))
	}
	want := []string{"key teammates:", "key ada:", "key instructions: |", "del Careful and terse.", "add Careful, terse and kind."}
	if !slices.Equal(lines, want) {
		t.Fatalf("patch %q; want %q", lines, want)
	}

	// The user edits the instructions in the settings meanwhile.
	tm, err := s.Store.Teammate(ctx, sb.EnvironmentID, sb.TeammateID)
	if err != nil {
		t.Fatal(err)
	}
	tm.Soul = "Careful and terse. Never force-push."
	if _, err := s.Store.UpdateTeammate(ctx, tm); err != nil {
		t.Fatal(err)
	}
	p = integrations.Set{s}.Proposed(ctx, a)
	if p.Stale != "Ada's instructions changed after Ada proposed this." || p.ChangedAt == nil || p.Patch[3].Text != "      Careful and terse. Never force-push." {
		t.Fatalf("after the instructions changed: %+v", p)
	}
	err = s.decide(ctx, a, integrations.Decision{Action: integrations.Allow})
	var moved Moved
	if !errors.As(err, &moved) || !errors.Is(err, store.ErrConflict) {
		t.Fatalf("saving it as it is: %v, want a refusal", err)
	}
	if a, _ := s.approval(t, sb, a.ID); a.Status != store.StatusPending || s.soul(t, sb) != "Careful and terse. Never force-push." {
		t.Fatalf("a refused save changed something: %s, %q", a.Status, s.soul(t, sb))
	}
	// The user's edit, made with both in view, saves.
	merged := "Careful, terse and kind. Never force-push."
	if err := s.decide(ctx, a, integrations.Decision{Action: integrations.Allow, Options: integrations.Options(Options{Soul: &merged})}); err != nil {
		t.Fatal(err)
	}
	if got := s.soul(t, sb); got != merged {
		t.Fatalf("soul %q", got)
	}
	a, _ = s.approval(t, sb, a.ID)
	if p = (integrations.Set{s}).Proposed(ctx, a); len(p.Patch) != 0 || p.Stale != "" || p.Editable || p.Path != "teammates.ada.instructions" {
		t.Fatalf("a saved proposal: %+v", p)
	}
}
