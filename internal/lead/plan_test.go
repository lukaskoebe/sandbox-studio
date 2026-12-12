package lead

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/chat"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// messenger records Lead's messages. A message to the fixture's chat starts a turn there at
// once, and Ada answers it unless quiet is set; then open is the turn, for the test to end.
type messenger struct {
	f     *fixture
	t     *testing.T
	mu    sync.Mutex
	sent  []string // chat: text
	from  []chat.FromLead
	quiet bool
	open  string
	err   error
	// lag runs between a turn's start and its message being in the thread, as a snapshot does.
	lag func()
	// hold keeps the messages in their threads' queues, as a turn that runs would.
	hold      bool
	held      map[string]bool // queued ids still waiting
	unqueued  []string
	startWait bool // Start waits for the computer until ctx ends
}

func (m *messenger) Queue(_ context.Context, _ string, chatID, text string, from chat.FromLead, sent func()) (string, error) {
	m.mu.Lock()
	if m.err != nil {
		m.mu.Unlock()
		return "", m.err
	}
	m.sent, m.from = append(m.sent, chatID+": "+text), append(m.from, from)
	quiet, lag := m.quiet, m.lag
	if m.hold {
		if m.held == nil {
			m.held = map[string]bool{}
		}
		id := fmt.Sprintf("q%d", len(m.sent))
		m.held[id] = true
		m.mu.Unlock()
		return id, nil
	}
	m.mu.Unlock()
	ctx := context.Background() // a message in the thread is there for good
	turn, err := m.f.st.StartChatTurn(ctx, chatID, "chat", "")
	if err != nil {
		return "", err
	}
	if lag != nil {
		lag()
	}
	body, _ := json.Marshal(chat.UserBody{Text: text, Lead: &from})
	if _, err := m.f.st.AddChatItem(ctx, store.ChatItem{ChatID: chatID, TurnID: turn.ID, Kind: chat.KindUser, Body: body}); err != nil {
		return "", err
	}
	sent()
	if quiet {
		m.mu.Lock()
		m.open = turn.ID
		m.mu.Unlock()
		return "", nil
	}
	m.f.answerIn(m.t, chatID, turn.ID, "The coupon tests pass on main.")
	return "", nil
}

func (m *messenger) Unqueue(_, _, queued string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.unqueued = append(m.unqueued, queued)
	if !m.held[queued] {
		return false
	}
	delete(m.held, queued)
	return true
}

// answer ends a turn of the fixture's chat with Ada's answer.
func (f *fixture) answer(t *testing.T, turnID, text string) { f.answerIn(t, f.chat.ID, turnID, text) }

func (f *fixture) answerIn(t *testing.T, chatID, turnID, text string) {
	t.Helper()
	ctx := context.Background()
	if _, err := f.st.AddChatItem(ctx, store.ChatItem{ChatID: chatID, TurnID: turnID, Kind: chat.KindAgent, Body: json.RawMessage(`{"text":` + quote(text) + `}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.EndChatTurn(ctx, chatID, turnID, "end_turn", nil); err != nil {
		t.Fatal(err)
	}
}

// Start opens a thread on the computer and sends text there as Queue does.
func (m *messenger) Start(ctx context.Context, env, sandboxID, title, text string, from chat.FromLead) (string, error) {
	m.mu.Lock()
	if m.err != nil {
		m.mu.Unlock()
		return "", m.err
	}
	m.sent, m.from = append(m.sent, "new "+sandboxID+" "+title+": "+text), append(m.from, from)
	wait := m.startWait
	m.mu.Unlock()
	if wait {
		<-ctx.Done()
		return "", ctx.Err()
	}
	c, err := m.f.st.CreateChat(ctx, store.Chat{EnvironmentID: env, SandboxID: sandboxID, TeammateID: m.f.ada.ID, Harness: "claude", Title: title})
	if err != nil {
		return "", err
	}
	turn, err := m.f.st.StartChatTurn(ctx, c.ID, "chat", "")
	if err != nil {
		return "", err
	}
	body, _ := json.Marshal(chat.UserBody{Text: text, Lead: &from})
	if _, err := m.f.st.AddChatItem(ctx, store.ChatItem{ChatID: c.ID, TurnID: turn.ID, Kind: chat.KindUser, Body: body}); err != nil {
		return "", err
	}
	m.f.answerIn(m.t, c.ID, turn.ID, "Started on it.")
	return c.ID, nil
}

func (m *messenger) calls() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.sent...)
}

func planFixture(t *testing.T) (*fixture, *messenger) {
	f := newFixture(t)
	m := &messenger{f: f, t: t}
	f.svc.Send = m
	f.svc.PlanPoll = 5 * time.Millisecond
	return f, m
}

func (f *fixture) draft(t *testing.T, text string) LeadPlanView {
	t.Helper()
	p, err := f.svc.NewPlan(context.Background(), f.env, text)
	if err != nil {
		t.Fatal(err)
	}
	f.svc.plans.Wait()
	p, err = f.svc.Plan(context.Background(), f.env, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func (f *fixture) decide(t *testing.T, approvalID, action string) error {
	t.Helper()
	a, err := f.st.Approval(context.Background(), f.env, approvalID)
	if err != nil {
		t.Fatal(err)
	}
	return f.svc.decide(context.Background(), a, integrations.Decision{Action: action})
}

const twoSteps = `{"reply": "I'll ask Ada to run the tests.", "title": "Coupon tests", "steps": [
 {"kind": "message", "thread": "th1", "text": "Run the coupon tests on main and tell me how they do. My key is sk-ant-api03-` + "xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx" + `."},
 {"kind": "message", "thread": "th9", "text": "A thread that isn't there."},
 {"kind": "start", "teammate": "tm1", "computer": "pc7", "title": "Elsewhere", "text": "A computer that isn't hers."}]}`

func TestPlanSendsNothingUntilApproved(t *testing.T) {
	f, m := planFixture(t)
	ctx := context.Background()
	f.turn(t, "Write the coupon importer", "Done.", 1)
	f.llm.plan = "```json\n" + twoSteps + "\n```"
	f.llm.report = "Ada says the coupon tests pass on main."

	p := f.draft(t, "  Have Ada check the coupon tests  ")
	if p.State != store.LeadPlanProposed || p.Title != "Coupon tests" || len(p.Steps) != 1 || p.ApprovalID == "" {
		t.Fatalf("plan = %+v", p)
	}
	st := p.Steps[0]
	if st.Kind != StepMessage || st.ChatID != f.chat.ID || st.Thread != "Coupon import" || st.Teammate != "Ada" || st.Computer != "ada-shop" ||
		st.State != StepProposed || strings.Contains(st.Text, "sk-ant") {
		t.Errorf("step = %+v", st)
	}
	if len(p.Items) != 2 || p.Items[0].Kind != ItemYou || p.Items[0].Text != "Have Ada check the coupon tests" ||
		p.Items[1].Kind != ItemLead || !strings.Contains(p.Items[1].Text, "left out 2 step(s)") || len(p.Items[1].Steps) != 1 || p.Items[1].Cost == 0 {
		t.Errorf("items = %+v", p.Items)
	}
	a, err := f.st.Approval(ctx, f.env, p.ApprovalID)
	if err != nil || a.Kind != ApprovalKind || a.Status != store.StatusPending || a.Subject != p.ID {
		t.Fatalf("approval = %+v, %v", a, err)
	}
	var payload PlanPayload
	if err := json.Unmarshal(a.Payload, &payload); err != nil || payload.Lead != "Lead" || len(payload.Steps) != 1 || payload.Digest != digest(p.Steps) {
		t.Errorf("payload = %+v, %v", payload, err)
	}
	if calls := m.calls(); len(calls) != 0 {
		t.Fatalf("sent before approval: %v", calls)
	}

	if err := f.decide(t, p.ApprovalID, integrations.Allow); err != nil {
		t.Fatal(err)
	}
	f.svc.plans.Wait()
	calls := m.calls()
	if len(calls) != 1 || !strings.HasPrefix(calls[0], f.chat.ID+": Run the coupon tests") || m.from[0].PlanID != p.ID ||
		m.from[0].Name != "Lead" || m.from[0].Plan != "Coupon tests" || m.from[0].ApprovedAt.IsZero() {
		t.Fatalf("sent = %v from %+v", calls, m.from)
	}
	p, err = f.svc.Plan(ctx, f.env, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if p.State != store.LeadPlanDone || p.ApprovedAt == nil || len(p.Steps) != 3 {
		t.Fatalf("plan after = %+v", p)
	}
	for _, st := range p.Steps {
		if st.State != StepDone {
			t.Errorf("step %s = %s (%s)", st.Kind, st.State, st.Note)
		}
	}
	last := p.Items[len(p.Items)-1]
	if last.Kind != ItemReport || last.Text != "Ada says the coupon tests pass on main." || len(last.Threads) != 1 ||
		last.Threads[0].ChatID != f.chat.ID || !last.Threads[0].Answered {
		t.Errorf("report = %+v", last)
	}
	if a, _ := f.st.Approval(ctx, f.env, p.ApprovalID); a.Status != store.StatusApproved {
		t.Errorf("approval after = %s", a.Status)
	}
	if _, err := f.svc.PlanMessage(ctx, f.env, p.ID, "Again?"); !errors.Is(err, ErrPlanClosed) {
		t.Errorf("a message to a done plan: %v", err)
	}
}

func TestPlanChangeWithdrawsItsApproval(t *testing.T) {
	f, m := planFixture(t)
	ctx := context.Background()
	f.turn(t, "Write the coupon importer", "Done.", 1)
	f.llm.plan = twoSteps
	p := f.draft(t, "Have Ada check the coupon tests")
	first := p.ApprovalID

	f.llm.plan = `{"reply": "Then a new thread.", "title": "Coupon tests", "steps": [{"kind": "start", "teammate": "tm1", "computer": "pc1", "title": "Coupon tests", "text": "Run them."}]}`
	if _, err := f.svc.PlanMessage(ctx, f.env, p.ID, "Use a new thread"); err != nil {
		t.Fatal(err)
	}
	f.svc.plans.Wait()
	if a, _ := f.st.Approval(ctx, f.env, first); a.Status != store.StatusDismissed {
		t.Errorf("the first approval = %s", a.Status)
	}
	if err := f.decide(t, first, integrations.Allow); err == nil {
		t.Error("the withdrawn approval was allowed")
	}
	p, _ = f.svc.Plan(ctx, f.env, p.ID)
	if p.State != store.LeadPlanProposed || p.ApprovalID == first || len(p.Steps) != 1 || p.Steps[0].Kind != StepStart || p.Steps[0].SandboxID != f.sb.ID {
		t.Fatalf("redrafted = %+v", p)
	}
	calls := f.llm.calls
	if last := calls[len(calls)-1]; !strings.Contains(last.User, "Use a new thread") || !strings.Contains(last.User, "Step 1: message Ada") {
		t.Errorf("redraft call = %s", last.User)
	}

	if err := f.decide(t, p.ApprovalID, integrations.Deny); err != nil {
		t.Fatal(err)
	}
	p, _ = f.svc.Plan(ctx, f.env, p.ID)
	if p.State != store.LeadPlanCancelled || p.Steps[0].State != StepSkipped || len(m.calls()) != 0 {
		t.Errorf("denied = %+v, sent %v", p, m.calls())
	}
}

func TestPlanQuestionAndFailures(t *testing.T) {
	f, m := planFixture(t)
	ctx := context.Background()
	f.llm.plan = `{"reply": "Which branch?", "title": "Tests", "steps": [], "question": {"text": "Which branch?", "options": ["main", "main", "release"]}}`
	p := f.draft(t, "Run the tests")
	q := p.Items[len(p.Items)-1].Question
	if p.State != store.LeadPlanAsking || p.ApprovalID != "" || q == nil || len(q.Options) != 2 {
		t.Fatalf("asking = %+v", p)
	}

	// A message that can't be sent fails its step, and a plan with nothing sent fails.
	f.turn(t, "Write the coupon importer", "Done.", 1)
	f.llm.plan = twoSteps
	if _, err := f.svc.PlanMessage(ctx, f.env, p.ID, "main"); err != nil {
		t.Fatal(err)
	}
	f.svc.plans.Wait()
	p, _ = f.svc.Plan(ctx, f.env, p.ID)
	m.err = errors.New("Ada's computer did not start")
	if err := f.decide(t, p.ApprovalID, integrations.Allow); err != nil {
		t.Fatal(err)
	}
	f.svc.plans.Wait()
	p, _ = f.svc.Plan(ctx, f.env, p.ID)
	if p.State != store.LeadPlanFailed || p.Steps[0].State != StepFailed || p.Steps[0].Note != "Ada's computer did not start" {
		t.Fatalf("failed = %+v", p)
	}
	if last := p.Items[len(p.Items)-1]; last.Kind != ItemReport || !strings.Contains(last.Text, "None of the messages went out") {
		t.Errorf("report = %+v", last)
	}

	// Without a model Lead says why.
	f.svc.Utility = nil
	p = f.draft(t, "Anything")
	if last := p.Items[len(p.Items)-1]; p.State != store.LeadPlanAsking || last.Kind != ItemNote || !strings.Contains(last.Text, "utility model") {
		t.Errorf("no model = %+v", p)
	}
}

func TestPlanWaitsForTheAnswerAndRecovers(t *testing.T) {
	f, m := planFixture(t)
	ctx := context.Background()
	f.turn(t, "Write the coupon importer", "Done.", 1)
	f.llm.plan = twoSteps
	f.llm.report = "Ada answered."
	m.quiet = true
	p := f.draft(t, "Have Ada check the coupon tests")
	if err := f.decide(t, p.ApprovalID, integrations.Allow); err != nil {
		t.Fatal(err)
	}
	waiting := func() bool {
		v, _ := f.svc.Plan(ctx, f.env, p.ID)
		return v.State == store.LeadPlanRunning && len(v.Steps) == 3 && v.Steps[1].State == StepRunning
	}
	for deadline := time.Now().Add(5 * time.Second); !waiting(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the plan never waited")
		}
	}
	m.mu.Lock()
	open := m.open
	m.mu.Unlock()
	f.answer(t, open, "They pass.")
	f.svc.plans.Wait()
	p, _ = f.svc.Plan(ctx, f.env, p.ID)
	if p.State != store.LeadPlanDone || p.Items[len(p.Items)-1].Text != "Ada answered." {
		t.Fatalf("after the answer = %+v", p)
	}

	// A Studio that stopped mid-draft leaves the plan for the user to send again.
	stuck, err := f.st.AddLeadPlan(ctx, store.LeadPlan{EnvironmentID: f.env, Title: "Stuck", CreatedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	f.svc.recoverPlans(ctx)
	f.svc.plans.Wait()
	v, _ := f.svc.Plan(ctx, f.env, stuck.ID)
	if v.State != store.LeadPlanAsking || len(v.Items) != 1 || !strings.Contains(v.Items[0].Text, "Studio stopped") {
		t.Errorf("recovered = %+v", v)
	}
}

// waitPlans waits for the plans in flight, failing after a while.
func (f *fixture) waitPlans(t *testing.T) {
	t.Helper()
	done := make(chan struct{})
	go func() { f.svc.plans.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the plan never finished")
	}
}

// A message whose turn starts long before it is in the thread, as when its computer's files
// take a while to snapshot, still finds the answer to it.
func TestPlanFindsTheAnswerAfterASlowStart(t *testing.T) {
	f, m := planFixture(t)
	ctx := context.Background()
	var mu sync.Mutex
	var skew time.Duration
	f.svc.Now = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return time.Now().Add(skew)
	}
	m.lag = func() {
		mu.Lock()
		skew += 30 * time.Second
		mu.Unlock()
	}
	f.turn(t, "Write the coupon importer", "Done.", 1)
	f.llm.plan = twoSteps
	f.llm.report = "Ada says they pass."
	p := f.draft(t, "Have Ada check the coupon tests")
	if err := f.decide(t, p.ApprovalID, integrations.Allow); err != nil {
		t.Fatal(err)
	}
	f.waitPlans(t)
	p, _ = f.svc.Plan(ctx, f.env, p.ID)
	last := p.Items[len(p.Items)-1]
	if p.State != store.LeadPlanDone || len(last.Threads) != 1 || !last.Threads[0].Answered {
		t.Fatalf("plan = %+v, report = %+v", p, last)
	}
}

// Cancel takes back a message that still waits for its thread's turn to end, and stops a new
// thread whose computer is still starting.
func TestPlanCancelTakesBackWhatHasntGone(t *testing.T) {
	f, m := planFixture(t)
	ctx := context.Background()
	f.turn(t, "Write the coupon importer", "Done.", 1)
	f.llm.plan = twoSteps
	m.hold = true
	p := f.draft(t, "Have Ada check the coupon tests")
	if err := f.decide(t, p.ApprovalID, integrations.Allow); err != nil {
		t.Fatal(err)
	}
	until := func(what string, ok func(LeadPlanView) bool) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			if v, _ := f.svc.Plan(ctx, f.env, p.ID); ok(v) {
				return
			}
			if time.Now().After(deadline) {
				t.Fatal(what)
			}
		}
	}
	until("the plan never waited", func(v LeadPlanView) bool { return len(v.Steps) == 3 && v.Steps[1].State == StepRunning })
	if _, err := f.svc.CancelPlan(ctx, f.env, p.ID); err != nil {
		t.Fatal(err)
	}
	f.waitPlans(t)
	p, _ = f.svc.Plan(ctx, f.env, p.ID)
	m.mu.Lock()
	unqueued, held := m.unqueued, len(m.held)
	m.mu.Unlock()
	if p.State != store.LeadPlanCancelled || p.Steps[0].State != StepSkipped || p.Steps[0].Note != notSent || held != 0 || len(unqueued) != 1 {
		t.Fatalf("plan = %+v, unqueued %v, held %d", p, unqueued, held)
	}

	f.llm.plan = `{"reply": "Then a new thread.", "title": "Coupon tests", "steps": [{"kind": "start", "teammate": "tm1", "computer": "pc1", "title": "Coupon tests", "text": "Run them."}]}`
	m.startWait = true
	p = f.draft(t, "Have Ada check them in a new thread")
	if err := f.decide(t, p.ApprovalID, integrations.Allow); err != nil {
		t.Fatal(err)
	}
	until("the start never ran", func(v LeadPlanView) bool { return len(v.Steps) > 0 && v.Steps[0].State == StepRunning })
	if _, err := f.svc.CancelPlan(ctx, f.env, p.ID); err != nil {
		t.Fatal(err)
	}
	f.waitPlans(t)
	p, _ = f.svc.Plan(ctx, f.env, p.ID)
	if p.State != store.LeadPlanCancelled || p.Steps[0].State != StepSkipped {
		t.Fatalf("plan = %+v", p)
	}
	if len(f.svc.runs) != 0 {
		t.Errorf("runs left: %v", f.svc.runs)
	}
}

// Two runs of one plan, as when a follow-up is approved while the first still goes through
// the steps, carry out each step once.
func TestPlanStepRunsOnce(t *testing.T) {
	f, m := planFixture(t)
	ctx := context.Background()
	f.turn(t, "Write the coupon importer", "Done.", 1)
	f.llm.plan = twoSteps
	f.llm.report = "Ada answered."
	p := f.draft(t, "Have Ada check the coupon tests")
	// Approved as Approve does, without starting a run: the test starts them.
	err := f.svc.updatePlan(ctx, f.env, p.ID, func(p *store.LeadPlan, steps []PlanStep) ([]PlanStep, error) {
		now := time.Now()
		p.State, p.ApprovedAt = store.LeadPlanRunning, &now
		steps[0].State = StepPending
		return append(steps, PlanStep{Kind: StepWait, State: StepPending}, PlanStep{Kind: StepTell, State: StepPending}), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if f.svc.claimStep(ctx, f.env, p.ID, 1) != stepClaimed || f.svc.claimStep(ctx, f.env, p.ID, 1) != stepBusy {
		t.Fatal("a step was claimed twice, or not at all")
	}
	f.svc.releaseStep(p.ID, 1)
	f.svc.setStep(ctx, f.env, p.ID, 1, func(st *PlanStep) { st.State = StepPending })

	var wg sync.WaitGroup
	start := make(chan struct{})
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			f.svc.execute(ctx, f.env, p.ID)
		}()
	}
	close(start)
	wg.Wait()
	if calls := m.calls(); len(calls) != 1 {
		t.Fatalf("sent %d times: %v", len(calls), calls)
	}
	v, _ := f.svc.Plan(ctx, f.env, p.ID)
	reports := 0
	for _, it := range v.Items {
		if it.Kind == ItemReport {
			reports++
		}
	}
	if v.State != store.LeadPlanDone || reports != 1 || !v.Items[len(v.Items)-1].Threads[0].Answered {
		t.Fatalf("plan %s with %d reports: %+v", v.State, reports, v.Items)
	}
	if len(f.svc.runs) != 0 {
		t.Errorf("runs left: %v", f.svc.runs)
	}
}

func TestRosterLeavesOutTheUsersOwnComputers(t *testing.T) {
	f, _ := planFixture(t)
	ctx := context.Background()
	own, err := f.st.CreateSandbox(ctx, store.Sandbox{EnvironmentID: f.env, Name: "mine"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.CreateChat(ctx, store.Chat{EnvironmentID: f.env, SandboxID: own.ID, Harness: "claude", Title: "My own"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.CreateChat(ctx, store.Chat{EnvironmentID: f.env, SandboxID: f.sb.ID, TeammateID: f.ada.ID, Harness: "claude", Heartbeat: true}); err != nil {
		t.Fatal(err)
	}
	r, err := f.svc.roster(ctx, f.env)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Teammates) != 1 || len(r.Computers) != 1 || r.Computers[0].Name != "ada-shop" || len(r.Threads) != 1 || r.Threads[0].Title != "Coupon import" {
		t.Errorf("roster = %+v", r)
	}
}

// A step whose claim can't be saved stays pending, and the run stops there instead of sending
// the steps after it out of order.
func TestPlanStopsAtAStepItCantClaim(t *testing.T) {
	f, m := planFixture(t)
	ctx := context.Background()
	f.turn(t, "Write the coupon importer", "Done.", 1)
	f.llm.plan = twoSteps
	p := f.draft(t, "Have Ada check the coupon tests")
	err := f.svc.updatePlan(ctx, f.env, p.ID, func(p *store.LeadPlan, steps []PlanStep) ([]PlanStep, error) {
		now := time.Now()
		p.State, p.ApprovedAt = store.LeadPlanRunning, &now
		steps[0].State = StepPending
		return append(steps, PlanStep{Kind: StepWait, State: StepPending}, PlanStep{Kind: StepTell, State: StepPending}), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.DB().Exec(`CREATE TRIGGER full_disk BEFORE UPDATE ON lead_plans BEGIN SELECT RAISE(ABORT, 'database or disk is full'); END`); err != nil {
		t.Fatal(err)
	}
	if got := f.svc.claimStep(ctx, f.env, p.ID, 1); got != stepFailed {
		t.Fatalf("claim %d, want failed", got)
	}
	run, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	f.svc.execute(run, f.env, p.ID)
	if calls := m.calls(); len(calls) != 0 {
		t.Fatalf("sent %v past a step it couldn't claim", calls)
	}
	v, _ := f.svc.Plan(ctx, f.env, p.ID)
	if v.State != store.LeadPlanRunning {
		t.Fatalf("plan %s, want it running for Studio's next start", v.State)
	}
}

// A routine's thread, the check-ins' or a task's, is a conversation the user has too: the Lead
// sees it, and its teammate is busy while the user's turn works in it. A check-in doesn't keep
// the teammate busy; a task's run does, Run now too, as in a run's chat of its own. A run's chat
// of its own isn't in the roster.
func TestRosterHasTheRoutineThreads(t *testing.T) {
	t.Run("check-ins", func(t *testing.T) {
		testRosterHasTheRoutineThread(t, "", `{"text":"Heartbeat","run":{"taskId":"","checkIn":true,"runId":"b1","at":"2026-12-12T09:00:00Z"}}`)
	})
	t.Run("task", func(t *testing.T) {
		testRosterHasTheRoutineThread(t, "task1", `{"text":"Scheduled run","run":{"taskId":"task1","runId":"r1","at":"2026-12-12T09:00:00Z"}}`)
	})
}

func testRosterHasTheRoutineThread(t *testing.T, task, run string) {
	f, _ := planFixture(t)
	ctx := context.Background()
	title := "Check-ins"
	if task != "" {
		title = "Inbox sweep"
	}
	if _, err := f.st.CreateChat(ctx, store.Chat{EnvironmentID: f.env, SandboxID: f.sb.ID, TeammateID: f.ada.ID, Harness: "claude", Heartbeat: task == "", TaskID: task,
		Title: title + " · Mon 09:00"}); err != nil {
		t.Fatal(err)
	}
	thread, err := f.st.CreateChat(ctx, store.Chat{EnvironmentID: f.env, SandboxID: f.sb.ID, TeammateID: f.ada.ID, Harness: "claude", Heartbeat: task == "", TaskID: task,
		Title: title, TitleSet: true})
	if err != nil {
		t.Fatal(err)
	}
	busy := func(body string) bool {
		t.Helper()
		tr, err := f.st.StartChatTurn(ctx, thread.ID, store.OriginChat, "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.st.AddChatItem(ctx, store.ChatItem{ChatID: thread.ID, TurnID: tr.ID, Kind: "user", Body: []byte(body)}); err != nil {
			t.Fatal(err)
		}
		if _, err := f.st.SetChatState(ctx, f.env, thread.ID, store.ChatRunning, store.ChatIdle); err != nil {
			t.Fatal(err)
		}
		r, err := f.svc.roster(ctx, f.env)
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Threads) != 2 || r.Threads[0].Title != title && r.Threads[1].Title != title {
			t.Fatalf("threads = %+v", r.Threads)
		}
		if _, err := f.st.EndChatTurn(ctx, thread.ID, tr.ID, "end_turn", nil); err != nil {
			t.Fatal(err)
		}
		if _, err := f.st.SetChatState(ctx, f.env, thread.ID, store.ChatIdle, store.ChatRunning); err != nil {
			t.Fatal(err)
		}
		return r.Teammates[0].Busy
	}
	if busy(run) != (task != "") {
		t.Errorf("busy with a run: %v", task == "")
	}
	if !busy(`{"text":"What did you find?"}`) {
		t.Error("not busy with the user's turn")
	}
}
