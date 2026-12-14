package gitreview

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/chat"
	"github.com/lukaskoebe/sandbox-studio/internal/configrepo"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/souls"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
	"github.com/lukaskoebe/sandbox-studio/internal/suggest"
	"github.com/lukaskoebe/sandbox-studio/internal/tasks"
)

// proposalClone is a teammate whose settings live in its repository, with its files on main,
// and the landings Studio was told of.
type proposalClone struct {
	*studioClone
	h      *harness
	tm     store.Teammate
	sb     store.Sandbox
	landed []studiorepo.Landing
}

func newProposalClone(t *testing.T) *proposalClone {
	t.Helper()
	h := newHarness(t)
	c := newStudioClone(t, h, "")
	list, err := h.st.Teammates(h.ctx, h.env.ID)
	if err != nil || len(list) != 1 {
		t.Fatal(err, len(list))
	}
	tm := list[0]
	tm.Model, tm.Models, tm.Soul = "model-a", []string{"model-b"}, "Be kind.\n"
	if tm, err = h.st.UpdateTeammate(h.ctx, tm); err != nil {
		t.Fatal(err)
	}
	studioCommit(t, c.bare, map[string]string{
		studiorepo.SoulFile:     "Be kind.\n",
		studiorepo.SettingsFile: string(studiorepo.FormatSettings(studiorepo.SettingsOf(tm))),
		studiorepo.RulesFile:    string(studiorepo.FormatRules(nil)),
	})
	if tm, err = h.st.SetTeammateSettingsStorage(h.ctx, h.env.ID, tm.ID, store.SettingsInRepository); err != nil {
		t.Fatal(err)
	}
	sbs, err := h.st.Sandboxes(h.ctx, h.env.ID)
	if err != nil {
		t.Fatal(err)
	}
	p := &proposalClone{studioClone: c, h: h, tm: tm}
	for _, sb := range sbs {
		if sb.TeammateID == tm.ID {
			p.sb = sb
		}
	}
	h.svc.Landed = func(ctx context.Context, _ store.Teammate, _ *git.Repository) {
		l, _ := studiorepo.LandingOf(ctx)
		p.landed = append(p.landed, l)
	}
	c.must(c.git("pull", "-q"))
	return p
}

// proposal is the pending card of branch.
func (p *proposalClone) proposal(branch string) store.Approval {
	p.t.Helper()
	list, err := p.h.st.Approvals(p.h.ctx, p.h.env.ID, store.StatusPending, 100)
	if err != nil {
		p.t.Fatal(err)
	}
	for _, a := range list {
		if a.Kind == KindProposal && a.Status == store.StatusPending {
			if pp, _ := ReadProposal(a); pp != nil && pp.Branch == branch {
				return a
			}
		}
	}
	p.t.Fatalf("no pending proposal of %s", branch)
	return store.Approval{}
}

func (p *proposalClone) decide(a store.Approval, action string) error {
	a, err := p.h.st.Approval(p.h.ctx, p.h.env.ID, a.ID)
	if err != nil {
		return err
	}
	return p.h.svc.decideProposal(p.h.ctx, a, integrations.Decision{Action: action})
}

// propose commits files on a new branch from main and pushes it as propose/<name>.
func (p *proposalClone) propose(name, msg string, files map[string]string) string {
	p.t.Helper()
	p.must(p.git("checkout", "-q", "-B", "propose/"+name, "origin/main"))
	p.commit(msg, files)
	out := p.must(p.git("push", "origin", "HEAD:propose/"+name))
	p.must(p.git("checkout", "-q", "main"))
	return out
}

func TestProposalApprove(t *testing.T) {
	p := newProposalClone(t)
	set := studiorepo.SettingsOf(p.tm)
	set.Role = "Reviewer"
	settings := string(studiorepo.FormatSettings(set))

	// On main a gated file is refused, with the way to propose it.
	p.commit("Change my role", map[string]string{studiorepo.SettingsFile: settings})
	out, err := p.git("push", "origin", "HEAD:main")
	if err == nil {
		t.Fatalf("a push of teammate.yaml to main went through:\n%s", out)
	}
	wants(t, out, "propose/<name>")
	p.must(p.git("reset", "-q", "--hard", "origin/main"))

	out = p.propose("role", "Change my role\n\nThe user asked me to review.", map[string]string{studiorepo.SettingsFile: settings})
	wants(t, out, "proposal waiting for the user: Change my role (teammate.yaml)")
	a := p.proposal("propose/role")
	pc, err := p.h.svc.proposedChange(p.h.ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if len(pc.Files) != 1 || pc.Files[0].Renderer != approvals.RenderSettings || len(pc.Files[0].Settings) != 1 || pc.Files[0].Settings[0].After != "Reviewer" {
		t.Fatalf("proposed: %+v", pc.Files)
	}
	if pc.Stale != "" {
		t.Errorf("stale: %s", pc.Stale)
	}
	pp, _ := ReadProposal(a)
	if pp.Reason != "The user asked me to review." || pp.Title != "Change my role" {
		t.Errorf("payload %+v", pp)
	}

	if err := p.decide(a, integrations.Allow); err != nil {
		t.Fatal(err)
	}
	log := p.must(p.run(p.bare, "log", "-1", "--format=%an <%ae>%n%B", "main"))
	wants(t, log, "Merge propose/role: Change my role", "Approval: "+a.ID, studiorepo.User.Email)
	if got := p.must(p.run(p.bare, "show", "main:"+studiorepo.SettingsFile)); got != settings {
		t.Errorf("main's teammate.yaml:\n%s", got)
	}
	if len(p.landed) != 1 || p.landed[0].Approval != a.ID || p.landed[0].SandboxID != p.sb.ID {
		t.Errorf("landed %+v", p.landed)
	}
	done, _ := p.h.st.Approval(p.h.ctx, p.h.env.ID, a.ID)
	if pp, _ := ReadProposal(done); done.Status != store.StatusApproved || pp.State != "merged" || pp.Merge == "" {
		t.Errorf("after: %s %+v", done.Status, pp)
	}
	// A second answer finds it decided.
	if err := p.h.svc.decideProposal(p.h.ctx, done, integrations.Decision{Action: integrations.Allow}); err == nil {
		t.Error("a decided proposal merged twice")
	}
}

func TestProposalDecline(t *testing.T) {
	p := newProposalClone(t)
	p.propose("soul", "Be terse", map[string]string{studiorepo.SoulFile: "Be kind and terse.\n"})
	a := p.proposal("propose/soul")
	pc, err := p.h.svc.proposedChange(p.h.ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if pc.What != "Instructions" || pc.Files[0].Renderer != approvals.RenderText || pc.Files[0].After != "Be kind and terse.\n" {
		t.Errorf("proposed: %+v", pc.Files[0])
	}
	head := strings.TrimSpace(p.must(p.run(p.bare, "rev-parse", "propose/soul")))
	before := p.main()
	if err := p.decide(a, integrations.Deny); err != nil {
		t.Fatal(err)
	}
	if p.main() != before || len(p.landed) != 0 {
		t.Error("a declined proposal changed main")
	}
	if got := strings.TrimSpace(p.must(p.run(p.bare, "rev-parse", "propose/soul"))); got != head {
		t.Error("the declined branch moved")
	}
	done, _ := p.h.st.Approval(p.h.ctx, p.h.env.ID, a.ID)
	if pp, _ := ReadProposal(done); done.Status != store.StatusDenied || pp.State != "declined" {
		t.Errorf("after: %s %+v", done.Status, pp)
	}

	// A new push of the branch replaces the card.
	p.must(p.git("checkout", "-q", "propose/soul"))
	p.commit("Be terse, really", map[string]string{studiorepo.SoulFile: "Be terse.\n"})
	p.must(p.git("push", "origin", "HEAD:propose/soul"))
	first := p.proposal("propose/soul")
	p.commit("Be terse, kindly", map[string]string{studiorepo.SoulFile: "Be terse and kind.\n"})
	p.must(p.git("push", "origin", "HEAD:propose/soul"))
	second := p.proposal("propose/soul")
	if first.ID == second.ID {
		t.Error("a new push kept the old card")
	}
	if err := p.decide(first, integrations.Allow); err == nil {
		t.Error("the replaced card merged")
	}
}

// Approving merges what main would be after the checks ran again: main moved since the push.
func TestProposalChecksAgainOnMerge(t *testing.T) {
	p := newProposalClone(t)
	p.propose("report", "Weekly report", map[string]string{
		"tasks/report/task.md":  "---\ntitle: Weekly report\nmodel: model-b\n---\nSum up the week.\n",
		"tasks/report/schedule": "0 9 * * 1\n",
	})
	a := p.proposal("propose/report")
	pc, err := p.h.svc.proposedChange(p.h.ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	var sched *approvals.ScheduleChange
	for _, f := range pc.Files {
		if f.Schedule != nil {
			sched = f.Schedule
		}
	}
	if sched == nil || sched.After != "at 09:00 on Monday" || len(sched.Next) != 3 {
		t.Fatalf("schedule: %+v", sched)
	}
	// The user stops offering model-b on main.
	tm := p.tm
	tm.Models = nil
	studioCommit(t, p.bare, map[string]string{studiorepo.SettingsFile: string(studiorepo.FormatSettings(studiorepo.SettingsOf(tm)))})
	err = p.decide(a, integrations.Allow)
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "model-b is not a model you offer") {
		t.Fatalf("merge: %v", err)
	}
	if got, _ := p.h.st.Approval(p.h.ctx, p.h.env.ID, a.ID); got.Status != store.StatusPending {
		t.Error("a refused merge decided the card")
	}
}

// A proposal whose files main changed since can't merge, and its card says so.
func TestProposalStale(t *testing.T) {
	p := newProposalClone(t)
	p.propose("soul", "Be terse", map[string]string{studiorepo.SoulFile: "Be terse.\n"})
	a := p.proposal("propose/soul")
	studioCommit(t, p.bare, map[string]string{studiorepo.SoulFile: "Be kind and brief.\n"})
	pc, err := p.h.svc.proposedChange(p.h.ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(pc.Stale, "soul.md") {
		t.Errorf("stale: %q", pc.Stale)
	}
	if err := p.decide(a, integrations.Allow); !errors.Is(err, store.ErrConflict) {
		t.Errorf("merge: %v", err)
	}
}

// A branch that changes no gated file is no proposal; and a teammate whose settings live in
// the database has none at all.
func TestProposalNeedsGatedFiles(t *testing.T) {
	p := newProposalClone(t)
	out := p.propose("notes", "Notes", map[string]string{"one-time/2026-12-12/notes.md": "x\n"})
	wants(t, out, "changes nothing that needs the user's approval")
	if _, err := p.h.st.SetTeammateSettingsStorage(p.h.ctx, p.h.env.ID, p.tm.ID, store.SettingsInDatabase); err != nil {
		t.Fatal(err)
	}
	out = p.propose("soul", "Be terse", map[string]string{studiorepo.SoulFile: "Be terse.\n"})
	if strings.Contains(out, "proposal") {
		t.Errorf("a database teammate's branch became a proposal:\n%s", out)
	}
}

// Propose is the wrappers' way: a commit by the teammate on a new branch, and its card.
func TestProposeWrapper(t *testing.T) {
	p := newProposalClone(t)
	edit := func(read func(string) ([]byte, bool)) (map[string][]byte, error) {
		return map[string][]byte{studiorepo.SoulFile: []byte("Be terse.\n")}, nil
	}
	res, err := p.h.svc.Propose(p.h.ctx, p.sb, studiorepo.ProposalRequest{Name: "soul", Title: "Be terse", Reason: "Shorter answers.", Chat: "c1", Edit: edit})
	if err != nil {
		t.Fatal(err)
	}
	if res.Branch != "propose/soul" || len(res.Files) != 1 {
		t.Errorf("result %+v", res)
	}
	log := p.must(p.run(p.bare, "log", "-1", "--format=%B", "propose/soul"))
	wants(t, log, "Be terse", "Shorter answers.", "Chat: c1")
	a := p.proposal("propose/soul")
	if pp, _ := ReadProposal(a); pp.ChatID != "c1" || pp.Reason != "Shorter answers." {
		t.Errorf("payload %+v", pp)
	}
	// Another one gets a branch of its own: none is moved back.
	res, err = p.h.svc.Propose(p.h.ctx, p.sb, studiorepo.ProposalRequest{Name: "soul", Title: "Be terse", Edit: edit})
	if err != nil || res.Branch != "propose/soul-2" {
		t.Errorf("second: %+v %v", res, err)
	}
	// A change that doesn't pass the checks is refused before any branch.
	_, err = p.h.svc.Propose(p.h.ctx, p.sb, studiorepo.ProposalRequest{Name: "bad", Title: "Bad", Edit: func(func(string) ([]byte, bool)) (map[string][]byte, error) {
		return map[string][]byte{"tasks/x/schedule": []byte("not cron\n")}, nil
	}})
	if !errors.Is(err, ErrInvalid) {
		t.Errorf("bad: %v", err)
	}
}

// pages is the settings pages as suggest needs them: a rule is checked as it is.
type pages struct{}

func (pages) CheckRule(_ context.Context, _ string, r store.Rule) (store.Rule, error) {
	if r.Ports == nil {
		r.Ports = []int{}
	}
	return r, nil
}
func (pages) ChangeRule(context.Context, string, store.Rule, bool, func(store.Rule, store.Write) error) error {
	return nil
}
func (pages) SetToolPolicy(context.Context, string, string, string, string, func(store.Write) error) error {
	return nil
}
func (pages) SetToolNote(_ context.Context, _, _, _, note string, _ func(store.Write) error) (string, error) {
	return note, nil
}
func (pages) SendNote(context.Context, string, string, string, chat.FromSuggestion) error { return nil }

// call runs one of an integration's tools from the teammate's computer.
func (p *proposalClone) call(in integrations.Integration, tool string, args map[string]any) map[string]any {
	p.t.Helper()
	def, ok := integrations.Set{in}.Tool(tool)
	if !ok {
		p.t.Fatalf("no tool %s", tool)
	}
	raw, _ := json.Marshal(args)
	out, err := def.Handle(agentproto.WithCallerChat(p.h.ctx, "c1"), p.sb, raw)
	if err != nil {
		p.t.Fatalf("%s: %v", tool, err)
	}
	b, _ := json.Marshal(out)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return m
}

// The agent's commands make proposals for a teammate whose settings live in its repository:
// `studio soul propose`, `studio suggest rule-add` for its own lasting rule, and a task with a
// schedule. A rule for one computer stays a suggestion card.
func TestWrappersPropose(t *testing.T) {
	p := newProposalClone(t)
	st := p.h.st

	so := &souls.Service{Store: st, Proposer: p.h.svc}
	out := p.call(so, agentproto.MethodSoulPropose, map[string]any{"soul": "Be kind and brief.", "reason": "Shorter answers."})
	if out["branch"] != "propose/soul" {
		t.Fatalf("soul: %v", out)
	}
	if got := p.must(p.run(p.bare, "show", "propose/soul:soul.md")); got != "Be kind and brief.\n" {
		t.Errorf("soul.md on the branch: %q", got)
	}
	if log := p.must(p.run(p.bare, "log", "-1", "--format=%an%n%B", "propose/soul")); !strings.Contains(log, "Chat: c1") {
		t.Errorf("the proposal's commit: %s", log)
	}

	cfg := &configrepo.Service{Store: st, Repos: p.h.svc,
		Sign: func(_ context.Context, tm store.Teammate, _ string) object.Signature {
			return object.Signature{Name: tm.Name, Email: "agent@example.com"}
		}}
	tsk := &tasks.Service{Store: st, Proposer: p.h.svc, Repo: cfg, Log: slog.New(slog.NewTextHandler(testWriter{t}, nil))}
	cfg.Tasks = tsk
	p.h.svc.Landed = cfg.Landed

	sug := &suggest.Service{Store: st, Proposer: p.h.svc}
	sug.SetSettings(pages{})
	out = p.call(sug, agentproto.MethodSuggestRuleAdd, map[string]any{"host": "api.example.com", "ports": "443", "for": "teammate", "reason": "The API"})
	if out["branch"] != "propose/rule-api.example.com" {
		t.Fatalf("rule: %v", out)
	}
	a := p.proposal("propose/rule-api.example.com")
	pc, err := p.h.svc.proposedChange(p.h.ctx, a)
	if err != nil || len(pc.Files) != 1 || len(pc.Files[0].Rules) != 1 || pc.Files[0].Rules[0].Op != "add" || pc.Files[0].Rules[0].Host != "api.example.com" {
		t.Fatalf("rules card: %+v %v", pc, err)
	}
	if err := p.decide(a, integrations.Allow); err != nil {
		t.Fatal(err)
	}
	if got := p.must(p.run(p.bare, "show", "main:"+studiorepo.RulesFile)); !strings.Contains(got, "host: api.example.com") {
		t.Errorf("rules.yaml after the merge:\n%s", got)
	}
	rules, _ := st.Rules(p.h.ctx, p.h.env.ID)
	if len(rules) != 1 || rules[0].Host != "api.example.com" || rules[0].TeammateID != p.tm.ID || len(rules[0].Ports) != 1 {
		t.Errorf("the rule Studio applied: %+v", rules)
	}
	// A rule for this computer alone isn't one the file keeps: a suggestion card, as before.
	out = p.call(sug, agentproto.MethodSuggestRuleAdd, map[string]any{"host": "docs.example.com", "reason": "Docs"})
	if out["branch"] != nil || out["status"] != "suggested" {
		t.Errorf("a computer's rule: %v", out)
	}

	raw, _ := json.Marshal(map[string]any{"title": "Weekly report", "repeat": "days", "days": "mon", "time": "09:00", "until": "2027-01-31",
		"reason": "The user asked for a weekly summary."})
	res, err := tsk.HandleCall(p.h.ctx, p.sb.ID, agentproto.MethodTaskCreate, raw)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(res)
	if !strings.Contains(string(b), `"branch":"propose/weekly-report"`) {
		t.Fatalf("task_create: %s", b)
	}
	if got := p.must(p.run(p.bare, "show", "main:tasks/weekly-report/task.md")); !strings.Contains(got, "title: Weekly report") {
		t.Errorf("task.md on main:\n%s", got)
	}
	if got := p.must(p.run(p.bare, "show", "propose/weekly-report:tasks/weekly-report/schedule")); !strings.Contains(got, "0 9 * * 1") ||
		!strings.Contains(got, "until=2027-01-31") {
		t.Errorf("the proposed schedule:\n%s", got)
	}
}

// studio lint checks a settings file as a push would.
func TestLintSettings(t *testing.T) {
	p := newProposalClone(t)
	raw, _ := json.Marshal(agentproto.LintRequest{Branch: "propose/x", Files: []agentproto.LintFile{{Path: "tasks/x/schedule", Content: "0 25 * * *\n", Size: 11}}})
	out, err := p.h.svc.studioLint(p.h.ctx, p.sb, raw)
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Join(out.(agentproto.LintReply).Lines, "\n"); !strings.Contains(lines, "error[cron]") {
		t.Errorf("lint: %s", lines)
	}
}

type testWriter struct{ t *testing.T }

func (w testWriter) Write(b []byte) (int, error) { w.t.Log(string(b)); return len(b), nil }

// A proposal whose merge would change more gated files than its card shows is refused: here
// B, built on A, puts A's soul back, which after A's merge B's card doesn't show.
func TestProposalMergesOnlyWhatItShows(t *testing.T) {
	p := newProposalClone(t)
	p.must(p.git("checkout", "-q", "-B", "propose/a", "origin/main"))
	p.commit("Be brief", map[string]string{studiorepo.SoulFile: "Be brief.\n"})
	p.must(p.git("push", "origin", "HEAD:propose/a"))
	p.must(p.git("checkout", "-q", "-B", "propose/b"))
	p.commit("A rule", map[string]string{studiorepo.SoulFile: "Be kind.\n",
		studiorepo.RulesFile: "rules:\n  - host: api.example.com\n    ports: [443]\n"})
	p.must(p.git("push", "origin", "HEAD:propose/b"))
	p.must(p.git("checkout", "-q", "main"))
	b := p.proposal("propose/b")
	if pb, _ := ReadProposal(b); len(pb.Files) != 1 || pb.Files[0] != studiorepo.RulesFile {
		t.Fatalf("b's files: %v", pb.Files)
	}
	if err := p.decide(p.proposal("propose/a"), integrations.Allow); err != nil {
		t.Fatal(err)
	}
	err := p.decide(b, integrations.Allow)
	if !errors.Is(err, ErrProposalStale) || !strings.Contains(err.Error(), "soul.md") {
		t.Fatalf("b merged what its card doesn't show: %v", err)
	}
	if got := p.must(p.run(p.bare, "show", "main:"+studiorepo.SoulFile)); got != "Be brief.\n" {
		t.Errorf("soul.md on main: %q", got)
	}
}

// A teammate's own propose/ pushes count toward the limit of waiting proposals, as the
// wrappers' do; a newer push of a waiting branch replaces its card, so it still goes.
func TestProposalPushLimit(t *testing.T) {
	p := newProposalClone(t)
	for i := range MaxProposals {
		p.propose(fmt.Sprintf("p%d", i), "Soul", map[string]string{studiorepo.SoulFile: fmt.Sprintf("Be kind %d.\n", i)})
	}
	if n := len(p.h.svc.pendingProposals(p.h.ctx, p.tm, "")); n != MaxProposals {
		t.Fatalf("%d proposals of one title wait; want one per branch, %d", n, MaxProposals)
	}
	p.must(p.git("checkout", "-q", "-B", "propose/one-more", "origin/main"))
	p.commit("Soul", map[string]string{studiorepo.SoulFile: "Be kinder.\n"})
	out, err := p.git("push", "origin", "HEAD:propose/one-more")
	if err == nil {
		t.Fatalf("an 11th proposal went through:\n%s", out)
	}
	wants(t, out, "wait for the user already")
	p.must(p.git("checkout", "-q", "-B", "propose/p0", "origin/propose/p0"))
	p.commit("Soul again", map[string]string{studiorepo.SoulFile: "Be kind, again.\n"})
	p.must(p.git("push", "origin", "HEAD:propose/p0"))
}

// A push Studio couldn't store raises no proposal.
func TestProposalNotRaisedWhenNotStored(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("folder modes")
	}
	p := newProposalClone(t)
	objects := filepath.Join(p.bare, "objects")
	setMode := func(mode os.FileMode) {
		_ = filepath.WalkDir(objects, func(path string, d fs.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				_ = os.Chmod(path, mode)
			}
			return nil
		})
	}
	setMode(0o555)
	t.Cleanup(func() { setMode(0o755) })
	p.must(p.git("checkout", "-q", "-B", "propose/soul", "origin/main"))
	p.commit("Soul", map[string]string{studiorepo.SoulFile: "Be brief.\n"})
	out, err := p.git("push", "origin", "HEAD:propose/soul")
	if err == nil {
		t.Fatalf("the push went through:\n%s", out)
	}
	if strings.Contains(out, "proposal waiting") {
		t.Errorf("a proposal was raised for a push that wasn't stored:\n%s", out)
	}
	if n := len(p.h.svc.pendingProposals(p.h.ctx, p.tm, "")); n != 0 {
		t.Errorf("%d proposals wait", n)
	}
}

// The title and brief of a task the user made are the user's: on main the teammate changes only
// its status and due, and its own tasks freely; a proposal shows the change, and approving it
// may turn on Always approve, after which such a push lands at once, recorded as an approved
// card the activity keeps.
func TestUserTasksAreProposals(t *testing.T) {
	p := newProposalClone(t)
	ctx := p.h.ctx
	task := func(name, by string) {
		if _, err := p.h.st.CreateTask(ctx, store.Task{EnvironmentID: p.h.env.ID, TeammateID: p.tm.ID, Title: "Digest " + name,
			Details: "Sum up the week.", Status: store.TaskOpen, CreatedBy: by, RepoName: name}); err != nil {
			t.Fatal(err)
		}
	}
	task("users", store.TaskByUser)
	task("own", store.TaskByTeammate)
	md := func(title, status, brief string) string {
		return string(studiorepo.FormatTask(studiorepo.Task{Title: title, Status: status, Brief: brief}))
	}
	studioCommit(t, p.bare, map[string]string{
		"tasks/users/task.md": md("Digest users", "open", "Sum up the week."),
		"tasks/own/task.md":   md("Digest own", "open", "Sum up the week."),
	})
	p.must(p.git("pull", "-q"))

	// The user's title, refused on main with the way to propose it.
	p.commit("Rename the digest", map[string]string{"tasks/users/task.md": md("Weekly digest", "open", "Sum up the week.")})
	out, err := p.git("push", "origin", "HEAD:main")
	if err == nil {
		t.Fatalf("a change of the user's task's title went through:\n%s", out)
	}
	wants(t, out, "the user made this task: its title change on main only with their approval", "propose/<name>")
	p.must(p.git("reset", "-q", "--hard", "origin/main"))
	// Its status, and the teammate's own task, are the teammate's.
	p.commit("Work on both", map[string]string{
		"tasks/users/task.md": md("Digest users", "in_progress", "Sum up the week."),
		"tasks/own/task.md":   md("My digest", "open", "Sum up the week, briefly."),
	})
	p.must(p.git("push", "origin", "HEAD:main"))

	// A proposal of the brief: the card says it is the user's task and shows the diff.
	out = p.propose("brief", "Sharper brief", map[string]string{"tasks/users/task.md": md("Digest users", "in_progress", "Sum up the week's merges.")})
	wants(t, out, "proposal waiting for the user: Sharper brief (tasks/users/task.md)")
	a := p.proposal("propose/brief")
	pp, _ := ReadProposal(a)
	if len(pp.UserTasks) != 1 || pp.UserTasks[0] != "tasks/users/task.md" {
		t.Fatalf("payload %+v", pp)
	}
	pc, err := p.h.svc.proposedChange(ctx, a)
	if err != nil || len(pc.Files) != 1 || !adds(pc.Files[0].Patch, "Sum up the week's merges.") {
		t.Fatalf("proposed %+v (%v)", pc, err)
	}
	always := integrations.Options(ProposalOptions{AlwaysApproveTasks: true})
	if err := p.h.svc.decideProposal(ctx, a, integrations.Decision{Action: integrations.Deny, Options: always}); !errors.Is(err, integrations.ErrAction) {
		t.Fatalf("Always approve with a decline: %v", err)
	}
	if err := p.h.svc.decideProposal(ctx, a, integrations.Decision{Action: integrations.Allow, Options: always}); err != nil {
		t.Fatal(err)
	}

	// With Always approve on, the push lands, and a card approved at once records it.
	tm, err := p.h.st.SetTeammateAlwaysApproveTasks(ctx, p.h.env.ID, p.tm.ID, true)
	if err != nil || !tm.AlwaysApproveTasks {
		t.Fatal(err)
	}
	p.must(p.git("pull", "-q"))
	p.commit("Rename the digest", map[string]string{"tasks/users/task.md": md("Weekly digest", "in_progress", "Sum up the week's merges.")})
	p.must(p.git("push", "origin", "HEAD:main"))
	list, err := p.h.st.Approvals(ctx, p.h.env.ID, store.StatusApproved, 100)
	if err != nil {
		t.Fatal(err)
	}
	var rec *ProposalPayload
	for _, x := range list {
		if x.Kind == KindProposal {
			if pp, _ := ReadProposal(x); pp != nil && pp.Decided == "always" {
				rec = pp
				pc, err := p.h.svc.proposedChange(ctx, x)
				if err != nil || len(pc.Files) != 1 || !adds(pc.Files[0].Patch, "title: Weekly digest") {
					t.Fatalf("recorded change %+v (%v)", pc, err)
				}
			}
		}
	}
	if rec == nil || rec.Title != "Rename the digest" || rec.Branch != "main" || len(rec.Files) != 1 {
		t.Fatalf("no card records the change: %+v", rec)
	}
	rows, err := p.h.st.PendingActivity(ctx, p.h.env.ID, p.tm.ID, 100)
	if err != nil || !slices.ContainsFunc(rows, func(r store.ActivityRow) bool { return r.Kind == KindProposal && r.By == "always" }) {
		t.Fatalf("activity %+v (%v)", rows, err)
	}
}

// adds reports whether patch adds the line text.
func adds(patch []approvals.PatchLine, text string) bool {
	return slices.ContainsFunc(patch, func(l approvals.PatchLine) bool { return l.Op == "add" && l.Text == text })
}
