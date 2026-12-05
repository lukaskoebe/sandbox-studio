package hostsleep

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agenthook"
	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// at is 5 December 2026 at h:m:s in UTC, the zone the notes are given in here.
func at(h, m, s int) time.Time { return time.Date(2026, 12, 5, h, m, s, 0, time.UTC) }

// nap is the sleep of the report's example: 14:02 to 16:10.
var nap = Sleep{Start: at(14, 2, 0), End: at(16, 10, 0)}

type fakeNotes struct {
	*Notes
	now    time.Time
	sleeps []Sleep
}

func newNotes(sleeps ...Sleep) *fakeNotes {
	f := &fakeNotes{sleeps: sleeps}
	f.Notes = &Notes{
		Sleeps:   func() []Sleep { return f.sleeps },
		Now:      func() time.Time { return f.now },
		Location: time.UTC,
	}
	return f
}

// hook is ev of session s at t.
func (f *fakeNotes) hook(t time.Time, harness, s, event string, durationMs int64) string {
	f.now = t
	return f.Note("sb1", agenthook.Event{Harness: harness, Event: event, SessionID: s, DurationMs: durationMs})
}

const toolNote = "The host computer was asleep from 14:02 to 16:10 UTC (2 h 8 min) while this ran; it was paused, so a timeout may come from the sleep, not from the command. Run it again if needed."

// TestToolNote: Claude Code's Bash call began at 14:01 and timed out after the wake. The note
// is the same whether the guest's clock counted the sleep (the duration spans it) or not
// (the duration is the minute before and the second after), and it comes once per session.
func TestToolNote(t *testing.T) {
	for name, ms := range map[string]int64{
		"guest clock counted the sleep": (2*time.Hour + 9*time.Minute + 1*time.Second).Milliseconds(),
		"guest clock stopped":           61_000,
	} {
		t.Run(name, func(t *testing.T) {
			f := newNotes(nap)
			if got := f.hook(at(16, 10, 1), "claude", "s1", agenthook.ToolError, ms); got != toolNote {
				t.Fatalf("note %q", got)
			}
			if got := f.hook(at(16, 10, 3), "claude", "s1", agenthook.ToolEnd, ms); got != "" {
				t.Fatalf("told twice: %q", got)
			}
			// Another session in the same sandbox is told too, once.
			if got := f.hook(at(16, 10, 4), "claude", "s2", agenthook.ToolEnd, ms); got != toolNote {
				t.Fatalf("other session: %q", got)
			}
		})
	}
}

// TestToolNoteAfterTheWake: a call that began after the wake hears nothing, nor does one
// that ended before the host slept.
func TestToolNoteAfterTheWake(t *testing.T) {
	f := newNotes(nap)
	if got := f.hook(at(14, 1, 0), "claude", "s1", agenthook.ToolEnd, 5000); got != "" {
		t.Fatalf("before: %q", got)
	}
	if got := f.hook(at(16, 20, 0), "claude", "s1", agenthook.ToolEnd, 5000); got != "" {
		t.Fatalf("after: %q", got)
	}
	// The sleep is still untold, so a call that did span it hears about it.
	if got := f.hook(at(16, 20, 5), "claude", "s1", agenthook.ToolError, (2*time.Hour + 30*time.Minute).Milliseconds()); got != toolNote {
		t.Fatalf("spanning: %q", got)
	}
}

// TestToolNoteWithoutDuration: Codex's PostToolUse has no duration, so the call began after
// the last hook Studio heard from the session; with none heard, nothing is said.
func TestToolNoteWithoutDuration(t *testing.T) {
	f := newNotes(nap)
	if got := f.hook(at(16, 10, 5), "codex", "c0", agenthook.ToolEnd, 0); got != "" {
		t.Fatalf("unheard session: %q", got)
	}
	f.hook(at(14, 0, 0), "codex", "c1", agenthook.UserPrompt, 0)
	f.hook(at(14, 1, 0), "codex", "c1", agenthook.ToolEnd, 0)
	if got := f.hook(at(16, 10, 5), "codex", "c1", agenthook.ToolEnd, 0); got != toolNote {
		t.Fatalf("note %q", got)
	}
	if got := f.hook(at(16, 11, 0), "codex", "c1", agenthook.ToolEnd, 0); got != "" {
		t.Fatalf("told twice: %q", got)
	}
}

const promptNote = "The host computer was asleep from 14:02 to 16:10 UTC (2 h 8 min) during your last turn. Tool calls that ran then were paused, so a timeout may come from the sleep, not from the command. Run them again if needed."

// TestPromptNote: the next prompt tells a sleep the last turn ran across that no tool event
// told, if a tool event or the turn's stop proves the turn was still going after it.
func TestPromptNote(t *testing.T) {
	t.Run("turn ran across the sleep", func(t *testing.T) {
		f := newNotes(nap)
		f.hook(at(13, 50, 0), "opencode", "o1", agenthook.UserPrompt, 0)
		f.hook(at(16, 15, 0), "opencode", "o1", agenthook.Stop, 0)
		if got := f.hook(at(16, 30, 0), "opencode", "o1", agenthook.UserPrompt, 0); got != promptNote {
			t.Fatalf("note %q", got)
		}
		f.hook(at(16, 40, 0), "opencode", "o1", agenthook.Stop, 0)
		if got := f.hook(at(16, 50, 0), "opencode", "o1", agenthook.UserPrompt, 0); got != "" {
			t.Fatalf("told twice: %q", got)
		}
	})
	t.Run("turn was over before the sleep", func(t *testing.T) {
		f := newNotes(nap)
		f.hook(at(13, 50, 0), "claude", "c1", agenthook.UserPrompt, 0)
		f.hook(at(13, 55, 0), "claude", "c1", agenthook.Stop, 0)
		if got := f.hook(at(16, 30, 0), "claude", "c1", agenthook.UserPrompt, 0); got != "" {
			t.Fatalf("idle session told: %q", got)
		}
	})
	t.Run("the spanning call's hook failed, a later one got through", func(t *testing.T) {
		f := newNotes(nap)
		f.hook(at(13, 50, 0), "claude", "c1", agenthook.UserPrompt, 0)
		f.hook(at(16, 12, 0), "claude", "c1", agenthook.ToolEnd, 1000) // began after the wake
		f.hook(at(16, 15, 0), "claude", "c1", agenthook.Stop, 0)
		if got := f.hook(at(16, 30, 0), "claude", "c1", agenthook.UserPrompt, 0); got != promptNote {
			t.Fatalf("note %q", got)
		}
	})
	t.Run("a tool event told it", func(t *testing.T) {
		f := newNotes(nap)
		f.hook(at(13, 50, 0), "claude", "c1", agenthook.UserPrompt, 0)
		if got := f.hook(at(16, 10, 1), "claude", "c1", agenthook.ToolError, 61_000); got != toolNote {
			t.Fatalf("tool note %q", got)
		}
		f.hook(at(16, 15, 0), "claude", "c1", agenthook.Stop, 0)
		if got := f.hook(at(16, 30, 0), "claude", "c1", agenthook.UserPrompt, 0); got != "" {
			t.Fatalf("told twice: %q", got)
		}
	})
	t.Run("only a tool event after the wake, no stop", func(t *testing.T) {
		f := newNotes(nap)
		f.hook(at(13, 50, 0), "claude", "c1", agenthook.UserPrompt, 0)
		f.hook(at(16, 12, 0), "claude", "c1", agenthook.ToolEnd, 1000)
		if got := f.hook(at(16, 30, 0), "claude", "c1", agenthook.UserPrompt, 0); got != promptNote {
			t.Fatalf("note %q", got)
		}
	})
	t.Run("resumed and compacted after the wake, idle before it", func(t *testing.T) {
		f := newNotes(nap)
		f.hook(at(13, 50, 0), "claude", "c1", agenthook.UserPrompt, 0)
		f.hook(at(13, 55, 0), "claude", "c1", agenthook.Stop, 0)
		f.hook(at(16, 20, 0), "claude", "c1", agenthook.SessionStart, 0)
		f.hook(at(16, 21, 0), "claude", "c1", agenthook.PreCompact, 0)
		if got := f.hook(at(16, 30, 0), "claude", "c1", agenthook.UserPrompt, 0); got != "" {
			t.Fatalf("idle session told: %q", got)
		}
	})
	t.Run("no hook after the wake", func(t *testing.T) {
		f := newNotes(nap)
		f.hook(at(13, 50, 0), "opencode", "o1", agenthook.UserPrompt, 0)
		if got := f.hook(at(16, 30, 0), "opencode", "o1", agenthook.UserPrompt, 0); got != "" {
			t.Fatalf("told without proof the turn went on: %q", got)
		}
	})
	t.Run("first prompt Studio hears", func(t *testing.T) {
		f := newNotes(nap)
		if got := f.hook(at(16, 30, 0), "claude", "c1", agenthook.UserPrompt, 0); got != "" {
			t.Fatalf("note %q", got)
		}
	})
}

// TestNoteText: several sleeps, sleeps on another day, and the durations.
func TestNoteText(t *testing.T) {
	f := newNotes(
		Sleep{Start: time.Date(2026, 12, 4, 23, 0, 0, 0, time.UTC), End: at(1, 0, 0)},
		Sleep{Start: at(2, 0, 0), End: at(7, 5, 0)},
	)
	got := f.hook(at(7, 6, 0), "claude", "s1", agenthook.ToolError, (9 * time.Hour).Milliseconds())
	want := "The host computer slept 2 times between Fri 4 Dec 23:00 and 07:05 UTC (7 h 5 min in all) while this ran;"
	if !strings.HasPrefix(got, want) {
		t.Fatalf("note %q, want %q…", got, want)
	}
	for d, want := range map[time.Duration]string{
		40 * time.Second:                "40 s",
		45*time.Minute + 20*time.Second: "45 min",
		2*time.Hour + 8*time.Minute:     "2 h 8 min",
		3 * time.Hour:                   "3 h",
		27*time.Hour + 10*time.Minute:   "1 d 3 h",
		48 * time.Hour:                  "2 d",
	} {
		if got := durationText(d); got != want {
			t.Errorf("%v: %q, want %q", d, got, want)
		}
	}
}

func TestNotesIgnoreSessionlessAndBound(t *testing.T) {
	f := newNotes(nap)
	if got := f.hook(at(16, 10, 1), "claude", "", agenthook.ToolEnd, 100_000_000); got != "" {
		t.Fatalf("no session: %q", got)
	}
	if got := f.hook(at(16, 10, 1), "claude", strings.Repeat("s", agenthook.MaxSessionID+1), agenthook.ToolEnd, 100_000_000); got != "" {
		t.Fatalf("long session ID: %q", got)
	}
	// A duration out of bounds is no duration: with nothing heard before, no note.
	if got := f.hook(at(16, 10, 1), "claude", "s9", agenthook.ToolEnd, agenthook.MaxDuration+1); got != "" {
		t.Fatalf("huge duration: %q", got)
	}
	for i := range maxSessions + 10 {
		f.hook(at(16, 20, 0).Add(time.Duration(i)*time.Millisecond), "claude", fmt.Sprint(i), agenthook.Stop, 0)
	}
	if len(f.sessions) > maxSessions {
		t.Fatalf("%d sessions kept", len(f.sessions))
	}
	if _, ok := f.sessions["sb1\x00claude\x00"+fmt.Sprint(maxSessions+9)]; !ok {
		t.Fatal("the newest session was dropped")
	}
}

// TestRoute: tool events, and stops without a transcript, are answered here and never reach
// the memory; a prompt's note comes before the memory's context, and alone when the memory
// fails; everything else passes through untouched.
func TestRoute(t *testing.T) {
	f := newNotes(nap)
	var calls []string
	memErr := error(nil)
	route := f.Route(func(_ context.Context, sandbox, method string, params json.RawMessage) (any, error) {
		var ev agenthook.Event
		_ = json.Unmarshal(params, &ev)
		calls = append(calls, method+" "+ev.Event)
		if memErr != nil {
			return nil, memErr
		}
		return agenthook.Result{Event: ev.Event, Context: "<studio-memory>use pnpm</studio-memory>"}, nil
	})
	call := func(t time.Time, ev agenthook.Event) (any, error) {
		f.now = t
		ev.Harness, ev.SessionID = "claude", "s1"
		b, _ := json.Marshal(ev)
		return route(context.Background(), "sb1", agentproto.MethodHook, b)
	}
	_, _ = call(at(13, 50, 0), agenthook.Event{Event: agenthook.UserPrompt})
	res, err := call(at(16, 10, 1), agenthook.Event{Event: agenthook.ToolError, DurationMs: 61_000})
	if err != nil || res != (agenthook.Result{Event: agenthook.ToolError, Context: toolNote}) {
		t.Fatalf("tool: %+v %v", res, err)
	}
	res, _ = call(at(16, 10, 2), agenthook.Event{Event: agenthook.ToolEnd, DurationMs: 10})
	if res != (agenthook.Result{Event: agenthook.ToolEnd}) {
		t.Fatalf("quiet tool: %+v", res)
	}
	if strings.Join(calls, ",") != "hook user-prompt" {
		t.Fatalf("memory heard %q", calls)
	}

	// A prompt after a turn that ran across a second sleep, with no tool event after it.
	f.sleeps = append(f.sleeps, Sleep{Start: at(17, 0, 0), End: at(18, 0, 0)})
	_, _ = call(at(18, 5, 0), agenthook.Event{Event: agenthook.Stop})
	res, err = call(at(18, 10, 0), agenthook.Event{Event: agenthook.UserPrompt})
	r, _ := res.(agenthook.Result)
	if err != nil || !strings.HasPrefix(r.Context, "The host computer was asleep from 17:00 to 18:00 UTC (1 h) during your last turn.") ||
		!strings.HasSuffix(r.Context, "\n\n<studio-memory>use pnpm</studio-memory>") {
		t.Fatalf("prompt: %+v %v", res, err)
	}

	// The memory fails: the note goes alone; without a note the error goes back.
	f.sleeps = append(f.sleeps, Sleep{Start: at(19, 0, 0), End: at(20, 0, 0)})
	memErr = errors.New("db locked")
	_, _ = call(at(20, 5, 0), agenthook.Event{Event: agenthook.Stop})
	res, err = call(at(20, 10, 0), agenthook.Event{Event: agenthook.UserPrompt})
	if r, _ := res.(agenthook.Result); err != nil || !strings.HasPrefix(r.Context, "The host computer was asleep from 19:00 to 20:00 UTC") {
		t.Fatalf("memory failed: %+v %v", res, err)
	}
	if _, err := call(at(20, 20, 0), agenthook.Event{Event: agenthook.UserPrompt}); !errors.Is(err, memErr) {
		t.Fatalf("error swallowed: %v", err)
	}
	if _, err := call(at(20, 30, 0), agenthook.Event{Event: agenthook.Stop, Transcript: "user: hi\n"}); !errors.Is(err, memErr) {
		t.Fatalf("stop's error swallowed: %v", err)
	}
	calls = nil
	if res, err := call(at(20, 40, 0), agenthook.Event{Event: agenthook.Stop}); err != nil || res != (agenthook.Result{Event: agenthook.Stop}) || len(calls) != 0 {
		t.Fatalf("bare stop: %+v %v, memory heard %q", res, err, calls)
	}

	// Other calls pass through.
	calls = nil
	memErr = nil
	if _, err := route(context.Background(), "sb1", "remember", json.RawMessage(`{}`)); err != nil || len(calls) != 1 {
		t.Fatalf("other method: %v %q", err, calls)
	}
}
