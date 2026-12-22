package browser

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// The user's find asks the guest with the query, only while the user drives, as it scrolls the
// page, and takes nothing the guest's script couldn't answer.
func TestFind(t *testing.T) {
	f := newFixture(t)
	if err := f.svc.Start(f.ctx, f.env, f.ada.ID); err != nil {
		t.Fatal(err)
	}
	ask := func(page any, q agentproto.BrowserFindQuery) (FoundText, error) {
		f.fb.mu.Lock()
		f.fb.found = page
		f.fb.mu.Unlock()
		return f.svc.Find(f.ctx, f.env, f.ada.ID, "", q)
	}
	page := func(count, current int) map[string]int { return map[string]int{"count": count, "current": current} }
	q := agentproto.BrowserFindQuery{Text: `a "word"`, Go: 2}
	if _, err := ask(page(3, 2), q); !errors.Is(err, ErrNoTakeover) {
		t.Fatalf("while the agent drives: %v", err)
	}
	if err := f.svc.SetTakeover(f.ctx, f.env, f.ada.ID, "", true); err != nil {
		t.Fatal(err)
	}
	if got, err := ask(page(3, 2), q); err != nil || got != (FoundText{Count: 3, Current: 2}) {
		t.Fatalf("found %+v, %v", got, err)
	}
	last := f.fb.allCommands()
	if cmd := last[len(last)-1]; !slices.Equal(cmd.Args, []string{agentproto.BrowserFind, `{"text":"a \"word\"","matchCase":false,"go":2}`}) {
		t.Errorf("command = %+v", cmd)
	}
	if got, err := ask(page(0, -1), q); err != nil || got != (FoundText{Current: -1}) {
		t.Errorf("nothing found: %+v, %v", got, err)
	}
	for _, bad := range []any{nil, "3", page(3, 3), page(-1, -1), page(maxFound+1, 0), page(1, -2)} {
		if got, err := ask(bad, q); err == nil {
			t.Errorf("%v: found %+v, want an error", bad, got)
		}
	}
	if _, err := ask(page(1, 0), agentproto.BrowserFindQuery{Text: strings.Repeat("ä", agentproto.MaxBrowserFind+1)}); !errors.Is(err, ErrLongFind) {
		t.Errorf("a long text: %v", err)
	}
	st := f.state(f.ada.ID)
	f.svc.mu.Lock()
	st.visible = true
	f.svc.mu.Unlock()
	if _, err := ask(page(1, 0), q); !errors.Is(err, ErrHidden) {
		t.Errorf("a page showing a credential: %v", err)
	}
}
