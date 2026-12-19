package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"
)

func TestHeartbeatSchedule(t *testing.T) {
	ctx := context.Background()
	s, work, other := openTeammateStore(t)
	p, err := s.CreateTeammate(ctx, Teammate{EnvironmentID: work.ID, Name: "Iris", Harness: "claude", GitName: "Iris", GitEmail: "iris@agents.invalid"})
	if err != nil {
		t.Fatal(err)
	}
	if p.Heartbeat != nil {
		t.Fatalf("a new teammate has a schedule: %+v", p.Heartbeat)
	}

	on := &Heartbeat{EveryHours: 4, FromHour: 9, ToHour: 18}
	got, err := s.SetHeartbeat(ctx, work.ID, p.ID, on)
	if err != nil || got.Heartbeat == nil || *got.Heartbeat != *on {
		t.Fatalf("set: %+v (%v)", got.Heartbeat, err)
	}
	list, err := s.HeartbeatTeammates(ctx)
	if err != nil || len(list) != 1 || list[0].ID != p.ID || *list[0].Heartbeat != *on {
		t.Fatalf("scheduled teammates: %+v (%v)", list, err)
	}

	if got, err := s.SetHeartbeat(ctx, work.ID, p.ID, nil); err != nil || got.Heartbeat != nil {
		t.Fatalf("off: %+v (%v)", got.Heartbeat, err)
	}
	if list, _ := s.HeartbeatTeammates(ctx); len(list) != 0 {
		t.Fatalf("a teammate with its schedule off is listed: %+v", list)
	}
	if _, err := s.SetHeartbeat(ctx, other.ID, p.ID, on); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a teammate of another environment: %v", err)
	}
}

func TestRecordBeatMovesScheduleAndLogsOutcomes(t *testing.T) {
	ctx := context.Background()
	s, work, _ := openTeammateStore(t)
	p, _ := s.CreateTeammate(ctx, Teammate{EnvironmentID: work.ID, Name: "Iris", Harness: "claude", GitName: "Iris", GitEmail: "iris@agents.invalid"})
	sb, err := s.CreateSandbox(ctx, Sandbox{EnvironmentID: work.ID, Name: "dev", TeammateID: p.ID})
	if err != nil {
		t.Fatal(err)
	}
	chat, err := s.CreateChat(ctx, Chat{EnvironmentID: work.ID, SandboxID: sb.ID, TeammateID: p.ID, Harness: "claude", Heartbeat: true})
	if err != nil {
		t.Fatal(err)
	}

	base := time.Unix(1_800_000_000, 0)
	// A check-in with nothing to do moves the schedule and is not logged.
	if err := s.RecordBeat(ctx, Beat{EnvironmentID: work.ID, TeammateID: p.ID, At: base}); err != nil {
		t.Fatal(err)
	}
	// A started one and a skipped one are logged, the newest first.
	if err := s.RecordBeat(ctx, Beat{EnvironmentID: work.ID, TeammateID: p.ID, At: base.Add(time.Hour), Outcome: BeatStarted, ChatID: chat.ID}); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordBeat(ctx, Beat{EnvironmentID: work.ID, TeammateID: p.ID, At: base.Add(2 * time.Hour), Outcome: BeatSkipped, Reason: "no provider"}); err != nil {
		t.Fatal(err)
	}

	got, err := s.Teammate(ctx, work.ID, p.ID)
	if err != nil || !got.HeartbeatAt.Equal(base.Add(2*time.Hour)) {
		t.Fatalf("schedule moved to %v (%v)", got.HeartbeatAt, err)
	}
	beats, err := s.Beats(ctx, work.ID, p.ID, 0)
	if err != nil || len(beats) != 2 {
		t.Fatalf("logged beats: %+v (%v)", beats, err)
	}
	if beats[0].Outcome != BeatSkipped || beats[0].Reason != "no provider" || beats[0].ChatID != "" {
		t.Fatalf("newest beat: %+v", beats[0])
	}
	if beats[1].Outcome != BeatStarted || beats[1].ChatID != chat.ID {
		t.Fatalf("started beat: %+v", beats[1])
	}

	if err := s.RecordBeat(ctx, Beat{EnvironmentID: work.ID, TeammateID: "missing", At: base}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown teammate: %v", err)
	}
}

func TestRunningHeartbeatsCountsOnlyHeartbeatTurns(t *testing.T) {
	ctx := context.Background()
	s, work, _ := openTeammateStore(t)
	p, _ := s.CreateTeammate(ctx, Teammate{EnvironmentID: work.ID, Name: "Iris", Harness: "claude", GitName: "Iris", GitEmail: "iris@agents.invalid"})
	sb, err := s.CreateSandbox(ctx, Sandbox{EnvironmentID: work.ID, Name: "dev", TeammateID: p.ID})
	if err != nil {
		t.Fatal(err)
	}
	beat, err := s.CreateChat(ctx, Chat{EnvironmentID: work.ID, SandboxID: sb.ID, TeammateID: p.ID, Harness: "claude", Heartbeat: true})
	if err != nil {
		t.Fatal(err)
	}
	user, err := s.CreateChat(ctx, Chat{EnvironmentID: work.ID, SandboxID: sb.ID, TeammateID: p.ID, Harness: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []Chat{beat, user} {
		if _, err := s.SetChatState(ctx, work.ID, c.ID, ChatRunning, ChatIdle); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := s.RunningHeartbeats(ctx, work.ID, p.ID); err != nil || n != 1 {
		t.Fatalf("running heartbeats: %d (%v)", n, err)
	}
	if c, err := s.Chat(ctx, work.ID, beat.ID); err != nil || !c.Heartbeat {
		t.Fatalf("the heartbeat flag is not stored: %+v (%v)", c, err)
	}
	if c, err := s.Chat(ctx, work.ID, user.ID); err != nil || c.Heartbeat {
		t.Fatalf("a user chat is marked: %+v (%v)", c, err)
	}
}

// A sandbox has at most MaxWaitingNetwork network cards waiting. Past it a new host is refused,
// while one it already asked about counts an attempt; another sandbox, and other kinds of card,
// are not held back. An answered card makes room.
func TestWaitingNetworkCardsAreCapped(t *testing.T) {
	ctx := context.Background()
	s, work, _ := openTeammateStore(t)
	sb, err := s.CreateSandbox(ctx, Sandbox{EnvironmentID: work.ID, Name: "busy"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.CreateSandbox(ctx, Sandbox{EnvironmentID: work.ID, Name: "other"})
	if err != nil {
		t.Fatal(err)
	}
	ask := func(sandboxID, kind, subject string) (Approval, error) {
		a, _, err := s.RequestApproval(ctx, Approval{EnvironmentID: work.ID, SandboxID: sandboxID, Kind: kind, Subject: subject, Payload: json.RawMessage(`{}`)})
		return a, err
	}
	var first Approval
	for i := range MaxWaitingNetwork {
		kind := "network"
		if i%2 == 1 {
			kind = "network.request"
		}
		a, err := ask(sb.ID, kind, fmt.Sprintf("host%d.example:443", i))
		if err != nil {
			t.Fatalf("card %d: %v", i, err)
		}
		if i == 0 {
			first = a
		}
	}
	if _, err := ask(sb.ID, "network", "one-more.example:443"); !errors.Is(err, ErrTooManyAsks) {
		t.Fatalf("past the cap: %v", err)
	}
	if a, err := ask(sb.ID, "network", "host0.example:443"); err != nil || a.Attempts != 2 {
		t.Fatalf("a host it already asked about: %+v (%v)", a, err)
	}
	if _, err := ask(other.ID, "network", "one-more.example:443"); err != nil {
		t.Fatalf("another sandbox: %v", err)
	}
	if _, err := ask(sb.ID, "browser.action", "click"); err != nil {
		t.Fatalf("another kind: %v", err)
	}
	if err := s.DecideApproval(ctx, work.ID, first.ID, StatusDismissed, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := ask(sb.ID, "network", "one-more.example:443"); err != nil {
		t.Fatalf("after an answer: %v", err)
	}
}

func TestTeammateSandboxAndPendingApprovals(t *testing.T) {
	ctx := context.Background()
	s, work, _ := openTeammateStore(t)
	p, _ := s.CreateTeammate(ctx, Teammate{EnvironmentID: work.ID, Name: "Iris", Harness: "claude", GitName: "Iris", GitEmail: "iris@agents.invalid"})
	if _, err := s.TeammateSandbox(ctx, work.ID, p.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a teammate without sandboxes: %v", err)
	}
	older, err := s.CreateSandbox(ctx, Sandbox{EnvironmentID: work.ID, Name: "older", TeammateID: p.ID})
	if err != nil {
		t.Fatal(err)
	}
	newer, err := s.CreateSandbox(ctx, Sandbox{EnvironmentID: work.ID, Name: "newer", TeammateID: p.ID})
	if err != nil {
		t.Fatal(err)
	}
	// Sandboxes created in the same second are told apart by their creation time here.
	if _, err := s.db.ExecContext(ctx, "UPDATE sandboxes SET created_at = created_at - 60 WHERE id = ?", older.ID); err != nil {
		t.Fatal(err)
	}
	// A browser VM is never a teammate's sandbox for check-ins, however recent.
	if _, err := s.CreateSandbox(ctx, Sandbox{EnvironmentID: work.ID, Name: "browser", TeammateID: p.ID, Kind: SandboxKindBrowser}); err != nil {
		t.Fatal(err)
	}
	sb, err := s.TeammateSandbox(ctx, work.ID, p.ID)
	if err != nil || sb.ID != newer.ID {
		t.Fatalf("latest sandbox: %+v (%v)", sb, err)
	}

	if n, err := s.PendingApprovals(ctx, work.ID, newer.ID); err != nil || n != 0 {
		t.Fatalf("no approvals yet: %d (%v)", n, err)
	}
	for _, subject := range []string{"github.com:443", "example.com:443"} {
		if _, _, err := s.RequestApproval(ctx, Approval{EnvironmentID: work.ID, SandboxID: newer.ID, Kind: "network.request",
			Subject: subject, Payload: json.RawMessage("{}")}); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := s.PendingApprovals(ctx, work.ID, newer.ID); err != nil || n != 2 {
		t.Fatalf("pending approvals: %d (%v)", n, err)
	}
	if n, err := s.PendingApprovals(ctx, work.ID, older.ID); err != nil || n != 0 {
		t.Fatalf("another sandbox's approvals: %d (%v)", n, err)
	}
	// Kinds the agent waits on no answer to are left out when asked.
	if _, _, err := s.RequestApproval(ctx, Approval{EnvironmentID: work.ID, SandboxID: newer.ID, Kind: "mcp.watched",
		Subject: "news", Payload: json.RawMessage("{}")}); err != nil {
		t.Fatal(err)
	}
	if n, err := s.PendingApprovals(ctx, work.ID, newer.ID); err != nil || n != 3 {
		t.Fatalf("all pending approvals: %d (%v)", n, err)
	}
	if n, err := s.PendingApprovals(ctx, work.ID, newer.ID, "mcp.watched", "studio.report"); err != nil || n != 2 {
		t.Fatalf("pending approvals but news: %d (%v)", n, err)
	}
	// What was refused while the teammate worked on its own holds nothing up.
	if _, _, err := s.RequestApproval(ctx, Approval{EnvironmentID: work.ID, SandboxID: newer.ID, Kind: "network", Subject: "alone.example:443", Alone: true, Payload: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	if n, err := s.PendingApprovals(ctx, work.ID, newer.ID, "mcp.watched", "studio.report"); err != nil || n != 2 {
		t.Fatalf("with one refused alone: %d %v", n, err)
	}
	flags, err := s.SessionFlags(ctx, work.ID, time.Now().Add(-time.Hour), time.Now().Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(flags, func(f SessionFlag) bool {
		return f.Label == "alone.example:443" && f.Kind == FlagBlocked && f.State == StatusDenied
	}) {
		t.Fatalf("flags %+v", flags)
	}
}

// routineThread makes a routine's thread in sandbox with three ended turns, a run, the user's
// and another run, and a run's chat of its own with the run's turn and the user's: a task's
// with task, the check-ins' without.
func routineThread(t *testing.T, s *Store, env, teammate, sandbox, task string) (thread, own Chat, turns []ChatTurn) {
	t.Helper()
	ctx := context.Background()
	var err error
	title := "Check-ins"
	if task != "" {
		title = "Inbox sweep"
	}
	if thread, err = s.CreateChat(ctx, Chat{EnvironmentID: env, SandboxID: sandbox, TeammateID: teammate, Harness: "claude", Heartbeat: task == "", TaskID: task,
		Title: title, TitleSet: true}); err != nil {
		t.Fatal(err)
	}
	if own, err = s.CreateChat(ctx, Chat{EnvironmentID: env, SandboxID: sandbox, TeammateID: teammate, Harness: "claude", Heartbeat: task == "", TaskID: task,
		Title: title + " · Mon 09:00"}); err != nil {
		t.Fatal(err)
	}
	turn := func(c Chat, body string) ChatTurn {
		tr, err := s.StartChatTurn(ctx, c.ID, OriginChat, "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.AddChatItem(ctx, ChatItem{ChatID: c.ID, TurnID: tr.ID, Kind: "user", Body: []byte(body)}); err != nil {
			t.Fatal(err)
		}
		if tr, err = s.EndChatTurn(ctx, c.ID, tr.ID, "end_turn", nil); err != nil {
			t.Fatal(err)
		}
		return tr
	}
	run := `{"text":"Heartbeat","run":{"taskId":"","checkIn":true,"runId":"b1","at":"2026-12-12T09:00:00Z"}}`
	if task != "" {
		// Run now: a run's all the same, though the user asked for it.
		run = `{"text":"Scheduled run","run":{"taskId":"` + task + `","runId":"r1","at":"2026-12-12T09:00:00Z"}}`
	}
	turns = []ChatTurn{turn(thread, run), turn(thread, `{"text":"What did you find?"}`), turn(thread, run),
		turn(own, `{"text":"Heartbeat"}`), turn(own, `{"text":"And then?"}`)}
	return thread, own, turns
}

// In a routine's thread, a task's or the check-ins', the user's turns are a chat's, the runs'
// stay runs': for activity spans, the timeline and memory. A run's chat of its own is all run.
func TestUserTurnsInARoutineThread(t *testing.T) {
	for _, task := range []string{"", "task1"} {
		t.Run("task="+task, func(t *testing.T) {
			testUserTurnsInARoutineThread(t, task)
		})
	}
}

func testUserTurnsInARoutineThread(t *testing.T, task string) {
	ctx := context.Background()
	s, work, _ := openTeammateStore(t)
	p, _ := s.CreateTeammate(ctx, Teammate{EnvironmentID: work.ID, Name: "Iris", Harness: "claude", GitName: "Iris", GitEmail: "iris@agents.invalid"})
	sb, err := s.CreateSandbox(ctx, Sandbox{EnvironmentID: work.ID, Name: "dev", TeammateID: p.ID})
	if err != nil {
		t.Fatal(err)
	}
	thread, own, turns := routineThread(t, s, work.ID, p.ID, sb.ID, task)
	if !thread.RoutineThread() || own.RoutineThread() {
		t.Fatalf("thread %v, own %v", thread.RoutineThread(), own.RoutineThread())
	}
	want := map[string]bool{turns[0].ID: true, turns[1].ID: false, turns[2].ID: true, turns[3].ID: true, turns[4].ID: false}
	for id, run := range want {
		chatID := thread.ID
		if id == turns[3].ID || id == turns[4].ID {
			chatID = own.ID
		}
		if got, err := s.RunTurn(ctx, chatID, id); err != nil || got != run {
			t.Errorf("turn %s: run %v (%v), want %v", id, got, err, run)
		}
	}
	if ids, err := s.RunTurns(ctx, thread.ID); err != nil || len(ids) != 2 || !ids[turns[0].ID] || !ids[turns[2].ID] {
		t.Fatalf("run turns: %v %v", ids, err)
	}
	// Spans and the timeline: scheduled, a run's, are the runs' turns and every turn of a run's
	// chat of its own.
	spans, err := s.EnvironmentTurns(ctx, work.ID, time.Unix(0, 0), time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	scheduled := map[string]int{}
	for _, sp := range spans {
		if sp.Scheduled {
			scheduled[sp.ChatID]++
		}
	}
	if scheduled[thread.ID] != 2 || scheduled[own.ID] != 2 {
		t.Fatalf("scheduled turns: %v of %+v", scheduled, spans)
	}
	digests, err := s.TeammateTurns(ctx, work.ID, p.ID, time.Unix(0, 0), 10)
	if err != nil || len(digests) != 5 {
		t.Fatalf("timeline: %+v %v", digests, err)
	}
	for _, d := range digests {
		run := want[d.TurnID] || d.ChatID == own.ID
		if d.Heartbeat != (run && task == "") || d.TaskID != map[bool]string{true: task}[run] {
			t.Errorf("timeline turn %s: check-in %v, task %q", d.TurnID, d.Heartbeat, d.TaskID)
		}
	}
	// Memory reads the thread, not a run's chat of its own.
	chats, err := s.ChatsToRemember(ctx, time.Unix(0, 0), time.Now().Add(time.Hour), time.Now().Add(time.Hour), 10)
	if err != nil || len(chats) != 1 || chats[0].ID != thread.ID {
		t.Fatalf("chats to remember: %+v %v", chats, err)
	}
}
