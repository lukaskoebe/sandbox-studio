package chat

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/acp/acptest"
	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// acts puts the fixture's teammate at Acts, with nobody in a terminal.
func (f *fixture) acts(t *testing.T) {
	t.Helper()
	level := store.OwnActs
	if _, err := f.s.Store.SetTeammateOnItsOwn(t.Context(), f.sb.EnvironmentID, f.sb.TeammateID, &level, nil); err != nil {
		t.Fatal(err)
	}
	f.s.Presence = &approvals.Presence{Agent: func(context.Context, string) (bool, error) { return false, nil }}
}

func (f *fixture) asks(t *testing.T, chat string) approvals.Answer {
	t.Helper()
	return approvals.Asks(t.Context(), f.s.Store, f.s.Presence, approvals.From{Environment: f.sb.EnvironmentID, Sandbox: f.sb.ID, Chat: chat})
}

func (f *fixture) sendAs(t *testing.T, p Prompt) store.ChatTurn {
	t.Helper()
	turn, err := f.s.Send(context.Background(), f.sb.EnvironmentID, f.chat.ID, f.launch(), p)
	if err != nil {
		t.Fatal(err)
	}
	return turn
}

// Who is behind each kind of message.
func TestPromptAlone(t *testing.T) {
	now := time.Now()
	for name, c := range map[string]struct {
		p     Prompt
		alone bool
	}{
		"the user's message":       {Prompt{}, false},
		"the user's note":          {Prompt{Suggestion: &FromSuggestion{}}, false},
		"the user's review":        {Prompt{Review: &FromReview{}}, false},
		"Run now":                  {Prompt{Run: &FromRun{TaskID: "t"}}, false},
		"a scheduled run":          {Prompt{Run: &FromRun{TaskID: "t", DueAt: &now}}, true},
		"a check-in":               {Prompt{Run: &FromRun{CheckIn: true}}, true},
		"a plan the user approved": {Prompt{Lead: &FromLead{}}, false},
		"Lead's own follow-up":     {Prompt{Lead: &FromLead{Auto: true}}, true},
		"a step the user applied":  {Prompt{Next: &FromNext{Applied: true}}, false},
		"a step of its own":        {Prompt{Next: &FromNext{}}, true},
		"a reminder":               {Prompt{Reminder: &FromReminder{}}, true},
		"a watch's news":           {Prompt{Watch: &FromWatch{}}, true},
		"a job's news":             {Prompt{Job: &FromJob{}}, true},
		"a scan's note":            {Prompt{Scan: &FromScan{}}, true},
		"a teammate's question":    {Prompt{Peer: &FromPeer{}}, true},
	} {
		if got := c.p.alone(); got != c.alone {
			t.Errorf("%s: alone = %v", name, got)
		}
	}
}

// A message of the user's steered into a scheduled run has Studio ask them again.
func TestSteeringIntoAScheduledRunIsTheUserThere(t *testing.T) {
	for name, a := range map[string]*acptest.Agent{
		"steers": {Steering: true, Turns: []acptest.Turn{{Steps: []acptest.Step{{Update: json.RawMessage(working)}, {WaitSteer: true}, {WaitCancel: true}}}}},
		"joins":  {Joins: true, Turns: []acptest.Turn{{Steps: []acptest.Step{{Update: json.RawMessage(working)}, {WaitSteer: true}, {WaitCancel: true}}}}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, a)
			f.acts(t)
			due := time.Now()
			turn := f.sendAs(t, Prompt{Text: "check the deploy", Run: &FromRun{TaskID: "t", DueAt: &due}})
			if got := f.asks(t, f.chat.ID); got != approvals.Alone {
				t.Fatalf("a scheduled run: %v", got)
			}
			f.until(t, "the agent wrote", func(l Log) bool { return strings.Contains(kinds(l.Items), "agent") })
			if d := f.steer(t, "use the staging one"); !d.Steered {
				t.Fatalf("Steer = %+v", d)
			}
			if got := f.asks(t, f.chat.ID); got != approvals.Ask {
				t.Fatalf("with the user's message in it: %v", got)
			}
			if got := f.asks(t, ""); got != approvals.Ask {
				t.Fatalf("with the user's message in it, unnamed: %v", got)
			}
			if err := f.s.Cancel(context.Background(), f.sb.EnvironmentID, f.chat.ID); err != nil {
				t.Fatal(err)
			}
			f.wait(t, turn.ID)
		})
	}
}

// A message that isn't the user's leaves a run as it was.
func TestAScanNoteIsNotTheUser(t *testing.T) {
	a := &acptest.Agent{Steering: true, Turns: []acptest.Turn{{Steps: []acptest.Step{{Update: json.RawMessage(working)}, {WaitSteer: true}, {WaitCancel: true}}}}}
	f := newFixture(t, a)
	f.acts(t)
	turn := f.sendAs(t, Prompt{Text: "Reminder", Reminder: &FromReminder{ID: "r"}})
	f.until(t, "the agent wrote", func(l Log) bool { return strings.Contains(kinds(l.Items), "agent") })
	ok, err := f.s.SteerRunning(context.Background(), f.sb.EnvironmentID, f.chat.ID, Prompt{Text: "refused", Scan: &FromScan{ID: "s", What: "it"}})
	if err != nil || !ok {
		t.Fatalf("SteerRunning = %v, %v", ok, err)
	}
	if got := f.asks(t, f.chat.ID); got != approvals.Alone {
		t.Fatalf("after Studio's note: %v", got)
	}
	_ = f.s.Cancel(context.Background(), f.sb.EnvironmentID, f.chat.ID)
	f.wait(t, turn.ID)
}

// Work the agent starts by itself has nobody behind it.
func TestATurnTheAgentStartedIsAlone(t *testing.T) {
	a := &acptest.Agent{Turns: []acptest.Turn{{Steps: steps(working)}}}
	f := newFixture(t, a)
	f.acts(t)
	first := f.send(t, "work")
	f.wait(t, first.ID)
	a.Notify(json.RawMessage(ownStarted))
	f.until(t, "the agent's turn", func(l Log) bool { return len(l.Turns) == 2 && l.Chat.State == store.ChatRunning })
	if got := f.asks(t, f.chat.ID); got != approvals.Alone {
		t.Fatalf("the agent's own turn: %v", got)
	}
	a.Notify(ownEnded("completed"))
	f.until(t, "its end", func(l Log) bool { return l.Chat.State == store.ChatIdle })
}

// After a restart in the middle of a turn of its own, nothing runs, so Studio asks; the next
// message of the user's is theirs.
func TestRestartInAnOwnTurn(t *testing.T) {
	ctx := context.Background()
	a := &acptest.Agent{Turns: []acptest.Turn{{Steps: []acptest.Step{{Update: json.RawMessage(working)}, {WaitCancel: true}}}, {Steps: steps(noted)}}}
	f := newFixture(t, a)
	f.acts(t)
	turn := f.sendAs(t, Prompt{Text: "Look at the flaky test", Next: &FromNext{ID: "n", Title: "Look at the flaky test"}})
	if got := f.asks(t, ""); got != approvals.Alone {
		t.Fatalf("the own turn: %v", got)
	}
	// Studio comes up again on the same records; the agent of before is gone.
	again := &Service{Store: f.s.Store, Guest: f.g, Waiters: f.s.Waiters, Presence: f.s.Presence}
	t.Cleanup(again.Close)
	if err := again.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.asks(t, ""); got != approvals.Ask {
		t.Fatalf("after the restart: %v", got)
	}
	if got := f.asks(t, f.chat.ID); got != approvals.Ask {
		t.Fatalf("after the restart, by its chat: %v", got)
	}
	if cur, err := f.s.Store.ChatTurn(ctx, f.chat.ID, turn.ID); err != nil || cur.StopReason != StopInterrupted {
		t.Fatalf("the turn: %+v, %v", cur, err)
	}
}

// An agent's permission request is refused at once in a turn nobody started, and asked in the
// user's.
func TestChatPermissionAlone(t *testing.T) {
	agent := &acptest.Agent{Turns: []acptest.Turn{{Steps: []acptest.Step{{Permission: json.RawMessage(permissionStep)}}},
		{Steps: []acptest.Step{{Permission: json.RawMessage(permissionStep)}}}}}
	f := newFixture(t, agent)
	f.acts(t)
	turn := f.sendAs(t, Prompt{Text: "Reminder", Reminder: &FromReminder{ID: "r"}})
	_, log := f.wait(t, turn.ID)
	it := log.Items[1]
	if it.Kind != KindPermission || it.Status != StatusDenied || it.ApprovalID == "" {
		t.Fatalf("item %+v", it.ChatItem)
	}
	if got, _ := f.s.Store.Approval(t.Context(), f.sb.EnvironmentID, it.ApprovalID); got.Status != store.StatusDenied || !got.Alone {
		t.Fatalf("approval %+v", got)
	}
	f.send(t, "edit")
	if a := f.pendingApproval(t); a.Alone {
		t.Fatalf("the user's turn: %+v", a)
	}
}
