package sandboxes

import (
	"maps"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// The owner's other Studios see who works in a terminal from what the watcher saw last: an agent
// that prints counts for its computer's teammate, one at its prompt or seen too long ago doesn't.
func TestWorkingTerminals(t *testing.T) {
	st, err := store.Open(t.Context(), ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := t.Context()
	env, err := st.CreateEnvironment(ctx, "Home lab")
	if err != nil {
		t.Fatal(err)
	}
	ada, err := st.CreateTeammate(ctx, store.Teammate{EnvironmentID: env.ID, Name: "Ada", Harness: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	m := &Manager{Store: st}
	add := func(name, teammate string, at time.Time, list ...Terminal) {
		sb, err := st.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: name, TeammateID: teammate})
		if err != nil {
			t.Fatal(err)
		}
		if m.terminals.last == nil {
			m.terminals.last = map[string]watchedTerminals{}
		}
		m.terminals.last[sb.ID] = watchedTerminals{env: env.ID, at: at, list: list}
	}
	works := Terminal{Agent: true, State: TerminalWorking}
	now := time.Now()
	add("shop", ada.ID, now, works, works, Terminal{Agent: true, State: TerminalIdle}, Terminal{State: TerminalBusy})
	add("old", ada.ID, now.Add(-time.Hour), works)
	add("mine", "", now, works)
	got, err := m.WorkingTerminals(ctx, env.ID)
	if err != nil || !maps.Equal(got, map[string]int{ada.ID: 2}) {
		t.Errorf("%v, %v", got, err)
	}
	if m.watchedElsewhere() {
		t.Error("watched before anyone asked")
	}
	if m.WatchedElsewhere(); !m.watchedElsewhere() {
		t.Error("not watched")
	}
}
