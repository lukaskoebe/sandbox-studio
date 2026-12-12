package heartbeat

import (
	"context"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/chat"
	"github.com/lukaskoebe/sandbox-studio/internal/runtime"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// usage is a turn's usage with the context at used of 200000 tokens.
func usage(used int64) *chat.TurnUsage {
	size := int64(200_000)
	return &chat.TurnUsage{ContextUsed: &used, ContextSize: &size}
}

// next moves the fixture to the task's next run and runs it.
func (f *fixture) next(task store.Task) store.Task {
	f.t.Helper()
	f.now = *task.NextRunAt
	return f.due(task)
}

func (f *fixture) prompts() []string {
	f.chats.mu.Lock()
	defer f.chats.mu.Unlock()
	return append([]string(nil), f.chats.prompts...)
}

// userRuns are the run marks of the user messages of a chat, in order.
func (f *fixture) userRuns(chatID string) []chat.FromRun {
	f.t.Helper()
	items, err := f.st.ChatItems(context.Background(), chatID, "")
	if err != nil {
		f.t.Fatal(err)
	}
	var out []chat.FromRun
	for _, it := range items {
		if u := chat.ItemView(it).User; u != nil && u.Run != nil {
			out = append(out, *u.Run)
		}
	}
	return out
}

// A task's runs continue its one thread, named after the task: the agent resumes its session
// while its context is less than half full, and each run's message marks the run.
func TestRunsContinueTheTasksThread(t *testing.T) {
	f := newFixture(t)
	f.sandbox(runtime.StatusRunning, true)
	ctx := context.Background()
	task := f.due(f.scheduled("Inbox", daily, f.now))
	first := f.runs(task)[0]
	if task.RunChatID == "" || first.ChatID != task.RunChatID || first.TurnSeq != 1 {
		t.Fatalf("first run: %+v, thread %q", first, task.RunChatID)
	}
	f.endTurnWith(first.ChatID, false, "end_turn", usage(40_000))

	task = f.next(task)
	runs := f.runs(task)
	if len(runs) != 2 || runs[0].ChatID != first.ChatID || runs[0].TurnSeq != 2 {
		t.Fatalf("second run: %+v", runs)
	}
	if len(f.chats.started()) != 1 || len(f.chats.fresh) != 0 {
		t.Fatalf("chats made %d, new sessions %v", len(f.chats.started()), f.chats.fresh)
	}
	p := f.prompts()
	if !strings.Contains(p[0], "the next runs continue here") || !strings.Contains(p[1], "your earlier runs are above") {
		t.Fatalf("prompts: %q", p)
	}
	marks := f.userRuns(first.ChatID)
	if len(marks) != 2 || marks[0].RunID != first.ID || marks[1].RunID != runs[0].ID || marks[1].DueAt == nil || marks[1].Fresh {
		t.Fatalf("run marks: %+v", marks)
	}
	c, err := f.st.Chat(ctx, f.env.ID, first.ChatID)
	if err != nil || c.Title != "Inbox" {
		t.Fatalf("thread: %+v (%v)", c, err)
	}
}

// A schedule whose thread is new opens a chat for each run, named after the task and the time.
func TestANewThreadForEachRun(t *testing.T) {
	f := newFixture(t)
	f.sandbox(runtime.StatusRunning, true)
	each := daily
	each.Thread = store.ThreadNew
	task := f.due(f.scheduled("Inbox", each, f.now))
	f.endTurnWith(f.runs(task)[0].ChatID, false, "end_turn", usage(1000))
	task = f.next(task)
	runs := f.runs(task)
	if len(runs) != 2 || runs[0].ChatID == runs[1].ChatID || task.RunChatID != "" {
		t.Fatalf("runs: %+v, thread %q", runs, task.RunChatID)
	}
	c, err := f.st.Chat(context.Background(), f.env.ID, runs[0].ChatID)
	if err != nil || !strings.HasPrefix(c.Title, "Inbox · ") {
		t.Fatalf("chat: %+v (%v)", c, err)
	}
	if p := f.prompts(); strings.Contains(p[1], "thread") {
		t.Fatalf("a run of its own was told of a thread: %q", p[1])
	}
}

// A thread that was deleted or moved to the terminal is replaced by a new one.
func TestAGoneThreadIsReplaced(t *testing.T) {
	for name, gone := range map[string]func(f *fixture, chatID string){
		"deleted": func(f *fixture, id string) {
			if err := f.st.DeleteChat(context.Background(), f.env.ID, id); err != nil {
				f.t.Fatal(err)
			}
		},
		"in the terminal": func(f *fixture, id string) {
			if _, err := f.st.SetChatState(context.Background(), f.env.ID, id, store.ChatTerminal, store.ChatIdle); err != nil {
				f.t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.sandbox(runtime.StatusRunning, true)
			task := f.due(f.scheduled("Inbox", daily, f.now))
			old := task.RunChatID
			f.endTurnWith(old, false, "end_turn", usage(1000))
			gone(f, old)
			task = f.next(task)
			if task.RunChatID == "" || task.RunChatID == old || f.runs(task)[0].ChatID != task.RunChatID {
				t.Fatalf("thread %q after %q: %+v", task.RunChatID, old, f.runs(task))
			}
		})
	}
}

// A run that finds the context half full, or not said, starts a new session in the thread, with
// the last run's final message and the path of the task's notes.
func TestAFullThreadStartsANewSession(t *testing.T) {
	for name, u := range map[string]*chat.TurnUsage{"half full": usage(100_000), "unknown": nil} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.sandbox(runtime.StatusRunning, true)
			ctx := context.Background()
			task := f.due(f.scheduled("Inbox", daily, f.now))
			if err := f.st.SetTaskRepoName(ctx, f.env.ID, task.ID, "inbox"); err != nil {
				t.Fatal(err)
			}
			thread := task.RunChatID
			turn, _ := f.st.LastChatTurn(ctx, thread)
			if _, err := f.st.AddChatItem(ctx, store.ChatItem{ChatID: thread, TurnID: turn.ID, Kind: chat.KindAgent,
				Body: []byte(`{"text":"Three new issues, all triaged."}`)}); err != nil {
				t.Fatal(err)
			}
			f.endTurnWith(thread, false, "end_turn", u)
			task = f.next(task)
			if f.runs(task)[0].ChatID != thread || len(f.chats.fresh) != 1 || f.chats.fresh[0] != thread {
				t.Fatalf("runs %+v, new sessions %v", f.runs(task), f.chats.fresh)
			}
			p := f.prompts()[1]
			if !strings.Contains(p, "<studio-last-run>\nThree new issues, all triaged.\n</studio-last-run>") ||
				!strings.Contains(p, "~/studio/tasks/inbox/notes/") {
				t.Fatalf("prompt: %q", p)
			}
			if marks := f.userRuns(thread); !marks[1].Fresh {
				t.Fatalf("run marks: %+v", marks)
			}
		})
	}
}

// A run that leaves the context half full is followed by Studio's /compact where the harness
// takes it; the compaction belongs to the run, isn't news, and isn't a turn of the user's.
func TestAHalfFullThreadIsCompacted(t *testing.T) {
	f := newFixture(t)
	f.compacts = true
	f.sandbox(runtime.StatusRunning, true)
	ctx := context.Background()
	quiet := daily
	quiet.Quiet = true
	task := f.due(f.scheduled("Inbox", quiet, f.now))
	run := f.runs(task)[0]
	c := f.endTurnWith(run.ChatID, false, "end_turn", usage(120_000))
	if !c.Quiet || f.lastNews {
		t.Fatalf("the quiet run: %+v, news %v", c, f.lastNews)
	}
	f.chats.mu.Lock()
	queued := f.chats.queued
	f.chats.mu.Unlock()
	if len(queued) != 1 || queued[0].p.Text != CompactPrompt || queued[0].p.Run == nil || !queued[0].p.Run.Compact || queued[0].p.Run.RunID != run.ID {
		t.Fatalf("queued: %+v", queued)
	}
	f.idle()
	if err := f.chats.sendQueued(ctx); err != nil {
		t.Fatal(err)
	}
	c = f.endTurnWith(run.ChatID, false, "end_turn", usage(20_000))
	if !c.Quiet || f.lastNews {
		t.Fatalf("after the compaction: %+v, news %v", c, f.lastNews)
	}
	task = f.next(task)
	if len(f.chats.fresh) != 0 || f.runs(task)[0].ChatID != run.ChatID {
		t.Fatalf("after a compaction the run went on: new sessions %v, runs %+v", f.chats.fresh, f.runs(task))
	}
}

// Quiet is judged per run: a quiet run's message stays marked after a run that wasn't, and the
// thread is as quiet as its latest run.
func TestQuietPerRun(t *testing.T) {
	f := newFixture(t)
	f.sandbox(runtime.StatusRunning, true)
	quiet := daily
	quiet.Quiet = true
	task := f.due(f.scheduled("Inbox", quiet, f.now))
	thread := task.RunChatID
	if c := f.endTurnWith(thread, false, "end_turn", usage(1000)); !c.Quiet {
		t.Fatal("the first run was not quiet")
	}
	task = f.next(task)
	if c := f.endTurnWith(thread, true, "end_turn", usage(2000)); c.Quiet || !f.lastNews {
		t.Fatalf("a run that changed files left the thread quiet: %+v", c)
	}
	runs := f.runs(task)
	if runs[0].Quiet || !runs[1].Quiet {
		t.Fatalf("runs: %+v", runs)
	}
	if marks := f.userRuns(thread); !marks[0].Quiet || marks[1].Quiet {
		t.Fatalf("run marks: %+v", marks)
	}
}

// A run due while the task's last run still works goes into it as a message; one due while the
// user works in the thread waits for their turn.
func TestARunDueWhileTheLastWorks(t *testing.T) {
	f := newFixture(t)
	f.sandbox(runtime.StatusRunning, true)
	ctx := context.Background()
	task := f.due(f.scheduled("Inbox", daily, f.now))
	thread := task.RunChatID
	task = f.next(task) // the first run still works
	runs := f.runs(task)
	if len(runs) != 2 || runs[0].Outcome != store.RunStarted || runs[0].ChatID != thread || runs[0].TurnSeq != 1 || len(f.chats.steered) != 1 {
		t.Fatalf("runs %+v, steered %q", runs, f.chats.steered)
	}
	if marks := f.userRuns(thread); len(marks) != 2 || !marks[1].Steered {
		t.Fatalf("run marks: %+v", marks)
	}
	f.endTurnWith(thread, false, "end_turn", usage(1000))
	f.idle()

	// The user's turn in the thread: the run waits for it.
	if _, err := f.st.SetChatState(ctx, f.env.ID, thread, store.ChatRunning, store.ChatIdle); err != nil {
		t.Fatal(err)
	}
	if _, err := f.chats.turn(ctx, thread, chat.Prompt{Text: "Look at the new label too"}); err != nil {
		t.Fatal(err)
	}
	task = f.next(task)
	runs = f.runs(task)
	if len(runs) != 3 || runs[0].ChatID != thread || runs[0].TurnSeq != 0 || len(f.chats.steered) != 1 {
		t.Fatalf("runs %+v, steered %q", runs, f.chats.steered)
	}
	f.idle()
	if err := f.chats.sendQueued(ctx); err != nil {
		t.Fatal(err)
	}
	if runs = f.runs(task); runs[0].TurnSeq != 3 {
		t.Fatalf("the waiting run's turn: %+v", runs[0])
	}
}
